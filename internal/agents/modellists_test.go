package agents

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"yardr.dev/yardr/internal/scripttest"
	"yardr.dev/yardr/internal/store"
)

func TestMain(m *testing.M) {
	code := m.Run()
	scripttest.Remove()
	os.Exit(code)
}

// listYard is a yard whose harnesses are stand-ins on PATH: each writes down
// that it ran and with which login, and then does what its test says.
type listYard struct {
	*ModelLists
	t        *testing.T
	dir      string
	settings map[string]string
	groups   []store.Group
	crew     []store.CrewMember
}

func newListYard(t *testing.T) *listYard {
	t.Helper()
	y := &listYard{ModelLists: NewModelLists(t.TempDir()), t: t, dir: t.TempDir(),
		settings: map[string]string{store.OperatorSetting: "jo", store.DefaultKindSetting: "claude"}}
	t.Setenv("PATH", y.dir+":/usr/bin:/bin")
	for _, name := range []string{"ZHIPU_API_KEY", "CODEX_API_KEY", "CODEX_HOME"} {
		t.Setenv(name, "")
	}
	return y
}

// tool makes the program of kind a stand-in that runs body.
func (y *listYard) tool(kind, body string) {
	y.t.Helper()
	ran := filepath.Join(y.dir, kind+".ran")
	scripttest.Write(y.t, filepath.Join(y.dir, kind), "echo \"$ZHIPU_API_KEY$CODEX_API_KEY\" >>'"+ran+"'\n"+body+"\n")
}

// ran are the logins kind's stand-in ran with, in order, "-" for none.
func (y *listYard) ran(kind string) []string {
	y.t.Helper()
	body, err := os.ReadFile(filepath.Join(y.dir, kind+".ran"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		y.t.Fatal(err)
	}
	var logins []string
	for line := range strings.Lines(string(body)) {
		if line = strings.TrimSpace(line); line == "" {
			line = "-"
		}
		logins = append(logins, line)
	}
	return logins
}

func (y *listYard) file(path string, lines ...string) string {
	y.t.Helper()
	if !filepath.IsAbs(path) {
		path = filepath.Join(y.dir, path)
	}
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)); err != nil {
		y.t.Fatal(err)
	}
	return path
}

func (y *listYard) key(kind, user string, lines ...string) string {
	y.t.Helper()
	path, err := store.HarnessKeyFile(y.home, kind, user)
	if err != nil {
		y.t.Fatal(err)
	}
	return y.file(path, lines...)
}

func (y *listYard) group(name string, cfg map[string]any) {
	y.groups = append(y.groups, store.Group{Name: name, Runner: "herdr", Config: cfg})
}

func (y *listYard) member(name string, cfg map[string]any) {
	kind, _ := cfg["kind"].(string)
	y.crew = append(y.crew, store.CrewMember{Name: name, Runner: "herdr", Kind: kind, Config: cfg})
}

func (y *listYard) answer(ctx context.Context, ask ModelAsk) (map[string]KindModels, error) {
	return y.Answer(ctx, ask, y.settings, y.groups, y.crew, Installed)
}

func (y *listYard) ask(ask ModelAsk) map[string]KindModels {
	y.t.Helper()
	got, err := y.answer(y.t.Context(), ask)
	if err != nil {
		y.t.Fatalf("%+v: %v", ask, err)
	}
	return got
}

// settle waits for the runs that are out.
func (y *listYard) settle() {
	y.t.Helper()
	y.mu.Lock()
	var out []*modelRun
	for _, run := range y.runs {
		out = append(out, run)
	}
	y.mu.Unlock()
	for _, run := range out {
		<-run.done
	}
}

// edit changes each kept list in the file.
func (y *listYard) edit(change func(k *keptList)) {
	y.t.Helper()
	y.mu.Lock()
	defer y.mu.Unlock()
	lists := y.load()
	for id, k := range lists {
		change(&k)
		lists[id] = k
	}
	if err := y.save(lists); err != nil {
		y.t.Fatal(err)
	}
}

// said is lists in short: whom each is for, a + before a crew member, then its
// models or why it has none.
func said(k KindModels) []string {
	out := []string{}
	for _, l := range k.Lists {
		var who []string
		if l.New {
			who = append(who, "new")
		}
		who = append(who, l.Groups...)
		for _, c := range l.Crew {
			who = append(who, "+"+c)
		}
		out = append(out, strings.Join(who, " ")+": "+strings.Join(append(ModelIDs(l.Rows), l.Unknown), " "))
	}
	return out
}

func (y *listYard) want(what string, got, want []string) {
	y.t.Helper()
	if !slices.Equal(got, want) {
		y.t.Errorf("%s: %q, want %q", what, got, want)
	}
}

// Each line of the table a list is read by: one that is not there, or was read
// before its program or a file of it changed, is waited for; a fresh one is
// answered as it is; an older one is answered at once and read again behind the
// answer, whatever becomes of the call. A read that gives nothing keeps the
// rows and their time, and says why.
func TestModelListsAreReadByTheirState(t *testing.T) {
	y := newListYard(t)
	empty := y.file("empty.env")
	h, _ := Lookup("opencode")
	if w := y.ModelLists.want(h, modelUser{envFile: empty}, envFiles{}); w.EnvFile != empty || w.EnvAt != changedAt(empty) {
		t.Fatalf("an empty env file for models.env is %+v, want its path and time kept", w.listState)
	}
	env := y.file("signalman.env", "ZHIPU_API_KEY=one")
	y.member("signalman", map[string]any{"kind": "opencode", "env_file": env})
	ask := ModelAsk{Kind: "opencode", Crew: "signalman"}
	const behind = -1 // a run behind the answer may have begun by now or not
	step := func(what, list string, runs int) ListedModels {
		t.Helper()
		got := y.ask(ask)["opencode"]
		y.want(what, said(got), []string{"+signalman: " + list})
		if ran := y.ran("opencode"); runs != behind && len(ran) != runs {
			t.Errorf("%s: the tool ran %d times, want %d", what, len(ran), runs)
		}
		if len(got.Lists) == 0 {
			t.FailNow()
		}
		return got.Lists[0]
	}
	older := func(k *keptList) { k.ReadAt = k.ReadAt.Add(-modelsFresh) }

	y.tool("opencode", "echo not signed in >&2; exit 1")
	if l := step("a first read that fails", "not signed in", 1); !l.ReadAt.IsZero() || l.Rows == nil {
		t.Errorf("a list with no rows: %+v", l)
	}
	y.want("a failed first read is not kept", said(y.ask(ModelAsk{Skip: true})["opencode"]), []string{})
	y.tool("opencode", "echo zai/a")
	step("none", "zai/a ", 2)
	y.tool("opencode", "echo zai/b")
	step("fresh", "zai/a ", 2)
	y.ModelLists = NewModelLists(y.home)
	step("fresh, by a new keeper of the home", "zai/a ", 2)

	y.edit(older)
	gate := filepath.Join(y.dir, "go")
	y.tool("opencode", "while [ ! -e '"+gate+"' ]; do sleep 0.01; done; echo zai/b")
	ctx, cancel := context.WithCancel(t.Context())
	got, err := y.answer(ctx, ask)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	y.want("older", said(got["opencode"]), []string{"+signalman: zai/a "})
	y.file(gate)
	y.settle()
	step("after the run behind the answer", "zai/b ", 3)

	y.tool("opencode", "echo zai/c")
	if err := os.Chtimes(env, time.Time{}, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	step("the env file changed", "zai/c ", 4)
	y.edit(func(k *keptList) { k.ProgramAt-- })
	y.tool("opencode", "echo zai/d")
	was := step("the program changed", "zai/d ", 5)

	y.edit(older)
	// The tool is held again, or the answer could already say that it failed.
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	y.tool("opencode", "while [ ! -e '"+gate+"' ]; do sleep 0.01; done; echo loading >&2; echo '  no network  ' >&2; echo >&2; exit 1")
	step("older, before a read that fails", "zai/d ", behind)
	y.file(gate)
	y.settle()
	if l := step("after a read that failed", "zai/d no network", behind); !l.ReadAt.Equal(was.ReadAt.Add(-modelsFresh)) {
		t.Errorf("the rows are of %s, want the time they were read, %s", l.ReadAt, was.ReadAt.Add(-modelsFresh))
	}
	y.settle()
	y.edit(func(k *keptList) { k.ProgramAt-- })
	y.tool("opencode", "echo a new form of output")
	step("a tool that finds nothing", "zai/d it listed no models", 8)
	if k := y.ask(ModelAsk{Skip: true})["opencode"]; len(k.Models) != 0 || k.Unknown != "not asked" {
		t.Errorf("skip_models: models %v, unknown %q", k.Models, k.Unknown)
	}

	y.tool("opencode", "echo zai/e")
	y.file(y.path(), "{")
	step("a file that does not read", "zai/e ", 9)
}

// Two calls at once share one run, which does not end with the call that
// began it.
func TestModelListsShareARun(t *testing.T) {
	y := newListYard(t)
	gate := filepath.Join(y.dir, "go")
	y.tool("opencode", "while [ ! -e '"+gate+"' ]; do sleep 0.01; done; echo zai/a")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := y.answer(ctx, ModelAsk{Kind: "opencode"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("a call that ended: %v", err)
	}
	h, _ := Lookup("opencode")
	w := y.ModelLists.want(h, modelUser{login: "jo"}, envFiles{})
	w.ProgramAt = changedAt(filepath.Join(y.dir, "opencode"))
	if first, second := y.read(t.Context(), w), y.read(t.Context(), w); first == nil || first != second {
		t.Fatalf("two calls wait for the runs %p and %p, want one", first, second)
	}
	y.file(gate)
	y.want("the shared list", said(y.ask(ModelAsk{Kind: "opencode"})["opencode"]), []string{"new: zai/a "})
	y.want("the runs", y.ran("opencode"), []string{"-"})
}

// What the file holds is paths, times and rows: no value of an env file or a
// key file, one the tool printed as it failed included, and no one else may
// read it.
func TestModelListsKeepNoValue(t *testing.T) {
	y := newListYard(t)
	y.key("codex", "jo", "CODEX_API_KEY=sk-of-the-key-file")
	y.member("signalman", map[string]any{"kind": "opencode", "env_file": y.file("s.env", "ZHIPU_API_KEY=sk-of-the-env-file", "EMPTY=")})
	y.tool("codex", `echo '{"models":[{"slug":"gpt","visibility":"list"}]}'`)
	y.tool("opencode", "echo zai/a")
	y.ask(ModelAsk{Kind: "codex"})
	y.ask(ModelAsk{Kind: "opencode", Crew: "signalman"})
	long := strings.Repeat("é", modelsSaid+50)
	y.tool("codex", "echo "+long+" >&2; echo refused: $CODEX_API_KEY >&2; exit 1")
	y.tool("opencode", "printf 'bad key \\033%s\\n' $ZHIPU_API_KEY >&2; exit 1")
	y.edit(func(k *keptList) { k.ReadAt = k.ReadAt.Add(-modelsFresh) })
	y.ask(ModelAsk{Kind: "codex"})
	y.ask(ModelAsk{Kind: "opencode", Crew: "signalman"})
	y.settle()
	got := y.ask(ModelAsk{Skip: true})
	y.want("codex", said(got["codex"]), []string{"new +signalman: gpt " + strings.Repeat("é", modelsSaid)})
	y.want("opencode", said(got["opencode"]), []string{"+signalman: zai/a exit status 1"})
	body, err := os.ReadFile(y.path())
	if err != nil || strings.Contains(string(body), "sk-of") || !json.Valid(body) {
		t.Errorf("models.json (%v): %s", err, body)
	}
	if info, err := os.Stat(y.path()); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("models.json: %v, %v; want mode 0600", info.Mode(), err)
	}
	if left, _ := filepath.Glob(filepath.Join(y.home, ".models-*")); left != nil {
		t.Errorf("left behind: %v", left)
	}
}

// A call for one list runs one tool, with that member's files, however many
// lists the yard could have, and a call that skips the tools runs none.
func TestModelListsReadOnlyTheOneAskedFor(t *testing.T) {
	y := newListYard(t)
	y.key("codex", "jo", "CODEX_API_KEY=jo")
	for _, name := range []string{"ada", "hal", "sam"} {
		env := y.file(name+".env", "ZHIPU_API_KEY="+name)
		y.group(name+"s", map[string]any{"kind": "opencode", "env_file": env})
		y.member(name, map[string]any{"kind": "codex", "env_file": env})
	}
	y.tool("opencode", `echo "zai/$ZHIPU_API_KEY"`)
	y.tool("codex", "exit 1")
	y.tool("claude", "exit 1")
	for kind, k := range y.ask(ModelAsk{Skip: true}) {
		if k.Lists == nil || len(k.Lists) != 0 {
			t.Errorf("%s with nothing kept: %#v, want an empty list", kind, k.Lists)
		}
	}
	y.want("the one asked for", said(y.ask(ModelAsk{Kind: "opencode", Crew: "hal"})["opencode"]), []string{"hals +hal: zai/hal "})
	got := y.ask(ModelAsk{Skip: true})
	y.want("the one kept", said(got["opencode"]), []string{"hals +hal: zai/hal "})
	y.want("codex", said(got["codex"]), []string{})
	y.want("opencode's runs", y.ran("opencode"), []string{"hal"})
	y.want("the others' runs", append(y.ran("codex"), y.ran("claude")...), nil)
}

// Whose list it is, by the files a session's login comes from.
func TestModelListsSayWhomTheyAreFor(t *testing.T) {
	opencode := `echo opencode/free; [ -z "$ZHIPU_API_KEY" ] || echo "zai/$ZHIPU_API_KEY"`
	codex := `echo '{"models":[{"slug":"gpt'"$CODEX_API_KEY"'","visibility":"list"}]}'`
	yard := func(t *testing.T) *listYard {
		y := newListYard(t)
		y.tool("opencode", opencode)
		y.tool("codex", codex)
		return y
	}
	t.Run("a key no login_env names", func(t *testing.T) {
		y := yard(t)
		shared := y.file("b.env", "ZHIPU_API_KEY=b")
		y.member("ada", map[string]any{"kind": "opencode", "env_file": y.file("a.env", "ZHIPU_API_KEY=a")})
		y.member("hal", map[string]any{"kind": "opencode", "env_file": shared})
		y.member("sam", map[string]any{"kind": "opencode", "env_file": shared})
		got := y.ask(ModelAsk{})["opencode"]
		y.want("lists", said(got), []string{"new: opencode/free ", "+ada: opencode/free zai/a ", "+hal +sam: opencode/free zai/b "})
		y.want("models, for a kind that only members with an env file run", got.Models, []string{"opencode/free"})
		if ran := y.ran("opencode"); len(ran) != 3 {
			t.Errorf("the tool ran with %q, want once for each list", ran)
		}
	})
	t.Run("a move to another harness", func(t *testing.T) {
		y := yard(t)
		cfg := map[string]any{"kind": "claude", "env_file": y.file("a.env", "ZHIPU_API_KEY=a")}
		y.member("ada", cfg)
		want := []string{"+ada: opencode/free zai/a "}
		y.want("before", said(y.ask(ModelAsk{Kind: "opencode", Crew: "ada"})["opencode"]), want)
		y.crew = nil
		cfg["kind"] = "opencode"
		y.member("ada", cfg)
		y.want("after", said(y.ask(ModelAsk{Kind: "opencode", Crew: "ada"})["opencode"]), want)
		y.want("runs", append(y.ran("opencode"), y.ran("codex")...), []string{"a"})
	})
	t.Run("an env file that moves no login", func(t *testing.T) {
		y := yard(t)
		y.group("builders", map[string]any{"kind": "codex", "env_file": y.file("a.env", "ZHIPU_API_KEY=a")})
		y.group("keepers", map[string]any{"kind": "codex"})
		y.want("codex", said(y.ask(ModelAsk{Kind: "codex", Group: "builders"})["codex"]), []string{"new builders keepers: gpt "})
		y.want("codex is not given it", y.ran("codex"), []string{"-"})
		y.want("opencode", said(y.ask(ModelAsk{Kind: "opencode", Group: "builders"})["opencode"]), []string{"builders: opencode/free zai/a "})
	})
	t.Run("a login with a key file", func(t *testing.T) {
		y := yard(t)
		y.key("codex", "ada", "CODEX_API_KEY=-ada", "ZHIPU_API_KEY=not a login of codex")
		y.group("adas", map[string]any{"kind": "codex", "login_for": "ada"})
		y.group("own", map[string]any{"kind": "codex", "login_for": "ada", "env_file": y.file("o.env", "CODEX_API_KEY=-own")})
		y.group("builders", map[string]any{"kind": "codex"})
		got := y.ask(ModelAsk{})["codex"]
		y.want("lists", said(got), []string{"new builders: gpt ", "adas: gpt-ada ", "own: gpt-own "})
		y.mu.Lock()
		defer y.mu.Unlock()
		for id := range y.load() {
			if id.EnvFile != "" && id.KeyFile != "" {
				t.Errorf("the key file counts beside an env file that sets the key: %+v", id)
			}
		}
	})
	t.Run("a member not made yet", func(t *testing.T) {
		y := yard(t)
		y.key("codex", "jo", "CODEX_API_KEY=-jo")
		got := y.ask(ModelAsk{Kind: "codex"})
		y.want("the operator's", said(got["codex"]), []string{"new: gpt-jo "})
		y.want("models", got["codex"].Models, []string{"gpt-jo"})
		if got["opencode"].Unknown != "not in use" || got["claude"].Unknown != "not in use" {
			t.Errorf("kinds nobody runs: %q, %q", got["opencode"].Unknown, got["claude"].Unknown)
		}
	})
	t.Run("a file that does not read", func(t *testing.T) {
		y := yard(t)
		open := y.file("open.env", "ZHIPU_API_KEY=a")
		cfg := map[string]any{"kind": "opencode", "env_file": open}
		y.member("ada", cfg)
		y.member("hal", map[string]any{"kind": "opencode", "env_file": filepath.Join(y.dir, "none.env")})
		y.member("sam", map[string]any{"kind": "opencode", "env_file": y.file("bad.env", "ZHIPU_API_KEY")})
		y.ask(ModelAsk{Kind: "opencode", Crew: "ada"})
		if err := os.Chmod(open, 0o644); err != nil {
			t.Fatal(err)
		}
		y.want("lists", said(y.ask(ModelAsk{})["opencode"]), []string{"new: opencode/free ",
			"+ada: the env file is open to others (mode 0644); chmod 600 it",
			"+hal: the env file: no such file or directory", "+sam: the env file line 1: want KEY=VALUE"})
		y.want("runs", y.ran("opencode"), []string{"a", "-"})
		if err := os.Chmod(open, 0o600); err != nil {
			t.Fatal(err)
		}
		y.want("ada's, kept all the while", said(y.ask(ModelAsk{Kind: "opencode", Crew: "ada"})["opencode"])[1:2], []string{"+ada: opencode/free zai/a "})
		if err := os.Chmod(y.key("codex", "jo", "CODEX_API_KEY=k"), 0o640); err != nil {
			t.Fatal(err)
		}
		y.crew = nil
		y.want("a key file", said(y.ask(ModelAsk{Kind: "codex"})["codex"]), []string{"new: the key file is open to others (mode 0640); chmod 600 it"})
		y.want("codex's runs", y.ran("codex"), nil)
	})
	t.Run("a file no longer named", func(t *testing.T) {
		y := yard(t)
		y.member("ada", map[string]any{"kind": "opencode", "env_file": y.file("a.env", "ZHIPU_API_KEY=a")})
		y.ask(ModelAsk{Kind: "opencode", Crew: "ada"})
		y.crew = nil
		y.member("ada", map[string]any{"kind": "opencode"})
		y.want("lists", said(y.ask(ModelAsk{Skip: true})["opencode"]), []string{})
		y.ask(ModelAsk{Kind: "opencode"})
		if body, err := os.ReadFile(y.path()); err != nil || strings.Contains(string(body), "a.env") {
			t.Errorf("after the next write (%v): %s", err, body)
		}
	})
	t.Run("a kind that is not installed", func(t *testing.T) {
		y := yard(t)
		y.member("ada", map[string]any{"kind": "grok"})
		got := y.ask(ModelAsk{Kind: "grok", Crew: "ada"})["grok"]
		if len(got.Lists) != 0 || got.Unknown != "not installed" {
			t.Errorf("grok: %+v", got)
		}
	})
}

// A setting that its own list lacks is named, and none where the list cannot
// tell: there is none, it holds examples, or a command may change the login.
func TestModelListsNameWhatTheyLack(t *testing.T) {
	y := newListYard(t)
	y.tool("codex", `echo '{"models":[{"slug":"luna","visibility":"list","supported_reasoning_levels":[{"effort":"low"}]},{"slug":"plain","visibility":"list"}]}'`)
	y.tool("claude", `echo "  --model <model>  'opus'"`)
	cases := map[string]struct {
		cfg  map[string]any
		want []string
	}{
		"listed":      {map[string]any{"kind": "codex", "model": "luna", "effort": "low"}, []string{}},
		"model":       {map[string]any{"kind": "codex", "model": "sol", "effort": "low"}, []string{"model"}},
		"effort":      {map[string]any{"kind": "codex", "model": "luna", "effort": "high"}, []string{"effort"}},
		"kind-level":  {map[string]any{"kind": "codex", "model": "plain", "effort": "high"}, []string{}},
		"no-level":    {map[string]any{"kind": "codex", "model": "plain", "effort": "most"}, []string{"effort"}},
		"default":     {map[string]any{"kind": "codex", "effort": "high"}, []string{}},
		"partial":     {map[string]any{"kind": "claude", "model": "claude-opus-5-6"}, []string{}},
		"env-command": {map[string]any{"kind": "codex", "model": "sol", "env_command": "/bin/false"}, []string{}},
	}
	for name, c := range cases {
		y.group(name, c.cfg)
		y.member(name, c.cfg)
	}
	for name, unlisted := range y.ask(ModelAsk{Skip: true})["codex"].Crew {
		if unlisted == nil || len(unlisted) != 0 {
			t.Errorf("%s with nothing kept: %#v", name, unlisted)
		}
	}
	got := y.ask(ModelAsk{})
	if k := got["claude"]; len(k.Lists) != 1 || !k.Lists[0].Partial {
		t.Errorf("claude's list is not said to be partial: %+v", k.Lists)
	}
	for name, c := range cases {
		k := got[c.cfg["kind"].(string)]
		y.want("group "+name, k.Groups[name], c.want)
		y.want("crew "+name, k.Crew[name], c.want)
	}
}

// Listed is what the store takes of the kept lists: the ids and the levels of
// all the lists of a kind, every login's, each once. A home with no file, or
// one that does not read, names none.
func TestModelListsAreListedForTheStore(t *testing.T) {
	t.Parallel()
	lists := NewModelLists(t.TempDir())
	listed := func(kind string, models, efforts []string) {
		t.Helper()
		if m, e := lists.Listed(kind); !slices.Equal(m, models) || !slices.Equal(e, efforts) {
			t.Errorf("Listed(%q) = %q, %q, want %q, %q", kind, m, e, models, efforts)
		}
	}
	listed("codex", nil, nil)
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(lists.path(), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"lists":[{"kind":"codex","rows":[{"id":"b","efforts":["low","high"]}]},
		{"kind":"codex","env_file":"/env","rows":[{"id":"a","efforts":["ultra","low"]},{"id":"b","efforts":[]}]},
		{"kind":"claude","rows":[{"id":"c","efforts":["max"]}]}]}`)
	listed("codex", []string{"a", "b"}, []string{"high", "low", "ultra"})
	listed("claude", []string{"c"}, []string{"max"})
	listed("kimi", nil, nil)
	write(`{"lists":`)
	listed("codex", nil, nil)
}

func TestModelAsksRefused(t *testing.T) {
	y := newListYard(t)
	y.group("builders", nil)
	y.member("ada", nil)
	y.groups = append(y.groups, store.Group{Name: "night", Runner: "exec"})
	for want, asks := range map[string][]ModelAsk{
		"skip_models runs no tool":           {{Skip: true, Kind: "codex"}, {Skip: true, Group: "builders"}, {Skip: true, Crew: "ada"}},
		"asked for with a kind":              {{Group: "builders"}, {Crew: "ada"}},
		"not for both":                       {{Kind: "codex", Group: "builders", Crew: "ada"}, {Group: "builders", Crew: "ada"}},
		"harness kind nope: not found":       {{Kind: "nope"}},
		"group ada that runs a harness":      {{Kind: "codex", Group: "ada"}},
		"group night that runs a harness":    {{Kind: "codex", Group: "night"}},
		"crew member builders that runs a h": {{Kind: "codex", Crew: "builders"}},
	} {
		for _, ask := range asks {
			if _, err := y.answer(t.Context(), ask); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%+v: %v, want a refusal that says %q", ask, err, want)
			}
		}
	}
	if len(y.ran("codex")) != 0 {
		t.Error("a refused call ran a tool")
	}
}
