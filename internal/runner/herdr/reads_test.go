package herdr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"yardr.dev/yardr/internal/dispatch"
	"yardr.dev/yardr/internal/scripttest"
	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/internal/storetest"
	"yardr.dev/yardr/internal/testload"
)

// The tests here read a kind whose program answers for its sessions
// (reads.latest, reads.whole): OpenCode, by its own harness file, with a
// stand-in opencode first on PATH. Every answer is made up. They set PATH and
// the package's limits, so none runs side by side with the others.

// standInOpenCode puts a stand-in opencode first on PATH. program sets what it
// does, and runs reads what it logged, one line to a run: its arguments, then
// the HOME and XDG_DATA_HOME it was given.
func standInOpenCode(t *testing.T) (program func(body string), runs func() []string) {
	t.Helper()
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "runs")
	t.Setenv("PATH", bin+":/bin:/usr/bin")
	program = func(body string) {
		t.Helper()
		scripttest.Write(t, filepath.Join(bin, "opencode"), `#!/bin/sh
printf '%s|%s|%s\n' "$*" "$HOME" "$XDG_DATA_HOME" >> '`+log+`'
`+body)
	}
	runs = func() []string {
		t.Helper()
		b, err := os.ReadFile(log)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
	}
	return program, runs
}

// crewRead is the handle of a crew member's running OpenCode session.
func crewRead(id string) map[string]any {
	return map[string]any{harnessKind: "opencode", agentSession: id, "pane": "w1:p2"}
}

// The line is the latest call the program answers with, running or not, with
// the time of its call from milliseconds; entries with none are passed over.
func TestHerdrActionAsksTheKindsProgram(t *testing.T) {
	ctx := context.Background()
	program, runs := standInOpenCode(t)
	answer := filepath.Join(t.TempDir(), "answer")
	program("cat '" + answer + "'\n")
	t.Setenv("HOME", "/daemon/home")
	t.Setenv("XDG_DATA_HOME", "/daemon/data")

	type m = map[string]any
	const at = int64(1798372230833)
	message := func(streamed int64, parts ...any) m {
		return m{"type": "assistant", "time": m{"created": streamed - 9000, "streamed": streamed}, "content": parts}
	}
	tool := func(name string, input any) m {
		return m{"type": "tool", "name": name, "state": m{"status": "running", "input": input}}
	}
	said := m{"type": "text", "text": "Looking."}
	put := func(rows ...any) {
		t.Helper()
		b, err := json.Marshal(m{"data": append([]any{}, rows...), "cursor": m{}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(answer, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for name, c := range map[string]struct {
		rows []any
		want string
		at   int64
	}{
		"a running call, the newest of two": {rows: []any{
			message(at, tool("shell", m{"command": "go test ./..."})),
			message(at-60000, tool("read", m{"path": "/w/old.go"})),
		}, want: "Running go", at: at},
		"the newest entry with no call is passed over": {rows: []any{
			message(at, said),
			message(at-60000, said, tool("write", m{"path": "/home/ada/w/notes.md", "content": "x"})),
		}, want: "Writing notes.md", at: at - 60000},
		"the last call of an entry":               {rows: []any{message(at, tool("grep", m{"pattern": "x"}), said, tool("edit", m{"path": "a.go"}))}, want: "Editing a.go", at: at},
		"ten entries with no call answer nothing": {rows: slices.Repeat([]any{message(at, said)}, 10)},
		"a call whose input is still streaming": {rows: []any{
			m{"type": "assistant", "time": m{"created": at}, "content": []any{tool("write", "")}},
		}, want: "Writing"},
		"no entry yet": {},
	} {
		t.Run(name, func(t *testing.T) {
			put(c.rows...)
			want := time.Time{}
			if c.at != 0 {
				want = time.UnixMilli(c.at).UTC()
			}
			var logs bytes.Buffer
			h := &Herdr{Log: slog.New(slog.NewTextHandler(&logs, nil))}
			text, got, err := h.Action(ctx, crewRead("ses_1a2b"))
			if err != nil || text != c.want || !got.Equal(want) || logs.Len() != 0 {
				t.Errorf("Action = %q at %v, %v, logging %q, want %q at %v and no log", text, got, err, logs.String(), c.want, want)
			}
		})
	}

	// The program is asked for the session with the arguments its file names, in
	// the daemon's environment with the homes the session started with over it.
	put()
	home, data := t.TempDir(), t.TempDir()
	const args = "api --standalone GET /api/session/ses_1a2b/message?limit=10&order=desc&type=assistant"
	for name, c := range map[string]struct {
		handle map[string]any
		want   string
	}{
		"both kept":    {map[string]any{paneHome: home, agentHomeKey: data}, args + "|" + home + "|" + data},
		"HOME alone":   {map[string]any{paneHome: home}, args + "|" + home + "|/daemon/data"},
		"neither kept": {nil, args + "|/daemon/home|/daemon/data"},
	} {
		handle := crewRead("ses_1a2b")
		for k, v := range c.handle {
			handle[k] = v
		}
		if _, _, err := (&Herdr{}).Action(ctx, handle); err != nil {
			t.Fatal(err)
		}
		if got := runs(); got[len(got)-1] != c.want {
			t.Errorf("%s: the program ran as %q, want %q", name, got[len(got)-1], c.want)
		}
	}
}

// A read that fails answers nothing and no error, is logged once for its reason
// and without what the program printed, and is not run again for a while.
func TestHerdrActionFailedReadAnswersNothing(t *testing.T) {
	ctx := context.Background()
	program, runs := standInOpenCode(t)
	timeout, limit, retry := readTimeout, readLimit, readRetry
	defer func() { readTimeout, readLimit, readRetry = timeout, limit, retry }()

	for name, c := range map[string]struct {
		body           string
		timeout        time.Duration
		limit          int
		reason, stderr string
	}{
		"fails": {body: "echo 'the session said this'\necho 'HTTP 404 Not Found' >&2\nexit 1\n",
			reason: "opencode: exit status 1", stderr: "HTTP 404 Not Found"},
		"hangs":           {body: "exec /bin/sleep 30\n", timeout: 500 * time.Millisecond, reason: "opencode ran past 500ms and was stopped"},
		"prints no JSON":  {body: "echo 'the session said this'\n", reason: "opencode printed no JSON object"},
		"prints no list":  {body: "echo '{\"data\":{}}'\n", reason: "opencode printed no list at data"},
		"prints too much": {body: "echo '{\"data\":[\"the session said this " + strings.Repeat("x", 100) + "\"]}'\n", limit: 100, reason: "opencode printed more than 100 bytes"},
	} {
		t.Run(name, func(t *testing.T) {
			program(c.body)
			readTimeout, readLimit, readRetry = timeout, limit, retry
			if c.timeout != 0 {
				readTimeout = c.timeout
			}
			if c.limit != 0 {
				readLimit = c.limit
			}
			var logs bytes.Buffer
			h := &Herdr{Log: slog.New(slog.NewTextHandler(&logs, nil))}
			before := len(runs())
			ask := func(wantRuns int) {
				t.Helper()
				text, at, err := h.Action(ctx, crewRead("ses_1a2b"))
				if err != nil || text != "" || !at.IsZero() {
					t.Errorf("Action = %q at %v, %v, want nothing and no error", text, at, err)
				}
				if n := len(runs()) - before; n != wantRuns {
					t.Errorf("the program ran %d times, want %d", n, wantRuns)
				}
			}
			ask(1)
			ask(1)
			// Once the wait is over it is run again, and the same reason is not
			// logged a second time.
			readRetry = 0
			ask(2)
			got := logs.String()
			if strings.Count(got, "session not read") != 1 || !strings.Contains(got, c.reason) || !strings.Contains(got, c.stderr) {
				t.Errorf("logs = %q, want one line with %q and %q", got, c.reason, c.stderr)
			}
			if strings.Contains(got, "the session said this") {
				t.Errorf("logs hold what the program printed: %q", got)
			}
		})
	}
}

// The count of an ended session is what opencode's export of it says: its own
// total, else the sum of its messages, which falls short. Reasoning is output,
// and what was read from and written to the cache is counted.
func TestHerdrUsageAsksTheKindsProgram(t *testing.T) {
	ctx := context.Background()
	program, runs := standInOpenCode(t)
	answer := filepath.Join(t.TempDir(), "answer")
	program("cat '" + answer + "'\n")
	t.Setenv("HOME", "/daemon/home")
	t.Setenv("XDG_DATA_HOME", "/daemon/data")

	type m = map[string]any
	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	tokens := func(input, output, reasoning, read, written int) m {
		return m{"input": input, "output": output, "reasoning": reasoning, "cache": m{"read": read, "write": written}}
	}
	reply := func(done time.Time, used m) m {
		return m{"type": "assistant", "time": m{"created": done.Add(-time.Second).UnixMilli(), "completed": done.UnixMilli()}, "tokens": used}
	}
	said := m{"type": "user", "time": m{"created": at.UnixMilli()}, "text": "Say hello."}
	put := func(total m, messages ...any) {
		t.Helper()
		info := m{"id": "ses_1a2b"}
		if total != nil {
			info["tokens"] = total
		}
		b, err := json.Marshal(m{"info": info, "messages": append([]any{}, messages...)})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(answer, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	kept := func(until time.Time) map[string]any {
		handle := crewRead("ses_1a2b")
		handle[countDue] = map[string]any{countUntil: until.Format(time.RFC3339Nano)}
		return handle
	}

	total := tokens(1000, 200, 50, 9000, 40)
	two := []any{said, reply(at, tokens(10, 2, 1, 100, 3)), reply(at.Add(time.Minute), tokens(20, 4, 2, 200, 6))}
	var (
		ownTotal = store.Usage{Input: 1000, FreshInput: 1000, Output: 250, CacheRead: 9000, CacheWrite: 40}
		sum      = store.Usage{Input: 30, FreshInput: 30, Output: 9, CacheRead: 300, CacheWrite: 9}
		first    = store.Usage{Input: 10, FreshInput: 10, Output: 3, CacheRead: 100, CacheWrite: 3}
	)
	for name, c := range map[string]struct {
		total    m
		rows     []any
		handle   map[string]any // nil: an ended session
		fallback bool
		usage    store.Usage
		partial  bool
		missing  string
	}{
		"its own total":                       {total: total, rows: two, usage: ownTotal},
		"its own total, fallback allowed":     {total: total, rows: two, fallback: true, usage: ownTotal},
		"no total, so the sum at once":        {rows: two, usage: sum, partial: true},
		"no total, fallback allowed":          {rows: two, fallback: true, usage: sum, partial: true},
		"left running, to the cutoff":         {total: total, rows: two, handle: kept(at), usage: first, partial: true},
		"left running, nothing by the cutoff": {total: total, rows: two, handle: kept(at.Add(-time.Millisecond)), missing: missingNoLine},
		"nothing to count":                    {rows: []any{said}, missing: missingNoLine},
		"nothing to count, fallback allowed":  {rows: []any{said}, fallback: true, missing: missingNoLine},
	} {
		t.Run(name, func(t *testing.T) {
			put(c.total, c.rows...)
			handle := c.handle
			if handle == nil {
				handle = crewRead("ses_1a2b")
			}
			before := len(runs())
			got, partial, missing, err := (&Herdr{}).Usage(ctx, handle, time.Time{}, c.fallback)
			if err != nil || got != c.usage || partial != c.partial || missing != c.missing {
				t.Errorf("Usage = %+v, partial %v, missing %q, %v; want %+v, %v, %q", got, partial, missing, err, c.usage, c.partial, c.missing)
			}
			const want = "session export --standalone ses_1a2b|/daemon/home|/daemon/data"
			if ran := runs()[before:]; len(ran) != 1 || ran[0] != want {
				t.Errorf("the program ran as %q, want once as %q", ran, want)
			}
		})
	}

	// An id that cannot stand in an argument is no id, and nothing is run.
	before := len(runs())
	for _, id := range []string{"", "-ses_1", "ses_1/../x"} {
		if _, _, missing, err := (&Herdr{}).Usage(ctx, crewRead(id), time.Time{}, true); err != nil || missing != missingNoID {
			t.Errorf("Usage with the id %q: missing %q, %v, want %q", id, missing, err, missingNoID)
		}
	}
	if n := len(runs()) - before; n != 0 {
		t.Errorf("the program ran %d times for no id", n)
	}
}

// A count whose read fails is the error to try again on until the fallback is
// allowed, and then a missing count; the program is not run again for a while.
func TestHerdrUsageFailedRead(t *testing.T) {
	ctx := context.Background()
	program, runs := standInOpenCode(t)
	timeout := wholeTimeout
	defer func() { wholeTimeout = timeout }()

	for name, c := range map[string]struct {
		body    string
		timeout time.Duration
		reason  string
	}{
		"fails": {body: "echo 'Session not found' >&2\nexit 1\n", reason: "opencode: exit status 1"},
		"hangs": {body: "exec /bin/sleep 30\n", timeout: 500 * time.Millisecond, reason: "opencode ran past 500ms and was stopped"},
	} {
		t.Run(name, func(t *testing.T) {
			program(c.body)
			wholeTimeout = timeout
			if c.timeout != 0 {
				wholeTimeout = c.timeout
			}
			h, before := &Herdr{}, len(runs())
			for range 2 {
				u, _, missing, err := h.Usage(ctx, crewRead("ses_1a2b"), time.Time{}, false)
				if err == nil || err.Error() != c.reason || errors.Is(err, dispatch.ErrUsageNotYet) || missing != "" || u != (store.Usage{}) {
					t.Errorf("Usage = %+v, missing %q, %v, want the error %q", u, missing, err, c.reason)
				}
			}
			if u, _, missing, err := h.Usage(ctx, crewRead("ses_1a2b"), time.Time{}, true); err != nil || missing != missingUnread || u != (store.Usage{}) {
				t.Errorf("Usage with the fallback = %+v, missing %q, %v, want %q", u, missing, err, missingUnread)
			}
			if n := len(runs()) - before; n != 1 {
				t.Errorf("the program ran %d times, want once for three questions", n)
			}
			done, cancel := context.WithCancel(ctx)
			cancel()
			if _, _, _, err := h.Usage(done, crewRead("ses_1a2b"), time.Time{}, true); !errors.Is(err, context.Canceled) {
				t.Errorf("Usage with a canceled context: %v", err)
			}
		})
	}
}

// waiting is a context that tells when somebody waits on it.
type waiting struct {
	context.Context
	asked chan struct{}
	once  sync.Once
}

func (w *waiting) Done() <-chan struct{} {
	w.once.Do(func() { close(w.asked) })
	return w.Context.Done()
}

// Questions asked while a read is on share its run, and the first caller
// leaving does not end the second's answer. A count of the session asked beside
// its line is a read of its own, with its own arguments and answer.
func TestHerdrActionSharesOneRead(t *testing.T) {
	program, runs := standInOpenCode(t)
	timeout, whole := readTimeout, wholeTimeout
	readTimeout, wholeTimeout = time.Minute, time.Minute // the runs are held open by the test
	defer func() { readTimeout, wholeTimeout = timeout, whole }()
	dir := t.TempDir()
	answer, export, open := filepath.Join(dir, "answer"), filepath.Join(dir, "export"), filepath.Join(dir, "open")
	for path, body := range map[string]string{
		answer: `{"data":[{"type":"assistant","content":[{"type":"tool","name":"shell","state":{"input":{"command":"go vet"}}}]}]}`,
		export: `{"info":{"tokens":{"input":7}},"messages":[]}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	program("while [ ! -e '" + open + "' ]; do sleep 0.01; done\n" +
		"case $1 in session) cat '" + export + "';; *) cat '" + answer + "';; esac\n")

	h := &Herdr{}
	type answered struct {
		text string
		err  error
	}
	// line asks for what the session is doing, count for what it used.
	line := func(ctx context.Context) (string, error) {
		text, _, err := h.Action(ctx, crewRead("ses_1a2b"))
		return text, err
	}
	count := func(ctx context.Context) (string, error) {
		u, _, missing, err := h.Usage(ctx, crewRead("ses_1a2b"), time.Time{}, false)
		return fmt.Sprintf("%d input%s", u.Input, missing), err
	}
	// ask asks in a goroutine of its own and waits until it waits on the run.
	ask := func(ctx context.Context, question func(context.Context) (string, error)) <-chan answered {
		t.Helper()
		w, got := &waiting{Context: ctx, asked: make(chan struct{})}, make(chan answered, 1)
		go func() {
			text, err := question(w)
			got <- answered{text, err}
		}()
		select {
		case <-w.asked:
		case <-time.After(testload.Scale(10 * time.Second)):
			t.Fatal("a question did not wait on the read")
		}
		return got
	}
	receive := func(got <-chan answered) answered {
		t.Helper()
		select {
		case r := <-got:
			return r
		case <-time.After(testload.Scale(10 * time.Second)):
			t.Fatal("a question was not answered")
			return answered{}
		}
	}

	first, leave := context.WithCancel(context.Background())
	a := ask(first, line)
	b := ask(context.Background(), line)
	leave()
	if r := receive(a); !errors.Is(r.err, context.Canceled) || r.text != "" {
		t.Errorf("the caller that left = %q, %v, want its context's error", r.text, r.err)
	}
	if err := os.WriteFile(open, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := receive(b); r.err != nil || r.text != "Running go" {
		t.Errorf("the caller that stayed = %q, %v, want Running go", r.text, r.err)
	}
	if n := len(runs()); n != 1 {
		t.Errorf("the program ran %d times for two questions at once, want one", n)
	}

	if err := os.Remove(open); err != nil {
		t.Fatal(err)
	}
	doing, used := ask(context.Background(), line), ask(context.Background(), count)
	if err := os.WriteFile(open, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := receive(doing); r.err != nil || r.text != "Running go" {
		t.Errorf("the line asked beside a count = %q, %v, want Running go", r.text, r.err)
	}
	if r := receive(used); r.err != nil || r.text != "7 input" {
		t.Errorf("the count asked beside a line = %q, %v, want its total", r.text, r.err)
	}
	ran := runs()[1:]
	slices.Sort(ran)
	if len(ran) != 2 || !strings.HasPrefix(ran[0], "api ") || !strings.HasPrefix(ran[1], "session export --standalone ses_1a2b|") {
		t.Errorf("the program ran as %q for a line and a count at once, want one run of each", ran)
	}
}

// paneActions is h as the store's screen reader for its latest actions, as the
// server's reader asks a session's pane for one.
type paneActions struct{ *Herdr }

func (paneActions) Screen(context.Context, map[string]any) (string, error) { return "", nil }

func (paneActions) Watch(context.Context, map[string]any) (<-chan store.ScreenFrame, error) {
	return nil, nil
}

// The program is run for a crew member's running session alone, and only for an
// id that can stand in a path.
func TestHerdrActionStartsNoProgram(t *testing.T) {
	ctx := context.Background()
	program, runs := standInOpenCode(t)
	program("echo '{\"data\":[]}'\n")
	h := &Herdr{}
	bead := func(keys ...string) map[string]any {
		handle := crewRead("ses_1a2b")
		for i := 0; i < len(keys); i += 2 {
			handle[keys[i]] = keys[i+1]
		}
		return handle
	}
	for name, handle := range map[string]map[string]any{
		"a bead in a worktree":        bead("branch", "yard/yard-13", "repo", "/r"),
		"a bead in a plain directory": bead("bead", "yard-13", "dir", "/d"),
		"an id with a slash":          crewRead("ses_1/../x"),
		"an id with a query":          crewRead("ses_1?limit=1"),
		"an id with an escape":        crewRead("ses_1%2f"),
		"an id that is an option":     crewRead("-ses_1"),
		"no id":                       crewRead(""),
	} {
		if text, at, err := h.Action(ctx, handle); err != nil || text != "" || !at.IsZero() {
			t.Errorf("%s: Action = %q at %v, %v, want nothing", name, text, at, err)
		}
	}
	if got := runs(); len(got) != 0 {
		t.Errorf("the program ran: %q", got)
	}

	// Through SessionAction, a crew member's session that has ended: it is read
	// while it runs and not after.
	api, st := storetest.NewOwned(t)
	st.SetScreenReader(paneActions{h})
	if _, err := api.PutCrew(ctx, store.CrewMember{Name: "yardmaster", Runner: "herdr"}, "me"); err != nil {
		t.Fatal(err)
	}
	if err := api.CrewStartedFor(ctx, "yardmaster", "", crewRead("ses_1a2b")); err != nil {
		t.Fatal(err)
	}
	if _, err := api.SessionAction(ctx, "yardmaster"); err != nil || len(runs()) != 1 {
		t.Fatalf("SessionAction of a running session: %v, %d runs, want one", err, len(runs()))
	}
	if err := api.CrewStoppedFor(ctx, "yardmaster", "", "stopped"); err != nil {
		t.Fatal(err)
	}
	if got, err := api.SessionAction(ctx, "yardmaster"); err != nil || *got != (store.SessionAction{}) || len(runs()) != 1 {
		t.Errorf("SessionAction of an ended session = %+v, %v, %d runs, want nothing and no run", got, err, len(runs()))
	}
}
