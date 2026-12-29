package dispatch

import (
	"cmp"
	"context"
	"sync"

	"yardr.dev/yardr/internal/limits"
	"yardr.dev/yardr/internal/store"
)

// A harness whose login is lost stops on it (session_harness_error with the
// reason not_logged_in), and ProviderStatus lists that login of its kind as
// signed out until a login_led says it is logged in again. A login the yard
// leads logs the step logged_in when it is made (harnesslogin.go). One made by
// hand, in another terminal, followed by `yardr bead release` or `yardr crew
// restart` (the way the error's hint names first) leaves nothing of its own
// behind but a session on the login that works again. So the dispatcher keeps
// the logins a harness stopped on since they were last made, and the first
// session on such a login it sees working logs the step logged_in_elsewhere,
// which ProviderStatus counts as it counts logged_in.
//
// Each of these events says which login it is of (withLogin), so that one
// person's login that ends turns no other's red, and one that is made clears no
// other's.

// signedOutLogin is a login of a harness kind, by the word events tell it by.
type signedOutLogin struct{ kind, login string }

// loginOf is l as a login of kind. One that cannot be told counts as the
// machine's, as an event that names none does (store.EventLogin).
func loginOf(kind string, l limits.Login) signedOutLogin {
	return signedOutLogin{kind, cmp.Or(l.Scope(), store.LoginAmbient)}
}

// withLogin is data, of an event on a harness's login, saying that the login is
// l, where it can be told which that is.
func withLogin(data map[string]any, l limits.Login) map[string]any {
	if login := l.Scope(); login != "" {
		data["login"] = login
	}
	return data
}

// signedOutKinds are those logins, in memory. A daemon that starts again takes
// up the ones the events still list, so the first session seen working on one
// ends its listing after a restart just as it does within a running daemon.
//
// Crew sessions are kept side by side, each on a clone of the dispatcher
// (workerClone), so the set has a lock of its own, and a clone reaches the
// pass's set through host (signedOutSet).
type signedOutKinds struct {
	mu     sync.Mutex
	logins map[signedOutLogin]bool
}

// seedSignedOut restores the set from the event log once when a dispatcher
// starts. An error leaves the set empty, as it starts today.
func (d *Dispatcher) seedSignedOut(ctx context.Context) {
	d.defaults()
	rows, err := d.Store.SignedOutKinds(ctx, 500)
	if err != nil {
		d.Log.Warn("signed-out kinds", "err", err)
		return
	}
	for _, row := range rows {
		d.signedOutSet().add(signedOutLogin{row.Kind, row.Login})
	}
}

// add notes that a harness stopped on the login l.
func (s *signedOutKinds) add(l signedOutLogin) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.logins == nil {
		s.logins = map[signedOutLogin]bool{}
	}
	s.logins[l] = true
}

// take takes l off the set and reports whether it was on it, so that of any
// number of sessions seen working together one is told so.
func (s *signedOutKinds) take(l signedOutLogin) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	was := s.logins[l]
	delete(s.logins, l)
	return was
}

// has reports whether a login of kind is on the set.
func (s *signedOutKinds) has(kind string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for l := range s.logins {
		if l.kind == kind {
			return true
		}
	}
	return false
}

// signedOutSet is the pass's set of signed-out logins, where a crew worker's
// clone reaches it through host, as it reaches the limits cache.
func (d *Dispatcher) signedOutSet() *signedOutKinds {
	if d.host != nil {
		return &d.host.signedOut
	}
	return &d.signedOut
}

// noteSignedOut notes l, a login of kind, as signed out where a
// session_harness_error of reason was just logged for it, when the reason is
// its login.
func (d *Dispatcher) noteSignedOut(kind, reason string, l limits.Login) {
	if reason == ReasonNotLoggedIn {
		d.signedOutSet().add(loginOf(kind, l))
	}
}

// kindLoggedIn is what the yard does of its own where the login l led is made:
// the harness's onboarding is marked done, and the login is signed out no more,
// as the step logged_in of the login_led that follows says. It answers the
// login: the machine's, or for a key the one that a session with no env file of
// its own has on the operator's key file, where the key went.
func (d *Dispatcher) kindLoggedIn(ctx context.Context, l *harnessLead) limits.Login {
	d.markOnboarded(ctx, l.kind)
	login := limits.Login{Way: store.LoginByProgram}
	if l.step == leadKey {
		var err error
		if login, err = limits.ReadLogin(d.Home, l.kind, d.operatorName(ctx), ""); err != nil {
			d.Log.Warn("read the login of a key just given", "kind", l.kind, "err", err)
		}
	}
	d.signedOutSet().take(loginOf(l.kind, login))
	return login
}

// loggedInElsewhere logs, on journal, the first time a session of kind is
// seen working after a harness stopped on its login and no login the yard
// led has been made since: it was logged in outside the yard. login reads the
// session's login, which is asked only while a login of kind is signed out,
// since it reads files and every pass comes here for every working session.
// data names the session. A login is told once, however many sessions are seen
// working, and again only after a harness stops on it again.
func (d *Dispatcher) loggedInElsewhere(ctx context.Context, journal, kind string, login func() readLogin, data map[string]any) {
	if !d.signedOutSet().has(kind) {
		return
	}
	l := login()
	if l.err != nil {
		return // it works, on a login that is not known: that clears none
	}
	of := loginOf(kind, l.Login)
	if !d.signedOutSet().take(of) {
		return
	}
	data["kind"], data["step"] = kind, "logged_in_elsewhere"
	data["reason"] = kind + " works again: it was logged in outside the yard"
	if err := d.Store.LogDispatch(ctx, journal, "login_led", actor, withLogin(data, l.Login)); err != nil {
		// Kept, so that a session seen working on a later pass says it.
		d.signedOutSet().add(of)
		d.Log.Warn("login_led event", "kind", kind, "err", err)
		return
	}
	d.Log.Info("a harness works again after a login made outside the yard", "kind", kind, "login", of.login)
}

// crewLoggedInElsewhere is loggedInElsewhere for the crew member's session s.
func (d *Dispatcher) crewLoggedInElsewhere(ctx context.Context, s *memberSession) {
	kind := harnessKind(s.member.Config)
	d.loggedInElsewhere(ctx, s.member.Journal, kind, func() readLogin { return d.crewLogin(ctx, s, kind) }, s.who(map[string]any{}))
}
