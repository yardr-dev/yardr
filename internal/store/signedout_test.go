package store_test

import (
	"context"
	"fmt"
	"testing"

	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/internal/storetest"
)

func TestSignedOutKindsAfterRestarts(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	ctx := context.Background()

	must := func(kind, step, reason string) {
		t.Helper()
		data := map[string]any{"kind": "claude", "crew": "yardmaster"}
		if step != "" {
			data["step"] = step
		}
		if reason != "" {
			data["reason"] = reason
		}
		if err := s.LogDispatch(ctx, "", kind, "yard", data); err != nil {
			t.Fatal(err)
		}
	}

	must("login_led", "logged_in", "")
	must("session_harness_error", "", store.ReasonNotLoggedIn)
	rows, err := s.SignedOutKinds(ctx, 500)
	if err != nil || len(rows) != 1 || rows[0].Kind != "claude" || rows[0].Crew != "yardmaster" {
		t.Fatalf("signed out after an error: %+v, %v", rows, err)
	}

	must("login_led", "logged_in_elsewhere", "")
	rows, err = s.SignedOutKinds(ctx, 500)
	if err != nil || len(rows) != 0 {
		t.Fatalf("signed out after outside login: %+v, %v", rows, err)
	}

	// Each login of a kind is lost and made for itself, and an event that
	// names none is of the machine's.
	event := func(event, kind, login string) {
		t.Helper()
		data := map[string]any{"kind": kind, "step": "logged_in", "reason": store.ReasonNotLoggedIn}
		if login != "" {
			data["login"] = login
		}
		if err := s.LogDispatch(ctx, "", event, "yard", data); err != nil {
			t.Fatal(err)
		}
	}
	lostAre := func(what, want string) {
		t.Helper()
		rows, err := s.SignedOutKinds(ctx, 500)
		var got []string
		for _, r := range rows {
			got = append(got, r.Kind+" "+r.Login)
		}
		if err != nil || fmt.Sprint(got) != want {
			t.Errorf("%s: signed out are %v, %v, want %s", what, got, err, want)
		}
	}
	event("session_harness_error", "claude", "env:ada")
	lostAre("ada's login lost", "[claude env:ada]")
	event("login_led", "claude", "ambient")
	event("login_led", "claude", "")
	event("login_led", "claude", "env:hal")
	event("login_led", "codex", "env:ada")
	lostAre("every other login made", "[claude env:ada]")
	event("session_harness_error", "kimi", "")
	event("session_harness_error", "claude", "")
	lostAre("the machine's lost too", "[claude ambient claude env:ada kimi ambient]")
	event("login_led", "claude", "env:ada")
	lostAre("ada's made again", "[claude ambient kimi ambient]")
	event("login_led", "claude", "ambient")
	lostAre("the machine's, by its name", "[kimi ambient]")
}
