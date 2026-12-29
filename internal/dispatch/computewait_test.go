package dispatch_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"yardr.dev/yardr/internal/compute"
	"yardr.dev/yardr/internal/dispatch"
	"yardr.dev/yardr/internal/store"
)

// queueTicket writes a ticket into the pool at home under the name compute
// gives it, held where it has a grant and else in line, and keeps its lock as
// the command that asked would until drop.
func queueTicket(t *testing.T, home string, tk compute.Ticket) (drop func()) {
	t.Helper()
	sub, name := "waiting", fmt.Sprintf("1-2-%020d-%s", tk.Asked, tk.ID)
	if tk.Granted != 0 {
		sub, name = "held", fmt.Sprintf("%020d-%s", tk.Granted, tk.ID)
	}
	path := filepath.Join(home, ".yardr", "compute", sub, name)
	must(t, os.MkdirAll(filepath.Dir(path), 0700))
	f, err := os.Create(path)
	must(t, err)
	t.Cleanup(func() { f.Close() })
	must(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX))
	must(t, json.NewEncoder(f).Encode(tk))
	return func() { must(t, os.Remove(path)) }
}

// A line of `yardr compute` that nothing has moved for half an hour is told on
// the bead of the waiter first in it, once for each ticket, with who holds the
// tickets, and only where that waiter is a session of this yard. A viewer who
// is not the operator is not told the holders, whose beads they may not see.
func TestComputeStood(t *testing.T) {
	t.Parallel()
	s, f, d := setup(t)
	ctx := t.Context()
	at := time.Now()
	now := at
	dispatch.SetClock(d, func() time.Time { return now })
	must(t, s.PutGroup(ctx, store.Group{Name: "g", Runner: "fake", Limit: 2}, "me"))
	_, err := s.AddRoute(ctx, store.Route{Stage: "new", Group: "g"}, "me")
	must(t, err)
	b, err := s.CreateBead(ctx, store.NewBead{Title: "waits"}, "me")
	must(t, err)
	must(t, d.Reconcile(ctx))
	got, err := s.GetBead(ctx, b.ID)
	must(t, err)
	session := *got.Session

	home := t.TempDir()
	d.Compute = compute.New(home, nil).ForYard(t.TempDir())
	ticket := func(id, bead, session string, weight int, asked time.Time, granted ...time.Time) func() {
		tk := compute.Ticket{ID: id, Asked: asked.UnixNano(),
			Request: compute.Request{Bead: bead, Session: session, Weight: weight}}
		for _, g := range granted {
			tk.Granted = g.UnixNano()
		}
		return queueTicket(t, home, tk)
	}
	ticket("held1", "other-a1", "s1", 1, at.Add(-time.Hour), at.Add(-10*time.Minute))
	ticket("held2", "", "", 1, at.Add(-time.Hour), at)
	first := ticket("first", b.ID, session, 2, at)
	second := ticket("second", b.ID, session, 1, at.Add(1))
	ticket("third", "far-a1", "elsewhere", 1, at.Add(2))

	pass := func(after time.Duration, want int) []store.Event {
		t.Helper()
		now = at.Add(after)
		must(t, d.Reconcile(ctx))
		told := eventKinds(t, s, b.ID, "compute_stood")
		if len(told) != want {
			t.Fatalf("after %s: %d compute_stood events, want %d: %v", after, len(told), want, told)
		}
		return told
	}
	pass(29*time.Minute, 0)
	told := pass(30*time.Minute, 1)
	data, err := json.Marshal(told[0].Data)
	must(t, err)
	want := fmt.Sprintf(`{"held":[{"bead":"other-a1","minutes":40,"weight":1},{"bead":"","minutes":30,"weight":1}],`+
		`"session":%q,"stage":"new","waited":"30m0s","weight":2}`, session)
	if string(data) != want {
		t.Fatalf("compute_stood = %s, want %s", data, want)
	}
	seen, _ := store.EventFor("sam", false, told[0])
	data, err = json.Marshal(seen.Data)
	must(t, err)
	if strings.Contains(string(data), "other-a1") || seen.Data["held"] != nil || seen.Data["session"] != session {
		t.Fatalf("a viewer who is not the operator is told %s", data)
	}

	pass(31*time.Minute, 1)                // the same ticket
	first()                                // gives up its place
	pass(31*time.Minute+30*time.Second, 1) // the line is read once a minute
	if told = pass(32*time.Minute, 2); told[1].Data["weight"] != float64(1) {
		t.Fatalf("the next ticket = %v", told[1].Data)
	}
	second()
	pass(33*time.Minute, 2) // the first in line is no session of this yard

	// A line that cannot be read stops nothing in the pass.
	d.Compute = compute.New("", nil).ForYard(t.TempDir())
	next, err := s.CreateBead(ctx, store.NewBead{Title: "next"}, "me")
	must(t, err)
	pass(34*time.Minute, 2)
	if !slices.Contains(f.starts(), next.ID) {
		t.Fatalf("starts = %v, want %s", f.starts(), next.ID)
	}
}
