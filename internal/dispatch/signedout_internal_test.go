package dispatch

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"yardr.dev/yardr/internal/limits"
	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/internal/storetest"
)

// Crew sessions are kept side by side, so of the sessions on a signed-out
// login seen working together one is told so: the login comes off the set
// once, whoever takes it, and one that was never on it is told of to none.
func TestSignedOutKindIsTakenOnce(t *testing.T) {
	t.Parallel()
	var set signedOutKinds
	set.add(signedOutLogin{"claude", "ambient"})
	var told atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if set.take(signedOutLogin{"claude", "ambient"}) {
				told.Add(1)
			}
			if set.take(signedOutLogin{"claude", "env:ada"}) {
				told.Add(100)
			}
		}()
	}
	wg.Wait()
	if got := told.Load(); got != 1 {
		t.Errorf("sessions told of a login coming off the set: %d, want 1, all for the login that was on it", got)
	}
}

// A daemon that starts takes up the lost logins from the events, each for
// itself: a session that works on another login of the harness ends none, nor
// does one whose login is not known, and one that works on the lost login ends
// that one alone, once.
func TestLostLoginsAreTakenUpAgainByLogin(t *testing.T) {
	t.Parallel()
	ctx, s := context.Background(), storetest.New(t)
	own := func(dir string) limits.Login {
		return limits.Login{Way: store.LoginByEnvFile, Entries: []string{"CLAUDE_CONFIG_DIR=" + dir}}
	}
	ada, hal, machine := own("/logins/ada"), own("/logins/hal"), limits.Login{Way: store.LoginByProgram}
	for _, data := range []map[string]any{
		withLogin(map[string]any{"kind": "claude", "reason": ReasonNotLoggedIn}, ada),
		{"kind": "claude", "reason": ReasonNotLoggedIn}, // from before the events named a login
	} {
		if err := s.LogDispatch(ctx, "", "session_harness_error", actor, data); err != nil {
			t.Fatal(err)
		}
	}
	d := &Dispatcher{Store: s}
	d.seedSignedOut(ctx)
	for _, c := range []struct {
		what, kind string
		works      readLogin
		lost       string
	}{
		{"hal's works", "claude", readLogin{Login: hal}, "[ambient " + ada.Scope() + "]"},
		{"one that cannot be read works", "claude", readLogin{err: errors.New("no such file")}, "[ambient " + ada.Scope() + "]"},
		{"another harness works", "codex", readLogin{Login: ada}, "[ambient " + ada.Scope() + "]"},
		{"ada's works", "claude", readLogin{Login: ada}, "[ambient]"},
		{"ada's works on", "claude", readLogin{Login: ada}, "[ambient]"},
		{"the machine's works", "claude", readLogin{Login: machine}, "[]"},
	} {
		d.loggedInElsewhere(ctx, "", c.kind, func() readLogin { return c.works }, map[string]any{})
		rows, err := s.SignedOutKinds(ctx, 500)
		lost := []string{}
		for _, r := range rows {
			lost = append(lost, r.Login)
		}
		if err != nil || fmt.Sprint(lost) != c.lost {
			t.Errorf("%s: lost are %v, %v, want %s", c.what, lost, err, c.lost)
		}
	}
	if led, err := s.EventsOfKind(ctx, "login_led", 10); err != nil || len(led) != 2 {
		t.Errorf("login_led events = %v, %v, want one for each lost login", led, err)
	}
}
