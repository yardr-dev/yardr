package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"time"
)

// TypedKey is one thing to type: a run of text, or one key by its name.
type TypedKey struct {
	Text string `json:"text,omitempty"`
	Key  string `json:"key,omitempty"`
}

// Typing is what one call of TypeSession types, and what the window showed.
type Typing struct {
	Kind     string     `json:"kind"`     // "key" or "sentence", for the event: no check rests on it
	Unlocked bool       `json:"unlocked"` // the system's unlock was given when typing was turned on
	Program  string     `json:"program"`  // as the screen's stream names it
	Rows     []string   `json:"rows"`     // a mark of each row shown 0.4 s before the press
	Keys     []TypedKey `json:"keys"`
}

// SessionTyped is what TypeSession answers: nothing where all was typed, else the
// check that stopped it (a Typist's error); what came before it is typed.
type SessionTyped struct {
	Refused string `json:"refused,omitempty"`
	Says    string `json:"says,omitempty"`
}

func (t *SessionTyped) Error() string { return t.Says }

// Typist types into a pane through its runner, with every check of it, and names
// the program in front there, an error where nothing may be typed.
type Typist interface {
	Program(ctx context.Context, handle map[string]any) (string, error)
	Type(ctx context.Context, handle map[string]any, t Typing, crew bool, hold func() error) error
}

// SetTypist is SetInterrupter for TypeSession.
func (s *Store) SetTypist(t Typist) { s.typist = t }

// TypeSession types the keys of t into the pane of the running session session
// names. Each call leaves pane_send before any check, and pane_refused where the
// typing was stopped; no event, log or error has what was typed. One call at a
// time has a pane, so nothing of another comes between a sentence and its Enter.
func (s *Store) TypeSession(ctx context.Context, session string, t Typing) (*SessionTyped, error) {
	p, err := s.sessionPane(ctx, session)
	if err != nil {
		return nil, err
	}
	kind := map[string]string{"key": "key", "sentence": "sentence"}[t.Kind] // no other word of the caller's reaches an event, which agents read
	about := map[string]any{"session": p.id, "kind": kind}
	if p.crew != "" {
		about = sessionData(p.user, map[string]any{"crew": p.crew, "kind": kind})
	}
	// Each write gets a copy: delivering a bead-less event adds to its data.
	record := func(ctx context.Context, event string) error {
		return s.writeVia(ctx, func(w *wtx) error {
			operator, err := operatorIn(w.Tx)
			if err != nil {
				return err
			}
			return w.event("", event, cmp.Or(w.via.user, operator), maps.Clone(about))
		})
	}
	if err := record(ctx, "pane_send"); err != nil {
		return nil, fmt.Errorf("nothing was typed, since the call could not be recorded: %w", err)
	}
	if kind == "" {
		return nil, errors.New(`nothing was typed: kind is "key" or "sentence"`)
	}
	pane, _ := p.handle["pane"].(string)
	if !p.live || pane == "" || s.typist == nil {
		return nil, fmt.Errorf("%s has no running pane to type into", p.what)
	}
	defer s.typeTurns.lock(pane)()
	if err = ctx.Err(); err == nil { // the caller may have gone while it waited
		err = s.typist.Type(ctx, p.handle, t, p.crew != "", func() error {
			// The store's own call, so with no caller for daemonOnly to refuse.
			_, err := s.HoldNudges(context.Background(), cmp.Or(p.crew, p.id), p.user, pane)
			return err
		})
	}
	refused, ok := errors.AsType[*SessionTyped](err)
	if err != nil {
		// The word alone: herdr's words may hold what it was sent. The caller may be
		// gone, and a failed write is dropped, since the refusal matters more.
		about["refused"] = cmp.Or(refused, &SessionTyped{Refused: "failed"}).Refused
		_ = record(context.WithoutCancel(ctx), "pane_refused")
		if !ok {
			return nil, fmt.Errorf("%s: %w", p.what, err)
		}
	}
	return cmp.Or(refused, &SessionTyped{}), nil
}

// HoldNudges puts the hold NudgeStalled on a session that still has pane, unless
// one stands, and answers the hold there now: none where the pane is another.
// session is a bead session's id, or a crew member's name with the user of the
// conversation. The daemon's alone (daemonOnly), and with LiftNudges its one way
// to change a hold: a handle it writes says nothing of it (keepHold).
func (s *Store) HoldNudges(ctx context.Context, session, user, pane string) (hold string, err error) {
	if err := s.daemonOnly(ctx, "HoldNudges"); err != nil {
		return "", err
	}
	err = s.changeHold(session, user, func(_ *wtx, h map[string]any) error {
		if at, _ := h["pane"].(string); h == nil || at != pane {
			return nil
		}
		if h[NudgeStalled] == nil {
			h[NudgeStalled] = now().UTC().Format(time.RFC3339Nano) // no other hold's time: LiftNudges tells them apart by it
		}
		hold, _ = h[NudgeStalled].(string)
		return nil
	})
	return hold, err
}

// LiftNudges takes hold off a session, named as for HoldNudges, and says whether
// it stood: one put on since the daemon looked at the pane stays. The daemon's
// alone (daemonOnly); a person's lift is ClearNudgeHold.
func (s *Store) LiftNudges(ctx context.Context, session, user, hold string) (lifted bool, err error) {
	if err := s.daemonOnly(ctx, "LiftNudges"); err != nil {
		return false, err
	}
	err = s.changeHold(session, user, func(_ *wtx, h map[string]any) error {
		if lifted = h[NudgeStalled] == hold; lifted {
			delete(h, NudgeStalled)
		}
		return nil
	})
	return lifted, err
}

// changeHold runs fn, in one write, on the handle of a session named as for HoldNudges.
func (s *Store) changeHold(session, user string, fn func(*wtx, map[string]any) error) error {
	err := s.changeSession(session, func(w *wtx, st *Session) error { return fn(w, st.Handle) })
	if errors.Is(err, ErrNotFound) {
		return s.changeCrewSession(session, user, func(w *wtx, _ *CrewMember, st *CrewSession) error { return fn(w, st.Handle) })
	}
	return err
}

// keepHold is handle, which the daemon writes over was, with the hold of was in
// the same pane: the daemon may have read handle before that hold came or went.
func keepHold(was, handle map[string]any) map[string]any {
	out := map[string]any{}
	maps.Copy(out, handle)
	if out[NudgeStalled] = was[NudgeStalled]; out[NudgeStalled] == nil || was["pane"] != out["pane"] {
		delete(out, NudgeStalled)
	}
	return out
}
