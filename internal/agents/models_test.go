package agents

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"yardr.dev/yardr/internal/store"
)

// Each kind's models word, as its file says it, read over what its installed
// tool printed or its files held, trimmed from the real output: the rows of the
// kind's list, with every field the tool says.
func TestModelsWords(t *testing.T) {
	t.Parallel()
	bare := func(id string) ModelRow { return ModelRow{ID: id, Efforts: []string{}} }
	seen := map[string]bool{}
	for _, c := range []struct {
		kind, text string
		want       []ModelRow
	}{
		{"claude", `  --mcp-config <configs...>             Load MCP servers from JSON files or
                                        strings (space-separated)
  --model <model>                       Model for the current session. Use an
                                        alias for the latest model (e.g.
                                        'fable', 'opus', or 'sonnet') or a
                                        model's full name.
  -n, --name <name>                     Set a display name for this session
                                        (shown in the prompt box, /resume
`, []ModelRow{{ID: "fable", Label: "", Efforts: []string{}, Effort: "", Subscription: ""}, bare("opus"), bare("sonnet")}},
		// An older version's help, which named a full name too.
		{"claude", `  --mcp-config <configs...>             Load MCP servers
  --model <model>                       Model for the current session. Provide
                                        an alias for the latest model (e.g.
                                        'fable', 'opus', or 'sonnet') or a
                                        model's full name (e.g. 'claude-x').
  --name <name>                         Set a display name ('n')
`, []ModelRow{{ID: "fable", Label: "", Efforts: []string{}, Effort: "", Subscription: ""}, bare("opus"), bare("sonnet"), bare("claude-x")}},
		{"agy", "Fetching available models...\n" +
			"gemini-4-neon-high\tGemini Neon (High)\n" +
			"gemini-4-neon-xhigh\tGemini Neon (XHigh)\n" +
			"gemini-4-neon-high\tGemini Neon (High)\n" +
			"gemini-pro-orchestrator-neon\tOrchestrator (Neon)\n" +
			"claude-opus-5-5-low\tClaude Opus 5.5 (Low)\n",
			[]ModelRow{
				{ID: "gemini-4-neon-high", Label: "Gemini Neon (High)", Efforts: []string{"high"}, Effort: "high", Subscription: ""},
				{ID: "gemini-4-neon-xhigh", Label: "Gemini Neon (XHigh)", Efforts: []string{"xhigh"}, Effort: "xhigh"},
				{ID: "gemini-pro-orchestrator-neon", Label: "Orchestrator (Neon)", Efforts: []string{}},
				{ID: "claude-opus-5-5-low", Label: "Claude Opus 5.5 (Low)", Efforts: []string{"low"}, Effort: "low"},
			}},
		{"grok", "You are not authenticated.\n\nDefault model: grok-4.7\n\nAvailable models:\n  * grok-4.7 (default)\n  - grok-4.7-build-fast\n    grok-4.7-mini\n",
			[]ModelRow{{ID: "grok-4.7", Label: "", Efforts: []string{}, Effort: "", Subscription: ""}, bare("grok-4.7-build-fast"), bare("grok-4.7-mini")}},
		{"opencode", "deepseek/deepseek-v4-pro\nopencode/big-pickle\nopencode/nemotron-3.5-super-vl-free\n\nsome banner text\n",
			[]ModelRow{
				{ID: "deepseek/deepseek-v4-pro", Label: "", Efforts: []string{}, Effort: "", Subscription: "deepseek"},
				{ID: "opencode/big-pickle", Efforts: []string{}, Subscription: "opencode"},
				{ID: "opencode/nemotron-3.5-super-vl-free", Efforts: []string{}, Subscription: "opencode"},
			}},
		{"pi", `provider        model                      context  max-out  thinking  images
deepseek        deepseek-flash             1M       384K     yes       yes
github-copilot  claude-haiku-4.5           200K     64K      yes       yes
kimi-coding     k3                         1.0M     131.1K   yes       yes
`, []ModelRow{
			{ID: "deepseek/deepseek-flash", Label: "", Efforts: []string{}, Effort: "", Subscription: "deepseek"},
			{ID: "github-copilot/claude-haiku-4.5", Efforts: []string{}, Subscription: "github-copilot"},
			{ID: "kimi-coding/k3", Efforts: []string{}, Subscription: "kimi-coding"},
		}},
		{"kiro", `{"default_model":"auto","models":[
{"model_id":"auto","model_name":"auto","description":"Models chosen by task","context_window_tokens":1000000},
{"model_id":"claude-opus-5.5","model_name":"Claude Opus 5.5"},
{"model_id":"claude-opus-5.5","model_name":"a second of the same id"},
{"model_id":"","model_name":"no id"}]}`, []ModelRow{
			{ID: "auto", Label: "auto", Efforts: []string{}, Effort: "", Subscription: ""},
			{ID: "claude-opus-5.5", Label: "Claude Opus 5.5", Efforts: []string{}},
		}},
		// Two files of the catalog, as the glob gives them.
		{"muse", `{"schema_version":3,"provider_id":"meta","profile_id":"tbh","source":"provider_catalog","rows":[
{"model_id":"muse-wonder-1.0","display_label":"muse-wonder-1.0","visibility":"visible","is_default":false,"reasoning_effort_variants":[{"tier":"minimal","description":null},{"tier":"low","description":null},{"tier":"max","description":null}]},
{"model_id":"muse-image-1.0","display_label":"muse-image-1.0","visibility":"hidden","reasoning_effort_variants":[]},
{"model_id":"","display_label":"no id","visibility":"visible"}]}
{"schema_version":3,"provider_id":"meta","profile_id":"other","source":"provider_catalog","rows":[
{"model_id":"muse-wonder-1.0","display_label":"a second of the same id","visibility":"visible"},
{"model_id":"muse-spark-1.3","display_label":"muse-spark-1.3","visibility":"visible","reasoning_effort_variants":[{"tier":"high","description":null}]}]}
`, []ModelRow{
			{ID: "muse-wonder-1.0", Label: "muse-wonder-1.0", Efforts: []string{"minimal", "low", "max"}, Effort: "", Subscription: ""},
			{ID: "muse-spark-1.3", Label: "muse-spark-1.3", Efforts: []string{"high"}},
		}},
		{"codex", `{"models":[
{"slug":"gpt-6.3-astra","display_name":"GPT-6.3-Astra","default_reasoning_level":"medium","supported_reasoning_levels":[{"effort":"low","description":"Fast responses with lighter reasoning"},{"effort":"persistent","description":"Keep working on long-running tasks"}],"shell_type":"unified_exec","visibility":"list"},
{"slug":"gpt-reserve","display_name":"GPT-Reserve","default_reasoning_level":"medium","supported_reasoning_levels":[{"effort":"low","description":"Fast"}],"shell_type":"unified_exec","visibility":"hide"},
{"slug":"gpt-6-luna","display_name":"GPT-6-Luna","default_reasoning_level":"medium","supported_reasoning_levels":[{"effort":"low","description":"Fast"},{"effort":"medium","description":"Balances"},{"effort":"high","description":"Deep"},{"effort":"xhigh","description":"Extra"},{"effort":"max","description":"Maximum"}],"shell_type":"unified_exec","visibility":"list"}]}`, []ModelRow{
			{ID: "gpt-6.3-astra", Label: "GPT-6.3-Astra", Efforts: []string{"low", "persistent"}, Effort: "medium", Subscription: ""},
			{ID: "gpt-6-luna", Label: "GPT-6-Luna", Efforts: []string{"low", "medium", "high", "xhigh", "max"}, Effort: "medium"},
		}},
		// Kimi's tables, the last one's name not the model before it.
		{"kimi", `default_model = "kimi-code/k3"

[models."kimi-code/kimi-for-coding-highspeed"]
provider = "managed:kimi-code"
model = "kimi-for-coding-highspeed"
max_context_size = 262144
capabilities = [ "thinking", "always_thinking", "image_in", "video_in", "tool_use" ]
display_name = "K2.7 Code Highspeed"

[models."kimi-code/k3-turbo"]
provider = "kimi"

[models."kimi-code/k3"]
provider = "managed:kimi-code"

display_name = "K3"
support_efforts = [ "low", "high", "max" ]

[services.moonshot_search]
display_name = "not a model's"
`, []ModelRow{
			{ID: "kimi-code/kimi-for-coding-highspeed", Label: "K2.7 Code Highspeed", Efforts: []string{}, Effort: "", Subscription: ""},
			bare("kimi-code/k3-turbo"),
			{ID: "kimi-code/k3", Label: "K3", Efforts: []string{}},
		}},
	} {
		seen[c.kind] = true
		h, _ := Lookup(c.kind)
		if h.Models == nil {
			t.Errorf("%s: no models word", c.kind)
			continue
		}
		if got, err := readModels(h.Models, c.text); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, %v; want %+v", c.kind, got, err, c.want)
		}
	}
	// Copilot's is a fixed list.
	seen["copilot"] = true
	copilot, _ := Lookup("copilot")
	want := []ModelRow{{ID: "auto", Label: "", Efforts: []string{}, Effort: "", Subscription: ""}, bare("fusion")}
	if got, err := Models(copilot, context.Background()); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("copilot: %+v, %v; want %+v", got, err, want)
	}
	for _, h := range Harnesses {
		if !seen[h.Kind] {
			t.Errorf("%s: no row of its list is held here", h.Kind)
		}
	}
	// What no built-in file asks of the two ways: an id made of a pattern's
	// groups where none is named id, without the label and the effort, and a
	// where that holds a value that is no string.
	for name, c := range map[string]struct {
		models store.ModelList
		text   string
		want   []ModelRow
	}{
		"no group named id": {
			store.ModelList{Pick: `(?m)^(?P<subscription>\S+) (\S+) (?P<effort>\S+) (?P<label>.*)$`}, "acme x1 high Acme One\n",
			[]ModelRow{{ID: "acme/x1", Label: "Acme One", Efforts: []string{"high"}, Effort: "high", Subscription: "acme"}}},
		"where a flag": {
			store.ModelList{JSON: &store.ModelJSON{Rows: "m", ID: "id", Where: map[string]string{"on": "true"}}},
			`{"m":[{"id":"a","on":true},{"id":"b","on":false},{"id":"c"}]}`, []ModelRow{bare("a")}},
	} {
		if got, err := readModels(&c.models, c.text); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, c.want)
		}
	}
	// What lists nothing names none: a tool's status line alone, a header
	// alone, JSON with no model at the path.
	for kind, text := range map[string]string{"agy": "Fetching available models...\n", "kiro": `{"models":[]}`, "muse": `{"rows":[{"model_id":"x","visibility":"hidden"}]}`, "pi": "provider  model  context\n"} {
		h, _ := Lookup(kind)
		if got, err := readModels(h.Models, text); err != nil || len(got) != 0 {
			t.Errorf("%s of %q: %+v, %v; want none", kind, text, got, err)
		}
	}
	// A text read as JSON that is none is an error, not an empty list.
	for _, c := range [][2]string{{"kiro", "not json"}, {"codex", ""}, {"muse", `{"rows":[]} trailing`}} {
		h, _ := Lookup(c[0])
		if got, err := readModels(h.Models, c[1]); got != nil || err == nil || !strings.Contains(err.Error(), "the models are not JSON") {
			t.Errorf("%s of %q: %+v, %v; want an error that the models are not JSON", c[0], c[1], got, err)
		}
	}
}

// One rule for errors, the same for every kind: a command that fails with
// nothing printed fails the list, one that prints something is read; a single
// file that cannot be read fails it, a glob skips such a file and fails when
// it matches none; a text read as JSON that is none fails it; and nothing
// picked is an empty list with no error.
func TestModelsErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for path, body := range map[string]string{"a.json": `"id": "one"`, "j/a.json": `{"m":[{"id":"x"}]}`, "j/c.json": `{"m":[{"id":"y"}]}`} {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "b.json"), 0o700); err != nil { // read as a file, it fails
		t.Fatal(err)
	}
	pick := `"id": "([^"]+)"`
	paths := &store.ModelJSON{Rows: "m", ID: "id"}
	ctx := context.Background()
	for name, c := range map[string]struct {
		models  store.ModelList
		want    []string
		wantErr string
	}{
		"a failing command, nothing printed": {store.ModelList{Run: []string{"sh", "-c", "exit 3"}, Pick: pick}, nil, "exit status 3"},
		"a failing command that printed":     {store.ModelList{Run: []string{"sh", "-c", `echo '"id": "two"'; exit 3`}, Pick: pick}, []string{"two"}, ""},
		"a single file unread":               {store.ModelList{File: filepath.Join(dir, "none.toml"), Pick: pick}, nil, "no such file"},
		"a glob past a file unread":          {store.ModelList{File: filepath.Join(dir, "*.json"), Pick: pick}, []string{"one"}, ""},
		"a glob that matches nothing":        {store.ModelList{File: filepath.Join(dir, "*.toml"), Pick: pick}, nil, "no file matches " + filepath.Join(dir, "*.toml")},
		"nothing picked":                     {store.ModelList{Run: []string{"echo", "banner"}, Pick: pick}, nil, ""},
		"JSON from a command that failed":    {store.ModelList{Run: []string{"sh", "-c", `echo '{"m":[{"id":"two"}]}'; exit 3`}, JSON: paths}, []string{"two"}, ""},
		"a glob of JSON files":               {store.ModelList{File: filepath.Join(dir, "j", "*.json"), JSON: paths}, []string{"x", "y"}, ""},
		"output that is no JSON":             {store.ModelList{Run: []string{"echo", "banner"}, JSON: paths}, nil, "the models are not JSON"},
		"no output to read as JSON":          {store.ModelList{Run: []string{"true"}, JSON: paths}, nil, "the models are not JSON"},
	} {
		m := c.models
		rows, err := Models(store.Harness{HarnessWords: store.HarnessWords{Models: &m}}, ctx)
		got := ModelIDs(rows)
		switch {
		case c.wantErr == "" && err != nil, c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
			t.Errorf("%s: err %v, want %q", name, err, c.wantErr)
		case !slices.Equal(got, c.want):
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	if got, err := Models(store.Harness{}, ctx); got != nil || err != nil {
		t.Errorf("a kind with no models word: %v, %v; want none", got, err)
	}
}

func TestModelsKept(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fresh := store.Harness{
		Kind: "kept-test",
		HarnessWords: store.HarnessWords{
			Models: &store.ModelList{List: []string{"opus", "sonnet"}},
		},
	}
	got, earlier, err := ModelsKept(fresh, ctx)
	if err != nil || earlier != "" || !slices.Equal(got, []string{"opus", "sonnet"}) {
		t.Fatalf("first list: models %v, earlier %q, err %v", got, earlier, err)
	}
	failing := store.Harness{
		Kind: "kept-test",
		HarnessWords: store.HarnessWords{
			Models: &store.ModelList{File: filepath.Join(t.TempDir(), "missing.json"), Pick: `"id": "([^"]+)"`},
		},
	}
	got, earlier, err = ModelsKept(failing, ctx)
	if err != nil || !strings.Contains(earlier, "no such file or directory") || !slices.Equal(got, []string{"opus", "sonnet"}) {
		t.Fatalf("kept list: models %v, earlier %q, err %v", got, earlier, err)
	}
	never := store.Harness{
		Kind: "never-kept-test",
		HarnessWords: store.HarnessWords{
			Models: &store.ModelList{File: filepath.Join(t.TempDir(), "missing.json"), Pick: `"id": "([^"]+)"`},
		},
	}
	got, earlier, err = ModelsKept(never, ctx)
	if err == nil || earlier != "" || got != nil {
		t.Fatalf("never kept: models %v, earlier %q, err %v", got, earlier, err)
	}
}

func TestPresetsAreHerdrKinds(t *testing.T) {
	for _, p := range Harnesses {
		if !slices.Contains(HerdrKinds, p.Kind) {
			t.Errorf("preset %s is not a kind herdr can start", p.Kind)
		}
	}
}

func TestUnattendedArgs(t *testing.T) {
	for kind, want := range map[string][]string{
		"claude": {"--permission-mode", "auto"},
		"codex":  {"--dangerously-bypass-approvals-and-sandbox"},
		"agy":    {"--dangerously-skip-permissions"},
		"kimi":   {"--yolo"},
		"kiro":   {"--trust-tools=*"},
		"muse":   {"--yolo"},
		"pi":     nil,
	} {
		if got := UnattendedArgs(kind); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", kind, got, want)
		}
	}
	// Every kind is offered once, presets first.
	kinds := Kinds()
	if len(kinds) != len(HerdrKinds) || kinds[0] != "claude" || !IsKind("gemini") || IsKind("nope") {
		t.Fatalf("kinds = %v", kinds)
	}
	for _, p := range Harnesses {
		if !IsKind(p.Kind) {
			t.Errorf("preset %s is not a herdr kind", p.Kind)
		}
	}
}

// A preset is found by its label in either spelling, and a kind that
// offers none of that name (or none at all) says so: what a yard's
// permissions_preset is held to.
func TestPreset(t *testing.T) {
	for _, c := range []struct {
		kind, label string
		args        []string
	}{
		{"claude", "bypass", []string{"--dangerously-skip-permissions"}},
		{"claude", "Accept Edits", []string{"--permission-mode", "acceptEdits"}},
		{"claude", "accept-edits", []string{"--permission-mode", "acceptEdits"}},
		{"codex", "bypass", []string{"--dangerously-bypass-approvals-and-sandbox"}},
	} {
		perm, ok := Preset(c.kind, c.label)
		if !ok || !slices.Equal(perm.Args, c.args) {
			t.Errorf("Preset(%s, %q) = %+v, %v; want %v", c.kind, c.label, perm, ok, c.args)
		}
	}
	for _, kindLabel := range [][2]string{{"claude", "yolo"}, {"kimi", "bypass"}, {"pi", "bypass"}, {"nope", "bypass"}} {
		if _, ok := Preset(kindLabel[0], kindLabel[1]); ok {
			t.Errorf("Preset(%s, %q) found, want none", kindLabel[0], kindLabel[1])
		}
	}
	if got := PresetLabels("claude"); !slices.Equal(got, []string{"auto", "accept edits", "bypass", "read only"}) {
		t.Errorf("PresetLabels(claude) = %v", got)
	}
	if got := PresetLabels("pi"); len(got) != 0 {
		t.Errorf("PresetLabels(pi) = %v, want none", got)
	}
}

// The one-shot form of a kind ends in the prompt; a kind with none known
// has none, and the forms are not changed by a call.
func TestOneShotArgs(t *testing.T) {
	for kind, want := range map[string][]string{
		"claude": {"-p", "say ok"},
		"codex":  {"exec", "--skip-git-repo-check", "say ok"},
		"cursor": nil,
	} {
		if got := OneShotArgs(kind, "say ok"); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", kind, got, want)
		}
	}
	claude, _ := Lookup("claude")
	if OneShotArgs("claude", "again"); len(claude.Flags.OneShot) != 1 {
		t.Errorf("the form of claude was changed: %v", claude.Flags.OneShot)
	}
}
