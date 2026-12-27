package herdr

// What a kind's own program is run to read of a session (store.Harness.Reads),
// for a harness that keeps its sessions in no file yardr reads, and the one
// way the kind's program is run.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/config"
	"yardr.dev/yardr/internal/store"
)

// programLine is the longest the one line of a program's error is kept.
const programLine = 200

var (
	// readTimeout bounds one read of a session's latest entries. OpenCode's takes
	// under half a second, so one that takes this long is stuck, and it is
	// stopped.
	readTimeout = 5 * time.Second
	// wholeTimeout bounds the read of a whole session. OpenCode's longest export
	// measured took under a second, and the daemon counts inside its own pass, so
	// a program that hangs holds up everything else for this long.
	wholeTimeout = 10 * time.Second
	// readLimit is the most bytes a read may print: an entry holds what its
	// call read or wrote, so a few can be large, and this is far past them.
	readLimit = 64 << 20
	// readRetry is how long a session whose read failed is not read again.
	readRetry = time.Minute
)

// readKept is how long a failed read is remembered, with the reasons already
// logged for its session.
const readKept = time.Hour

// readableID is a session id a read's arguments can hold: it stands in a path,
// so it holds no separator, query or escape, and begins with no "-", which
// would make it an option.
var readableID = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)

// runKind runs the kind's own program (agents.Executable) with args, never
// through a shell and with nothing on its standard input, for at most timeout,
// in env, or in the server's environment for a nil one. It answers up to limit
// bytes of what it printed on stdout, more marked as cut, the first line of what
// it printed on stderr, and how it did not end well: not started (its cause
// kept, so exec.ErrNotFound is found), an exit status or a signal, or stopped at
// the timeout or with ctx.
func runKind(ctx context.Context, kind string, args, env []string, timeout time.Duration, limit int) (out []byte, line string, err error) {
	program := agents.Executable(kind)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, stderr, code, err := config.Command{Argv: append([]string{program}, args...), Env: env, Timeout: timeout, Max: limit}.Run(runCtx)
	line = firstLine(stderr, programLine)
	switch {
	case err == nil && code == 0:
		return out, line, nil
	case ctx.Err() != nil:
		return nil, "", ctx.Err()
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return nil, "", fmt.Errorf("%s ran past %s and was stopped", program, timeout)
	case err != nil:
		return nil, line, fmt.Errorf("%s: %w", program, err)
	}
	return nil, line, fmt.Errorf("%s: exit status %d", program, code)
}

// crewSession tells a crew member's handle from a bead's by what their starts
// put on them: a worktree start puts "branch", a directory start puts "bead",
// and a crew member's handle has neither. Only a crew member's running session
// is read by its program for its latest call: a read starts a program each time
// somebody asks, which is done for the always-on agents alone.
func crewSession(handle map[string]any) bool {
	_, branch := handle["branch"]
	_, bead := handle["bead"]
	return !branch && !bead
}

// readEnv is the environment a read runs in: the server's, with the session's
// HOME and the variable that moves the harness's data (src.HomeEnv) as the
// handle kept them, so the program looks where the session wrote. The session's
// other variables are not given: a read asks no model and needs no key.
func readEnv(src store.ReadsSource, handle map[string]any) []string {
	env := os.Environ()
	if home := cleanPaneHome(str(handle, paneHome, "")); home != "" {
		env = append(env, "HOME="+home) // the last of a repeated name wins
	}
	if dir := cleanPaneHome(str(handle, agentHomeKey, "")); dir != "" && src.HomeEnv != "" {
		env = append(env, src.HomeEnv+"="+dir)
	}
	return env
}

// reads are the runs of a kind's program that are on, and those that failed, by
// kind, session and which read it is.
type reads struct {
	mu   sync.Mutex
	runs map[string]*sessionRead
}

// sessionRead is one run of a session's read, which every question asked while
// it is on waits for, and what is remembered of it when it failed. done is
// closed when the run is over, after rows, or why and failed, are set.
type sessionRead struct {
	done   chan struct{}
	rows   [][]byte
	why    string // why a failed read has no rows
	failed time.Time
	told   map[string]bool // the reasons logged for the session
}

// latestRows is the latest entries of the session id (reads.latest), the newest
// first: none where the read failed (readSession).
func (h *Herdr) latestRows(ctx context.Context, kind store.Harness, id string, env []string) ([][]byte, error) {
	rows, _, err := h.readSession(ctx, kind, id, env, false)
	return rows, err
}

// readSession is the entries of the session id as kind's program prints them, by
// reads.latest, or by reads.whole for whole, in the order readRows gives them, or
// why there are none. A failed read is logged once for its reason, and for a
// while after one the same read is not run again. Questions asked while a read is
// on share its run, and each waits no longer than its own context, which does not
// end the run: err is that context's.
func (h *Herdr) readSession(ctx context.Context, kind store.Harness, id string, env []string, whole bool) (rows [][]byte, why string, err error) {
	key := kind.Kind + " " + id
	if whole {
		key += " whole" // no id holds a space, so the two reads never share a run
	}
	h.reads.mu.Lock()
	r := h.reads.runs[key]
	if r == nil || !r.failed.IsZero() && time.Since(r.failed) >= readRetry {
		r = h.startRead(context.WithoutCancel(ctx), kind, id, env, whole, key, r)
	}
	running := r.failed.IsZero()
	why = r.why
	h.reads.mu.Unlock()
	if !running {
		return nil, why, nil
	}
	select {
	case <-r.done:
		return r.rows, r.why, nil
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
}

// startRead starts a run of a session's read and keeps it at key, after last,
// the failed run before it. It is called with h.reads.mu held.
func (h *Herdr) startRead(ctx context.Context, kind store.Harness, id string, env []string, whole bool, key string, last *sessionRead) *sessionRead {
	if h.reads.runs == nil {
		h.reads.runs = map[string]*sessionRead{}
	}
	for k, old := range h.reads.runs {
		if !old.failed.IsZero() && time.Since(old.failed) >= readKept {
			delete(h.reads.runs, k)
		}
	}
	r := &sessionRead{done: make(chan struct{}), told: map[string]bool{}}
	if last != nil {
		r.told = last.told
	}
	h.reads.runs[key] = r
	go func() {
		rows, why, line := readRows(ctx, kind.Kind, *kind.Reads, whole, id, env)
		h.reads.mu.Lock()
		defer h.reads.mu.Unlock()
		if why == "" {
			delete(h.reads.runs, key)
			r.rows = rows
		} else {
			r.why, r.failed = why, time.Now()
			if !r.told[why] && h.Log != nil {
				h.Log.Warn("session not read", "harness", kind.Kind, "session", id, "reason", why, "stderr", line)
			}
			r.told[why] = true
		}
		close(r.done)
	}()
	return r
}

// readRows runs one read of the session id and answers its entries, or why there
// are none, with the first line of what the program said on stderr. What it
// printed on stdout is in neither: it holds the session's words. The latest
// entries (reads.latest) come the newest first. A whole session's (reads.whole,
// for whole) come the oldest first, followed by one more, the rest of what the
// program printed without that list, where a harness may say its own total.
func readRows(ctx context.Context, kind string, src store.ReadsSource, whole bool, id string, env []string) (rows [][]byte, why, line string) {
	read, timeout := src.Latest, readTimeout
	if whole {
		read, timeout = src.Whole, wholeTimeout
	}
	args := slices.Clone(read.Args)
	for i := range args {
		args[i] = strings.ReplaceAll(args[i], "{session}", id)
	}
	out, line, err := runKind(ctx, kind, args, env, timeout, readLimit)
	program := agents.Executable(kind)
	switch {
	case err != nil:
		return nil, err.Error(), line
	case len(out) > readLimit:
		return nil, fmt.Sprintf("%s printed more than %d bytes", program, readLimit), line
	}
	var answer map[string]any
	if json.Unmarshal(out, &answer) != nil {
		return nil, program + " printed no JSON object", line
	}
	entries, ok := pathValue(answer, read.Rows).([]any)
	if !ok {
		return nil, program + " printed no list at " + read.Rows, line
	}
	for _, e := range entries {
		if row, err := json.Marshal(e); err == nil {
			rows = append(rows, row)
		}
	}
	// The latest are wanted the newest first, a whole session's the oldest.
	if read.NewestFirst == whole {
		slices.Reverse(rows)
	}
	if whole {
		dropPath(answer, read.Rows)
		if rest, err := json.Marshal(answer); err == nil {
			rows = append(rows, rest)
		}
	}
	return rows, "", line
}

// dropPath takes what stands at path, a path of keys joined by dots, out of v.
func dropPath(v map[string]any, path string) {
	steps := strings.Split(path, ".")
	for _, k := range steps[:len(steps)-1] {
		v, _ = v[k].(map[string]any)
	}
	delete(v, steps[len(steps)-1])
}
