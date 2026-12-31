package cli

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"yardr.dev/yardr/internal/runner/stream"
	"yardr.dev/yardr/internal/store"
)

// A member over the stream is told that its mail comes to it and its text goes
// out by itself, and is shown no entry: its first turn would do the work and
// answer nobody. A member in a pane reads what it always did.
func TestPrimeOfAMemberOverTheStream(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := userYard(t)
	for name, runner := range map[string]string{"ida": store.StreamRunner, "bo": "herdr"} {
		if _, err := st.PutCrew(ctx, store.CrewMember{Name: name, Runner: runner, Config: map[string]any{"kind": "claude"}}, "jo"); err != nil {
			t.Fatal(err)
		}
		if err := st.Mail(ctx, name, "is the shed painted?", "jo"); err != nil {
			t.Fatal(err)
		}
	}
	inPane := []string{"is the shed painted?", primeHandles, primeAnswers + " yardr mail --with <name> reads"}
	over := []string{"## Inbox: 1 unread\n\n" + streamPrimeInbox, streamPrimeHandles, streamPrimeAnswers + " yardr mail --with <name> reads", streamPrimeReacts}
	for _, c := range []struct {
		name      string
		want, not []string
	}{{"bo", inPane, over}, {"ida", over, inPane}} {
		out := mustAs(t, st, c.name, "prime", "--crew", c.name)
		for _, want := range c.want {
			if !strings.Contains(out, want) {
				t.Errorf("the prime of %s lacks %q:\n%s", c.name, want, out)
			}
		}
		for _, not := range c.not {
			if strings.Contains(out, not) {
				t.Errorf("the prime of %s has %q", c.name, not)
			}
		}
		if strings.Contains(out, "%!") {
			t.Errorf("the prime of %s is ill formed:\n%s", c.name, out)
		}
		if asJSON := mustAs(t, st, c.name, "prime", "--crew", c.name, "--json"); strings.Contains(asJSON, "is the shed painted?") != (c.name == "bo") {
			t.Errorf("the JSON of %s's prime:\n%s", c.name, asJSON)
		}
	}
}

// Which entries a turn has, and whether it answers somebody. What the holder
// does with them is tested beside it (internal/runner/stream).
func TestStreamInboxNext(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := userYard(t)
	if _, err := st.PutCrew(ctx, store.CrewMember{Name: "ida", Runner: store.StreamRunner, Config: map[string]any{"kind": "claude"}}, "jo"); err != nil {
		t.Fatal(err)
	}
	a := testApp(t, st, newHomeDir(t), "YARDR_CREW=ida", "YARDR_ACTOR=ida")
	next := func(through string) (h stream.Handing) {
		t.Helper()
		out, err := run(t, a.rootCmd(), stream.InboxSubcommand, "next", "--through", through)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if err := json.Unmarshal([]byte(out), &h); err != nil {
			t.Fatalf("%q: %v", out, err)
		}
		return h
	}
	if h := next("99999"); h != (stream.Handing{}) {
		t.Errorf("an empty inbox gives %+v", h)
	}
	for range streamRun + 2 {
		if err := st.Mail(ctx, "ida", "from a member", "yardmaster"); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Mail(ctx, "ida", "from a person", "jo"); err != nil {
		t.Fatal(err)
	}
	page, err := st.InboxFor(ctx, "ida", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		entries int
		answer  bool
	}{{streamRun, false}, {2, false}, {1, true}} {
		h := next("99999")
		if n := strings.Count(h.Text, "mail from "); n != c.entries || h.Answer != c.answer || h.Seq != page.Events[n-1].Seq {
			t.Fatalf("handed %d entries, %+v, want %d and an answer %v", n, h, c.entries, c.answer)
		}
		if err := st.AckInboxFor(ctx, "ida", "", h.Seq); err != nil {
			t.Fatal(err)
		}
		page.Events = page.Events[c.entries:]
	}

	// A sender who is a person of the yard no more is sent nothing.
	mustAs(t, st, "jo", "user", "add", "hal")
	if err := st.Mail(ctx, "ida", "from hal", "hal"); err != nil {
		t.Fatal(err)
	}
	h := next("99999")
	mustAs(t, st, "jo", "user", "rm", "hal")
	a.stdin = strings.NewReader("an answer")
	if out, err := run(t, a.rootCmd(), stream.InboxSubcommand, "answer", strconv.FormatUint(h.Seq, 10)); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mails, err := st.EventsOfKind(ctx, "mail", 1)
	if err != nil {
		t.Fatal(err)
	}
	if page, err = st.InboxFor(ctx, "ida", "", 0); err != nil || page.Total != 0 || mails[0].Seq != h.Seq {
		t.Errorf("%d unread, %v, the last mail is %d; want %d marked and nothing sent", page.Total, err, mails[0].Seq, h.Seq)
	}
}
