package main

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

const (
	liveEvery = 100 * time.Millisecond // between two writes, at least
	liveBeat  = 5 * time.Second        // and at most: the yard takes an older file for a dead one's
	liveMax   = 64 << 10               // bytes of a file the yard reads
)

// liveText is what the crew member is writing, as docs/api.md has the yard
// read it ("A crew member's text, live").
type liveText struct {
	State   string `json:"state"` // writing, working, asking or ready
	Tool    string `json:"tool,omitempty"`
	Answers int    `json:"answers,omitempty"` // the seq of the mail the text answers
	Text    string `json:"text"`
}

// live keeps a liveText in a file of the yard's for as long as run runs.
type live struct {
	path string
	tell func(any)

	mu   sync.Mutex
	text liveText
	wake chan struct{}
}

func newLive(yard, crew string, tell func(any)) *live {
	return &live{path: filepath.Join(yard, "live", crew+".json"), tell: tell, wake: make(chan struct{}, 1)}
}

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

// run writes the file from the first set on, and removes it when ctx ends.
func (l *live) run(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-l.wake:
	}
	told := false
	for {
		if err := l.write(); err != nil && !told {
			told = true
			l.tell(postSays{"What is written here cannot be followed in the apps: " + err.Error() + ". The chat goes on, and the answers go out as mail."})
		}
		select {
		case <-ctx.Done():
		case <-time.After(liveEvery):
		}
		select {
		case <-ctx.Done():
			if l.dir() == nil {
				_ = os.Remove(l.path)
			}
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
	if err := l.dir(); err != nil {
		return err
	}
	return putNew(l.path, t.file())
}

// dir makes sure that the file's directory is one, and not a link to another,
// and that it is the user's alone.
func (l *live) dir() error {
	dir := filepath.Dir(l.path)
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
		_ = out.Encode(t) // strings and a number: it cannot fail
		return b.Bytes()
	}
	if b := upTo(len(whole)); len(b) <= liveMax {
		return b
	}
	return upTo(sort.Search(len(whole), func(n int) bool { return len(upTo(n+1)) > liveMax }))
}

// liveText is what the chat's crew member is doing now.
func (c *chat) liveText() liveText {
	t := liveText{State: "ready", Text: strings.TrimSpace(c.shown)}
	if c.shownTo != nil && len(c.shownTo.seqs) > 0 {
		t.Answers = c.shownTo.seqs[len(c.shownTo.seqs)-1]
	}
	switch {
	case len(c.asks) > 0:
		t.State = "asking" // of what, only the chat says: it is answered there
	case c.tool != "":
		t.State, t.Tool = "working", toolName(c.tool)
	case c.busy():
		t.State = "writing"
	}
	return t
}
