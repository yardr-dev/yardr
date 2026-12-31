package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// What the member writes can be followed while it is written: the holder keeps
// it in a file of the yard's, which the server streams while somebody follows
// (docs/api.md, "A crew member's text, live"). It goes past the store, which
// would sync every piece to disk and keep for ever what the letter says a
// moment later.

const (
	liveEvery = 100 * time.Millisecond // between two writes, at least
	liveBeat  = 5 * time.Second        // and at most: the yard takes an older file for a dead one's
	liveMax   = 64 << 10               // bytes of a file the yard reads
)

// liveText is what the file says.
type liveText struct {
	State   string `json:"state"` // writing, working, asking or ready
	Tool    string `json:"tool,omitempty"`
	Ask     uint64 `json:"ask,omitempty"`     // the card waited for
	Answers uint64 `json:"answers,omitempty"` // the seq of the mail the text answers
	Text    string `json:"text"`
}

// writes is what the holder says the live text from.
type writes struct {
	text    strings.Builder // the message being written, or the last answer
	answers uint64          // the mail it answers, 0 for none
	tool    string          // the tool that was called since it began
	live    *live
}

// says is what the live text says now. Its state goes by what is open and told
// here, not by the status, which says running while a letter is being sent.
func (h *holder) says() liveText {
	t := liveText{State: "writing", Answers: h.answers, Text: h.text.String()}
	switch {
	case len(h.open) > 0:
		t.State = "asking" // of what, only the card says
		if cards := h.cards(); len(cards) > 0 {
			t.Ask = cards[0]
		}
	case h.told == StateIdle:
		t.State = "ready"
	case h.tool != "":
		t.State, t.Tool = "working", h.tool
	}
	return t
}

// live keeps a liveText in the file at path for as long as run runs.
type live struct {
	path string
	wake chan struct{}

	mu   sync.Mutex
	text liveText
}

func newLive(path string) *live { return &live{path: path, wake: make(chan struct{}, 1)} }

// set has the file say t soon. It never waits for the disk.
func (l *live) set(t liveText) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t == l.text {
		return
	}
	l.text = t
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// run writes the file from the first set on, again whenever that changes, and
// now and then while it does not, and removes it when ctx ends. Only the first
// write that fails is told: the next may well go well.
func (l *live) run(ctx context.Context, failed func(error)) {
	select {
	case <-ctx.Done():
		return
	case <-l.wake:
	}
	told := false
	for {
		if err := l.write(); err != nil && !told {
			told = true
			failed(err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(liveEvery):
		}
		select {
		case <-ctx.Done():
			removeLive(l.path)
			return
		case <-l.wake:
		case <-time.After(liveBeat - 2*liveEvery): // early, for the time a write takes
		}
	}
}

func (l *live) write() error {
	l.mu.Lock()
	t := l.text
	l.mu.Unlock()
	if err := os.Mkdir(filepath.Dir(l.path), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := ownDir(filepath.Dir(l.path)); err != nil {
		return err
	}
	return putWhole(l.path, t.file())
}

// ownDir makes sure that dir is a directory and not a link to another, and
// that it is the user's alone.
func ownDir(dir string) error {
	info, err := os.Lstat(dir)
	switch {
	case err != nil:
		return err
	case !info.IsDir():
		return fmt.Errorf("%s is no directory", dir)
	case info.Mode().Perm() != 0o700:
		return os.Chmod(dir, 0o700)
	}
	return nil
}

// removeLive removes the live text at path, and nothing through a linked
// directory.
func removeLive(path string) {
	if ownDir(filepath.Dir(path)) == nil {
		_ = os.Remove(path)
	}
}

// file is t in JSON. The yard passes over a file that is too large, so a text
// that makes it one loses its end. As much of it stays each time, whatever
// came after: else a client would be sent the whole again with every word.
func (t liveText) file() []byte {
	whole := t.Text
	upTo := func(n int) []byte {
		for n < len(whole) && n > 0 && !utf8.RuneStart(whole[n]) {
			n--
		}
		t.Text = whole[:n]
		var b bytes.Buffer
		out := json.NewEncoder(&b)
		out.SetEscapeHTML(false)
		_ = out.Encode(t) // strings and numbers: it cannot fail
		return b.Bytes()
	}
	// In JSON a text is never shorter than it is, so no longer part of it than
	// the file may hold is tried.
	if len(whole) <= liveMax {
		if b := upTo(len(whole)); len(b) <= liveMax {
			return b
		}
	}
	return upTo(sort.Search(min(len(whole), liveMax), func(n int) bool { return len(upTo(n+1)) > liveMax }))
}
