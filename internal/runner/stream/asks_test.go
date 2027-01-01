package stream

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"yardr.dev/yardr/internal/store"
)

// removes is a question for Bash, as Claude Code asks it.
func removes(what string) string {
	return `{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"rm ` + what + `","description":"Remove it"},"description":"Remove it"}`
}

func (y *crewYard) permit(t *testing.T, handle map[string]any, requests ...string) {
	t.Helper()
	must(t, y.r.Nudge(context.Background(), handle, "permit ["+strings.Join(requests, ",")+"]"))
}

// cards are ida's cards that are open or put aside.
func (y *crewYard) cards(t *testing.T) (open []store.ResolvedAsk) {
	t.Helper()
	notes, err := y.Notes(context.Background(), y.ida(t).Journal)
	must(t, err)
	for _, r := range store.ResolveAsks(notes, time.Now()) {
		if r.State == store.AskOpen || r.State == store.AskAside {
			open = append(open, r)
		}
	}
	return open
}

// waitCards waits until n cards are open and the session says it waits for them.
func (y *crewYard) waitCards(t *testing.T, handle map[string]any, n int) (open []store.ResolvedAsk) {
	t.Helper()
	d, _ := holderOf(handle)
	eventually(t, fmt.Sprintf("%d open cards", n), func() bool {
		open = y.cards(t)
		s, err := d.Status()
		return err == nil && len(open) == n && len(s.Asks) == n
	})
	return open
}

func (y *crewYard) pick(t *testing.T, card store.ResolvedAsk, option int, words string) {
	t.Helper()
	must(t, y.AnswerAsk(context.Background(), y.ida(t).Journal, card.Note.Seq, option, words, "jo", false, nil, 0))
}

// answered waits for n answers and gives them, as "<request> <allow|deny> <input or why>".
func (y *crewYard) answered(t *testing.T, n int) (lines []string) {
	t.Helper()
	eventually(t, fmt.Sprintf("%d answers", n), func() bool {
		lines = strings.Split(strings.TrimSuffix(y.read("answers"), "\n"), "\n")
		return lines[0] != "" && strings.Count(y.read("answers"), "p") >= n && len(lines) >= n
	})
	return lines
}

// What the operator does with the card is what comes of the call. Only the
// first option is a yes, and no answer begins a turn of its own.
func TestAPermissionIsAnsweredOnItsCard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y := newCrewYard(t, nil)
	handle := y.start(t)
	y.idle(t, handle)
	journal := y.ida(t).Journal
	for _, c := range []struct {
		name   string
		settle func(card store.ResolvedAsk)
		want   string // of the answer
	}{
		{"allow once", func(card store.ResolvedAsk) {
			if status, err := y.r.Status(ctx, handle); err != nil || status != "blocked" {
				t.Errorf("status %q, %v with an open card, want blocked", status, err)
			}
			if got := y.r.OpenAsk(ctx, handle); got != card.Note.Seq {
				t.Errorf("the session waits for %d, want %d", got, card.Note.Seq)
			}
			if err := y.AnswerAsk(ctx, journal, card.Note.Seq, 1, "", "ida", false, nil, 0); err == nil || !strings.Contains(err.Error(), "only they or") {
				t.Errorf("the member's own answer: %v, want it refused", err)
			}
			waitLive(t, filepath.Join(y.home, "live", "ida.json"), liveText{State: "asking", Ask: card.Note.Seq})
			if card.Ask.To != "jo" || !slices.Contains(card.Ask.Context, "It is to run: `rm x`") {
				t.Errorf("card %+v, want one to jo with the command", card.Ask)
			}
			y.pick(t, card, 1, "")
		}, `allow {"command":"rm x","description":"Remove it"}`},
		{"no", func(card store.ResolvedAsk) { y.pick(t, card, 2, "") }, "deny The operator said no. Do without it"},
		{"no with words", func(card store.ResolvedAsk) { y.pick(t, card, 2, "keep it") }, "deny The operator said no, with these words: keep it"},
		{"you decide", func(card store.ResolvedAsk) { y.pick(t, card, 3, "") }, "deny The operator said no."},
		{"decline", func(card store.ResolvedAsk) {
			must(t, y.DeclineAsk(ctx, journal, card.Note.Seq, "not mine", "jo"))
		}, "deny The operator said no, with these words: not mine"},
		{"taken back by the operator", func(card store.ResolvedAsk) {
			must(t, y.TakeBackAsk(ctx, journal, card.Note.Seq, "not now", "jo"))
		}, "deny The operator said no, with these words: not now"},
		{"taken back by the member", func(card store.ResolvedAsk) {
			must(t, y.TakeBackAsk(ctx, journal, card.Note.Seq, "never mind", "ida"))
		}, "deny The card that asked the operator for this permission was taken back."},
	} {
		must(t, os.RemoveAll(filepath.Join(y.work, "answers")))
		y.permit(t, handle, removes("x"))
		c.settle(y.waitCards(t, handle, 1)[0])
		if got := y.answered(t, 1)[0]; !strings.HasPrefix(got, "p0 "+c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		y.idle(t, handle)
	}

	// Each answer but the member's own stands in its inbox, as one to any ask.
	turns := strings.Count(y.read("messages"), "\n")
	if left := y.unread(t, "ida"); left.Total != 6 {
		t.Errorf("%d unread, want the 6 answers", left.Total)
	}
	y.take(t, "ida", handle)
	eventually(t, "the answers marked", func() bool { return y.unread(t, "ida").Total == 0 })
	y.idle(t, handle)
	if got := strings.Count(y.read("messages"), "\n"); got != turns {
		t.Errorf("the answers began %d turns", got-turns)
	}
}

// Two calls side by side have a card each, and each its own answer.
func TestTwoPermissionsAtOnce(t *testing.T) {
	t.Parallel()
	y := newCrewYard(t, nil)
	handle := y.start(t)
	y.idle(t, handle)
	y.permit(t, handle, removes("x"), removes("y"))
	cards := y.waitCards(t, handle, 2)
	if a, b := cards[0].Ask.Context[0], cards[1].Ask.Context[0]; !strings.Contains(a, "rm x") || !strings.Contains(b, "rm y") {
		t.Fatalf("cards %q and %q, want one for each call", a, b)
	}
	y.pick(t, cards[1], 2, "")
	y.answered(t, 1)
	if left := y.waitCards(t, handle, 1); left[0].Note.Seq != cards[0].Note.Seq {
		t.Errorf("card %d is left, want %d", left[0].Note.Seq, cards[0].Note.Seq)
	}
	y.pick(t, cards[0], 1, "")
	got := y.answered(t, 2)
	if !strings.HasPrefix(got[0], "p1 deny") || !strings.HasPrefix(got[1], `p0 allow {"command":"rm x"`) {
		t.Errorf("answers %q", got)
	}
}

// Neither a card that was put aside nor a server that is gone settles a
// question, and the answer after both counts.
func TestAPermissionWaits(t *testing.T) {
	t.Parallel()
	y := newCrewYard(t, nil)
	handle := y.start(t)
	y.idle(t, handle)
	y.permit(t, handle, removes("x"))
	card := y.waitCards(t, handle, 1)[0]
	must(t, y.DeferAsk(context.Background(), y.ida(t).Journal, card.Note.Seq, "jo"))
	y.gone()
	y.pick(t, card, 1, "") // written while no wait can see it
	if got := y.read("answers"); got != "" {
		t.Errorf("answered %q with the card put aside and the server gone", got)
	}
	y.serve(t)
	if got := y.answered(t, 1)[0]; !strings.HasPrefix(got, "p0 allow") {
		t.Errorf("answer %q, want it allowed", got)
	}
}

// A card goes with its question, and nothing is sent to Claude Code for it.
func TestAPermissionCardIsTakenBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, over := range map[string]func(y *crewYard, handle map[string]any){
		"withdrawn": func(y *crewYard, handle map[string]any) { y.write(t, "withdraw"); y.idle(t, handle) },
		"the turn stopped": func(y *crewYard, handle map[string]any) {
			y.SetInterrupter(y.r)
			_, err := y.InterruptSession(ctx, "ida")
			must(t, err)
			y.idle(t, handle)
		},
		"the session stopped": func(y *crewYard, handle map[string]any) {
			must(t, y.r.Stop(ctx, handle))
			if open := y.cards(t); len(open) != 0 {
				t.Errorf("%d cards open after the stop", len(open))
			}
		},
		"the holder killed": func(y *crewYard, handle map[string]any) {
			y.kill(t, handle)
			if open := y.cards(t); len(open) != 1 {
				t.Errorf("%d cards open after the kill, want the one it left", len(open))
			}
			y.start(t)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			y := newCrewYard(t, nil)
			handle := y.start(t)
			y.idle(t, handle)
			y.permit(t, handle, removes("x"))
			y.waitCards(t, handle, 1)
			over(y, handle)
			eventually(t, "the card taken back", func() bool { return len(y.cards(t)) == 0 })
			if got := y.read("answers"); got != "" {
				t.Errorf("answered %q", got)
			}
		})
	}
}

// A put that wrote its card and was cut off is tried again, and leaves one card.
func TestAPermissionHasOneCard(t *testing.T) {
	t.Parallel()
	y := newCrewYard(t, nil)
	env := filepath.Join(y.tools, "env")
	b, err := os.ReadFile(env)
	must(t, err)
	cut := filepath.Join(y.tools, "cut")
	must(t, os.WriteFile(env, append(b, "STANDIN_CUT="+cut+"\n"...), 0o600))
	handle := y.start(t)
	y.idle(t, handle)
	y.permit(t, handle, removes("x"))
	eventually(t, "the first card", func() bool { return len(y.cards(t)) == 1 })
	first := y.cards(t)[0].Note.Seq
	card := y.waitCards(t, handle, 1)[0]
	if _, err := os.Stat(cut); err != nil || card.Note.Seq == first {
		t.Fatalf("card %d after %d, %v, want the first put cut off", card.Note.Seq, first, err)
	}
	y.pick(t, card, 1, "")
	if got := y.answered(t, 1)[0]; !strings.HasPrefix(got, "p0 allow") {
		t.Errorf("answer %q, want it allowed", got)
	}
}

// A question nobody can be asked is refused once that is given up, and a wait
// that failed is run again.
func TestAPermissionWithoutTheYard(t *testing.T) {
	t.Parallel()
	bin, dir := yard(t)
	must(t, os.WriteFile(filepath.Join(dir, "down"), nil, 0o600))
	d, work, _, wait := inProcess(t, func(h *holder) { h.yard, h.tryFor = bin, 200*time.Millisecond })
	say(t, d, "permit ["+removes("x")+"]")
	waitStatus(t, d, "the turn's end", turned)
	must(t, os.Remove(filepath.Join(dir, "down")))
	say(t, d, "permit ["+removes("x")+"]")
	waitStatus(t, d, "the second turn's end", func(s Status) bool { return turned(s) && s.Turns == 2 })
	b, _ := os.ReadFile(filepath.Join(work, "answers"))
	if want := "p0 deny " + cannotAsk + "\np0 allow " + `{"command":"rm x","description":"Remove it"}` + "\n"; string(b) != want {
		t.Errorf("answers %q, want %q", b, want)
	}
	if n := strings.Count(asked(dir), AskSubcommand+" "+askWait+" 5"); n != 2 {
		t.Errorf("waited %d times for the card, want 2: %q", n, asked(dir))
	}
	must(t, d.send(me(), command{Do: doEnd}))
	must(t, wait())
}

// Claude Code's own way to let a person choose is refused, and nobody is asked.
func TestChoicesAreRefused(t *testing.T) {
	t.Parallel()
	bin, dir := yard(t)
	d, work, _, wait := inProcess(t, func(h *holder) { h.yard = bin })
	say(t, d, `permit [{"subtype":"can_use_tool","tool_name":"AskUserQuestion","input":{"questions":[]}}]`)
	waitStatus(t, d, "the turn's end", turned)
	if b, _ := os.ReadFile(filepath.Join(work, "answers")); string(b) != "p0 deny "+noChoices+"\n" {
		t.Errorf("answer %q", b)
	}
	say(t, d, "helper")
	waitStatus(t, d, "the helper's turn", func(s Status) bool { return turned(s) && s.Turns == 2 })
	if got := asked(dir); strings.Contains(got, AskSubcommand+" "+askPut) {
		t.Errorf("the yard was asked %q", got)
	}
	must(t, d.send(me(), command{Do: doEnd}))
	must(t, wait())
}
