package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"yardr.dev/yardr/internal/testload"
)

// What the yard is told of a conversation, step by step.
func TestLiveTextSaysWhatIsWritten(t *testing.T) {
	t.Parallel()
	c, _, now := asking(t)
	c.post = newPost(yard{}, yard{}, "ada", c.keep, nil)
	var got liveText
	c.live = func(t liveText) { got = t }
	step := func(what string, want liveText, msgs ...any) {
		t.Helper()
		for _, msg := range msgs {
			c.Update(msg)
		}
		if got != want {
			t.Errorf("%s: %+v, want %+v", what, got, want)
		}
	}
	running, idle := Event{Kind: EventState, State: stateRunning}, Event{Kind: EventState, State: stateIdle}
	begin, text := Event{Kind: EventMessage}, func(s string) Event { return Event{Kind: EventText, Text: s, Message: s[:1]} }
	question := Event{Kind: EventAsk, Ask: &Ask{Tool: "Bash", Input: json.RawMessage(`{"command":"ls secret"}`), Choices: []Choice{{ID: "allow"}, {ID: "deny"}}}}

	// Mail from outside, in two parts: the reply names the second.
	step("handed over", liveText{State: "writing"}, mailCame{[]Mail{{Seq: 7, Text: "(1/2)\na"}, {Seq: 9, Text: "(2/2)\nb"}}}, running)
	step("a message begins", liveText{State: "writing", Answers: 9}, begin)
	step("a word", liveText{State: "writing", Answers: 9, Text: "I"}, text("I "))
	step("another", liveText{State: "writing", Answers: 9, Text: "I look"}, Event{Kind: EventText, Text: "look\x1b", Message: "I"})
	step("a tool", liveText{State: "working", Tool: "Bash", Answers: 9, Text: "I look"}, Event{Kind: EventTool, Text: "Bash"})
	step("a question", liveText{State: "asking", Answers: 9, Text: "I look"}, question)
	*now = now.Add(2 * quiet)
	step("a yes", liveText{State: "working", Tool: "Bash", Answers: 9, Text: "I look"}, typedKey("y"), typedKey("\r"))
	step("the next message", liveText{State: "writing", Answers: 9}, begin)
	step("its text", liveText{State: "writing", Answers: 9, Text: "Two."}, text("Two."))
	step("the end", liveText{State: "ready", Answers: 9, Text: "Two."}, Event{Kind: EventEnd}, idle)

	// A line typed here has its number once the yard has the mail.
	step("typed", liveText{State: "writing", Answers: 9, Text: "Two."}, typedKey("\r"), running)
	id := c.turn.id
	step("answered at once", liveText{State: "writing", Text: "Yes"}, begin, text("Yes"))
	step("numbered", liveText{State: "writing", Answers: 12, Text: "Yes"}, mailSent{ID: id, Seq: 12})
	c.stopping = true
	step("stopped", liveText{State: "ready", Answers: 12, Text: "Yes\n\n(Stopped by you before it was finished.)"}, Event{Kind: EventEnd}, idle)
	if out := c.keep.now().Outbox; !slices.Equal(out[len(out)-1].To, []int{12}) || out[len(out)-1].Text != got.Text {
		t.Errorf("the letter is %+v", out[len(out)-1])
	}

	// The turn may end before the number is there.
	c.input.SetValue("again")
	step("typed again", liveText{State: "ready", Text: "Zero"}, typedKey("\r"), running, begin, text("Zero"), Event{Kind: EventEnd}, idle)
	step("numbered late", liveText{State: "ready", Answers: 14, Text: "Zero"}, mailSent{ID: c.shownTo.id, Seq: 14})
	step("by itself", liveText{State: "writing", Text: "Done"}, running, begin, text("Done"))
}

// liveAt is the text in the yard's file, and whether there is one.
func liveAt(t *testing.T, home string) (text liveText, there bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, "live", "trial.json"))
	if errors.Is(err, os.ErrNotExist) {
		return text, false
	}
	if err := errors.Join(err, json.Unmarshal(b, &text)); err != nil {
		t.Fatalf("%v: %q", err, b)
	}
	return text, true
}

func TestLiveFileComesAndGoes(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "live", "trial.json")
	var said []any
	l := newLive(home, "trial", func(msg any) { said = append(said, msg) })
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { l.run(ctx); close(ended) }()
	until := func(want string) os.FileInfo {
		t.Helper()
		for deadline := time.Now().Add(testload.Scale(8 * time.Second)); ; time.Sleep(5 * time.Millisecond) {
			if got, there := liveAt(t, home); there && got.Text == want {
				info, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}
				return info
			}
			if time.Now().After(deadline) {
				t.Fatalf("the file never said %q", want)
			}
		}
	}
	l.set(liveText{State: "writing", Text: "one"})
	first := until("one")
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil || dir.Mode().Perm() != 0o700 || first.Mode() != 0o600 {
		t.Errorf("directory %v, file %v, %v", dir.Mode(), first.Mode(), err)
	}

	// What stands in the file's place, or the directory's, is another's.
	other := filepath.Join(home, "other")
	if err := errors.Join(os.WriteFile(other, []byte("theirs"), 0o600), os.Remove(path), os.Symlink(other, path)); err != nil {
		t.Fatal(err)
	}
	l.set(liveText{State: "writing", Text: "one two"})
	for deadline := time.Now().Add(testload.Scale(8 * time.Second)); ; time.Sleep(5 * time.Millisecond) {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the link was not replaced")
		}
	}
	if second := until("one two"); second.ModTime().Sub(first.ModTime()) < liveEvery {
		t.Errorf("written again after %v", second.ModTime().Sub(first.ModTime()))
	}
	if b, _ := os.ReadFile(other); string(b) != "theirs" {
		t.Errorf("the file the link names now holds %q", b)
	}
	cancel()
	<-ended
	if _, there := liveAt(t, home); there {
		t.Error("the file outlived the chat")
	}
	if len(said) != 0 {
		t.Errorf("the chat was told %v", said)
	}
}

func TestLiveDirectoryIsNoLink(t *testing.T) {
	t.Parallel()
	home, other := t.TempDir(), t.TempDir()
	theirs := filepath.Join(other, "trial.json")
	if err := errors.Join(os.WriteFile(theirs, []byte("theirs"), 0o600), os.Symlink(other, filepath.Join(home, "live"))); err != nil {
		t.Fatal(err)
	}
	said := make(chan any, 10)
	l := newLive(home, "trial", func(msg any) { said <- msg })
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { l.run(ctx); close(ended) }()
	l.set(liveText{Text: "one"})
	<-said
	l.set(liveText{Text: "two"})
	for deadline := time.Now().Add(testload.Scale(8 * time.Second)); len(l.wake) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it stopped at the first failure")
		}
	}
	cancel()
	<-ended
	if len(said) != 0 {
		t.Errorf("told again: %v", <-said)
	}
	if b, _ := os.ReadFile(theirs); string(b) != "theirs" {
		t.Errorf("the file behind the link now holds %q", b)
	}
}

func TestALongLiveTextLosesItsEnd(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a \"word\" – <b>\n", 8000)
	var last liveText
	for _, more := range []string{"", "x", "\n\n", strings.Repeat("ü", 5000)} {
		b := liveText{State: "writing", Answers: 9, Text: long + more}.file()
		var got liveText
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if len(b) > liveMax || len(b) < liveMax-20 || !strings.HasPrefix(long, got.Text) || !utf8.ValidString(got.Text) {
			t.Errorf("%d bytes, of which %d are text", len(b), len(got.Text))
		}
		if last != (liveText{}) && got != last {
			t.Errorf("another cut with %d bytes more", len(more))
		}
		last = got
	}
}
