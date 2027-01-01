package stream

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/internal/testload"
)

// mail writes to ida as from and gives the mail's number.
func (y *crewYard) mail(t *testing.T, from, text string) uint64 {
	t.Helper()
	ctx := context.Background()
	must(t, y.Mail(ctx, "ida", text, from))
	seq, err := y.Head(ctx)
	must(t, err)
	return seq
}

// unread is how many entries the member has not handled.
func (y *crewYard) unread(t *testing.T, member string) *store.InboxPage {
	t.Helper()
	page, err := y.InboxFor(context.Background(), member, "", 100)
	must(t, err)
	return page
}

// take has the session take its inbox, as the daemon asks it to.
func (y *crewYard) take(t *testing.T, member string, handle map[string]any) {
	t.Helper()
	must(t, y.r.TakeInbox(context.Background(), handle, y.unread(t, member).Last))
}

func (y *crewYard) idle(t *testing.T, handle map[string]any) {
	t.Helper()
	eventually(t, "the session idle", func() bool {
		s, err := y.r.Status(context.Background(), handle)
		return err == nil && s == "idle"
	})
}

// answers is what jo got from ida, each as "<answered seq> <text>".
func (y *crewYard) answers(t *testing.T) []string {
	t.Helper()
	letters, _, err := y.Conversation(context.Background(), "jo", "ida", 0, 0, 0)
	must(t, err)
	var got []string
	for _, l := range letters {
		if l.From == "ida" {
			got = append(got, fmt.Sprintf("%d %s", l.Answered, l.Text))
		}
	}
	return got
}

func (y *crewYard) wantAnswers(t *testing.T, want ...string) {
	t.Helper()
	if got := y.answers(t); !slices.Equal(got, want) {
		t.Errorf("answers %q, want %q", got, want)
	}
}

// kill ends the holder of handle as nothing of its own would.
func (y *crewYard) kill(t *testing.T, handle map[string]any) {
	t.Helper()
	_, p := holderOf(handle)
	must(t, syscall.Kill(p.PID, syscall.SIGKILL))
	eventually(t, "the holder gone", func() bool {
		alive, err := y.r.Alive(context.Background(), handle)
		return err == nil && !alive
	})
}

func (y *crewYard) write(t *testing.T, name string) {
	t.Helper()
	must(t, os.WriteFile(filepath.Join(y.work, name), nil, 0o600))
}

func reply(seq uint64, text string) string { return fmt.Sprintf("%d %s", seq, text) }

// Each mail of a person is a turn, whose last text is its answer. What stands
// between them is an event in a turn that answers nobody.
func TestAMailIsAnsweredWithTheTextOfItsTurn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y := newCrewYard(t, nil)
	member := y.member(t, "ida")
	member.On = append(member.On, "runtime_up")
	if _, err := y.PutCrew(ctx, member, "jo"); err != nil {
		t.Fatal(err)
	}
	handle := y.start(t)
	y.idle(t, handle)
	one := y.mail(t, "jo", "talk one")
	must(t, y.LogDispatch(ctx, "", "runtime_up", "yard", map[string]any{"group": "test", "runner": "test"}))
	two := y.mail(t, "jo", "talk two")
	three := y.mail(t, "jo", "talk three")
	y.take(t, "ida", handle)
	later := y.mail(t, "jo", "talk of later") // past what the session was told of
	eventually(t, "three answers", func() bool { return len(y.answers(t)) == 3 })
	y.idle(t, handle)
	y.wantAnswers(t, reply(one, "one"), reply(two, "two"), reply(three, "three"))
	waitLive(t, filepath.Join(y.home, "live", "ida.json"), liveText{State: "ready", Answers: three, Text: "three"})
	if left := y.unread(t, "ida"); left.Total != 1 || left.Last != later {
		t.Errorf("%d unread through %d, want the mail %d alone", left.Total, left.Last, later)
	}
	var order []string
	for l := range strings.Lines(y.read("messages")) {
		for _, w := range []string{"yardr prime", "is sent to jo", "Nobody is sent", "talk one", "runtime_up", "talk two", "talk three", "talk of"} {
			if strings.Contains(l, w) {
				order = append(order, w)
			}
		}
	}
	if want := []string{"yardr prime", "is sent to jo", "talk one", "Nobody is sent", "runtime_up", "is sent to jo", "talk two", "is sent to jo", "talk three"}; !slices.Equal(order, want) {
		t.Errorf("handed over %q, want %q", order, want)
	}
}

func TestTwoMembersWhoWriteToEachOtherStop(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y := newCrewYard(t, nil)
	ida := y.start(t)
	bo, err := y.r.StartCrew(ctx, y.member(t, "bo"), "")
	must(t, err)
	must(t, y.CrewStartedFor(ctx, "bo", "", bo))
	y.idle(t, ida)
	y.idle(t, bo)
	must(t, y.Mail(ctx, "bo", "talk to bo", "ida"))
	must(t, y.Mail(ctx, "ida", "talk to ida", "bo"))
	for member, handle := range map[string]map[string]any{"ida": ida, "bo": bo} {
		y.take(t, member, handle)
		eventually(t, "the mail handled by "+member, func() bool { return y.unread(t, member).Total == 0 })
		y.idle(t, handle)
	}
	mails, err := y.EventsOfKind(ctx, "mail", 100)
	must(t, err)
	if len(mails) != 2 {
		t.Errorf("%d mails, want the two they wrote", len(mails))
	}
}

// What the agent did about the mail itself is its answer, and a turn without
// words has one too.
func TestWhatElseAnswersAMail(t *testing.T) {
	t.Parallel()
	yardr := "'" + self() + "'"
	long := strings.TrimSpace(strings.Repeat("word ", store.MaxMailParts*store.MaxMailBytes/5+2000))
	for name, c := range map[string]struct {
		mail string
		want []string // the texts jo gets
	}{
		"no words":       {"hush", []string{"(The turn ended with nothing written.)"}},
		"its own reply":  {"tool echo mine | " + yardr + " reply SEQ -", []string{"mine"}},
		"a reaction":     {"tool " + yardr + " react SEQ ✅", nil},
		"eyes alone":     {"tool " + yardr + " react SEQ 👀", []string{"done"}},
		"more than fits": {"long", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			y := newCrewYard(t, nil)
			handle := y.start(t)
			y.idle(t, handle)
			if c.mail == "long" {
				must(t, os.WriteFile(filepath.Join(y.work, "long"), []byte(long), 0o600))
			}
			seq := y.mail(t, "jo", c.mail)
			y.take(t, "ida", handle)
			eventually(t, "the mail handled", func() bool { return y.unread(t, "ida").Total == 0 })
			y.idle(t, handle)
			got := y.answers(t)
			if c.mail == "long" {
				if len(got) != store.MaxMailParts || !strings.HasSuffix(got[len(got)-1], "The rest is left out.)") {
					t.Errorf("%d mails, the last ending %.80q", len(got), got[len(got)-1][max(0, len(got[len(got)-1])-80):])
				}
				return
			}
			var want []string
			for _, text := range c.want {
				want = append(want, reply(seq, text))
			}
			if !slices.Equal(got, want) {
				t.Errorf("answers %q, want %q", got, want)
			}
		})
	}
}

// A stopped turn answers its mail with what there was of it, and one that
// answers nobody is marked as handled all the same. What waits behind it is
// handed over.
func TestAStoppedTurn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y := newCrewYard(t, nil)
	handle := y.start(t)
	y.idle(t, handle)
	y.SetInterrupter(y.r)
	// stop stops the turn once it is in its middle, as InterruptSession does.
	stop := func() {
		t.Helper()
		left(t, y.work)
		must(t, os.Remove(filepath.Join(y.work, "left")))
		_, err := y.InterruptSession(ctx, "ida")
		must(t, err)
	}
	handled := func(what string) {
		t.Helper()
		eventually(t, what, func() bool { return y.unread(t, "ida").Total == 0 })
		y.idle(t, handle)
	}

	one := y.mail(t, "jo", "slow")
	y.take(t, "ida", handle)
	stop()
	handled("the stopped mail")
	y.wantAnswers(t, reply(one, "begun\n\n"+stoppedLine))

	two := y.mail(t, "jo", "mute") // nothing is written before it is stopped
	three := y.mail(t, "jo", "talk after")
	four := y.mail(t, "jo", "slow finishes") // it ends well all the same
	y.mail(t, "bo", "mute")                  // a turn that answers nobody
	y.take(t, "ida", handle)
	stop() // two
	stop() // four
	stop() // the other member's mail
	handled("what waited behind")
	y.wantAnswers(t, reply(one, "begun\n\n"+stoppedLine), reply(two, stoppedLine), reply(three, "after"), reply(four, "done"))
	if n := strings.Count(y.read("messages"), "mute"); n != 2 {
		t.Errorf("what was stopped was handed over %d times, want each once", n)
	}

	if _, err := y.InterruptSession(ctx, "ida"); err == nil || !strings.Contains(err.Error(), "sent no interrupt") {
		t.Errorf("a stop to an idle member = %v, want it refused", err)
	}
}

// A turn that a command in the background began goes on with the mail whose
// turn started the command, where that is known.
func TestATurnOfClaudeCodesOwn(t *testing.T) {
	t.Parallel()
	y := newCrewYard(t, nil)
	handle := y.start(t)
	y.idle(t, handle)
	var want []string
	// say has a mail start a command and gives its number once it is answered.
	say := func(text string) uint64 {
		t.Helper()
		seq := y.mail(t, "jo", text)
		y.take(t, "ida", handle)
		want = append(want, reply(seq, "started"))
		eventually(t, "the answer of the mail's turn", func() bool { return len(y.answers(t)) == len(want) })
		y.idle(t, handle)
		return seq
	}
	turns := func() int {
		d, _ := holderOf(handle)
		s, err := d.Status()
		must(t, err)
		return s.Turns
	}
	// over has the command end, and waits for its turn.
	over := func() {
		t.Helper()
		was := turns()
		y.write(t, "bg")
		eventually(t, "the command's turn", func() bool { return turns() > was })
		y.idle(t, handle)
	}

	seq := say("bg R1 the result")
	over()
	want = append(want, reply(seq, "the result"))
	y.wantAnswers(t, want...)

	seq = say("bg R2 bg R3 the last")
	over() // its turn writes nothing and starts another
	y.wantAnswers(t, want...)
	over()
	want = append(want, reply(seq, "the last"))
	y.wantAnswers(t, want...)

	say("bg R4 unknown nobody's")
	over()
	y.wantAnswers(t, want...)

	// The mail handed over just as such a turn begins is taken into it. The one
	// text answers two things, so nobody gets it, and the mail comes again.
	say("bg R5 folds bg R6 nested")
	y.write(t, "bg")
	eventually(t, "the command's end seen", func() bool { _, err := os.Stat(filepath.Join(y.work, "bg")); return err != nil })
	seq = y.mail(t, "jo", "talk again")
	y.take(t, "ida", handle)
	eventually(t, "the mail handled", func() bool { return y.unread(t, "ida").Total == 0 })
	y.idle(t, handle)
	want = append(want, reply(seq, "again"))
	y.wantAnswers(t, want...)
	if n := strings.Count(y.read("messages"), "talk again"); n != 2 {
		t.Errorf("the mail was handed over %d times, want 2", n)
	}
	before := turns()
	y.write(t, "bg")
	eventually(t, "the folded turn's background result", func() bool { return turns() > before })
	y.idle(t, handle)
	y.wantAnswers(t, want...)

	// A failed mail turn does not pass its background run a reply target.
	seq = y.mail(t, "jo", "bgfail R7 later")
	y.take(t, "ida", handle)
	y.idle(t, handle)
	y.wantAnswers(t, want...)
	if left := y.unread(t, "ida"); left.Total != 1 || left.Last != seq {
		t.Errorf("%d unread through %d, want the failed mail %d", left.Total, left.Last, seq)
	}
	before = turns()
	y.write(t, "bg")
	eventually(t, "the failed turn's background result", func() bool { return turns() > before })
	y.idle(t, handle)
	y.wantAnswers(t, want...)
	if left := y.unread(t, "ida"); left.Total != 1 || left.Last != seq {
		t.Errorf("%d unread through %d after the background result, want the failed mail %d", left.Total, left.Last, seq)
	}
}

// A session that was cut off is taken up again, and its mail is answered once.
func TestACutOffSessionIsTakenUp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, sent := range map[string]bool{"in the turn": false, "after the answer": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			y := newCrewYard(t, nil)
			was := y.start(t)
			y.idle(t, was)
			seq := y.mail(t, "jo", "slow")
			y.take(t, "ida", was)
			left(t, y.work) // the turn is in its middle
			if sent {
				must(t, y.MailReply(ctx, "jo", "done", "ida", seq))
			}
			y.kill(t, was)
			y.write(t, "go")
			now := y.start(t)
			y.idle(t, now)
			if id := was[store.HandleAgentSession].(string); !strings.HasSuffix(y.read("args"), "--resume\n"+id) || now[store.HandleAgentSession] != id {
				t.Errorf("session %v with %q, want %v resumed", now[store.HandleAgentSession], y.read("args"), id)
			}
			y.take(t, "ida", now)
			eventually(t, "the mail handled", func() bool { return y.unread(t, "ida").Total == 0 })
			y.idle(t, now)
			y.wantAnswers(t, reply(seq, "done"))
			if got := y.read("messages"); strings.Count(got, "yardr prime") != 1 || strings.Count(got, "was cut off") != 1 {
				t.Errorf("messages %q, want one prime and one word of the cut", got)
			}
		})
	}
}

func TestWhichSessionsAreTakenUp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y := newCrewYard(t, nil)
	id := func(handle map[string]any) string { return handle[store.HandleAgentSession].(string) }
	dies := func(handle map[string]any) {
		t.Helper()
		eventually(t, "the end of a session that cannot be resumed", func() bool { alive, err := y.r.Alive(ctx, handle); return err == nil && !alive })
	}
	first := y.start(t)
	y.idle(t, first)
	y.kill(t, first)
	y.write(t, "noresume")
	for try := range 2 {
		again := y.start(t)
		if id(again) != id(first) {
			t.Fatalf("try %d began a new session, want the one before resumed", try+1)
		}
		dies(again)
	}
	fresh := y.start(t)
	if id(fresh) == id(first) {
		t.Fatal("a third try to resume, want a new session")
	}
	must(t, os.Remove(filepath.Join(y.work, "noresume")))
	y.idle(t, fresh)

	must(t, y.r.Stop(ctx, fresh)) // as yardr crew stop has it
	stopped := y.start(t)
	if id(stopped) == id(fresh) {
		t.Error("a session that was stopped is resumed")
	}
	y.idle(t, stopped)

	// Ended by a signal, as when the machine goes down.
	d, p := holderOf(stopped)
	must(t, syscall.Kill(p.PID, syscall.SIGTERM))
	dies(stopped)
	if s, err := d.Status(); err != nil || s.End == nil || s.End.Asked {
		t.Errorf("end %+v, %v after a signal, want one nobody asked for", s.End, err)
	}
	signalled := y.start(t)
	if id(signalled) != id(stopped) {
		t.Error("a session a signal ended is not resumed")
	}
	y.idle(t, signalled)

	_, err := y.Journal(ctx, "ida", store.NoteHandoff, "go on with the shed", "ida")
	must(t, err)
	y.kill(t, signalled)
	if handed := y.start(t); id(handed) == id(signalled) {
		t.Error("a session that handed off is resumed")
	}
}

// The next session has the inbox once a restart is asked for.
func TestNothingIsHandedOverBeforeARestart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y := newCrewYard(t, nil)
	handle := y.start(t)
	y.idle(t, handle)
	y.mail(t, "jo", "talk one")
	_, err := y.Journal(ctx, "ida", store.NoteHandoff, "go on with the shed", "ida")
	must(t, err)
	y.take(t, "ida", handle)
	y.idle(t, handle)
	y.wantAnswers(t)
	if left := y.unread(t, "ida"); left.Total != 1 || strings.Contains(y.read("messages"), "talk one") {
		t.Errorf("%d unread, messages %q, want the mail left alone", left.Total, y.read("messages"))
	}
}

// The server is gone while the answer is to be sent.
func TestAnAnswerWaitsForTheServer(t *testing.T) {
	t.Parallel()
	y := newCrewYard(t, nil)
	handle := y.start(t)
	y.idle(t, handle)
	seq := y.mail(t, "jo", "slow")
	y.take(t, "ida", handle)
	left(t, y.work)
	y.gone()
	d, _ := holderOf(handle)
	s, err := d.Status()
	must(t, err)
	y.write(t, "go")
	waitStatus(t, d, "the end of the turn", func(now Status) bool { return now.Turns > s.Turns })
	if status, err := y.r.Status(context.Background(), handle); err != nil || status != "working" {
		t.Errorf("status %q, %v with an answer to send, want working", status, err)
	}
	y.serve(t)
	eventually(t, "the mail handled", func() bool { return y.unread(t, "ida").Total == 0 })
	y.idle(t, handle)
	y.wantAnswers(t, reply(seq, "done"))
}

// yard is a stand-in for yardr whose errands end once the file go is in dir,
// and fail while the file down is there, as the first wait for a card does. A
// put or a wait is held while holdput or holdwait is there, and next, where it
// is, is what is handed over. It leaves in dir what it was asked.
func yard(t *testing.T) (bin, dir string) {
	t.Helper()
	dir = t.TempDir()
	bin = filepath.Join(dir, "yardr")
	must(t, os.WriteFile(bin, []byte(`#!/bin/sh
cd '`+dir+`' || exit 1
echo "$* <$(cat)>" >>asked
[ ! -e down ] || { echo no server >&2; exit 1; }
case "$2" in
next) if [ -e next ]; then cat next; rm next; elif mkdir handed 2>/dev/null; then echo '{"seq":7,"answer":true,"text":"talk hello"}'; else echo '{}'; fi;;
put) while [ -e holdput ]; do sleep 0.02; done; echo '{"ask":5}';;
wait) while [ -e holdwait ]; do sleep 0.02; done; mkdir waited 2>/dev/null && exit 1; echo '{"allow":true}';;
answer) echo $$ >pid; while [ ! -e go ]; do sleep 0.02; done; echo sent >>sent;;
esac
`), 0o700))
	return bin, dir
}

func asked(dir string) string {
	b, _ := os.ReadFile(filepath.Join(dir, "asked"))
	return string(b)
}

// An end waits for an answer that is being sent, and not for good.
func TestAnEndWaitsForTheAnswer(t *testing.T) {
	t.Parallel()
	for name, sends := range map[string]bool{"sent": true, "never sent": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bin, dir := yard(t)
			d, _, _, wait := inProcess(t, func(h *holder) {
				h.yard = bin
				if !sends {
					h.endWait = 300 * time.Millisecond
				}
			})
			must(t, d.send(me(), command{Do: doMessage, Text: "talk first"}))
			must(t, d.send(me(), command{Do: doInbox, Through: 9}))
			eventually(t, "the answer under way", func() bool { b, _ := os.ReadFile(filepath.Join(dir, "pid")); return len(b) > 0 })
			must(t, d.send(me(), command{Do: doEnd}))
			s := waitStatus(t, d, "the end taken", func(s Status) bool { return s.End != nil })
			if !s.End.Asked || sends && s.State == StateEnded {
				t.Errorf("status %+v, end %+v with an answer under way, want an end that was asked for and waits", s, s.End)
			}
			if sends {
				must(t, os.WriteFile(filepath.Join(dir, "go"), nil, 0o600))
			}
			must(t, wait())
			if _, err := os.Stat(filepath.Join(dir, "sent")); (err == nil) != sends {
				t.Errorf("the answer was sent: %v, want %v", err == nil, sends)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "pid"))
			pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			gone(t, pid)
		})
	}
}

// What cannot be done is given up, and the holder goes on.
func TestAnErrandIsGivenUp(t *testing.T) {
	t.Parallel()
	bin, dir := yard(t)
	must(t, os.WriteFile(filepath.Join(dir, "down"), nil, 0o600))
	var errs tail
	// Each try starts a script. On a loaded machine the first alone can outlast
	// a short tryFor, and the test wants a second.
	d, _, _, wait := inProcess(t, func(h *holder) { h.yard, h.tryFor, h.errs = bin, testload.Scale(time.Second), &errs })
	must(t, d.send(me(), command{Do: doInbox, Through: 9}))
	waitStatus(t, d, "idle again", func(s Status) bool { return s.State == StateIdle })
	if n := strings.Count(asked(dir), "stream-inbox next --through 9"); n < 2 || !strings.Contains(errs.String(), "no server") {
		t.Errorf("tried %d times, errors %q", n, errs.String())
	}
	must(t, os.Remove(filepath.Join(dir, "down")))
	must(t, os.WriteFile(filepath.Join(dir, "go"), nil, 0o600))
	must(t, d.send(me(), command{Do: doInbox, Through: 9}))
	eventually(t, "the answer", func() bool { return strings.Contains(asked(dir), "stream-inbox answer 7 <hello>") })
	must(t, d.send(me(), command{Do: doEnd}))
	must(t, wait())
}

// A holder from before an upgrade does not know the word for the inbox.
func TestAnOlderHolderIsToldOfTheInbox(t *testing.T) {
	t.Parallel()
	d, err := DirOf(t.TempDir(), "s1")
	must(t, err)
	must(t, os.MkdirAll(d.commands(), 0o700))
	handle := map[string]any{handleDir: string(d), "shell_pid": me().PID, "shell_start": me().Start}
	woken := make(chan os.Signal, 2)
	signal.Notify(woken, syscall.SIGUSR1) // which would end the test
	defer signal.Stop(woken)
	for version, want := range map[int]string{1: doMessage, Version: doInbox} {
		must(t, d.writeStatus(Status{Version: version}))
		must(t, (&Runner{}).TakeInbox(context.Background(), handle, 5))
		cs, err := d.take()
		if err != nil || len(cs) != 1 || cs[0].Do != want {
			t.Errorf("version %d got %+v, %v, want %s", version, cs, err, want)
		}
	}
}
