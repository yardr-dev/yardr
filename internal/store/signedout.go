package store

import (
	"cmp"
	"context"
	"slices"
	"time"
)

// SignedOut is a login of a harness kind whose latest sign-in error is still
// open.
type SignedOut struct {
	Kind  string
	Login string // LoginAmbient, or the digest limits tells it by
	At    time.Time
	Crew  string
	Group string
}

// LoginAmbient is the word for the login a harness has on the yard's machine.
const LoginAmbient = "ambient"

// EventLogin is the login that e, a session_harness_error or a login_led,
// is of: the machine's where it names none.
func EventLogin(e Event) string {
	login, _ := e.Data["login"].(string)
	return cmp.Or(login, LoginAmbient)
}

// SignedOutKinds reads the latest limit events of each kind and applies the
// one rule for a login of a harness kind to be signed out: its latest
// not_logged_in error is later than its latest logged-in-led or
// logged-in-elsewhere event. Both event kinds keep 500 newest events; login_led
// is rare by itself, while session_harness_error can repeat, so an older
// sign-in error cannot leave 500 newer login_led events ahead of fewer than 500
// errors in practice.
func (s *Store) SignedOutKinds(ctx context.Context, limit int) ([]SignedOut, error) {
	errs, err := s.EventsOfKind(ctx, "session_harness_error", limit)
	if err != nil {
		return nil, err
	}
	leds, err := s.EventsOfKind(ctx, "login_led", limit)
	if err != nil {
		return nil, err
	}
	type key struct{ kind, login string }
	loggedIn := map[key]uint64{}
	for _, e := range leds {
		step, _ := e.Data["step"].(string)
		kind, _ := e.Data["kind"].(string)
		if kind != "" && (step == "logged_in" || step == "logged_in_elsewhere") {
			loggedIn[key{kind, EventLogin(e)}] = e.Seq
		}
	}
	lost := map[key]Event{}
	for _, e := range errs {
		kind, _ := e.Data["kind"].(string)
		reason, _ := e.Data["reason"].(string)
		if kind != "" && reason == ReasonNotLoggedIn {
			lost[key{kind, EventLogin(e)}] = e
		}
	}
	out := []SignedOut{}
	for k, e := range lost {
		if e.Seq > loggedIn[k] {
			crew, _ := e.Data["crew"].(string)
			group, _ := e.Data["group"].(string)
			out = append(out, SignedOut{Kind: k.kind, Login: k.login, At: e.At, Crew: crew, Group: group})
		}
	}
	slices.SortFunc(out, func(a, b SignedOut) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Login, b.Login))
	})
	return out, nil
}
