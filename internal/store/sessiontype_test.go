package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"testing"

	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/internal/storetest"
)

// typedAt is a Typist that says what it was handed and answers err, calling
// hold as a runner does before the first key at an agent's own input.
type typedAt struct {
	err   error
	holds bool
	got   []string
}

func (f *typedAt) Program(context.Context, map[string]any) (string, error) { return "1.2", f.err }

func (f *typedAt) Type(_ context.Context, h map[string]any, t store.Typing, crew bool, hold func() error) error {
	f.got = append(f.got, fmt.Sprintf("%v %v %v", h["pane"], crew, t.Keys))
	if f.holds {
		if err := hold(); err != nil {
			return err
		}
	}
	return f.err
}

// paneSends are the pane_send events of the yard, each as its actor and data.
func paneSends(t *testing.T, api store.API) (sends []string) {
	t.Helper()
	events, err := api.Events(context.Background(), "", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Kind == "pane_send" {
			data, _ := json.Marshal(e.Data)
			sends = append(sends, e.Actor+" "+string(data))
		}
	}
	return sends
}

// TypeSession hands the pane of the session it names to the runner, with
// whether it is a crew member's, and leaves one event for each call: who, by
// which device, which session and the kind, and nothing else. A call the runner
// refuses, one it fails and one for a session with no pane leave theirs too. A
// call without a kind, or with another word there, leaves its event with an empty kind and types nothing; one with no session
// cannot be recorded.
func TestTypeSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	api, st := storetest.NewOwned(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := api.AddUser(ctx, "ada", "me")
	must(err)
	must(api.SetSetting(ctx, store.OperatorSetting, "ada", "me"))
	must(api.PutGroup(ctx, store.Group{Name: "builders", Runner: "herdr", Limit: 4}, "me"))
	start := func(handle map[string]any) string {
		t.Helper()
		b, err := api.CreateBead(ctx, store.NewBead{Title: "Paint the shed"}, "me")
		must(err)
		sess, err := api.Claim(ctx, b.ID, "builders", "new", "me")
		must(err)
		must(api.MarkRunning(ctx, sess.ID, handle))
		return sess.ID
	}
	sess, bare := start(map[string]any{"agent": "paint", "pane": "p1"}), start(map[string]any{"pid": 4242})
	_, err = api.PutCrew(ctx, store.CrewMember{Name: "yardmaster", Runner: "herdr", Config: map[string]any{"env_for_ada": "/tmp/ada.env"}}, "ada")
	must(err)
	must(api.CrewStartedFor(ctx, "yardmaster", "", map[string]any{"pane": "p2"}))
	must(api.CrewStartedFor(ctx, "yardmaster", "ada", map[string]any{"agent": "yardmaster-ada", "pane": "p3"}))

	fake := &typedAt{}
	st.SetTypist(fake)
	word := []store.TypedKey{{Text: "hunter2"}}
	run := []store.TypedKey{{Key: "a1"}, {Key: "a2"}, {Key: "a3"}, {Key: "a4"}, {Key: "a5"}, {Key: "a6"}, {Key: "a7"}, {Key: "a8"}, {Key: "a9"}, {Key: "a10"}}
	stopped := &store.SessionTyped{Refused: "question_changed", Says: "it asks something else"}
	phone := store.WithVia(ctx, "ada", "phone")
	for _, c := range []struct {
		name, session, kind string
		ctx                 context.Context
		keys                []store.TypedKey
		err                 error
		event, handed       string // "" for none
		fails               bool
		direct              bool
	}{
		{"one letter called a sentence", sess, "sentence", ctx, []store.TypedKey{{Text: "a"}}, nil, `ada {"kind":"sentence","session":"` + sess + `"}`, "p1 false [{a }]", false, false},
		{"a run of keys called a key, from a device", "paint", "key", phone, run, nil, `ada {"kind":"key","session":"` + sess + `","via":"phone"}`, "p1 false " + fmt.Sprint(run), false, true},
		{"a crew member", "yardmaster", "key", ctx, word, nil, `ada {"crew":"yardmaster","kind":"key"}`, "p2 true [{hunter2 }]", false, false},
		{"a crew member's conversation", "yardmaster-ada", "key", ctx, word, nil, `ada {"crew":"yardmaster","kind":"key","user":"ada"}`, "p3 true [{hunter2 }]", false, false},
		{"a check that refuses", sess, "key", ctx, word, stopped, `ada {"kind":"key","session":"` + sess + `"}`, "p1 false [{hunter2 }]", false, false},
		{"a runner that fails", sess, "key", ctx, word, errors.New("herdr is gone"), `ada {"kind":"key","session":"` + sess + `"}`, "p1 false [{hunter2 }]", true, false},
		{"a session with no pane", bare, "key", ctx, word, nil, `ada {"kind":"key","session":"` + bare + `"}`, "", true, false},
		{"no kind", sess, "", ctx, word, nil, `ada {"kind":"","session":"` + sess + `"}`, "", true, false},
		{"another kind, kept out of the event", sess, "hunter2", ctx, word, nil, `ada {"kind":"","session":"` + sess + `"}`, "", true, false},
		{"no session", "nobody", "key", ctx, word, nil, "", "", true, false},
	} {
		before := len(paneSends(t, api))
		fake.err, fake.got = c.err, nil
		call := api
		if c.direct {
			// WithVia is set by the user listener and does not cross the socket.
			call = st
		}
		got, err := call.TypeSession(c.ctx, c.session, store.Typing{Kind: c.kind, Unlocked: true, Keys: c.keys})
		if (err != nil) != c.fails || err == nil && *got != (store.SessionTyped{Refused: map[bool]string{true: stopped.Refused}[c.err == stopped], Says: map[bool]string{true: stopped.Says}[c.err == stopped]}) {
			t.Errorf("%s: TypeSession = %+v, %v", c.name, got, err)
		}
		if err != nil && containsWord(err.Error()) {
			t.Errorf("%s: the refusal %q says what was typed", c.name, err)
		}
		if handed := fmt.Sprint(fake.got); c.handed == "" && len(fake.got) != 0 || c.handed != "" && handed != "["+c.handed+"]" {
			t.Errorf("%s: the runner was handed %s, want %q", c.name, handed, c.handed)
		}
		var event string
		if sends := paneSends(t, api)[before:]; len(sends) > 0 {
			event = fmt.Sprint(len(sends), " ", sends[0])
		}
		if want := map[bool]string{true: "", false: "1 " + c.event}[c.event == ""]; event != want {
			t.Errorf("%s: the event is %q, want %q", c.name, event, want)
		}
	}
	// A store no server owns has nothing to type with.
	st.SetTypist(nil)
	if _, err := api.TypeSession(ctx, sess, store.Typing{Kind: "key"}); err == nil {
		t.Error("TypeSession with no runner answers no error")
	}
}

func containsWord(s string) bool { return len(s) >= 7 && (s[:7] == "hunter2" || containsWord(s[1:])) }

// A person's first key at an agent's own input holds the yard's own typing off
// the session. No write of a handle changes the hold, however old the read it was
// made from: only a hold and a lift do, and the daemon's lift takes off the hold
// it looked at and no other. A session with a new pane is held no more.
func TestTypingHoldsTheYardsOwn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	api, st := storetest.NewOwned(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	st.SetTypist(&typedAt{holds: true})
	must(api.PutGroup(ctx, store.Group{Name: "builders", Runner: "herdr", Limit: 4}, "me"))
	b, err := api.CreateBead(ctx, store.NewBead{Title: "Paint the shed"}, "me")
	must(err)
	sess, err := api.Claim(ctx, b.ID, "builders", "new", "me")
	must(err)
	must(api.MarkRunning(ctx, sess.ID, map[string]any{"pane": "p1"}))
	_, err = api.PutCrew(ctx, store.CrewMember{Name: "yardmaster", Runner: "herdr"}, "me")
	must(err)
	must(api.CrewStartedFor(ctx, "yardmaster", "", map[string]any{"pane": "p2"}))
	for _, c := range []struct {
		session, pane string
		read          func() map[string]any
		write         func(map[string]any) error
	}{
		{sess.ID, "p1", func() map[string]any {
			s, err := api.GetSession(ctx, sess.ID)
			must(err)
			return s.Handle
		}, func(h map[string]any) error { return api.SetHandle(ctx, sess.ID, h) }},
		{"yardmaster", "p2", func() map[string]any {
			r, err := api.GetCrew(ctx, "yardmaster")
			must(err)
			return r.Session("").Handle
		}, func(h map[string]any) error { return api.SetCrewHandleFor(ctx, "yardmaster", "", h) }},
	} {
		var reads []map[string]any // every handle read so far, for a pass that writes it late
		read := func() map[string]any {
			reads = append(reads, c.read())
			return reads[len(reads)-1]
		}
		// late writes each of them back, and checks that hold is what stands.
		late := func(when string, hold any) {
			t.Helper()
			for i, h := range reads {
				h = maps.Clone(h)
				h["nudged_at"] = fmt.Sprint(when, i)
				must(c.write(h))
				if got := c.read(); got[store.NudgeStalled] != hold || got["nudged_at"] != h["nudged_at"] {
					t.Errorf("%s: %s, after a write of read %d the handle is %v, want the write and the hold %v", c.session, when, i, got, hold)
				}
			}
		}
		typed := func() string {
			t.Helper()
			_, err := api.TypeSession(ctx, c.session, store.Typing{Kind: "key"})
			must(err)
			hold, _ := read()[store.NudgeStalled].(string)
			if hold == "" {
				t.Fatalf("%s: a person typed and no hold stands", c.session)
			}
			return hold
		}
		clear := func() {
			t.Helper()
			if lifted, err := api.ClearNudgeHold(ctx, c.session); err != nil || !lifted {
				t.Fatalf("%s: ClearNudgeHold = %v, %v; want the hold lifted", c.session, lifted, err)
			}
			read()
		}
		lift := func(hold string, want bool) {
			t.Helper()
			if lifted, err := api.LiftNudges(ctx, c.session, "", hold); err != nil || lifted != want {
				t.Errorf("%s: LiftNudges(%q) = %v, %v; want %v", c.session, hold, lifted, err, want)
			}
		}

		read()
		lift("", false)
		first := typed()
		late("while the first hold stands", first)
		clear()
		late("after the first clear", nil)
		second := typed()
		late("while the second hold stands", second)
		lift(first, false)
		late("after a lift of the first hold", second)
		clear()
		late("after the second clear", nil)

		// The daemon's own hold and lift.
		if hold, err := api.HoldNudges(ctx, c.session, "", "p9"); err != nil || hold != "" {
			t.Errorf("%s: HoldNudges on another pane = %q, %v; want no hold", c.session, hold, err)
		}
		third, err := api.HoldNudges(ctx, c.session, "", c.pane)
		must(err)
		if again := typed(); third == "" || third == second || again != third {
			t.Errorf("%s: the daemon's hold is %q and then %q, want one of its own that typing leaves", c.session, third, again)
		}
		late("while the daemon's hold stands", third)
		lift(third, true)
		late("after the daemon's lift", nil)

		typed()
		moved := maps.Clone(read())
		moved["pane"] = "p9"
		must(c.write(moved))
		if h := c.read(); h[store.NudgeStalled] != nil {
			t.Errorf("%s: the hold went to a new pane: %v", c.session, h)
		}
	}
}
