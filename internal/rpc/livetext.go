package rpc

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"yardr.dev/yardr/internal/store"
)

// liveStale is how long after its last touch a live text's file still counts.
const liveStale = 15 * time.Second

// liveText is what a crew member's program says it is writing.
type liveText struct {
	State, Tool, Text string
	Answers, Ask      uint64 // the seqs of the mail answered and of the card waited for
}

// liveLine is one line of a live text's stream: what changed, the beat (At
// alone), or why the stream ended (Ended alone).
type liveLine struct {
	At      *int64  `json:"at,omitempty"` // milliseconds since the first line
	State   string  `json:"state,omitempty"`
	Tool    string  `json:"tool,omitempty"`
	Ask     uint64  `json:"ask,omitempty"`
	Answers uint64  `json:"answers,omitempty"`
	Text    *string `json:"text,omitempty"` // the whole; "" is a message just begun
	More    string  `json:"more,omitempty"`
	Ended   string  `json:"ended,omitempty"`
}

// since is what a client told old, zero at first, has still to be told, if anything.
// State, tool and ask go together: a state without an ask says that no card is named.
func (t liveText) since(old liveText) (line liveLine) {
	if t.State != old.State || t.Tool != old.Tool || t.Ask != old.Ask {
		line.State, line.Tool, line.Ask = t.State, t.Tool, t.Ask
	}
	if more, added := strings.CutPrefix(t.Text, old.Text); added && t.Answers == old.Answers && old.State != "" {
		line.More = more
	} else {
		line.Answers, line.Text = t.Answers, &t.Text
	}
	return line
}

// liveFile follows <home>/live/<crew member>.json, which the member's program
// replaces by a rename, touches every 5 seconds or sooner, and removes at the end.
type liveFile struct {
	st   *store.Store
	name string      // the crew member's
	seen os.FileInfo // as last looked at
	good time.Time   // when the last text that could be read was touched
	text liveText
}

// look reads the file if it changed, and says why there is no live text, ""
// while there is. One that cannot be read is passed over: the last good text
// stands until it is too old. The name is on record before its path is opened.
func (f *liveFile) look(ctx context.Context) (ended string) {
	path := filepath.Join(f.st.HomeDir(), "live", f.name+".json")
	var info os.FileInfo
	_, err := f.st.GetCrew(ctx, f.name)
	if err == nil {
		info, err = os.Lstat(path)
	}
	if err != nil {
		return "the crew member's session ended"
	}
	if f.seen == nil || info.Size() != f.seen.Size() || !info.ModTime().Equal(f.seen.ModTime()) {
		f.seen = info
		if text, ok := readLive(path); ok {
			f.text, f.good = text, info.ModTime()
		}
	}
	if time.Since(f.good) >= liveStale {
		return "the crew member's session no longer says what it writes"
	}
	return ""
}

// readLive reads the live text at path. It follows no link and opens without
// blocking, as a pipe may stand there. A larger file is cut, and so no JSON.
func readLive(path string) (t liveText, ok bool) {
	if dir, err := os.Lstat(filepath.Dir(path)); err != nil || !dir.IsDir() {
		return t, false
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return t, false
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return t, false
	}
	err = json.NewDecoder(io.LimitReader(f, 64<<10)).Decode(&t)
	printable := func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}
	t.Text, t.Tool = strings.Map(printable, t.Text), strings.Map(printable, t.Tool)
	return t, err == nil && slices.Contains([]string{"writing", "working", "asking", "ready"}, t.State)
}

// live is screen for what the crew member ?text= names is writing, from the
// whole of it on. Like a frame, a text is written here and kept nowhere.
func (a *api) live(w http.ResponseWriter, r *http.Request, still func() bool) {
	ctx, q := r.Context(), r.URL.Query()
	f := liveFile{st: a.st, name: q.Get("text")}
	ended := f.look(ctx)
	if ended != "" || q.Has("session") { // both name neither
		http.Error(w, "no crew member of that name has a live text", http.StatusNotFound)
		return
	}
	look, beat := time.Tick(100*time.Millisecond), time.Tick(a.beat)
	var opened time.Time
	var told liveText
	stream(w, r, a.writeTimeout, func() (any, bool) {
		if ended != "" {
			return nil, false
		}
		line := f.text.since(told)
		for due := false; !due && line == (liveLine{}); {
			select {
			case <-ctx.Done():
				return nil, false
			case <-beat:
				due = true
			case <-look:
				if ended = f.look(ctx); ended == "" {
					line = f.text.since(told)
				}
				line.Ended = ended
			}
		}
		if still != nil && !still() {
			return nil, false
		}
		if ended == "" {
			if opened.IsZero() {
				opened = time.Now()
			}
			at := time.Since(opened).Milliseconds()
			line.At, told = &at, f.text
		}
		return line, true
	})
}
