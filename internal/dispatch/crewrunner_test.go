package dispatch_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"yardr.dev/yardr/internal/dispatch"
	"yardr.dev/yardr/internal/store"
)

// streamFake is a crewRunner whose handles name it, as the stream's do.
type streamFake struct {
	*crewRunner
	stopErr error
}

func (f *streamFake) StartCrew(ctx context.Context, r store.CrewMember, user string) (map[string]any, error) {
	h, err := f.crewRunner.StartCrew(ctx, r, user)
	if h != nil {
		h["runner"] = store.StreamRunner
	}
	return h, err
}

func (f *streamFake) Stop(ctx context.Context, h map[string]any) error {
	if f.stopErr != nil {
		return f.stopErr
	}
	return f.crewRunner.Stop(ctx, h)
}

// runnerYard is a switchYard whose member runs in a pane and can be moved to
// the stream.
func runnerYard(t *testing.T) (*switchYard, *streamFake) {
	t.Helper()
	y := newSwitchYard(t)
	sf := &streamFake{crewRunner: &crewRunner{status: map[string]string{}, yard: y.API}}
	y.d.Runners["herdr"], y.d.Runners[store.StreamRunner] = y.f, sf
	must(t, y.own.DeleteCrew(y.ctx, "yardmaster", "", "jo"))
	_, err := y.own.PutCrew(y.ctx, store.CrewMember{Name: "yardmaster", Runner: "herdr", Config: map[string]any{"kind": "claude", "model": "opus"}}, "jo")
	must(t, err)
	return y, sf
}

func (y *switchYard) to(runner string) {
	y.t.Helper()
	m := crewMember(y.t, y)
	m.Runner = runner
	_, err := y.own.PutCrew(y.ctx, *m, "jo")
	must(y.t, err)
}

func (y *switchYard) handoff() {
	y.t.Helper()
	_, err := y.Journal(y.ctx, "yardmaster", store.NoteHandoff, "Next: go on", "yardmaster")
	must(y.t, err)
}

// A member goes over to the stream and back. The runner that has the session
// asks it for its handoff and ends it, also where the daemon replaced itself in
// between, and while it does not end nothing is started beside it.
func TestRunnerSwitchOverAndBack(t *testing.T) {
	t.Parallel()
	y, sf := runnerYard(t)
	y.pass()
	y.to(store.StreamRunner)
	y.pass()
	if len(y.f.nudges) != 1 || !strings.Contains(y.f.nudges[0], "jo is moving you to Claude Code, opus, over its own stream. Write your handoff now") || len(sf.nudges) != 0 {
		t.Fatalf("nudges %q in the pane and %q over the stream, want the handoff asked for once, in the pane", y.f.nudges, sf.nudges)
	}
	old := y.d
	y.d = &dispatch.Dispatcher{Store: old.Store, Runners: old.Runners, PromptSettle: -1, PromptWait: -1}
	t.Cleanup(func() { dispatch.WaitLimitsIdle(y.d) })
	dispatch.SetClock(y.d, func() time.Time { return y.now })
	y.handoff()
	y.pass()
	if y.f.stops != 1 || sf.n != 1 || sf.stops != 0 || y.f.n != 1 {
		t.Fatalf("herdr starts %d stops %d, stream starts %d stops %d", y.f.n, y.f.stops, sf.n, sf.stops)
	}
	y.lived()
	y.pass()
	if m := crewMember(t, y); m.Switch != nil || m.Runner != store.StreamRunner || !m.Live() {
		t.Fatalf("the member stands %+v, want the switch over", m)
	}

	y.to("herdr")
	y.pass()
	if len(sf.nudges) != 1 || strings.Contains(sf.nudges[0], "stream") || len(y.f.nudges) != 1 {
		t.Fatalf("on the way back: nudges %q over the stream and %q in the pane, want the handoff asked for over the stream", sf.nudges, y.f.nudges)
	}
	sf.stopErr = errors.New("it does not end")
	y.handoff()
	for range 2 {
		y.pass()
		if y.f.n != 1 || !crewMember(t, y).Live() {
			t.Fatalf("a session was started beside one that does not end: %d", y.f.n)
		}
	}
	sf.stopErr = nil
	y.pass()
	if sf.stops != 1 || y.f.n != 2 {
		t.Fatalf("stream stops %d, herdr starts %d", sf.stops, y.f.n)
	}
}

// A start that fails puts the old runner back, and the operator is told once.
func TestRunnerSwitchGoesBack(t *testing.T) {
	t.Parallel()
	y, sf := runnerYard(t)
	y.pass()
	y.to(store.StreamRunner)
	y.pass()
	sf.failNext = errors.New("no such flag")
	y.handoff()
	y.pass()
	y.pass()
	m, mail := crewMember(t, y), mailsTo(t, y, "jo")
	if m.Runner != "herdr" || m.Switch != nil || !m.Live() || y.f.n != 2 {
		t.Fatalf("after %d starts in a pane the member stands %+v, want it back there", y.f.n, m)
	}
	if want := "yardmaster did not start on Claude Code, opus, over its own stream: no such flag. It is back on Claude Code, opus."; len(mail) != 1 || !strings.Contains(fmt.Sprint(mail[0].Data["text"]), want) {
		t.Fatalf("mail %v, want one that says %q", mail, want)
	}
}

// What a start left open on the other runner, which the member's own would not
// find, is ended by the runner that has it before the next session starts.
func TestRunnerSwitchEndsALeftStart(t *testing.T) {
	t.Parallel()
	y, sf := runnerYard(t)
	must(t, y.CrewStartingFor(y.ctx, "yardmaster", "", map[string]any{
		"runner": store.StreamRunner, "agent": "left", "shell_pid": 2003381, "shell_start": 7}))
	sf.stopErr = errors.New("it does not end")
	y.pass()
	if y.f.n != 0 || crewMember(t, y).Starting["agent"] != "left" {
		t.Fatalf("%d starts beside what the last one left, which stands as %v", y.f.n, crewMember(t, y).Starting)
	}
	sf.stopErr = nil
	y.pass()
	if sf.stops != 1 || y.f.n != 1 || !crewMember(t, y).Live() {
		t.Fatalf("stream stops %d, herdr starts %d", sf.stops, y.f.n)
	}
}

// A daemon without the runner that has a member's session, or what a start
// left, leaves both as they are and goes on with its other members.
func TestCrewSessionOnARunnerTheDaemonLacks(t *testing.T) {
	t.Parallel()
	for _, left := range []bool{false, true} {
		y, _ := runnerYard(t)
		var reported strings.Builder
		y.d.Log = slog.New(slog.NewTextHandler(&reported, nil))
		if left {
			must(t, y.CrewStartingFor(y.ctx, "yardmaster", "", map[string]any{"runner": store.StreamRunner, "agent": "left"}))
		} else {
			y.to(store.StreamRunner)
			y.pass()
		}
		_, err := y.own.PutCrew(y.ctx, store.CrewMember{Name: "clerk", Runner: "herdr", Enabled: true, Config: map[string]any{"kind": "claude"}}, "jo")
		must(t, err)
		if !left {
			y.to("herdr")
		}
		delete(y.d.Runners, store.StreamRunner)
		y.pass()
		y.pass()
		clerk, err := y.GetCrew(y.ctx, "clerk")
		must(t, err)
		if m := crewMember(t, y); !clerk.Live() || y.f.n != 1 || m.Live() == left {
			t.Errorf("left %v: %d starts in a pane, the clerk live %v, the member %+v", left, y.f.n, clerk.Live(), m)
		}
		wantReport := "its session is on the runner stream, which this daemon does not have"
		if left {
			wantReport = "none is started on the herdr one: this daemon does not have that runner"
		}
		if !strings.Contains(reported.String(), wantReport) {
			t.Errorf("left %v: the missing runner was not reported with %q: %s", left, wantReport, reported.String())
		}
	}
}
