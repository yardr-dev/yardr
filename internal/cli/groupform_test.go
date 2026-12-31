package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/huh"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/pack"
	"yardr.dev/yardr/internal/rpc"
	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/internal/storetest"
)

func TestGroupFormRoundTrip(t *testing.T) {
	t.Parallel()
	g := store.Group{Name: "builders", Runner: "herdr", Limit: 2, Config: map[string]any{
		"kind": "claude", "prompt": "roles/builder.md", "keep": true,
		"args": []any{"--permission-mode", "auto", "--model", "opus", "--verbose"},
	}}
	a := answersFrom(g)
	if a.Model != "opus" || a.Kind != "claude" || a.Extra != "--verbose" ||
		!reflect.DeepEqual(a.PermArgs, []string{"--permission-mode", "auto"}) || a.Other["keep"] != true {
		t.Fatalf("answers = %+v", a)
	}
	back := a.group()
	want := store.Group{Name: "builders", Runner: "herdr", Limit: 2, Config: map[string]any{
		"kind": "claude", "model": "opus", "prompt": "roles/builder.md", "keep": true,
		"args": []any{"--permission-mode", "auto", "--verbose"},
	}}
	if !reflect.DeepEqual(back, want) {
		t.Fatalf("group = %+v\nwant   %+v", back, want)
	}
	// Changing runner to manual drops agent settings but keeps unknown keys.
	a.Runner = "manual"
	if m := a.group(); m.Config["kind"] != nil || m.Config["keep"] != true {
		t.Fatalf("manual config = %v", m.Config)
	}
}

func TestGroupFormNotify(t *testing.T) {
	t.Parallel()
	g := store.Group{Name: "humans", Runner: "manual", Limit: 1, Config: map[string]any{"notify": true}}
	a := answersFrom(g)
	if !a.Notify || a.Other["notify"] != nil {
		t.Fatalf("answers = %+v", a)
	}
	if back := a.group(); !reflect.DeepEqual(back, g) {
		t.Fatalf("group = %+v, want %+v", back, g)
	}
	a.Notify = false
	if back := a.group(); back.Config["notify"] != nil {
		t.Fatalf("notify off still stored: %v", back.Config)
	}
}

func TestGroupFormMembers(t *testing.T) {
	t.Parallel()
	g := store.Group{Name: "humans", Runner: "manual", Limit: 1, Config: map[string]any{}, Members: []string{"mckean", "yardmaster"}}
	a := answersFrom(g)
	if a.Members != "mckean, yardmaster" {
		t.Fatalf("members answer = %q", a.Members)
	}
	if back := a.group(); !reflect.DeepEqual(back, g) {
		t.Fatalf("group = %+v, want %+v", back, g)
	}
	// Leaving manual drops members: only manual groups may have them.
	a.Runner, a.Kind = "herdr", "claude"
	if back := a.group(); back.Members != nil {
		t.Fatalf("herdr group kept members %v", back.Members)
	}
	if got := describe(g); got != "manual · members mckean,yardmaster · limit 1" {
		t.Fatalf("describe = %q", got)
	}
}

func TestDescribe(t *testing.T) {
	t.Parallel()
	g := store.Group{Runner: "herdr", Limit: 1, Config: map[string]any{"kind": "codex", "model": "gpt-x"}}
	if got := describe(g); got != "herdr · codex · gpt-x · limit 1" {
		t.Fatalf("describe = %q", got)
	}
	g.Limit = 0
	if got := describe(g); got != "herdr · codex · gpt-x · limit 0 (paused)" {
		t.Fatalf("describe = %q", got)
	}
}

func TestGroupFormKeepsAPause(t *testing.T) {
	t.Parallel()
	g := store.Group{Name: "builders", Runner: "herdr", Limit: 0, Config: map[string]any{"kind": "claude"}}
	a := answersFrom(g)
	if a.Limit != "0" {
		t.Fatalf("limit answer = %q, want the pause as it is", a.Limit)
	}
	if back := a.group(); back.Limit != 0 {
		t.Fatalf("group limit = %d, want the pause kept", back.Limit)
	}
}

// A limit the form has not asked yet reads as the default of the runner: a
// new group is offered 50 when it is people, and 1 when it starts work.
func TestGroupFormLimitDefaultsByRunner(t *testing.T) {
	t.Parallel()
	for runner, want := range map[string]int{"herdr": 1, "exec": 1, "manual": 50} {
		if got := (groupAnswers{Name: "n", Runner: runner}).group().Limit; got != want {
			t.Errorf("%s group with no limit answered has limit %d, want %d", runner, got, want)
		}
	}
}

// listsStore is a yard's server as the forms and harness show meet it: its
// store, and the board it answers Providers with, each call written down.
type listsStore struct {
	store.API
	board rpc.ProvidersBoard
	err   error
	asked []string
}

func (s *listsStore) Providers(_ context.Context, skip bool, kind, group, crew string) (*rpc.ProvidersBoard, error) {
	s.asked = append(s.asked, fmt.Sprintf("%t %q %q %q", skip, kind, group, crew))
	return &s.board, s.err
}

// questionTitle is the first line of a form field's view, without its frame.
func questionTitle(f huh.Field) string {
	line, _, _ := strings.Cut(f.View(), "\n")
	return strings.TrimSpace(strings.TrimLeft(line, "┃ "))
}

// answerField puts want in a select or an input, as keys would.
func answerField(t *testing.T, f huh.Field, want string) {
	t.Helper()
	f.WithKeyMap(huh.NewDefaultKeyMap())
	f.Focus()
	switch x := f.(type) {
	case *huh.Input:
		x.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
		x.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(want)})
	case *huh.Select[string]:
		for range 30 {
			x.Update(tea.KeyMsg{Type: tea.KeyUp})
		}
		for i := 0; i < 30 && x.GetValue() != want; i++ {
			x.Update(tea.KeyMsg{Type: tea.KeyDown})
		}
	}
	if f.GetValue() != want {
		t.Fatalf("%s: answered %q, it holds %q", questionTitle(f), want, f.GetValue())
	}
}

// The forms offer the models of the yard's list by their labels, then an
// effort of the one picked. They ask for the list of a group or crew member
// that exists and runs a harness by its name, also after another agent is
// picked, and of a new one by the kind alone. A kind with no harness file is
// not asked about, and where the server cannot list the model is typed. A
// pack's import asks for no effort.
func TestFormsAskTheYardForModels(t *testing.T) {
	st := storetest.New(t)
	yard := &listsStore{API: st, board: rpc.ProvidersBoard{Kinds: []rpc.ProviderKind{
		{Kind: "claude", ModelsUnknown: "not installed"},
		{Kind: "codex", Lists: []agents.ListedModels{
			{New: true, Rows: []agents.ModelRow{{ID: "gpt-new", Label: "GPT New", Efforts: []string{"low"}, Effort: "low"}}},
			{Groups: []string{"form-builders"}, Rows: []agents.ModelRow{
				{ID: "gpt-6-luna", Label: "GPT-6 Luna", Provider: "plus", Efforts: []string{"low", "high"}, Effort: "low"}}},
			{Groups: []string{"form-effort"}, Rows: []agents.ModelRow{
				{ID: "gpt-6-luna", Label: "GPT-6 Luna", Efforts: []string{"low", "high"}, Effort: "low"}}},
		}},
	}}}
	a := testApp(t, st, newHomeDir(t))
	a.actor = "jo"
	mustAs(t, st, "jo", "init", "--harness", "claude", "--operator", "jo")
	mustAs(t, st, "jo", "group", "add", "form-builders", "--runner", "herdr", "--set", "kind=claude", "--set", "effort=low")
	mustAs(t, st, "jo", "group", "add", "form-checks", "--runner", "exec", "--set", `cmd="true"`)
	mustAs(t, st, "jo", "group", "add", "form-effort", "--runner", "herdr", "--set", "kind=codex", "--set", "effort=xhigh")
	mustAs(t, st, "jo", "crew", "add", "clerk", "--set", "kind=claude", "--dir", t.TempDir())
	stub(t, &listModels, yardModels) // without the spinner, which draws on stdout
	var answers map[string][]string  // by question, in the order it is asked
	var seen map[string]string       // every view of a question, by its title
	stubAsk(t, func(fields ...huh.Field) error {
		for _, f := range fields {
			title := questionTitle(f)
			seen[title] += f.View()
			if queue := answers[title]; len(queue) > 0 {
				answers[title] = queue[1:]
				answerField(t, f, queue[0])
			}
		}
		return nil
	})
	ctx := context.Background()
	// ran holds one form to its answers: what it asked the yard, and every
	// answer used.
	ran := func(form func() error, give map[string][]string, asked ...string) {
		t.Helper()
		answers, seen, yard.asked = give, map[string]string{}, nil
		if err := form(); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(yard.asked, asked) {
			t.Fatalf("asked the yard %q, want %q", yard.asked, asked)
		}
		for title, left := range answers {
			if len(left) > 0 {
				t.Fatalf("%q was not asked for %q: %q", title, left, slices.Sorted(maps.Keys(seen)))
			}
		}
	}
	var out bytes.Buffer
	groups := func() error { return a.groupForm(&out, ctx, yard) }
	holds := func(name, kind, model, effort string) {
		t.Helper()
		g, err := st.GetGroup(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(g.Config["kind"], " ", g.Config["model"], " ", g.Config["effort"]); got != kind+" "+model+" "+effort {
			t.Fatalf("group %s holds %q, want %q", name, got, kind+" "+model+" "+effort)
		}
	}

	// A group that exists, another agent picked: its own list, by label.
	ran(groups, map[string][]string{"Group": {"form-builders"}, "Agent": {"codex"}, "Model": {"gpt-6-luna"}, "Effort": {"high"}},
		`false "codex" "form-builders" ""`)
	holds("form-builders", "codex", "gpt-6-luna", "high")
	if !strings.Contains(seen["Model"], "GPT-6 Luna · gpt-6-luna · plus") || strings.Contains(seen["Effort"], "xhigh") {
		t.Fatalf("models:\n%s\nefforts:\n%s", seen["Model"], seen["Effort"])
	}

	// A model change does not offer an effort that its row does not name.
	ran(groups, map[string][]string{"Group": {"form-effort"}, "Agent": {"codex"}, "Model": {"gpt-6-luna"}, "Effort": {"high"}},
		`false "codex" "form-effort" ""`)
	holds("form-effort", "codex", "gpt-6-luna", "high")
	if strings.Contains(seen["Effort"], "xhigh") {
		t.Fatalf("the new model's effort question offered xhigh:\n%s", seen["Effort"])
	}

	// A new group, by the kind alone; a model of one level, its default, is
	// asked no effort.
	ran(groups, map[string][]string{"Group": {newGroup}, "Name": {"form-new"}, "Agent": {"codex"}, "Model": {"gpt-new"}},
		`false "codex" "" ""`)
	holds("form-new", "codex", "gpt-new", "<nil>")
	if _, ok := seen["Effort"]; ok {
		t.Fatalf("a model of one level was asked for an effort:\n%s", seen["Effort"])
	}

	// A group that exists and runs a script: by the kind alone, and a list
	// with no rows says why. The kind's levels are offered.
	ran(groups, map[string][]string{"Group": {"form-checks"}, "Runner": {"herdr"}, "Agent": {"claude"}, "Effort": {"max"}},
		`false "claude" "" ""`)
	holds("form-checks", "claude", "<nil>", "max")
	if !strings.Contains(seen["Model"], "(not installed)") {
		t.Fatalf("the model question gives no reason:\n%s", seen["Model"])
	}

	// A kind with no harness file: no call, the model typed, no effort.
	ran(groups, map[string][]string{"Group": {"form-builders"}, "Agent": {otherKind}, "Agent kind": {"gemini"}, "Model": {custom, "gemini-pro"}})
	holds("form-builders", "gemini", "gemini-pro", "<nil>")

	// An older server refuses the kind: the model is typed as before.
	yard.err = errors.New("Providers takes 1 argument, got 4")
	ran(groups, map[string][]string{"Group": {"form-builders"}, "Agent": {"claude"}, "Model": {custom, "claude-typed"}, "Effort": {"low"}},
		`false "claude" "form-builders" ""`)
	holds("form-builders", "claude", "claude-typed", "low")
	if !strings.Contains(seen["Model"], "Providers takes 1 argument, got 4") {
		t.Fatalf("the model question gives no reason:\n%s", seen["Model"])
	}
	yard.err = nil

	// A pack's import asks for the agent and the model alone.
	got := pack.Answers{}
	plan := &pack.Plan{Objects: []pack.Object{{Kind: "group", Name: "bound", Asks: []string{"group.bound.kind", "group.bound.model"}}}}
	ran(func() error { return a.askAnswers(ctx, yard, plan, got) },
		map[string][]string{"Agent for group bound": {"codex"}, "Model for group bound": {"gpt-new"}},
		`false "codex" "" ""`)
	if want := (pack.Answers{"group.bound.kind": "codex", "group.bound.model": "gpt-new"}); !maps.Equal(got, want) || len(seen) != 2 {
		t.Fatalf("answers %v, asked %q", got, slices.Sorted(maps.Keys(seen)))
	}

	// The crew form asks with the name of the member it edits.
	ran(func() error { return a.crewForm(&out, ctx, yard) },
		map[string][]string{"Crew": {"clerk"}, "Agent": {"claude"}, "Effort": {"high"}},
		`false "claude" "" "clerk"`)
	if m, err := st.GetCrew(ctx, "clerk"); err != nil || m.Effort != "high" {
		t.Fatalf("clerk = %+v, %v", m, err)
	}

	// A member keeps the runner it has.
	if _, err := st.PutCrew(ctx, store.CrewMember{Name: "ida", Runner: store.StreamRunner, Config: map[string]any{"kind": "claude"}}, "jo"); err != nil {
		t.Fatal(err)
	}
	ran(func() error { return a.crewForm(&out, ctx, yard) },
		map[string][]string{"Crew": {"ida"}, "Agent": {"claude"}, "Effort": {"high"}},
		`false "claude" "" "ida"`)
	if m, err := st.GetCrew(ctx, "ida"); err != nil || m.Effort != "high" || m.Runner != store.StreamRunner {
		t.Fatalf("ida = %+v, %v", m, err)
	}
}
