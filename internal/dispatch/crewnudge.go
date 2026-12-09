package dispatch

import (
	"context"
	"errors"
	"time"

	"yardr.dev/yardr/internal/store"
)

// renudgeAfter is how long after the last nudge typed to a crew session
// what it was nudged about is told again, while that stands unread and the
// session sits idle.
//
// Found live (yardr-rx51): a yardmaster's pane got no nudge for half an hour
// while mail stood unread. A nudge is typed once and marked (Notified), so
// one that the agent did not act on (it came as a turn began, or its Enter
// was lost) was never said again until something newer landed, and the
// events that did land, with the session idle, were not newer than it.
//
// The interval runs from each typing and is kept while the agent works, so a
// session that answers every nudge and acks nothing is typed to once in this
// time, not at the end of each turn.
const renudgeAfter = 5 * time.Minute

// stallRetry is how long a nudge herdr saw stall waits before the pane is
// looked at again (settleStalledNudge): it stays unnotified meanwhile, and
// one the agent took unseen is not looked at on every pass.
const stallRetry = time.Minute

// nudgeStalled is a crew member's d.status after a nudge herdr saw stall.
const nudgeStalled = "nudge stalled"

// nudgeStalledHold reports whether the session of key is inside stallRetry of
// a nudge herdr saw stall, and wakes the dispatcher when it ends.
func (d *Dispatcher) nudgeStalledHold(key string) bool {
	at, ok := d.nudgeAt[key]
	if !ok || d.status[key] != nudgeStalled {
		return false
	}
	due := at.Add(stallRetry)
	if !d.now().Before(due) {
		return false
	}
	d.lookAt(due)
	return true
}

// stalledNudge is a nudge typed and not seen taken: its text, its kind and
// the newest unread it was about (the inbox's).
type stalledNudge struct {
	text string
	kind crewNudgeKind
	last uint64
}

// settleStalledNudge settles a nudge typed and not seen taken, once its
// window has passed, without typing its text again. Text still in the input
// is submitted with Enter when the pane still belongs to the agent and its
// screen is ready. A nudge no longer in the input is treated as taken. A
// runner or pane that cannot tell is let be the same way: the mail stays
// unread and is told again by the renudgeAfter interval.
//
// typed is true only when the nudge the caller is about to type (kind, and
// for the inbox the newest unread, last) is the one just settled. A stall of
// another kind, or of older mail, is cleared and the pass stopped: what the
// caller wanted to say is typed on the next one.
func (d *Dispatcher) settleStalledNudge(ctx context.Context, runner Runner, s *memberSession, kind crewNudgeKind, last uint64) (typed, stopPass bool, err error) {
	key := s.key()
	st := d.stalledNudge[key]
	handle := s.st.Handle
	sub, canSubmit := runner.(PromptSubmitter)
	paneCheck, canCheck := runner.(NudgePaneChecker)
	if canSubmit && canCheck && paneCheck.CheckNudgePane(ctx, handle) == nil {
		if inInput, err := sub.PromptTyped(ctx, handle, st.text); err == nil && inInput {
			if held, err := d.crewNudgeInput(ctx, runner, s); held || err != nil {
				d.lookAt(d.now().Add(stallRetry))
				return false, true, err
			}
			sendCtx := WithSendFence(ctx, func(fctx context.Context) error {
				// The screen may have changed since PromptTyped read it.
				if c := PaneCacheFrom(fctx); c != nil {
					c.Drop(crewHandleString(handle, "pane"))
				}
				if err := safetyScreenBlocked(fctx, runner, handle); err != nil {
					return err
				}
				return paneCheck.CheckNudgePane(fctx, handle)
			})
			if err := sub.SubmitPrompt(sendCtx, handle); errors.Is(err, ErrSendFenced) {
				d.lookAt(d.now().Add(stallRetry))
				return false, true, nil
			} else if err != nil {
				return false, true, err
			}
		}
	}
	delete(d.status, key)
	delete(d.stalledNudge, key)
	d.stampNudge(key, d.now())
	if st.kind == kind && st.last == last {
		return true, false, nil
	}
	return false, true, nil
}

// crewNudgeDue reports whether the inbox of s is due a nudge on this pass,
// page being its unread. Gates after it (crewNudgeHeld, login/dialog safety,
// pre_nudge_gate, or an unconfirmed reset prompt) may still hold the nudge.
func (d *Dispatcher) crewNudgeDue(s *memberSession, page *store.InboxPage) bool {
	if d.nudgeStalledHold(s.key()) {
		return false
	}
	if page.Last > s.st.Notified {
		return true
	}
	at, ok := d.nudgeAt[s.key()]
	if !ok {
		return true
	}
	if due := at.Add(renudgeAfter); d.now().Before(due) {
		d.lookAt(due)
		return false
	}
	return true
}

// stampNudge records that a nudge was typed to the session of key at at.
func (d *Dispatcher) stampNudge(key string, at time.Time) {
	if d.nudgeAt == nil {
		d.nudgeAt = map[string]time.Time{}
	}
	d.nudgeAt[key] = at
}

// crewInboxNudge types msg, the nudge about the inbox of s whose newest
// unread is page.Last, and records what it said.
func (d *Dispatcher) crewInboxNudge(ctx context.Context, runner Runner, s *memberSession, page *store.InboxPage, msg string) error {
	typed, _, err := d.crewGatedNudge(ctx, runner, s, crewNudgeInbox, page, msg)
	if err != nil || !typed {
		return err
	}
	d.crewHarnessLook(s)
	if page.Last <= s.st.Notified {
		return nil
	}
	return d.Store.MarkNotifiedFor(ctx, s.member.Name, s.user, page.Last)
}
