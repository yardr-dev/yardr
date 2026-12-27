package dispatch_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"yardr.dev/yardr/internal/compute"
	"yardr.dev/yardr/internal/config"
	"yardr.dev/yardr/internal/dispatch"
	"yardr.dev/yardr/internal/peer"
	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/internal/version"
)

// Every completed pass stamps its build and the time, through a temporary
// file renamed into place: no temp file is left behind.
func TestPassStampsBuildAndTime(t *testing.T) {
	t.Parallel()
	_, _, d := setup(t)
	d.Home = t.TempDir()
	d.Binary = &version.Binary{Running: "rev-9"}
	now := time.Now().Truncate(time.Second)
	dispatch.SetClock(d, func() time.Time { return now })
	must(t, d.Reconcile(context.Background()))
	s, err := config.ReadPassStamp(d.Home)
	if err != nil || s.Build != "rev-9" || !s.At.Equal(now) {
		t.Fatalf("stamp = %+v, %v; want build rev-9 at %v", s, err, now)
	}
	now = now.Add(30 * time.Second)
	must(t, d.Reconcile(context.Background()))
	if s, err = config.ReadPassStamp(d.Home); err != nil || !s.At.Equal(now) {
		t.Fatalf("stamp after a second pass = %+v, %v; want it at %v", s, err, now)
	}
	names, err := filepath.Glob(filepath.Join(d.Home, ".*.tmp-*"))
	if err != nil || len(names) != 0 {
		t.Fatalf("temp files left in the home: %v, %v", names, err)
	}
}

// liveGate holds d's home paused by a gate naming this test's own process.
func liveGate(t *testing.T, home string) {
	t.Helper()
	var start uint64
	if st, err := peer.Describe(os.Getpid()); err == nil {
		start = st.Start
	}
	must(t, config.WriteUpgradeGate(home, config.UpgradeGate{PID: os.Getpid(), Start: start}))
}

// While the gate names a live process no bead is claimed and no agent is
// started, while passes still stamp; once it is lifted the bead dispatches.
func TestGatePausesClaimsAndStarts(t *testing.T) {
	t.Parallel()
	s, f, d := setup(t)
	ctx := context.Background()
	must(t, s.PutGroup(ctx, store.Group{Name: "g", Runner: "fake"}, "me"))
	_, _ = s.AddRoute(ctx, store.Route{Stage: "new", Group: "g"}, "me")
	b, _ := s.CreateBead(ctx, store.NewBead{Title: "x"}, "me")
	d.Home = t.TempDir()
	liveGate(t, d.Home)

	must(t, d.Reconcile(ctx))
	if got := f.starts(); len(got) != 0 {
		t.Fatalf("starts while paused = %v, want none", got)
	}
	if sessions, err := s.Sessions(ctx, false); err != nil || len(sessions) != 0 {
		t.Fatalf("sessions while paused = %v, %v; want none claimed", sessions, err)
	}
	if _, err := config.ReadPassStamp(d.Home); err != nil {
		t.Fatalf("no stamp while paused: %v", err)
	}
	must(t, os.Remove(config.At(d.Home).UpgradeGate()))
	must(t, d.Reconcile(ctx))
	if got := f.starts(); len(got) != 1 || got[0] != b.ID {
		t.Fatalf("starts once lifted = %v, want %s", got, b.ID)
	}
}

// While the gate names a live process no crew member is started, and the
// held start counts as no failure; once it is lifted the member starts.
func TestGateHoldsCrewStarts(t *testing.T) {
	t.Parallel()
	s, f, d := crewSetup(t, store.CrewMember{})
	ctx := context.Background()
	d.Home = t.TempDir()
	liveGate(t, d.Home)

	must(t, d.Reconcile(ctx))
	r, err := s.GetCrew(ctx, "yardmaster")
	if err != nil || r.Live() || f.n != 0 || r.Failures != 0 || r.RetryAfter != nil {
		t.Fatalf("crew member while paused: %+v starts %d, %v; want no start and no failure", r, f.n, err)
	}
	must(t, os.Remove(config.At(d.Home).UpgradeGate()))
	must(t, d.Reconcile(ctx))
	if r, _ := s.GetCrew(ctx, "yardmaster"); !r.Live() || f.n != 1 {
		t.Fatalf("crew member once lifted: %+v starts %d, want it started", r, f.n)
	}
}

// A live crew member is left running during the upgrade gate, even when it
// is disabled or has a restart pending. The deferred stop runs once the
// gate lifts.
func TestGateDoesNotStopLiveCrew(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		change func(*testing.T, context.Context, store.API) error
	}{
		{
			name: "disabled",
			change: func(t *testing.T, ctx context.Context, s store.API) error {
				return s.SetCrewEnabled(ctx, "yardmaster", false, "", "me")
			},
		},
		{
			name: "restart requested",
			change: func(t *testing.T, ctx context.Context, s store.API) error {
				return s.RequestRestartFor(ctx, "yardmaster", "", "requested by me", "", "me")
			},
		},
		{
			name: "handoff",
			change: func(t *testing.T, ctx context.Context, s store.API) error {
				_, err := s.Journal(ctx, "yardmaster", store.NoteHandoff, "Next turn", agentOf(t, s))
				return err
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, f, d := crewSetup(t, store.CrewMember{})
			ctx := context.Background()
			must(t, d.Reconcile(ctx))
			if err := test.change(t, ctx, s); err != nil {
				t.Fatal(err)
			}
			d.Home = t.TempDir()
			liveGate(t, d.Home)
			d.Compute = compute.New(t.TempDir(), nil)
			_, err := d.Compute.EnterStandby(ctx, "battery")
			must(t, err)

			must(t, d.Reconcile(ctx))
			r, err := s.GetCrew(ctx, "yardmaster")
			if err != nil || !r.Live() || f.stops != 0 {
				t.Fatalf("crew member during gate: %+v stops %d, %v; want it still live and not stopped", r, f.stops, err)
			}

			must(t, os.Remove(config.At(d.Home).UpgradeGate()))
			must(t, d.Reconcile(ctx))
			r, err = s.GetCrew(ctx, "yardmaster")
			must(t, err)
			if r.Live() || f.stops != 1 || f.n != 1 {
				t.Fatalf("standby after gate lifted: live %v, stops %d, starts %d", r.Live(), f.stops, f.n)
			}
			must(t, d.Compute.Resume(ctx))
			must(t, d.Reconcile(ctx))
			if (r.Enabled && f.n != 2) || (!r.Enabled && f.n != 1) {
				t.Fatalf("after resume: enabled %v, starts %d", r.Enabled, f.n)
			}
		})
	}
}

// A gate naming a dead process is removed and dispatch resumes.
func TestGateNamingADeadProcessIsRemoved(t *testing.T) {
	t.Parallel()
	s, f, d := setup(t)
	ctx := context.Background()
	must(t, s.PutGroup(ctx, store.Group{Name: "g", Runner: "fake"}, "me"))
	_, _ = s.AddRoute(ctx, store.Route{Stage: "new", Group: "g"}, "me")
	b, _ := s.CreateBead(ctx, store.NewBead{Title: "x"}, "me")
	d.Home = t.TempDir()
	// A pid that ran and was reaped: dead whatever the OS reports.
	reaped := exec.Command("true")
	must(t, reaped.Run())
	must(t, config.WriteUpgradeGate(d.Home, config.UpgradeGate{PID: reaped.Process.Pid}))

	must(t, d.Reconcile(ctx))
	if _, err := os.Stat(config.At(d.Home).UpgradeGate()); !os.IsNotExist(err) {
		t.Fatalf("the dead gate is still there: %v", err)
	}
	if got := f.starts(); len(got) != 1 || got[0] != b.ID {
		t.Fatalf("starts = %v, want %s dispatched", got, b.ID)
	}
}

// A gate that is unreadable names no process to wait on: it is removed
// and dispatch resumes.
func TestUnreadableGateIsRemoved(t *testing.T) {
	t.Parallel()
	s, f, d := setup(t)
	ctx := context.Background()
	must(t, s.PutGroup(ctx, store.Group{Name: "g", Runner: "fake"}, "me"))
	_, _ = s.AddRoute(ctx, store.Route{Stage: "new", Group: "g"}, "me")
	b, _ := s.CreateBead(ctx, store.NewBead{Title: "x"}, "me")
	d.Home = t.TempDir()
	must(t, os.WriteFile(config.At(d.Home).UpgradeGate(), []byte("not json"), 0o600))

	must(t, d.Reconcile(ctx))
	if _, err := os.Stat(config.At(d.Home).UpgradeGate()); !os.IsNotExist(err) {
		t.Fatalf("the unreadable gate is still there: %v", err)
	}
	if got := f.starts(); len(got) != 1 || got[0] != b.ID {
		t.Fatalf("starts = %v, want %s dispatched", got, b.ID)
	}
}

// Enter standby inside the first claim, before a session is visible.
type standbyAtClaim struct {
	store.API
	pool *compute.Pool
	busy bool
}

func (s *standbyAtClaim) Claim(ctx context.Context, bead, group, stage, actor string, via ...store.Routed) (*store.Session, error) {
	if _, err := s.pool.EnterStandby(ctx, "battery"); err != nil {
		return nil, err
	}
	var err error
	if s.busy, err = s.pool.IntakeBusy(); err != nil {
		return nil, err
	}
	return s.API.Claim(ctx, bead, group, stage, actor, via...)
}

func TestStandbyAcrossPassesAndRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, f, d := setup(t)
	home := t.TempDir()
	d.Home = t.TempDir()
	d.Compute = compute.New(home, nil).ForYard(d.Home)
	must(t, s.PutGroup(ctx, store.Group{Name: "g", Runner: "fake", Limit: 2}, "me"))
	_, err := s.AddRoute(ctx, store.Route{Stage: "new", Group: "g"}, "me")
	must(t, err)
	first, err := s.CreateBead(ctx, store.NewBead{Title: "live", Priority: 1}, "me")
	must(t, err)
	next, err := s.CreateBead(ctx, store.NewBead{Title: "waiting", Priority: 2}, "me")
	must(t, err)
	claim := &standbyAtClaim{API: s, pool: d.Compute}
	d.Store = claim
	must(t, d.Reconcile(ctx))
	if !claim.busy || len(f.starts()) != 1 {
		t.Fatalf("drain saw claim = %t, starts = %v", claim.busy, f.starts())
	}
	other := compute.New(home, nil).ForYard(t.TempDir())
	if busy, err := other.IntakeBusy(); err != nil || busy || !other.Standby() {
		t.Fatalf("other yard: intake busy = %t, err = %v", busy, err)
	}
	must(t, s.PutGroup(ctx, store.Group{Name: "paused", Runner: "fake"}, "me"))
	zero := 0
	_, err = s.SetGroup(ctx, "paused", store.GroupEdit{Limit: &zero}, "me")
	must(t, err)
	must(t, d.Reconcile(ctx))
	if len(f.stopped) != 0 {
		t.Fatalf("stopped in standby: %v", f.stopped)
	}
	restarted := &dispatch.Dispatcher{Store: s, Home: d.Home, Runners: d.Runners,
		Compute: compute.New(home, nil).ForYard(d.Home), Interval: 50 * time.Millisecond}
	stop := runDaemon(t, restarted)
	defer stop()
	wakePass(t, restarted, s)
	live, err := s.Sessions(ctx, false)
	must(t, err)
	if len(live) != 1 || live[0].Bead != first.ID || live[0].State != "running" {
		t.Fatalf("sessions after restart: %+v", live)
	}
	// No store write wakes the daemon on resume.
	must(t, other.Resume(ctx))
	waitSessionState(t, s, next.ID, "running")
	if got := f.starts(); len(got) != 2 || got[1] != next.ID {
		t.Fatalf("starts after resume: %v", got)
	}
	g, err := s.GetGroup(ctx, "paused")
	must(t, err)
	if g.Limit != 0 {
		t.Fatal("resume cleared a group pause")
	}
}

func TestStandbyPausesCrew(t *testing.T) {
	t.Parallel()
	_, f, d := crewSetup(t, store.CrewMember{})
	d.Compute = compute.New(t.TempDir(), nil)
	_, err := d.Compute.EnterStandby(t.Context(), "busy")
	must(t, err)
	must(t, d.Reconcile(t.Context()))
	if f.n != 0 {
		t.Fatal("crew started in standby")
	}
	must(t, d.Compute.Resume(t.Context()))
	must(t, d.Reconcile(t.Context()))
	if f.n != 1 {
		t.Fatal("crew did not start after resume")
	}
}

// Enter standby while the start worker refreshes the crew definition.
type standbyOnCrewRead struct {
	store.API
	pool *compute.Pool
}

func (s standbyOnCrewRead) GetCrew(ctx context.Context, name string) (*store.CrewMember, error) {
	member, err := s.API.GetCrew(ctx, name)
	if err == nil {
		_, err = s.pool.EnterStandby(ctx, "busy")
	}
	return member, err
}

func TestStandbyDuringCrewStart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, f, d := crewSetup(t, store.CrewMember{})
	d.Compute = compute.New(t.TempDir(), nil).ForYard(t.TempDir())
	d.Store = standbyOnCrewRead{s, d.Compute}
	must(t, d.Reconcile(ctx))
	r, err := s.GetCrew(ctx, "yardmaster")
	must(t, err)
	if !d.Compute.Standby() || f.n != 0 || r.Live() || r.Starting != nil || r.Failures != 0 || r.RetryAfter != nil {
		t.Fatalf("standby %v, starts %d, crew %+v", d.Compute.Standby(), f.n, r)
	}
	d.Store = s
	must(t, d.Compute.Resume(ctx))
	must(t, d.Reconcile(ctx))
	if f.n != 1 {
		t.Fatalf("starts after resume %d, want 1", f.n)
	}
}
