package dispatch

import (
	"context"
	"slices"
	"time"

	"yardr.dev/yardr/internal/store"
)

// computeStands is how long nothing may move the line of `yardr compute`
// before the yard says so. One heavy command rarely runs that long, and a
// notice too many costs a look at `yardr compute list`.
const computeStands = 30 * time.Minute

// computeStood logs compute_stood on the bead of the waiter first in the
// compute line, once for each ticket, when the line has stood for
// computeStands and the waiter is one of sessions. It names the holders: the
// queue cannot tell a hung command from a long one, and their owners can.
func (d *Dispatcher) computeStood(ctx context.Context, sessions []store.Session) {
	now := d.now()
	if d.Compute == nil || now.Sub(d.computeAsked) < time.Minute {
		return
	}
	d.computeAsked = now
	// A paused ticket owner must not hold up the whole pass.
	read, cancel := context.WithTimeout(ctx, time.Second)
	line, err := d.Compute.Standing(read, now)
	cancel()
	if err != nil {
		d.Log.Warn("read compute line", "err", err)
		return
	}
	if line.For < computeStands || line.First.ID == d.computeTold {
		return
	}
	i := slices.IndexFunc(sessions, func(s store.Session) bool { return s.ID == line.First.Session })
	if i < 0 {
		return // a person's own command, or another yard's, whose server tells it
	}
	s := sessions[i]
	held := make([]map[string]any, len(line.Held))
	for j, t := range line.Held {
		held[j] = map[string]any{"bead": t.Bead, "weight": t.Weight,
			"minutes": int(now.Sub(time.Unix(0, t.Granted)) / time.Minute)}
	}
	waited := round(now.Sub(time.Unix(0, line.First.Asked))).String()
	d.Log.Warn("compute line stood still", "session", s.ID, "bead", s.Bead, "waited", waited)
	err = d.Store.LogDispatch(ctx, s.Bead, "compute_stood", actor, map[string]any{
		"session": s.ID, "stage": s.Stage, "waited": waited, "weight": line.First.Weight, "held": held})
	if err != nil {
		d.Log.Warn("compute_stood event", "session", s.ID, "err", err)
		return
	}
	d.computeTold = line.First.ID
}
