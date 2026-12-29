package store

import (
	"os"
	"strings"
	"testing"

	"yardr.dev/yardr/internal/peer"
)

// The limit provider off remembers travels with the group: a redefinition
// by group add keeps it, as it keeps the group's subscriptions, and a limit
// set by hand (group set --limit) clears it. An off card filed before a
// group's limit moved is refused as stale, and nothing changes. A card is of a
// whole kind: it is refused where no group runs it, where its groups stand as
// asked and, for off and a logout, while a crew member runs it.
func TestRunAskProviderPausedLimit(t *testing.T) {
	t.Parallel()
	y, _ := runYard(t)
	pausedLimit := func(name string) (int, int) {
		t.Helper()
		g, err := y.GetGroup(y.ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		return g.Limit, g.PausedLimit
	}
	refused := func(want string, argv ...string) {
		t.Helper()
		if _, err := y.AddAsk(y.ctx, y.bead, listAsk("mckean", argv...), "mckean"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("a card for %q = %v, want it refused with %q", argv, err, want)
		}
	}
	refused("No group runs Codex: nothing to turn off", "provider", "off", "codex")
	refused("No group runs Codex: make one in Build", "provider", "on", "codex")
	codex := Group{Name: "codex-workers", Runner: "herdr", Config: map[string]any{"kind": "codex"}, Limit: 2}
	if err := y.PutGroup(y.ctx, codex, "mckean"); err != nil {
		t.Fatal(err)
	}
	refused("Codex is on already", "provider", "on", "codex")
	refused("Codex is on: pause its groups first", "harness", "logout", "codex")
	if _, err := y.PutCrew(y.ctx, CrewMember{Name: "porter", Runner: "herdr", Config: map[string]any{"kind": "codex"}}, "mckean"); err != nil {
		t.Fatal(err)
	}
	refused("Codex is run by crew porter: move them to another harness first", "provider", "off", "codex")
	refused("Codex is run by crew porter: move them to another harness first", "harness", "logout", "codex")
	if err := y.DeleteCrew(y.ctx, "porter", "", "mckean"); err != nil {
		t.Fatal(err)
	}
	stale := y.ask(t, listAsk("mckean", "provider", "off", "codex"), "mckean")
	if _, err := y.SetGroup(y.ctx, codex.Name, GroupEdit{Limit: new(3)}, "mckean"); err != nil {
		t.Fatal(err)
	}
	if _, err := y.ApproveAsk(y.ctx, y.bead, stale, "mckean", true, nil, 0); err == nil || !strings.Contains(err.Error(), "Codex stood otherwise: its groups or limits changed since") {
		t.Fatalf("approving an off card after a limit was set = %v, want it stale", err)
	}
	if limit, paused := pausedLimit(codex.Name); limit != 3 || paused != 0 {
		t.Fatalf("after a stale off the group is limit %d, paused limit %d", limit, paused)
	}

	seq := y.ask(t, listAsk("mckean", "provider", "off", "codex"), "mckean")
	if card := y.asked(t, seq); card.Ask.Run == nil || card.Ask.Run.Command() != "yardr provider off codex" || len(card.Ask.Weight) != 0 {
		t.Fatalf("off card = %+v, want provider off codex weighing nothing", card.Ask.Run)
	}
	if _, err := y.ApproveAsk(y.ctx, y.bead, seq, "mckean", true, nil, 0); err != nil {
		t.Fatal(err)
	}
	if limit, paused := pausedLimit(codex.Name); limit != 0 || paused != 3 {
		t.Fatalf("after off the group is limit %d, paused limit %d; want 0 and 3", limit, paused)
	}
	refused("Codex is off already", "provider", "off", "codex")
	codex.Limit = 0
	if err := y.PutGroup(y.ctx, codex, "mckean"); err != nil {
		t.Fatal(err)
	}
	if limit, paused := pausedLimit(codex.Name); limit != 0 || paused != 3 {
		t.Fatalf("redefined, the group is limit %d, paused limit %d; want 0 and 3 kept", limit, paused)
	}
	if _, err := y.SetGroup(y.ctx, codex.Name, GroupEdit{Limit: new(4)}, "mckean"); err != nil {
		t.Fatal(err)
	}
	if limit, paused := pausedLimit(codex.Name); limit != 4 || paused != 0 {
		t.Fatalf("after group set --limit 4 the group is limit %d, paused limit %d; want 4 and none", limit, paused)
	}
	// So does the limit a device saves (PutGroupSettings), read as the pause left it.
	if _, err := y.ApproveAsk(y.ctx, y.bead, y.ask(t, listAsk("mckean", "provider", "off", "codex"), "mckean"), "mckean", true, nil, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := y.PutGroupSettings(y.ctx, codex.Name, nil, nil, new(2), map[string]any{"limit": 0}, "mckean", false); err != nil {
		t.Fatal(err)
	}
	if limit, paused := pausedLimit(codex.Name); limit != 2 || paused != 0 {
		t.Fatalf("after a device saved limit 2 the group is limit %d, paused limit %d; want 2 and none", limit, paused)
	}
}

// ProviderTurn is the card's own write made at once: a step that is none of
// the three is refused, a sign-in is taken away by the operator alone, and a
// call from the pane of a crew member is that member's, whatever name it
// gives, so a pane that names the operator removes nothing, and the groups
// it pauses are recorded as the crew member's. Off and on turn the groups
// named and no other of their kinds, crew or none, and all of them or none.
func TestProviderTurn(t *testing.T) {
	t.Parallel()
	y, _ := runYard(t)
	if err := y.PutGroup(y.ctx, Group{Name: "codex-workers", Runner: "herdr", Config: map[string]any{"kind": "codex"}, Limit: 2}, "mckean"); err != nil {
		t.Fatal(err)
	}
	if _, err := y.ProviderTurn(y.ctx, "codex", "install", "mckean", nil); err == nil || !strings.Contains(err.Error(), `not "install"`) {
		t.Fatalf("ProviderTurn install = %v, want it refused as no step of a provider", err)
	}
	if _, err := y.ProviderTurn(y.ctx, "codex", "remove", "ada", nil); err == nil || !strings.Contains(err.Error(), "only the operator (mckean) may remove the sign-in of codex; this is ada") {
		t.Fatalf("ProviderTurn remove by ada = %v, want it the operator's", err)
	}
	me := os.Getpid()
	ps, err := peer.Describe(me)
	if err != nil {
		t.Skipf("this process cannot be described: %v", err)
	}
	if err := y.Store.CrewStartedFor(y.ctx, "yardmaster", "", map[string]any{"shell_pid": me, "shell_start": ps.Start}); err != nil {
		t.Fatal(err)
	}
	pane := WithCaller(y.ctx, me)
	if _, err := y.ProviderTurn(pane, "codex", "remove", "mckean", nil); err == nil || !strings.Contains(err.Error(), "only the operator (mckean) may remove the sign-in of codex; this is yardmaster") {
		t.Fatalf("ProviderTurn remove from the yardmaster's pane naming mckean = %v, want it refused as the yardmaster's", err)
	}
	if done, err := y.ProviderTurn(pane, "", "off", "mckean", []string{"codex-workers"}); err != nil || done != "group codex-workers: limit 2 -> 0" {
		t.Fatalf("ProviderTurn off from the yardmaster's pane = %q, %v", done, err)
	}
	if evs, err := y.EventsOfKind(y.ctx, "group_set", 1); err != nil || len(evs) != 1 || evs[0].Actor != "yardmaster" {
		t.Fatalf("the pause from the pane is recorded as %+v, %v, want a group_set by yardmaster", evs, err)
	}

	for _, g := range []Group{
		{Name: "codex-second", Runner: "herdr", Config: map[string]any{"kind": "codex"}, Limit: 3},
		{Name: "grok-workers", Runner: "herdr", Config: map[string]any{"kind": "grok"}, Limit: 4},
		{Name: "people", Runner: "manual", Limit: 5},
	} {
		if err := y.PutGroup(y.ctx, g, "mckean"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := y.PutCrew(y.ctx, CrewMember{Name: "porter", Runner: "herdr", Config: map[string]any{"kind": "grok"}}, "mckean"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		step  string
		names []string
		want  string // done, or the refusal
		// the limit and the paused limit of codex-workers, codex-second and grok-workers after it
		limits [3][2]int
	}{
		{"off", nil, "no group is named: name the groups to turn off", [3][2]int{{0, 2}, {3, 0}, {4, 0}}},
		{"on", []string{}, "no group is named: name the groups to turn on", [3][2]int{{0, 2}, {3, 0}, {4, 0}}},
		{"off", []string{"codex-second", "nosuch"}, "group nosuch: not found", [3][2]int{{0, 2}, {3, 0}, {4, 0}}},
		{"off", []string{"codex-second", ""}, "group : not found", [3][2]int{{0, 2}, {3, 0}, {4, 0}}},
		{"off", []string{"codex-second", "people"}, "group people starts no agents, so it is not turned off", [3][2]int{{0, 2}, {3, 0}, {4, 0}}},
		{"on", []string{"grok-workers", "codex-second"}, "on already: codex-second, grok-workers", [3][2]int{{0, 2}, {3, 0}, {4, 0}}},
		{"on", []string{"codex-workers", "codex-second"}, "group codex-workers: limit 0 -> 2", [3][2]int{{2, 0}, {3, 0}, {4, 0}}},
		{"off", []string{"grok-workers", "codex-workers", "grok-workers"}, "group codex-workers: limit 2 -> 0\ngroup grok-workers: limit 4 -> 0", [3][2]int{{0, 2}, {3, 0}, {0, 4}}},
		{"off", []string{"grok-workers"}, "off already: grok-workers", [3][2]int{{0, 2}, {3, 0}, {0, 4}}},
		{"on", []string{"grok-workers", "codex-workers"}, "group codex-workers: limit 0 -> 2\ngroup grok-workers: limit 0 -> 4", [3][2]int{{2, 0}, {3, 0}, {4, 0}}},
	} {
		got, err := y.ProviderTurn(y.ctx, "", c.step, "mckean", c.names)
		if err != nil {
			got = err.Error()
		}
		if got != c.want || (err == nil) != strings.HasPrefix(c.want, "group codex-workers: limit") {
			t.Errorf("ProviderTurn %s %q = %q (refused: %v), want %q", c.step, c.names, got, err != nil, c.want)
		}
		for i, name := range []string{"codex-workers", "codex-second", "grok-workers"} {
			if g, err := y.GetGroup(y.ctx, name); err != nil || [2]int{g.Limit, g.PausedLimit} != c.limits[i] {
				t.Errorf("after %s %q group %s is %+v, %v, want limit and paused limit %v", c.step, c.names, name, g, err, c.limits[i])
			}
		}
	}
}
