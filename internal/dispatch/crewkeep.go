package dispatch

import (
	"context"
	"maps"
	"slices"

	"yardr.dev/yardr/internal/store"
)

// How crew keeps its sessions beside the pass (see crew in crew.go):
// the work of one pass in member order, one worker's keep of one
// session on its per-session clone, and the memory the pass merges
// back as each worker leaves it.

// crewKeep is one session's work on one crew pass, in member order: the
// session to keep (keepSession, through starter), or, with stop set, a
// session the crew member no longer keeps, to stop for that reason.
type crewKeep struct {
	session memberSession
	runner  Runner // the one that has the session
	starter CrewRunner
	paused  bool
	stop    string
}

// crewOutcome is what one crew worker did with one session: the keep's
// error, the clone that keeps the session's memory and the start it asked
// for, and the runner asks it timed. The pass applies outcomes in member
// order (see crew): no worker writes what the pass keeps.
type crewOutcome struct {
	err   error
	clone *Dispatcher
	calls []callTime
}

// crewJobs is the pass's crew work, in member order: for each member its
// sessions to keep, then the sessions it no longer keeps, to stop.
func (d *Dispatcher) crewJobs(ctx context.Context, rs []store.CrewMember, paused bool) []crewKeep {
	// The line session runs where the operator is served; a conversation
	// session for each served user with its env set. The operator is never
	// marked, so the line asks unmarked.
	operator := d.operatorName(ctx)
	var jobs []crewKeep
	for _, r := range rs {
		starter, ok := d.Runners[r.Runner].(CrewRunner)
		if !ok {
			d.reportCrew(r.Name, "runner "+r.Runner+" cannot run crew members")
			continue
		}
		// What a runner this daemon does not have left running is not asked about
		// and not replaced: nobody could end it.
		keep := func(j crewKeep) {
			h := j.session.st.Handle
			if j.runner = d.runnerOf(r, h); j.runner == nil {
				d.reportCrew(r.Name, "its session is on the runner "+r.RunnerOf(h)+", which this daemon does not have")
				return
			}
			jobs = append(jobs, j)
		}
		var sessions []memberSession
		if r.Serves(operator, false) {
			sessions = append(sessions, newMemberSession(r, ""))
		}
		for _, user := range r.ConversationUsers() {
			sessions = append(sessions, newMemberSession(r, user))
		}
		for i := range sessions {
			keep(crewKeep{session: sessions[i], starter: starter, paused: paused})
		}
		if paused {
			continue
		}
		// Sessions the crew member no longer keeps stop: the line's where the
		// operator is not served, and a conversation the config no longer
		// declares. Its row lingers, unread by every slice.
		if !r.Serves(operator, false) && (r.Live() || len(r.Handle) > 0) {
			keep(crewKeep{session: newMemberSession(r, ""), stop: "the crew member no longer serves the operator"})
		}
		for _, user := range slices.Sorted(maps.Keys(r.Conversations)) {
			cs := r.Conversations[user]
			if !r.HasConversation(user) && (cs.Live() || len(cs.Handle) > 0) {
				keep(crewKeep{session: newMemberSession(r, user), stop: "the crew member no longer keeps a conversation session for " + user})
			}
		}
	}
	return jobs
}

// runnerOf is the runner that has the session of handle (store.RunnerOf).
func (d *Dispatcher) runnerOf(r store.CrewMember, handle map[string]any) Runner {
	return d.Runners[r.RunnerOf(handle)]
}

// keepCrewSession is one crew worker's keep of one session, timed as
// reap's workers are (see askLog): the session's whole keep chain runs
// here, in its own order, on a per-session clone (workerClone), and its
// memory, timed asks and asked-for start come back in the outcome for
// the pass to apply. The pane cache the pass put on ctx is shared as
// it stands: it guards its snapshots, and a worker still takes at most
// one of a pane.
func (d *Dispatcher) keepCrewSession(ctx context.Context, job crewKeep) (out crewOutcome) {
	ctx, log := withAskLog(ctx, d.now)
	defer func() { out.calls = log.calls }()
	s := job.session
	clone := d.workerClone(s.key())
	clone.crewStarts.inFlight = d.crewStarts.inFlight // read by the keep, written by no worker
	out.clone = clone
	if job.stop != "" {
		out.err = clone.stopCrew(ctx, job.runner, &s, job.stop)
	} else {
		out.err = clone.keepSession(ctx, job.runner, job.starter, &s, job.paused)
	}
	return out
}

func (d *Dispatcher) reportCrew(name, msg string) {
	if d.noted("crew member", name, msg) {
		return
	}
	d.Log.Warn("crew", "crew", name, "problem", msg)
}
