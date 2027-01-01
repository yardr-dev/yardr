package stream

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"yardr.dev/yardr/internal/testload"
)

// liveAt is what the live text in the file at path says.
func liveAt(path string) (text liveText, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return text, err
	}
	return text, json.Unmarshal(b, &text)
}

// waitLive waits until the file at path says want.
func waitLive(t *testing.T, path string, want liveText) {
	t.Helper()
	for end := time.Now().Add(testload.Scale(15 * time.Second)); ; time.Sleep(10 * time.Millisecond) {
		got, err := liveAt(path)
		if err == nil && got == want {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("the live text is %+v (%v), want %+v", got, err, want)
		}
	}
}

// The lines of Claude Code's that a test has the stand-in say.
const (
	saysRunning = `{"type":"system","subtype":"session_state_changed","state":"running"}`
	saysIdle    = `{"type":"system","subtype":"session_state_changed","state":"idle"}`
	saysBegin   = `{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1"}}}`
	saysTool    = `{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"tool_use","name":"Bash"}}}`
	saysRun     = `{"type":"system","subtype":"task_started","run_id":"R1"}`
	saysFailed  = `{"type":"result","subtype":"success","is_error":true,"result":"Not logged in"}`
	saysStopped = `{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["interrupted"]}`
)

func saysText(s string) string {
	b, _ := json.Marshal(s)
	return `{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":` + string(b) + `}}}`
}

// saysEnd ends a turn whose last text was result; of is the run that began it.
func saysEnd(result, of string) string {
	b, _ := json.Marshal(result)
	if of != "" {
		of = `,"origin":{"kind":"task-notification","runId":"` + of + `"}`
	}
	return `{"type":"result","subtype":"success","is_error":false,"result":` + string(b) + of + `}`
}

// The file says what the member is writing, step by step: the text as it grows,
// the tool that runs, the mail it answers and the card it waits for.
func TestLiveTextSaysWhatIsWritten(t *testing.T) {
	t.Parallel()
	bin, dir := yard(t)
	d, work, _, wait := inProcess(t, func(h *holder) { h.yard = bin })
	path := d.liveFile()
	put := func(name, text string) { must(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600)) }
	must(t, os.Mkdir(filepath.Join(dir, "handed"), 0o700)) // nothing but next is handed over
	must(t, os.WriteFile(filepath.Join(work, "puppet"), nil, 0o600))
	// say has the stand-in say lines, once it has said the ones before.
	say := func(lines ...string) {
		t.Helper()
		file := filepath.Join(work, "say")
		eventually(t, "what was said before", func() bool { _, err := os.Stat(file); return errors.Is(err, fs.ErrNotExist) })
		must(t, os.WriteFile(file+".new", []byte(strings.Join(lines, "\n")+"\n"), 0o600))
		must(t, os.Rename(file+".new", file))
	}
	// hand has the inbox hand text over, and waits until the stand-in has it.
	hand := func(seq string, answer bool, text string) {
		t.Helper()
		b, _ := json.Marshal(answer)
		put("next", `{"seq":`+seq+`,"answer":`+string(b)+`,"text":"`+text+`"}`)
		must(t, d.send(me(), command{Do: doInbox, Through: 9}))
		eventually(t, "the handing of "+text, func() bool {
			b, _ := os.ReadFile(filepath.Join(work, "messages"))
			return strings.Contains(string(b), text)
		})
	}
	is := func(want liveText) { t.Helper(); waitLive(t, path, want) }
	idle := func(what string) {
		t.Helper()
		waitStatus(t, d, what, func(s Status) bool { return s.State == StateIdle })
	}

	must(t, d.send(me(), command{Do: doMessage, Text: "hello"}))
	is(liveText{State: "writing"})
	say(saysBegin, saysText("The "))
	is(liveText{State: "writing", Text: "The "})
	say(saysText("beads"))
	is(liveText{State: "writing", Text: "The beads"})
	say(saysTool)
	is(liveText{State: "working", Tool: "Bash", Text: "The beads"})
	say(saysBegin)
	is(liveText{State: "writing"})
	say(saysText("Done."), saysEnd("Done.", ""), saysIdle)
	is(liveText{State: "ready", Text: "Done."})

	hand("7", true, "a mail")
	is(liveText{State: "writing", Text: "Done."}) // until its message begins
	say(saysBegin, saysText("Let me look."))
	is(liveText{State: "writing", Answers: 7, Text: "Let me look."})
	say(saysRun, saysTool)
	is(liveText{State: "working", Tool: "Bash", Answers: 7, Text: "Let me look."})
	say(saysBegin, saysText("Two are do"))
	is(liveText{State: "writing", Answers: 7, Text: "Two are do"})
	say(saysEnd("Two are done.", ""), saysIdle)
	is(liveText{State: "ready", Answers: 7, Text: "Two are done."})
	// The letter is still being sent, which the status calls running.
	waitStatus(t, d, "the letter under way", func(s Status) bool { return s.State == StateRunning })
	put("go", "")
	idle("the letter sent")

	// A turn that the end of a command begins: whose mail it goes on with is
	// known at its end.
	say(saysRunning, saysBegin, saysText("The build pa"))
	is(liveText{State: "writing", Text: "The build pa"})
	say(saysEnd("The build passed.", "R1"), saysIdle)
	is(liveText{State: "ready", Answers: 7, Text: "The build passed."})
	idle("that letter sent")

	hand("8", false, "an event")
	say(saysBegin, saysText("Noted."))
	is(liveText{State: "writing", Text: "Noted."})
	say(saysEnd("Noted.", ""), saysIdle)
	is(liveText{State: "ready", Text: "Noted."})
	idle("the event handled")

	hand("9", true, "a second mail")
	say(saysBegin, saysText("I try."))
	is(liveText{State: "writing", Answers: 9, Text: "I try."})
	say(saysFailed, saysIdle)
	is(liveText{State: "ready", Text: "I try."})
	idle("the failed turn over")

	// obeyed waits until the holder has taken the commands, which it carries out
	// before it hears the next line.
	obeyed := func() {
		t.Helper()
		eventually(t, "the command taken", func() bool { e, err := os.ReadDir(d.commands()); return err == nil && len(e) == 0 })
	}
	stop := func() { t.Helper(); must(t, d.send(me(), command{Do: doStop})); obeyed() }
	// A stopped turn's text ends as its letter reads.
	hand("10", true, "a third mail")
	say(saysBegin, saysText("Half of"))
	is(liveText{State: "writing", Answers: 10, Text: "Half of"})
	stop()
	say(saysStopped, saysIdle)
	is(liveText{State: "ready", Answers: 10, Text: "Half of\n\n" + stoppedLine})
	idle("that letter sent")
	// Before a message of its own, the text at hand is not the turn's.
	hand("11", true, "a fourth mail")
	stop()
	say(saysStopped, saysIdle)
	is(liveText{State: "ready", Answers: 11, Text: stoppedLine})
	idle("the bare letter sent")
	// A stop that comes when a turn has ended was for that one: the next turn's
	// failure is not taken for a stop.
	hand("12", true, "a fifth mail")
	say(saysBegin, saysEnd("Yes.", ""))
	is(liveText{State: "writing", Answers: 12, Text: "Yes."}) // not idle yet
	stop()
	say(saysIdle)
	idle("the answer sent")
	hand("13", true, "a sixth mail")
	say(saysFailed, saysIdle)
	waitStatus(t, d, "the failure, not taken for a stop", func(s Status) bool {
		return s.State == StateIdle && s.Turn != nil && s.Turn.Failed && !s.Turn.Stopped
	})
	for _, want := range []string{
		"stream-inbox answer 10 <Half of\n\n" + stoppedLine + ">",
		"stream-inbox answer 11 <" + stoppedLine + ">",
		"stream-inbox answer 12 <Yes.>",
	} {
		if !strings.Contains(asked(dir), want) {
			t.Errorf("asked %q, want %q", asked(dir), want)
		}
	}
	if strings.Contains(asked(dir), "stream-inbox answer 13") {
		t.Errorf("asked %q, want the failed turn to answer nobody", asked(dir))
	}

	// A question has no number until its card stands.
	must(t, os.Remove(filepath.Join(work, "puppet")))
	put("holdput", "")
	put("holdwait", "")
	must(t, d.send(me(), command{Do: doMessage, Text: "permit [" + removes("x") + "]"}))
	is(liveText{State: "asking", Text: "Yes."})
	must(t, os.Remove(filepath.Join(dir, "holdput")))
	is(liveText{State: "asking", Ask: 5, Text: "Yes."})
	must(t, os.Remove(filepath.Join(dir, "holdwait")))
	is(liveText{State: "ready", Text: "Yes."})

	must(t, d.send(me(), command{Do: doEnd}))
	must(t, wait())
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the file outlived the session: %v", err)
	}
}

// The file is the user's alone and is written again while nothing changes, and
// nothing goes through a linked directory.
func TestLiveFile(t *testing.T) {
	t.Parallel()
	// follow runs a writer for path until the test or stop ends it.
	follow := func(t *testing.T, path string) (l *live, failed chan error, stop func()) {
		l, failed = newLive(path), make(chan error, 10)
		ctx, cancel := context.WithCancel(context.Background())
		ran := make(chan struct{})
		go func() { defer close(ran); l.run(ctx, func(err error) { failed <- err }) }()
		stop = func() { cancel(); <-ran }
		t.Cleanup(stop)
		return l, failed, stop
	}
	one := liveText{State: "writing", Text: "one <b> & two"}

	t.Run("its own", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "live", "ida.json")
		l, failed, stop := follow(t, path)
		l.set(one)
		waitLive(t, path, one)
		dir, err := os.Lstat(filepath.Dir(path))
		must(t, err)
		first, err := os.Lstat(path)
		must(t, err)
		if dir.Mode().Perm() != 0o700 || first.Mode() != 0o600 {
			t.Errorf("directory %v, file %v", dir.Mode(), first.Mode())
		}
		if b, _ := os.ReadFile(path); !strings.Contains(string(b), one.Text) {
			t.Errorf("the file %q writes a sign as six bytes", b)
		}
		// Within the beat that the yard is promised, with nothing set.
		for end := time.Now().Add(testload.Scale(8 * time.Second)); ; time.Sleep(20 * time.Millisecond) {
			if info, err := os.Lstat(path); err == nil && info.ModTime().After(first.ModTime()) {
				break
			}
			if time.Now().After(end) {
				t.Fatal("a text that stands still is not touched")
			}
		}
		stop()
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) || len(failed) != 0 {
			t.Errorf("after the end: %v, %d failures", err, len(failed))
		}
	})

	t.Run("linked", func(t *testing.T) {
		t.Parallel()
		home, other := t.TempDir(), t.TempDir()
		theirs := filepath.Join(other, "ida.json")
		path := filepath.Join(home, "live", "ida.json")
		must(t, errors.Join(os.WriteFile(theirs, []byte("theirs"), 0o600), os.Symlink(other, filepath.Dir(path))))
		l, failed, stop := follow(t, path)
		l.set(one)
		select {
		case <-failed:
		case <-time.After(testload.Scale(8 * time.Second)):
			t.Fatal("no failure was told")
		}
		l.set(liveText{State: "ready"})
		eventually(t, "the second write tried", func() bool { return len(l.wake) == 0 })
		stop()
		removeLive(path)
		if len(failed) != 0 {
			t.Errorf("told again: %v", <-failed)
		}
		if b, err := os.ReadFile(theirs); string(b) != "theirs" {
			t.Errorf("the file behind the link holds %q, %v", b, err)
		}
	})
}

func TestALongLiveTextLosesItsEnd(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a \"word\" – <b>\n", 8000)
	var last liveText
	for _, more := range []string{"", "x", "\n\n", strings.Repeat("ü", 5000)} {
		b := liveText{State: "writing", Answers: 9, Text: long + more}.file()
		var got liveText
		must(t, json.Unmarshal(b, &got))
		if len(b) > liveMax || len(b) < liveMax-20 || !strings.HasPrefix(long, got.Text) || !utf8.ValidString(got.Text) {
			t.Errorf("%d bytes, of which %d are text", len(b), len(got.Text))
		}
		if last != (liveText{}) && got != last {
			t.Errorf("another cut with %d bytes more", len(more))
		}
		last = got
	}
}

// A holder that is killed cannot remove its file, so Stop and CloseLeft do. The
// daemon asks CloseLeft of an old session once the next one runs, whose file it
// is by then.
func TestWhatAKilledHolderLeaves(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y := newCrewYard(t, nil)
	path := filepath.Join(y.home, "live", "ida.json")
	there := func() bool { _, err := os.Lstat(path); return err == nil }
	runs := func() map[string]any {
		t.Helper()
		handle := y.start(t)
		y.idle(t, handle)
		eventually(t, "the live text", there)
		return handle
	}
	closes := func(handle map[string]any) {
		t.Helper()
		_, err := y.r.CloseLeft(ctx, y.ida(t), handle)
		must(t, err)
	}

	was := runs()
	y.kill(t, was)
	if !there() {
		t.Fatal("the killed holder removed its file")
	}
	now := runs()
	closes(was)
	if !there() {
		t.Error("closing an old session removed the running one's file")
	}
	y.kill(t, now)
	closes(was)
	if there() {
		t.Error("the file is left with no holder of the member's running")
	}

	again := runs()
	y.kill(t, again)
	must(t, y.r.Stop(ctx, again))
	if there() {
		t.Error("the file outlived the stop of a killed holder")
	}
}
