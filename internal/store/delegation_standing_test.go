package store_test

import (
	"context"
	"encoding/json"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/store"
)

// standingYard is newDelegationYard with the switch at step and pane the
// context of the yardmaster's own pane. Its calls go to the store itself: over
// the socket every call of the test process would be that pane's.
type standingYard struct {
	*delegationYard
	pane context.Context
}

func newStandingYard(t *testing.T, step string) *standingYard {
	t.Helper()
	y := &standingYard{delegationYard: newDelegationYard(t)}
	y.api = y.own
	y.step(t, step)
	y.pane = crewPane(t, y.own, y.ctx, "yardmaster")
	return y
}

func (y *standingYard) step(t *testing.T, step string) {
	t.Helper()
	if err := y.own.SetSetting(y.ctx, store.DelegationSetting, step, "jo"); err != nil {
		t.Fatal(err)
	}
}

// why is the yardmaster's pane with a run on this reason.
func (y *standingYard) why(reason string) context.Context {
	return store.WithDelegation(y.pane, store.DelegatedCall{Why: reason, Command: "yardr as typed"})
}

func (y *standingYard) group(ctx context.Context, name string, set map[string]any) error {
	_, err := y.own.SetGroup(ctx, name, store.GroupEdit{Set: set}, "yardmaster")
	return err
}

// put is a group the operator defines.
func (y *standingYard) put(t *testing.T, name, runner string, limit int, config map[string]any) {
	t.Helper()
	if err := y.own.PutGroup(y.ctx, store.Group{Name: name, Runner: runner, Limit: limit, Config: config}, "jo"); err != nil {
		t.Fatal(err)
	}
}

func (y *standingYard) route(t *testing.T, r store.Route) *store.Route {
	t.Helper()
	got, err := y.own.AddRoute(y.ctx, r, "jo")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (y *standingYard) records(t *testing.T) []store.Delegation {
	t.Helper()
	recs, err := y.own.Delegations(y.ctx, "jo", 0)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// refused runs run, which must be refused saying want and write nothing: no
// record, group, depot, setting or route differs after it.
func (y *standingYard) refused(t *testing.T, name, want string, run func() error) {
	t.Helper()
	stands := func() string {
		groups, err := y.own.Groups(y.ctx)
		depots, derr := y.own.Depots(y.ctx)
		settings, serr := y.own.Settings(y.ctx)
		routes, rerr := y.own.Routes(y.ctx)
		if err != nil || derr != nil || serr != nil || rerr != nil {
			t.Fatal(err, derr, serr, rerr)
		}
		b, err := json.Marshal([]any{groups, depots, settings, routes, len(y.records(t))})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	before := stands()
	if err := run(); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%s: err = %v, want %q", name, err, want)
	}
	if after := stands(); after != before {
		t.Errorf("%s: refused, and it wrote:\n%s\nwas\n%s", name, after, before)
	}
}

// presetArgs are the args of a kind's named permission preset.
func presetArgs(t *testing.T, kind, label string) []any {
	t.Helper()
	p, ok := agents.Preset(kind, label)
	if !ok {
		t.Fatalf("%s has no preset %s", kind, label)
	}
	var out []any
	for _, a := range p.Args {
		out = append(out, a)
	}
	return out
}

// Each command of the list runs from the yardmaster's pane on a reason at
// standing, and leaves a record that has the reason, what stood and the way
// back, and a line of the one mail of the next morning. Below standing, with no
// usable reason, with a mail beside it or from anyone else each is refused and
// writes nothing.
func standingRuns(t *testing.T) {
	t.Helper()
	const reason = "the builders wait on a cheaper model"
	y := newStandingYard(t, "standing")
	y.shedRepo(t)
	runs := []struct {
		name, of, back string
		run            func(ctx context.Context) error
	}{
		{"model", "group builders", "yardr group set builders 'model=sonnet'", func(ctx context.Context) error {
			return y.group(ctx, "builders", map[string]any{"model": "opus"})
		}},
		{"effort", "group builders", "yardr group set builders --unset effort", func(ctx context.Context) error {
			return y.group(ctx, "builders", map[string]any{"effort": "high"})
		}},
		{"asking preset", "group builders", "yardr group set builders --unset args", func(ctx context.Context) error {
			return y.group(ctx, "builders", map[string]any{"args": presetArgs(t, "claude", "accept edits")})
		}},
		{"kind and limit", "group spare", "yardr group set spare", func(ctx context.Context) error {
			limit := 2
			_, err := y.own.SetGroup(ctx, "spare", store.GroupEdit{Set: map[string]any{"kind": "claude"}, Limit: &limit}, "yardmaster")
			return err
		}},
		{"group add", "group helpers", "yardr group rm helpers", func(ctx context.Context) error {
			return y.own.PutGroup(ctx, store.Group{Name: "helpers", Runner: "herdr", Limit: 1, Config: map[string]any{"kind": "claude", "model": "opus"}}, "yardmaster")
		}},
		{"depot base", "depot shed", "yardr depot base shed origin/main", func(ctx context.Context) error {
			d, err := y.own.GetDepot(y.ctx, "shed")
			if err != nil {
				return err
			}
			d.Base = "main"
			return y.own.PutDepot(ctx, *d, "yardmaster")
		}},
		{"max_sessions", "setting max_sessions", "yardr settings set max_sessions ''", func(ctx context.Context) error {
			return y.own.SetSetting(ctx, store.MaxSessionsSetting, "1", "yardmaster")
		}},
	}
	for _, c := range runs {
		for _, step := range []string{"timed", "mail", "off"} {
			y.step(t, step)
			y.refused(t, c.name+" at "+step, "takes yardmaster_delegation at standing", func() error { return c.run(y.why(reason)) })
		}
		y.step(t, "standing")
		y.refused(t, c.name+" with no reason", "", func() error { return c.run(y.pane) })
		y.refused(t, c.name+" on a blank reason", "this one is blank", func() error { return c.run(y.why("  ")) })
		y.refused(t, c.name+" on two lines", "one line of plain text", func() error { return c.run(y.why("one\ntwo")) })
		y.refused(t, c.name+" on a long reason", "at most 300 bytes, not 301", func() error { return c.run(y.why(strings.Repeat("a", 301))) })
		y.refused(t, c.name+" on both", "not on both", func() error {
			return c.run(store.WithDelegation(y.pane, store.DelegatedCall{For: "jo", Mail: y.mail, Why: reason}))
		})
	}
	for _, c := range runs {
		if err := c.run(y.why(reason)); err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		rec := y.latestRecord(t)
		if rec.Of != c.of || rec.Why != reason || rec.Mail != 0 || rec.For != "jo" || rec.Command != "yardr as typed" || len(rec.Changes) == 0 || !strings.HasPrefix(rec.Back, c.back) {
			t.Errorf("%s: record %+v, want of %s for jo on the reason, taken back by %q", c.name, rec, c.of, c.back)
		}
		if telling := y.telling(t); telling != "" {
			t.Errorf("%s: mailed at once: %q", c.name, telling)
		}
	}
	if n := len(y.records(t)); n != len(runs) {
		t.Errorf("%d records of %d runs", n, len(runs))
	}
	y.toldInTheMorning(t, reason,
		"group builders: model sonnet → opus", "group builders: effort unset → high", "group builders: args",
		"group spare: --limit 1 → 2, kind codex → claude", "group helpers: new", "depot shed: base origin/main → main", "setting max_sessions: unset → 1")
}

// toldInTheMorning passes the yard's next 08:00, when jo is mailed these changes,
// each on reason and in the order of the records, and nothing sooner.
func (y *standingYard) toldInTheMorning(t *testing.T, reason string, changes ...string) {
	t.Helper()
	pass, err := y.own.FireTimers(y.ctx, time.Now().Add(-time.Hour))
	if err != nil || pass.Next == nil || pass.Next.Local().Format("15:04:05") != "08:00:00" {
		t.Fatalf("the pass before = %+v, %v, want one due at 08:00", pass, err)
	}
	due := *pass.Next
	for _, at := range []time.Time{due.Add(-time.Minute), due} {
		if telling := y.telling(t); telling != "" {
			t.Errorf("mailed before %s: %q", at, telling)
		}
		if _, err := y.own.FireTimers(y.ctx, at); err != nil {
			t.Fatal(err)
		}
	}
	want := "The yardmaster changed " + strconv.Itoa(len(changes)) + " things on its own since the last mail:\n"
	for i, c := range changes {
		want += "  " + strconv.Itoa(i+1) + "  " + c + "    " + reason + "\n"
	}
	if got := y.telling(t); got != want+"Each one whole, with its way back: yardr delegation show <number>" {
		t.Errorf("the morning's mail is\n%s\nwant\n%s", got, want)
	}
}

// A reason is the yardmaster's alone: the operator, a member and another crew
// member are refused one, whatever name the caller gives.
func standingIsTheYardmasters(t *testing.T) {
	t.Helper()
	y := newStandingYard(t, "standing")
	ctx := store.WithDelegation(y.ctx, store.DelegatedCall{Why: "because"})
	for _, who := range []string{"jo", "ada", "clerk"} {
		y.refused(t, who, "is the yardmaster's (yardmaster) alone; this is "+who, func() error {
			return y.own.PutGroup(ctx, store.Group{Name: "helpers", Runner: "herdr", Config: map[string]any{"kind": "claude"}}, who)
		})
		y.refused(t, who+" adds a route", "alone; this is "+who, func() error {
			_, err := y.own.AddRoute(ctx, store.Route{Stage: "new", Group: "builders"}, who)
			return err
		})
	}
	other := newStandingYard(t, "standing")
	pane := crewPane(t, other.own, other.ctx, "clerk")
	other.refused(t, "another pane under the yardmaster's name", "alone; this is clerk", func() error {
		return other.own.SetSetting(store.WithDelegation(pane, store.DelegatedCall{Why: "because"}), store.MaxSessionsSetting, "1", "yardmaster")
	})
}

// What a reason does not open is refused at standing, each by the store.
func standingRefusals(t *testing.T) {
	t.Helper()
	y := newStandingYard(t, "standing")
	y.shedRepo(t)
	y.put(t, "script", "exec", 1, map[string]any{"cmd": "make"})
	ctx := y.why("it seemed right")
	set := func(set map[string]any) func() error {
		return func() error { return y.group(ctx, "builders", set) }
	}
	setting := func(key, value string) func() error {
		return func() error { return y.own.SetSetting(ctx, key, value, "yardmaster") }
	}
	for name, c := range map[string]struct {
		run  func() error
		want string
	}{
		"dir":             {set(map[string]any{"dir": y.dir}), `unknown config key "dir"`},
		"worktrees":       {set(map[string]any{"worktrees": y.dir}), "and not its worktrees"},
		"prompt":          {set(map[string]any{"prompt": "/roles/b.md"}), "change prompt on group builders"},
		"cmd":             {set(map[string]any{"cmd": "make"}), "change cmd on group builders"},
		"env_file":        {set(map[string]any{"env_file": "/x.env"}), "change env_file on group builders"},
		"free args":       {set(map[string]any{"args": []any{"--yolo"}}), "never carries free args"},
		"skipping preset": {set(map[string]any{"args": []any{"--dangerously-skip-permissions"}}), "skips the agent's permission prompts"},
		"nice":            {set(map[string]any{"model": "opus", "nice": 5}), "and not its nice"},
		"an exec group": {func() error {
			return y.own.PutGroup(ctx, store.Group{Name: "merger", Runner: "exec", Limit: 1}, "yardmaster")
		}, "change runner on group merger"},
		"a script's effort": {func() error { return y.group(ctx, "script", map[string]any{"effort": "high"}) }, ""},
		"a base that is no twin": {func() error {
			d, err := y.own.GetDepot(y.ctx, "shed")
			if err != nil {
				t.Fatal(err)
			}
			d.Base = "yard/shed-1"
			return y.own.PutDepot(ctx, *d, "yardmaster")
		}, "shed"},
		"no sessions":       {setting(store.MaxSessionsSetting, "0"), "sets max_sessions from 1 to"},
		"sessions unset":    {setting(store.MaxSessionsSetting, ""), "sets max_sessions from 1 to"},
		"too many sessions": {setting(store.MaxSessionsSetting, strconv.Itoa(runtime.NumCPU()+1)), "sets max_sessions from 1 to"},
		"another setting":   {setting(store.DefaultKindSetting, "codex"), "sets max_sessions from 1 to"},
		"the switch":        {setting(store.DelegationSetting, "off"), "sets max_sessions from 1 to"},
		"crew set": {func() error {
			r, err := y.own.GetCrew(y.ctx, "clerk")
			if err != nil {
				t.Fatal(err)
			}
			r.Config = map[string]any{"model": "opus"}
			_, err = y.own.PutCrew(ctx, *r, "yardmaster")
			return err
		}, "takes no reason (--why)"},
		"user set": {func() error {
			_, err := y.own.SetUser(ctx, "jo", map[string]string{store.UserNotify: "pushover"}, "yardmaster")
			return err
		}, "takes no reason (--why)"},
		"hook add": {func() error {
			_, err := y.own.PutHook(ctx, store.Hook{Name: "tracker", Source: "token", SecretFile: store.HookSecretFile(y.own.HomeDir(), "tracker")}, "yardmaster")
			return err
		}, "takes no reason (--why)"},
		// The other doors to a group's settings hold no run to the list.
		"another door": {func() error {
			_, err := y.own.PutGroupSettings(ctx, "builders", map[string]any{"model": "opus"}, nil, nil, map[string]any{"model": "sonnet"}, "yardmaster", true)
			return err
		}, "takes no reason (--why)"},
	} {
		y.refused(t, name, c.want, c.run)
	}
	// The cited mail opens at standing what it opens at mail, and no setting.
	y.refused(t, "max_sessions on a mail", "may change a setting", func() error {
		return y.own.SetSetting(store.WithDelegation(y.pane, store.DelegatedCall{For: "jo", Mail: y.mail}), store.MaxSessionsSetting, "1", "yardmaster")
	})
	if err := y.group(store.WithDelegation(y.pane, store.DelegatedCall{For: "jo", Mail: y.mail}), "builders", map[string]any{"worktrees": y.dir}); err != nil {
		t.Errorf("worktrees on a cited mail at standing: %v", err)
	}
	if rec := y.latestRecord(t); rec.Mail != y.mail || rec.Why != "" || !strings.Contains(y.telling(t), "on your mail "+itoa(y.mail)) {
		t.Errorf("the record of a cited mail at standing = %+v", rec)
	}
}

// A run on a reason chooses among what the yard has: a kind already run on the
// machine's own login, and a model whose provider the yard can tell.
func standingGrantedAccess(t *testing.T) {
	t.Helper()
	y := newStandingYard(t, "standing")
	ctx := y.why("spread the work")
	y.put(t, "keyed", "herdr", 1, map[string]any{"kind": "kimi", "env_file": "/k.env"})
	y.put(t, "lent", "herdr", 1, map[string]any{"kind": "grok", "login_for": "ada"})
	set := func(group string, set map[string]any) func() error {
		return func() error { return y.group(ctx, group, set) }
	}
	y.refused(t, "a kind nothing runs", "runs copilot on the machine's own login", set("builders", map[string]any{"kind": "copilot"}))
	y.refused(t, "a kind on an env_file", "runs kimi on the machine's own login", set("builders", map[string]any{"kind": "kimi"}))
	y.refused(t, "a kind on a lent login", "runs grok on the machine's own login", set("builders", map[string]any{"kind": "grok"}))
	if err := set("spare", map[string]any{"kind": "claude", "model": "any-name-at-all"})(); err != nil {
		t.Errorf("the yardmaster's own kind with a model nobody has: %v", err)
	}

	y.put(t, "open", "herdr", 1, map[string]any{"kind": "opencode", "model": "zai/one"})
	y.put(t, "open-too", "herdr", 1, map[string]any{"kind": "opencode", "model": "zai/two"})
	y.put(t, "open-keyed", "herdr", 1, map[string]any{"kind": "opencode", "model": "zai/three", "env_file": "/o.env"})
	for _, model := range []string{"zai/three", "zai/nobody"} {
		y.refused(t, model, "runs opencode with the model "+model+" on this login", set("open", map[string]any{"model": model}))
	}
	y.refused(t, "a kind change that keeps the model", "runs opencode with the model any-name-at-all", set("spare", map[string]any{"kind": "opencode"}))
	if err := set("open", map[string]any{"effort": "high"})(); err != nil && strings.Contains(err.Error(), "on this login") {
		t.Errorf("an effort asks after the model that stands: %v", err)
	}
	if err := set("open", map[string]any{"model": "zai/two"})(); err != nil {
		t.Errorf("a model another group has on this login: %v", err)
	}
	if _, err := y.own.SetGroup(ctx, "open-too", store.GroupEdit{Unset: []string{"model"}}, "yardmaster"); err != nil {
		t.Errorf("no model: %v", err)
	}
}

// reviewFlow has a review that sends back, and a build whose way back is a
// plain move.
const reviewFlow = "backlog -> new\nnew -> review on done | backlog\nreview -> merged on done | new on changes | backlog on question\nmerged terminal\n"

// A group that works a review in any depot, by whichever route or seat, takes
// no change on a reason but its limit; one that works a stage left backward by
// a plain move takes them, and a depot whose flows do not read refuses by name.
func standingLeavesReviewsAlone(t *testing.T) {
	t.Helper()
	label, every, shed := "docs", store.OriginatorAny, "shed"
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, y *standingYard)
		want  string // "" where the change passes
	}{
		{"a route by label", func(t *testing.T, y *standingYard) {
			y.route(t, store.Route{Stage: "review", Depot: &shed, Label: &label, Group: "reviewers"})
		}, "works a review, stage review of depot shed"},
		{"a fallback", func(t *testing.T, y *standingYard) {
			y.route(t, store.Route{Stage: "review", Originator: &every, Group: "spare", When: "Weekly<80", Else: []store.RouteGroup{{Name: "reviewers"}}})
		}, "works a review, stage review of depot shed"},
		{"a default route", func(t *testing.T, y *standingYard) {
			y.route(t, store.Route{Stage: "review", Group: "reviewers"})
		}, "works a review, stage review of depot shed"},
		{"a limit's Then", func(t *testing.T, y *standingYard) {
			commitFiles(t, y.path(t), map[string]string{".yardr/flows/default.flow": "backlog -> new\nnew -> review on done\nreview -> merged on done | merged on changes max 2 then new\nmerged terminal\n"})
			y.route(t, store.Route{Stage: "review", Group: "reviewers"})
		}, "works a review, stage review of depot shed"},
		{"a seat", func(t *testing.T, y *standingYard) {
			y.seated(t, "checkers")
			y.route(t, store.Route{Role: "checkers", Originator: &every, Group: "reviewers"})
		}, "works a review, stage review of depot shed"},
		{"a flow that does not read", func(t *testing.T, y *standingYard) {
			commitFiles(t, y.path(t), map[string]string{".yardr/flows/default.flow": "new ->-> nowhere on\n"})
			y.route(t, store.Route{Stage: "new", Depot: &shed, Group: "reviewers"})
		}, "works in depot shed, whose flows cannot be read"},
		{"a build with a plain move back", func(t *testing.T, y *standingYard) {
			y.route(t, store.Route{Stage: "new", Group: "reviewers"})
		}, ""},
		{"a seat at the build", func(t *testing.T, y *standingYard) {
			y.seated(t, "checkers")
			y.route(t, store.Route{Role: "makers", Originator: &every, Group: "reviewers"})
		}, ""},
		{"no route at all", func(*testing.T, *standingYard) {}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			y := newStandingYard(t, "standing")
			runGit(t, y.path(t), "init", "-q", "-b", "main")
			commitFiles(t, y.path(t), map[string]string{".yardr/flows/default.flow": reviewFlow})
			d, err := y.own.GetDepot(y.ctx, "shed")
			if err != nil {
				t.Fatal(err)
			}
			d.Base = "main"
			if err := y.own.PutDepot(y.ctx, *d, "jo"); err != nil {
				t.Fatal(err)
			}
			y.put(t, "reviewers", "herdr", 1, map[string]any{"kind": "claude", "model": "opus"})
			c.setup(t, y)
			change := func() error { return y.group(y.why("cheaper"), "reviewers", map[string]any{"model": "haiku"}) }
			if c.want == "" {
				if err := change(); err != nil {
					t.Errorf("a new model: %v", err)
				}
				return
			}
			y.refused(t, "a new model", c.want, change)
			limit := 3
			if _, err := y.own.SetGroup(y.why("more of them"), "reviewers", store.GroupEdit{Limit: &limit}, "yardmaster"); err != nil {
				t.Errorf("the limit alone: %v", err)
			}
			if rec := y.latestRecord(t); rec.Of != "group reviewers" || rec.Why != "more of them" || len(rec.Changes) != 1 || rec.Changes[0].Key != "--limit" {
				t.Errorf("the limit's record = %+v", rec)
			}
		})
	}
}

func (y *standingYard) path(t *testing.T) string {
	t.Helper()
	d, err := y.own.GetDepot(y.ctx, "shed")
	if err != nil {
		t.Fatal(err)
	}
	return d.Path
}

// seated gives the depot shed a flow of the yard's whose review is worked by
// role and whose build by makers.
func (y *standingYard) seated(t *testing.T, role string) {
	t.Helper()
	f, err := store.ParseFlow(reviewFlow)
	if err != nil {
		t.Fatal(err)
	}
	f.Name, f.Roles = "seated", map[string]store.StageRole{"new": {Role: "makers"}, "review": {Role: role}}
	if _, err := y.own.PutFlow(y.ctx, *f, "jo"); err != nil {
		t.Fatal(err)
	}
	if err := y.own.SetFlowPointer(y.ctx, "shed", "", "seated", "jo"); err != nil {
		t.Fatal(err)
	}
}

// The yardmaster's route writes and limits run at every step as they did. At
// standing each leaves a record, with a reason or with none, and below it none.
func standingRecordsFreeWrites(t *testing.T) {
	t.Helper()
	for _, step := range []string{"mail", "standing"} {
		for _, reason := range []string{"", "a quiet week"} {
			t.Run(step+" "+reason, func(t *testing.T) {
				t.Parallel()
				y := newStandingYard(t, step)
				y.put(t, "script", "exec", 1, map[string]any{"cmd": "make"})
				ctx := y.pane
				if reason != "" {
					ctx = y.why(reason)
				}
				r, err := y.own.AddRoute(ctx, store.Route{Stage: "new", Group: "builders", Note: "first"}, "yardmaster")
				if err != nil {
					t.Fatal(err)
				}
				note, limit := "second", 4
				if _, err := y.own.SetRoute(ctx, r.ID, store.RouteEdit{Note: &note}, "yardmaster"); err != nil {
					t.Fatal(err)
				}
				if err := y.own.DeleteRoute(ctx, r.ID, "yardmaster"); err != nil {
					t.Fatal(err)
				}
				for _, group := range []string{"builders", "script"} {
					if _, err := y.own.SetGroup(ctx, group, store.GroupEdit{Limit: &limit}, "yardmaster"); err != nil {
						t.Fatal(err)
					}
				}
				recs := y.records(t)
				if step == "mail" {
					if len(recs) != 0 {
						t.Fatalf("below standing the free writes left %+v", recs)
					}
					return
				}
				if len(recs) != 5 {
					t.Fatalf("%d records of three route writes and two limits: %+v", len(recs), recs)
				}
				slices.Reverse(recs)
				for _, rec := range recs {
					if rec.Why != reason || rec.Mail != 0 || rec.For != "jo" {
						t.Errorf("record %+v, want for jo with the reason %q", rec, reason)
					}
				}
				var was, is store.Route
				added, set, removed := recs[0].Changes[0], recs[1].Changes[0], recs[2].Changes[0]
				if added.Had || !added.Has || recs[0].Back != "yardr route rm "+r.ID || !removed.Had || removed.Has {
					t.Errorf("added %+v (back %q), removed %+v", added, recs[0].Back, removed)
				}
				if json.Unmarshal([]byte(set.Was), &was) != nil || json.Unmarshal([]byte(set.Is), &is) != nil || was.Note != "first" || is.Note != "second" || is.Stage != "new" || is.Group != "builders" {
					t.Errorf("the set's record holds %q -> %q", set.Was, set.Is)
				}
				word := "route " + r.ID
				y.toldInTheMorning(t, map[bool]string{true: "no reason given", false: reason}[reason == ""],
					word+": added", word+": changed", word+": removed", "group builders: --limit 1 → 4", "group script: --limit 1 → 4")
				// The operator's own writes leave none.
				op := y.route(t, store.Route{Stage: "new", Group: "builders"})
				if n := len(y.records(t)); n != 5 {
					t.Errorf("the operator's route left a record: %d", n)
				}
				// A line apply's header, which the yardmaster can send with any
				// call, keeps no set of a route off the record: no line apply
				// sets one, and no record holds it.
				if _, err := y.own.SetRoute(store.WithDelegatedPack(ctx, 99), op.ID, store.RouteEdit{Note: &note}, "yardmaster"); err != nil {
					t.Fatal(err)
				}
				if n := len(y.records(t)); n != 6 {
					t.Errorf("a route set under a line apply's header left %d records, want 1", n-5)
				}
			})
		}
	}
}

// The card that raises the switch to standing names the groups whose agents
// never ask, a paused one apart, and has the switch's own line alone in a yard
// with none and on a raise to a lower step.
func standingCardWeight(t *testing.T) {
	t.Helper()
	const tail = " A stranger who talks the yardmaster round can have them run a command. That is so today too."
	skip := map[string]any{"kind": "claude", "args": []any{"--dangerously-skip-permissions"}}
	for _, c := range []struct {
		name       string
		on, paused []string
		to, want   string
	}{
		{"none", nil, nil, "standing", ""},
		{"one", []string{"fixers"}, nil, "standing", "1 group here runs agents that never ask permission: fixers." + tail},
		{"three", []string{"writers", "fixers", "menders"}, nil, "standing", "3 groups here run agents that never ask permission: fixers, menders, writers." + tail},
		{"a paused one", []string{"fixers"}, []string{"idle"}, "standing",
			"1 group here runs agents that never ask permission: fixers. Paused, with agents that never ask, and the yardmaster can start them: idle." + tail},
		{"paused alone", nil, []string{"idle"}, "standing", "Paused, with agents that never ask, and the yardmaster can start them: idle." + tail},
		{"a lower step", []string{"fixers"}, nil, "timed", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			y := &standingYard{delegationYard: newDelegationYard(t)}
			for _, name := range c.on {
				y.put(t, name, "herdr", 1, skip)
			}
			for _, name := range c.paused {
				// A definition's 0 is its runner's default: only a set pauses.
				y.put(t, name, "herdr", 1, skip)
				limit := 0
				if _, err := y.own.SetGroup(y.ctx, name, store.GroupEdit{Limit: &limit}, "jo"); err != nil {
					t.Fatal(err)
				}
			}
			b, err := y.own.CreateBead(y.ctx, store.NewBead{Title: "the switch"}, "jo")
			if err != nil {
				t.Fatal(err)
			}
			seq, err := y.own.AddAsk(y.ctx, b.ID, store.Ask{Question: "raise it?", To: "jo", Context: []string{"fewer mails"}, Run: &store.AskRun{Argv: []string{"settings", "set", store.DelegationSetting, c.to}}}, "yardmaster")
			if err != nil {
				t.Fatal(err)
			}
			w := y.askWeight(t, b.ID, seq)
			if want := "without asking: " + c.to; len(w) == 0 || !strings.HasSuffix(w[0].Line, want) || w[0].Class != store.WeightTrust {
				t.Fatalf("the first line of %+v lacks %q", w, want)
			}
			switch {
			case c.want == "" && len(w) != 1:
				t.Errorf("weight %+v, want the one line", w)
			case c.want != "" && (len(w) != 2 || w[1].Class != store.WeightTrust || !strings.HasSuffix(w[1].Line, c.want)):
				t.Errorf("weight %+v, want a second line %q", w, c.want)
			}
		})
	}
}
