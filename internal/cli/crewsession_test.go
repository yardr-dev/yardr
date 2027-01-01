package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yardr.dev/yardr/internal/store"
)

// sessionYard is a yard whose operator jo serves hal with a conversation:
// the user hal, for=hal with hal's env file, and hal's slice row, as the
// daemon's first pass leaves it.
func sessionYard(t *testing.T) store.API {
	t.Helper()
	st := userYard(t)
	ctx := context.Background()
	mustAs(t, st, "jo", "user", "add", "hal")
	mustAs(t, st, "jo", "crew", "set", "yardmaster", "for=hal,jo", "env_for_hal=/tmp/hal.env")
	if err := st.CrewStartedFor(ctx, "yardmaster", "hal", map[string]any{"agent": "y-hal"}); err != nil {
		t.Fatal(err)
	}
	return st
}

// crew set takes the serving list and the per-user env, and refuses users
// that do not exist; crew show names the conversation's session.
func TestCrewSetServingKeys(t *testing.T) {
	t.Parallel()
	st := userYard(t)
	mustAs(t, st, "jo", "user", "add", "hal")
	out := mustAs(t, st, "jo", "crew", "set", "yardmaster", "for=hal", "env_for_hal=/tmp/hal.env")
	if !strings.Contains(out, "for: (not set) -> hal") || !strings.Contains(out, "env_for_hal: (not set) -> /tmp/hal.env") {
		t.Errorf("crew set printed:\n%s", out)
	}
	refusedAs(t, st, "jo", "crew member yardmaster: for ghost: user ghost: not found",
		"crew", "set", "yardmaster", "for=ghost")
	refusedAs(t, st, "jo", "crew member yardmaster: env_for_ghost: user ghost: not found",
		"crew", "set", "yardmaster", "env_for_ghost=/tmp/x.env")
	if out := mustAs(t, st, "jo", "crew", "show", "yardmaster"); !strings.Contains(out, "for hal: stopped") {
		t.Errorf("crew show lacks the conversation's session:\n%s", out)
	}
}

// inbox --for shows a conversation's slice, and a session reads its own
// from $YARDR_CREW_FOR; --ack <seq> there leaves the line's unread.
func TestInboxForShowsSlice(t *testing.T) {
	t.Parallel()
	st := sessionYard(t)
	mustAs(t, st, "hal", "mail", "yardmaster", "hal asks about deploys")
	mustAs(t, st, "jo", "mail", "yardmaster", "jo notes the freeze")
	if out := mustAs(t, st, "jo", "inbox", "--crew", "yardmaster"); !strings.Contains(out, "jo notes the freeze") || strings.Contains(out, "hal asks") {
		t.Errorf("line inbox:\n%s", out)
	}
	out := mustAs(t, st, "jo", "inbox", "--crew", "yardmaster", "--for", "hal")
	if !strings.Contains(out, "hal asks about deploys") || strings.Contains(out, "jo notes") {
		t.Errorf("hal slice:\n%s", out)
	}
	refusedAs(t, st, "jo", "has no conversation session for ada", "inbox", "--crew", "yardmaster", "--for", "ada")
	env := yardEnv(t, st)
	env["YARDR_CREW_FOR"] = "hal"
	if out := mustAs(t, st, "jo", "inbox", "--crew", "yardmaster"); !strings.Contains(out, "hal asks about deploys") {
		t.Errorf("inbox with YARDR_CREW_FOR=hal:\n%s", out)
	}
	halBox, err := st.InboxFor(context.Background(), "yardmaster", "hal", 1)
	if err != nil {
		t.Fatal(err)
	}
	mustAs(t, st, "jo", "inbox", "--crew", "yardmaster", "--for", "hal", "--ack", fmt.Sprint(halBox.Last))
	env["YARDR_CREW_FOR"] = ""
	if out := mustAs(t, st, "jo", "inbox", "--crew", "yardmaster"); !strings.Contains(out, "jo notes the freeze") {
		t.Errorf("line inbox after hal's ack:\n%s", out)
	}
}

// prime --crew --for primes the conversation: its session named, its
// slice's mail, and its own handoff.
func TestPrimeCrewForShowsSlice(t *testing.T) {
	t.Parallel()
	st := sessionYard(t)
	mustAs(t, st, "hal", "mail", "yardmaster", "hal asks about deploys")
	mustAs(t, st, "jo", "mail", "yardmaster", "jo notes the freeze")
	out := mustAs(t, st, "jo", "prime", "--crew", "yardmaster", "--for", "hal")
	for _, want := range []string{"talks with `hal`", "hal asks about deploys"} {
		if !strings.Contains(out, want) {
			t.Errorf("hal prime lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "jo notes the freeze") {
		t.Errorf("hal prime holds the line's mail:\n%s", out)
	}
}

// crew show --for shows that slice's count; without it, each session's
// line carries its own. A session over the stream, which has no pane, has a
// line on going on in a terminal, and one in a pane has none.
func TestCrewShowSession(t *testing.T) {
	t.Parallel()
	st := sessionYard(t)
	mustAs(t, st, "hal", "mail", "yardmaster", "from hal")
	if out := mustAs(t, st, "jo", "crew", "show", "yardmaster", "--for", "hal"); !strings.Contains(out, "inbox 1 unread for hal") {
		t.Errorf("show --for hal:\n%s", out)
	}
	if out := mustAs(t, st, "jo", "crew", "show", "yardmaster"); !strings.Contains(out, "for hal: running") || !strings.Contains(out, "inbox 1 unread") || strings.Contains(out, "claude --resume") {
		t.Errorf("show:\n%s", out)
	}

	ctx := context.Background()
	if _, err := st.PutCrew(ctx, store.CrewMember{Name: "ida", Runner: store.StreamRunner, Dir: "/srv/ida", Config: map[string]any{"kind": "claude"}}, "jo"); err != nil {
		t.Fatal(err)
	}
	const id = "11111111-2222-4333-8444-555555555555"
	if err := st.CrewStartedFor(ctx, "ida", "", map[string]any{"runner": store.StreamRunner, store.HandleAgentSession: id}); err != nil {
		t.Fatal(err)
	}
	want := "  to go on with its session yourself: yardr crew stop ida, then claude --resume " + id + " in /srv/ida; what you type there runs as you, not as ida\n"
	if out := mustAs(t, st, "jo", "crew", "show", "ida"); !strings.Contains(out, want) {
		t.Errorf("show of a stream member lacks %q:\n%s", want, out)
	}
}

// What Claude Code showed to be missing in a session over the stream is on the
// member and in doctor, a person's own session by their name, and is no fault.
// One that ended says nothing any more.
func TestStreamNotesOnTheMemberAndInDoctor(t *testing.T) {
	t.Parallel()
	st := userYard(t)
	ctx := context.Background()
	mustAs(t, st, "jo", "user", "add", "hal")
	if _, err := st.PutCrew(ctx, store.CrewMember{Name: "ida", Runner: store.StreamRunner, Config: map[string]any{"kind": "claude", "env_for_hal": "/tmp/hal.env"}}, "jo"); err != nil {
		t.Fatal(err)
	}
	for user, status := range map[string]string{"": `{"state":"idle","unasked":true}`, "hal": `{"state":"idle","stateless":true}`} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "status.json"), []byte(status), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := st.CrewStartedFor(ctx, "ida", user, map[string]any{"runner": store.StreamRunner, "stream_dir": dir}); err != nil {
			t.Fatal(err)
		}
	}
	lines, forHal := []string{"crew ida: Claude Code refused a call", "crew ida for hal: Claude Code no longer tells its state"}, 1
	for _, args := range [][]string{{"crew", "show", "ida"}, {"doctor"}} {
		out, _ := as(t, st, "jo", args...) // doctor's faults are of a yard with no daemon
		for _, l := range lines {
			if !strings.Contains(out, l) {
				t.Errorf("%v lacks %q:\n%s", args, l, out)
			}
		}
	}
	if err := st.CrewStoppedFor(ctx, "ida", "hal", "done"); err != nil {
		t.Fatal(err)
	}
	if out := mustAs(t, st, "jo", "crew", "show", "ida"); strings.Contains(out, lines[forHal]) {
		t.Errorf("a session that ended has its note:\n%s", out)
	}
	for _, l := range (&yardState{Server: serverUp, Daemon: true, Stream: lines}).lines(t.TempDir()) {
		if l.tag == tagFault {
			t.Errorf("a note is a fault: %+v", l)
		}
	}
	claude := func(state, output string) []need {
		codex := need{Harness: "codex", Version: &versionCheck{State: versionAnswers, Output: "99.9.9"}}
		return []need{codex, {Harness: "claude", Version: &versionCheck{State: state, Output: output}}}
	}
	newer, over := claude(versionAnswers, "99.0.0 (Claude Code)"), []store.CrewMember{{Runner: store.StreamRunner}}
	if got := newerClaudeNote([]store.CrewMember{{Runner: "herdr"}}, newer); got != nil {
		t.Errorf("a yard with no member over the stream is told %q", got)
	}
	if got := newerClaudeNote(over, claude(versionNotHarness, "99.0.0 (another program)")); got != nil {
		t.Errorf("another program named claude is noted as %q", got)
	}
	if got := newerClaudeNote(over, newer); len(got) != 1 || !strings.Contains(got[0], "99.0.0") {
		t.Errorf("a newer Claude Code is noted as %q", got)
	}
}

// doctor reads a crew member as running where any session runs, and names
// a conversation that does not start: an exclusive yardmaster with its
// conversation up is no fault, and one whose conversation is blocked or gave
// up is told of by user. A stream handle has no herdr agent, whether it belongs
// to the line session or the first conversation that runs.
func TestDoctorSeesConversationSessions(t *testing.T) {
	t.Parallel()
	st := userYard(t)
	ctx := context.Background()
	mustAs(t, st, "jo", "user", "add", "hal")
	mustAs(t, st, "jo", "crew", "set", "yardmaster", "for=hal", "env_for_hal=/tmp/hal.env")
	if err := st.CrewStartedFor(ctx, "yardmaster", "hal", map[string]any{"agent": "y-hal"}); err != nil {
		t.Fatal(err)
	}
	// A run of its own each time, on the yard's environment.
	doctor := func() string {
		a := appOn(st)
		a.actor = "jo"
		out, _ := run(t, a.rootCmd(), "doctor")
		return out
	}
	out := doctor()
	if !strings.Contains(out, "ok     yardmaster") || !strings.Contains(out, "yardmaster is running (herdr agent y-hal)") {
		t.Errorf("doctor with the conversation up:\n%s", out)
	}
	if err := st.CrewStoppedFor(ctx, "yardmaster", "hal", "the session is gone"); err != nil {
		t.Fatal(err)
	}
	ym, err := st.GetCrew(ctx, "yardmaster")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.LogDispatch(ctx, ym.Journal, "crew_blocked", "yard", map[string]any{
		"crew": "yardmaster", "user": "hal", "reason": "another agent is it"}); err != nil {
		t.Fatal(err)
	}
	out = doctor()
	if !strings.Contains(out, "FAULT  crew        yardmaster for hal is not running: the daemon does not start it: another agent is it\n") ||
		strings.Contains(out, "none failing") {
		t.Errorf("doctor with the conversation blocked:\n%s", out)
	}
	for range 5 {
		if err := st.CrewStartFailedFor(ctx, "yardmaster", "hal", "no login", 0); err != nil {
			t.Fatal(err)
		}
	}
	out = doctor()
	if !strings.Contains(out, "yardmaster for hal is not running") || !strings.Contains(out, "crew start yardmaster") {
		t.Errorf("doctor with the conversation failed:\n%s", out)
	}
	for _, session := range []struct {
		name string
		user string
	}{{"line", ""}, {"conversation", "hal"}} {
		session := session
		t.Run(session.name+" stream", func(t *testing.T) {
			t.Parallel()
			st := userYard(t)
			mustAs(t, st, "jo", "user", "add", "hal")
			mustAs(t, st, "jo", "crew", "set", "yardmaster", "for=hal", "env_for_hal=/tmp/hal.env")
			if err := st.CrewStartedFor(ctx, "yardmaster", session.user, map[string]any{"runner": store.StreamRunner, "agent": "y-ym"}); err != nil {
				t.Fatal(err)
			}
			a := appOn(st)
			a.actor = "jo"
			out, _ := run(t, a.rootCmd(), "doctor")
			wantText(t, out, "ok     yardmaster  yardmaster is running (over Claude Code's own stream)")
			a = appOn(st)
			a.actor = "jo"
			out, _ = run(t, a.rootCmd(), "doctor", "--json")
			var report struct {
				State struct {
					Yardmaster map[string]json.RawMessage `json:"yardmaster"`
				} `json:"state"`
			}
			if err := json.Unmarshal([]byte(out), &report); err != nil {
				t.Fatalf("doctor --json: %v\n%s", err, out)
			}
			if report.State.Yardmaster == nil {
				t.Fatalf("doctor --json has no yardmaster:\n%s", out)
			}
			if _, ok := report.State.Yardmaster["agent"]; ok {
				t.Errorf("doctor --json has an agent for a stream session:\n%s", out)
			}
		})
	}
}

// crew restart --for restarts the conversation; the line's restart is
// untouched.
func TestCrewRestartFor(t *testing.T) {
	t.Parallel()
	st := sessionYard(t)
	ctx := context.Background()
	mustAs(t, st, "jo", "crew", "restart", "yardmaster", "--for", "hal")
	r, err := st.GetCrew(ctx, "yardmaster")
	if err != nil {
		t.Fatal(err)
	}
	if r.Conversations["hal"].RestartRequested == "" {
		t.Errorf("hal restart not requested: %+v", r.Conversations["hal"])
	}
	if r.RestartRequested != "" {
		t.Errorf("line restart requested: %q", r.RestartRequested)
	}
	refusedAs(t, st, "jo", "has no conversation session for ada", "crew", "restart", "yardmaster", "--for", "ada")
}
