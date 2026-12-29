package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/limits"
	"yardr.dev/yardr/internal/scripttest"
	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/internal/testload"
)

// The tests' stores do not wait for the disk (store.NoSyncEnv). storetest
// says so for every other package's; it imports this one, so here it is
// said again.
func TestMain(m *testing.M) {
	if mode := os.Getenv(strayEnv); mode != "" {
		stray(mode)
	}
	if os.Getenv(store.NoSyncEnv) == "" {
		os.Setenv(store.NoSyncEnv, "1")
	}
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "GIT_") {
			os.Unsetenv(k)
		}
	}
	testload.PreferRealGit()
	code := m.Run()
	scripttest.Remove()
	os.Exit(code)
}

func checkProvidersKindsSayInstallLoginAndKeyStatus(t *testing.T) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "yard.db"), agents.Catalogue())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	ctx := context.Background()

	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.SetSetting(ctx, store.OperatorSetting, "jo", "jo"))

	bin := t.TempDir()
	claude := filepath.Join(bin, "claude")
	must(os.WriteFile(claude, []byte("#!/bin/sh\n"), 0o755))
	t.Setenv("PATH", bin)

	oldInstalled := providerInstalled
	oldGOOS, oldGOARCH := providerGOOS, providerGOARCH
	t.Cleanup(func() {
		providerInstalled = oldInstalled
		providerGOOS, providerGOARCH = oldGOOS, oldGOARCH
	})
	providerInstalled = agents.Installed
	providerGOOS, providerGOARCH = "darwin", "arm64"

	key, err := store.HarnessKeyFile(st.HomeDir(), "claude", "jo")
	must(err)
	must(os.MkdirAll(filepath.Dir(key), 0o700))
	must(os.WriteFile(key, []byte("ANTHROPIC_API_KEY=stand-in-key\n"), 0o600))

	board, err := providersBoard(ctx, st, agents.NewModelLists(st.HomeDir()), agents.ModelAsk{})
	must(err)
	byKind := map[string]ProviderKind{}
	for _, row := range board.Kinds {
		byKind[row.Kind] = row
	}
	claudeRow := byKind["claude"]
	if !claudeRow.Installed || !claudeRow.Fetch || claudeRow.SignedIn != "key" ||
		!slices.Equal(claudeRow.Ways, []string{"Claude subscription", "Anthropic Console (API usage billing)", "API key"}) {
		t.Errorf("claude row = %+v", claudeRow)
	}
	codexRow := byKind["codex"]
	if codexRow.Installed || !codexRow.Fetch || !slices.Equal(codexRow.Ways, []string{"ChatGPT", "API key"}) || codexRow.SignedIn != "" {
		t.Errorf("codex row = %+v", codexRow)
	}
	copilotRow := byKind["copilot"]
	if copilotRow.Installed || !copilotRow.Fetch || !slices.Equal(copilotRow.Ways, []string{"GitHub"}) {
		t.Errorf("copilot row = %+v", copilotRow)
	}
	if byKind["kimi"].Fetch {
		t.Errorf("kimi row has a fetch: %+v", byKind["kimi"])
	}

	must(st.LogDispatch(ctx, "", "session_harness_error", "yard", map[string]any{"kind": "codex", "reason": store.ReasonNotLoggedIn}))
	must(st.LogDispatch(ctx, "", "login_led", "yard", map[string]any{"kind": "codex", "step": "logged_in_elsewhere"}))
	inUse := map[string]bool{"codex": false, "kimi": true}
	signedIn, err := limits.SignedIns(ctx, st, st.HomeDir(), inUse)
	must(err)
	if signedIn["codex"] != "login" {
		t.Errorf("codex signed_in after logged_in_elsewhere = %q, want login", signedIn["codex"])
	}

	must(st.LogDispatch(ctx, "", "session_harness_error", "yard", map[string]any{"kind": "kimi", "reason": store.ReasonNotLoggedIn}))
	signedIn, err = limits.SignedIns(ctx, st, st.HomeDir(), inUse)
	must(err)
	if signedIn["kimi"] != "" {
		t.Errorf("kimi signed_in after latest error = %q, want empty", signedIn["kimi"])
	}
	must(st.LogDispatch(ctx, "", "login_led", "yard", map[string]any{"kind": "kimi", "step": "logged_in_elsewhere"}))
	signedIn, err = limits.SignedIns(ctx, st, st.HomeDir(), inUse)
	must(err)
	if signedIn["kimi"] != "login" {
		t.Errorf("kimi signed_in after later login = %q, want login", signedIn["kimi"])
	}

	// It is the operator's: another login of the kind, lost or made, says
	// nothing of it.
	must(st.LogDispatch(ctx, "", "session_harness_error", "yard", map[string]any{"kind": "kimi", "reason": store.ReasonNotLoggedIn, "login": "env:ada"}))
	must(st.LogDispatch(ctx, "", "session_harness_error", "yard", map[string]any{"kind": "codex", "reason": store.ReasonNotLoggedIn}))
	must(st.LogDispatch(ctx, "", "login_led", "yard", map[string]any{"kind": "codex", "step": "logged_in", "login": "env:ada"}))
	signedIn, err = limits.SignedIns(ctx, st, st.HomeDir(), inUse)
	must(err)
	if signedIn["kimi"] != "login" || signedIn["codex"] != "" {
		t.Errorf("signed_in with another login of kimi lost and one of codex made = %v, want login of kimi alone", signedIn)
	}

	// The machine's login of claude is lost and the operator gives a key in its
	// place, which jo's key file holds. The lost one is listed while something
	// may run on it, or nothing runs claude at all.
	claudeIs := func(what string, listed bool) {
		t.Helper()
		status, err := providerStatus(ctx, st)
		must(err)
		got := slices.ContainsFunc(status.SignedOut, func(r SignedOutKind) bool { return r.Kind == "claude" && r.Login == "ambient" })
		if got != listed {
			t.Errorf("%s: claude's lost machine login listed = %v, want %v: %+v", what, got, listed, status.SignedOut)
		}
	}
	group := func(name string, config map[string]any) {
		t.Helper()
		must(st.PutGroup(ctx, store.Group{Name: name, Runner: "herdr", Config: config, Limit: 1}, "jo"))
	}
	porter := func(config map[string]any) {
		t.Helper()
		_, err := st.PutCrew(ctx, store.CrewMember{Name: "porter", Runner: "herdr", Config: config}, "jo")
		must(err)
	}
	must(st.LogDispatch(ctx, "", "session_harness_error", "yard", map[string]any{"kind": "claude", "reason": store.ReasonNotLoggedIn, "login": "ambient"}))
	must(st.LogDispatch(ctx, "", "login_led", "yard", map[string]any{"kind": "claude", "step": "logged_in",
		"login": limits.EnvScope([]string{"ANTHROPIC_API_KEY=stand-in-key"})}))
	group("coders", map[string]any{"kind": "codex"})
	claudeIs("nothing runs claude", true)
	group("builders", map[string]any{"kind": "claude"})
	porter(map[string]any{"kind": "claude"})
	claudeIs("claude runs on the key alone, codex on the machine's login", false)
	board, err = providersBoard(ctx, st, agents.NewModelLists(st.HomeDir()), agents.ModelAsk{})
	must(err)
	if i := slices.IndexFunc(board.Kinds, func(r ProviderKind) bool { return r.Kind == "claude" }); board.Kinds[i].SignedIn != "key" {
		t.Errorf("claude signed_in = %q on the operator's key, want key", board.Kinds[i].SignedIn)
	}
	_, err = st.AddUser(ctx, "ada", "jo")
	must(err)
	group("night", map[string]any{"kind": "claude", "login_for": "ada"}) // ada has no key file
	claudeIs("a group still on the machine's login", true)
	group("night", map[string]any{"kind": "claude"})
	claudeIs("that group on the key too", false)
	porter(map[string]any{"kind": "claude", "env_command": "true"})
	claudeIs("a crew member whose env_command may print any login", true)
}

func TestProvidersListsGroupsCrewAndModels(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "yard.db"), agents.Catalogue())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	ctx := context.Background()
	empty, err := providersBoard(ctx, st, agents.NewModelLists(st.HomeDir()), agents.ModelAsk{})
	if err != nil {
		t.Fatal(err)
	}
	if empty.Accounts == nil || len(empty.Accounts) != 0 {
		t.Fatalf("empty accounts = %v, want an empty list", empty.Accounts)
	}
	if empty.Providers == nil || len(empty.Providers) != 0 {
		t.Fatalf("empty providers = %v, want an empty list", empty.Providers)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.SetSetting(ctx, store.DefaultKindSetting, "claude", "jo"))
	// A source that maps claude and nothing else: keepers burns a provider no
	// source lists, coder is of a kind none maps.
	_, err = st.PutSource(ctx, "quokka.yaml", "name: quokka\nlimits:\n  command: [quokka-limits, \"{provider}\", --json]\n  kinds: { claude: claude }\n", "jo")
	must(err)
	must(st.PutGroup(ctx, store.Group{Name: "builders", Runner: "herdr", Config: map[string]any{"kind": "claude", "model": "opus"}}, "jo"))
	must(st.PutGroup(ctx, store.Group{Name: "keepers", Runner: "herdr", Config: map[string]any{"kind": "claude", "provider": "claude-team"}}, "jo"))
	if _, err := st.AddRoute(ctx, store.Route{Stage: "new", Group: "builders"}, "jo"); err != nil {
		t.Fatal(err)
	}
	_, err = st.PutCrew(ctx, store.CrewMember{Name: "yardmaster", Runner: "herdr", Config: map[string]any{"model": "sonnet"}}, "jo")
	must(err)
	_, err = st.PutCrew(ctx, store.CrewMember{Name: "coder", Runner: "herdr", Config: map[string]any{"kind": "codex"}}, "jo")
	must(err)

	oldInstalled := providerInstalled
	t.Cleanup(func() { providerInstalled = oldInstalled })
	providerInstalled = func(kind string) bool { return kind == "claude" || kind == "codex" }
	bin := t.TempDir()
	ran := filepath.Join(bin, "ran")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	scripttest.Write(t, filepath.Join(bin, "claude"), "echo claude >>'"+ran+"'\necho \"  --model <model>  'opus' or 'sonnet'\"\n")
	scripttest.Write(t, filepath.Join(bin, "codex"), "echo codex >>'"+ran+"'\necho model list unavailable >&2\nexit 1\n")

	board, err := providersBoard(ctx, st, agents.NewModelLists(st.HomeDir()), agents.ModelAsk{})
	if err != nil {
		t.Fatal(err)
	}
	var claude *ProviderKind
	for i := range board.Kinds {
		if board.Kinds[i].Kind == "claude" {
			claude = &board.Kinds[i]
		}
		if board.Kinds[i].Kind == "grok" && board.Kinds[i].ModelsUnknown != "not in use" {
			t.Errorf("grok models_unknown = %q, want not in use", board.Kinds[i].ModelsUnknown)
		}
	}
	if claude == nil {
		t.Fatal("claude kind absent")
	}
	if claude.KnownAs != "Claude" {
		t.Errorf("claude known_as = %q, want Claude", claude.KnownAs)
	}
	if !claude.InUse || claude.SignedIn != "login" || len(claude.Groups) != 2 || claude.Groups[0].Name != "builders" || claude.Groups[0].Model != "opus" ||
		len(claude.Crew) != 1 || claude.Crew[0].Name != "yardmaster" || claude.Crew[0].Model != "sonnet" {
		t.Fatalf("claude row = %+v", claude)
	}
	if !claude.Groups[0].Routed || claude.Groups[1].Routed || claude.Crew[0].Routed {
		t.Fatalf("claude routing = groups %+v, crew %+v; want builders routed only", claude.Groups, claude.Crew)
	}
	// What each burns: its setting where it has one, though no source lists
	// it, else its kind's mapping, the default kind's for yardmaster, else
	// nothing. The kind row still says who makes the harness.
	burns := map[string]string{}
	for _, row := range board.Kinds {
		for _, u := range row.Groups {
			burns["group "+u.Name] = u.Provider
		}
		for _, u := range row.Crew {
			burns["crew "+u.Name] = u.Provider
		}
	}
	wantBurns := map[string]string{"group builders": "claude", "group keepers": "claude-team", "crew yardmaster": "claude", "crew coder": ""}
	if !maps.Equal(burns, wantBurns) || claude.Maker != "Anthropic" {
		t.Errorf("providers burned = %v, claude made by %q, want %v and Anthropic", burns, claude.Maker, wantBurns)
	}
	// The makers table names the one word a source maps, and not the setting
	// that no source does.
	if want := []limits.ProviderName{{Name: "claude", Label: "Anthropic"}}; !slices.Equal(board.Providers, want) {
		t.Errorf("providers = %v, want %v", board.Providers, want)
	}
	if len(claude.Models) != 2 || claude.ModelsUnknown != "" {
		t.Fatalf("claude models = %v, unknown %q", claude.Models, claude.ModelsUnknown)
	}
	before, err := os.ReadFile(ran)
	must(err)
	api := newAPI(st, time.Second)
	result, _, err := invoke(ctx, api.methods["Providers"], json.RawMessage(`{"skip_models":true}`))
	if err != nil {
		t.Fatal(err)
	}
	short, ok := result.(*ProvidersBoard)
	if !ok {
		t.Fatalf("short Providers result = %T", result)
	}
	if !slices.Equal(board.Providers, short.Providers) {
		t.Fatalf("short providers = %v, want %v", short.Providers, board.Providers)
	}
	if len(short.Accounts) != 3 || !reflect.DeepEqual(board.Accounts, short.Accounts) {
		t.Errorf("short accounts = %+v, want the three of the whole answer: %+v", short.Accounts, board.Accounts)
	}
	for i := range board.Kinds {
		full := board.Kinds[i]
		shortRow := short.Kinds[i]
		if full.Kind != shortRow.Kind || full.Label != shortRow.Label || full.Maker != shortRow.Maker ||
			full.Installed != shortRow.Installed || full.Fetch != shortRow.Fetch || !slices.Equal(full.Ways, shortRow.Ways) ||
			full.SignedIn != shortRow.SignedIn || full.InUse != shortRow.InUse ||
			!reflect.DeepEqual(full.Groups, shortRow.Groups) || !reflect.DeepEqual(full.Crew, shortRow.Crew) {
			t.Errorf("short row changed: full %+v, short %+v", full, shortRow)
		}
		// Only claude's list was read, and it is kept for a call that reads none.
		if kept := len(shortRow.Lists); shortRow.Lists == nil || (shortRow.Kind == "claude") != (kept == 1) {
			t.Errorf("short %s lists = %#v", shortRow.Kind, shortRow.Lists)
		}
		if shortRow.Models == nil || len(shortRow.Models) != 0 || shortRow.ModelsUnknown != "not asked" {
			t.Errorf("short %s models = %#v, unknown %q", shortRow.Kind, shortRow.Models, shortRow.ModelsUnknown)
		}
	}
	if after, err := os.ReadFile(ran); err != nil || string(after) != string(before) {
		t.Errorf("skip_models ran a tool: %q, then %q (%v)", before, after, err)
	}
	var codex *ProviderKind
	for i := range board.Kinds {
		if board.Kinds[i].Kind == "codex" {
			codex = &board.Kinds[i]
		}
	}
	if codex == nil || !codex.InUse || len(codex.Crew) != 1 || codex.Crew[0].Name != "coder" ||
		codex.Crew[0].Model != "" || codex.ModelsUnknown != "model list unavailable" {
		t.Fatalf("codex row = %+v", codex)
	}
	// A word takes the first maker, by source name and then kind name, and
	// needs one: the unmapped makerless pi is absent.
	declare := func(name, kinds string) {
		t.Helper()
		text := "name: " + name + "\nlimits:\n  command: [" + name + "-limits, \"{provider}\", --json]\n  kinds: " + kinds + "\n"
		_, err := st.PutSource(ctx, name+".yaml", text, "jo")
		must(err)
	}
	declare("ant", "{ kimi: shared, codex: shared }")
	declare("bee", "{ grok: shared, copilot: github, pi: bare }")
	wantProviders := []limits.ProviderName{{Name: "claude", Label: "Anthropic"}, {Name: "github", Label: "GitHub"}, {Name: "shared", Label: "OpenAI"}}
	for range 20 {
		ordered, err := providersBoard(ctx, st, agents.NewModelLists(st.HomeDir()), agents.ModelAsk{})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ordered.Providers, wantProviders) {
			t.Fatalf("providers = %v, want %v", ordered.Providers, wantProviders)
		}
	}
	data, err := json.Marshal(board)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`{"name":"keepers","model":"","provider":"claude-team","routed":false,"unlisted":[]}`, `"providers":[{"name":"claude","label":"Anthropic"}]`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("board JSON lacks %s: %s", want, data)
		}
	}
	var encoded struct {
		Kinds []struct {
			Kind          string          `json:"kind"`
			Models        json.RawMessage `json:"models"`
			ModelsUnknown string          `json:"models_unknown"`
			ModelsEarlier string          `json:"models_earlier"`
		} `json:"kinds"`
	}
	if err := json.Unmarshal(data, &encoded); err != nil {
		t.Fatal(err)
	}
	for _, row := range encoded.Kinds {
		if row.Kind == "codex" {
			if string(row.Models) != `[]` || row.ModelsUnknown != "model list unavailable" {
				t.Fatalf("codex JSON row = %s", data)
			}
			checkProvidersKindsSayInstallLoginAndKeyStatus(t)
			return
		}
	}
	t.Fatalf("codex JSON row absent: %s", data)
}

// Providers takes whose list to read by name, in the order docs/api.md names
// its arguments, refuses what names none, and answers with no path of a file
// a login comes from, a file that does not read included.
func TestProvidersReadsTheListOfOneByName(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "yard.db"), agents.Catalogue())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	bin, files := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	scripttest.Write(t, filepath.Join(bin, "opencode"), "echo \"zai/$ZHIPU_API_KEY\"\n")
	oldInstalled := providerInstalled
	t.Cleanup(func() { providerInstalled = oldInstalled })
	providerInstalled = func(kind string) bool { return kind == "opencode" }
	must(st.SetSetting(ctx, store.OperatorSetting, "jo", "jo"))
	for _, name := range []string{"ada", "hal"} {
		env := filepath.Join(files, name+".env")
		must(os.WriteFile(env, []byte("ZHIPU_API_KEY="+name+"\n"), 0o600))
		_, err := st.PutCrew(ctx, store.CrewMember{Name: name, Runner: "herdr", Config: map[string]any{"kind": "opencode", "model": "zai/ada", "env_file": env}}, "jo")
		must(err)
	}
	must(st.PutGroup(ctx, store.Group{Name: "builders", Runner: "herdr", Config: map[string]any{"kind": "opencode", "env_file": filepath.Join(files, "ada.env")}}, "jo"))
	must(os.Chmod(filepath.Join(files, "hal.env"), 0o644))
	providers := newAPI(st, time.Second).methods["Providers"]
	ask := func(body string) (ProviderKind, string) {
		t.Helper()
		result, _, err := invoke(ctx, providers, json.RawMessage(body))
		must(err)
		data, err := json.Marshal(result)
		must(err)
		kinds := result.(*ProvidersBoard).Kinds
		return kinds[slices.IndexFunc(kinds, func(k ProviderKind) bool { return k.Kind == "opencode" })], string(data)
	}
	sock := socket(t)
	serve(t, sock, Handler(st, nil).ServeHTTP)
	clientRow, err := NewClient(sock).Providers(ctx, false, "opencode", "", "ada")
	must(err)
	clientKinds := clientRow.Kinds
	clientKind := clientKinds[slices.IndexFunc(clientKinds, func(k ProviderKind) bool { return k.Kind == "opencode" })]
	if len(clientKind.Lists) != 2 || !slices.Equal(agents.ModelIDs(clientKind.Lists[0].Rows), []string{"zai/ada"}) {
		t.Fatalf("typed Providers query = %+v, want ada's list and hal's unread list", clientKind.Lists)
	}
	row, data := ask(`{"kind":"opencode","crew":"ada"}`)
	if len(row.Lists) != 2 || !slices.Equal(row.Lists[0].Groups, []string{"builders"}) || !slices.Equal(row.Lists[0].Crew, []string{"ada"}) ||
		!slices.Equal(agents.ModelIDs(row.Lists[0].Rows), []string{"zai/ada"}) || len(row.Lists[1].Rows) != 0 || !strings.Contains(row.Lists[1].Unknown, "open to others") {
		t.Errorf("lists = %+v, want ada's with builders and hal's unread", row.Lists)
	}
	if strings.Contains(data, files) || strings.Contains(data, st.HomeDir()) || strings.Contains(data, ".env") {
		t.Errorf("the answer holds a path: %s", data)
	}
	must(os.Chmod(filepath.Join(files, "hal.env"), 0o600))
	row, _ = ask(`{"kind":"opencode","crew":"hal"}`)
	for _, u := range row.Crew {
		if want := map[string][]string{"ada": {}, "hal": {"model"}}[u.Name]; !slices.Equal(u.Unlisted, want) {
			t.Errorf("%s: unlisted %q, want %q", u.Name, u.Unlisted, want)
		}
	}
	for _, body := range []string{`{"group":"builders"}`, `{"crew":"ada"}`, `{"kind":"opencode","group":"builders","crew":"ada"}`,
		`{"skip_models":true,"kind":"opencode"}`, `{"skip_models":true,"group":"builders"}`, `{"skip_models":true,"crew":"ada"}`,
		`{"kind":"nope"}`, `{"kind":"opencode","group":"ada"}`, `{"kind":"opencode","crew":"nobody"}`} {
		if _, _, err := invoke(ctx, providers, json.RawMessage(body)); err == nil {
			t.Errorf("%s is answered, want a refusal", body)
		}
	}
}

// Routes carries what each link would do now, judged from the windows the
// daemon last told: the limits command of the source is never run, however
// the route reads its provider. A second source maps another kind to the same
// provider name, so the route must use the source that answers for its kind.
func TestRoutesJudgesNowWithoutTheLimitsCommand(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "yard.db"), agents.Catalogue())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	ran, cmd := filepath.Join(dir, "ran"), filepath.Join(dir, "limits")
	must(os.WriteFile(cmd, []byte("#!/bin/sh\ntouch '"+ran+"'\nexit 1\n"), 0o755))
	_, err = st.PutSource(ctx, "quokka.yaml", "name: quokka\nlimits:\n  command: ['"+cmd+"', \"{provider}\", --json]\n  kinds: { claude: anthropic }\n", "jo")
	must(err)
	_, err = st.PutSource(ctx, "alpha.yaml", "name: alpha\nlimits:\n  command: ['"+cmd+"', \"{provider}\", --json]\n  kinds: { kimi: anthropic }\n", "jo")
	must(err)
	must(st.LogDispatch(ctx, "", "limits_read", "yard", map[string]any{"source": "quokka", "provider": "anthropic", "login": "ambient",
		"windows": []map[string]any{{"label": "5h", "used_percent": 46}}, "unknown": ""}))
	must(st.LogDispatch(ctx, "", "limits_read", "yard", map[string]any{"source": "alpha", "provider": "anthropic", "login": "ambient",
		"windows": []map[string]any{{"label": "5h", "used_percent": 96}}, "unknown": ""}))
	must(st.PutGroup(ctx, store.Group{Name: "builders", Runner: "herdr", Config: map[string]any{"kind": "claude"}, Limit: 2}, "jo"))
	must(st.PutGroup(ctx, store.Group{Name: "spare-builders", Runner: "herdr", Config: map[string]any{"kind": "claude"}, Limit: 1}, "jo"))
	_, err = st.AddRoute(ctx, store.Route{Stage: "new", Group: "builders", When: "5h<40", Else: []store.RouteGroup{{Name: "spare-builders"}}}, "jo")
	must(err)

	rec := httptest.NewRecorder()
	Handler(st, nil).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/call/Routes", strings.NewReader("{}")))
	var reply struct {
		Result []struct {
			Group string `json:"group"`
			Now   []struct{ Group, State, Why string }
		} `json:"result"`
	}
	must(json.Unmarshal(rec.Body.Bytes(), &reply))
	if len(reply.Result) != 1 || reply.Result[0].Group != "builders" {
		t.Fatalf("Routes answered %s, want the one route", rec.Body.Bytes())
	}
	now := reply.Result[0].Now
	if len(now) != 2 || now[0].Group != "builders" || now[0].State != "held" || !strings.Contains(now[0].Why, "46%") ||
		now[1].Group != "spare-builders" || now[1].State != "takes" {
		t.Errorf("Routes' now = %+v, want builders held by its 5h window at 46%%, then spare-builders takes", now)
	}
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Routes ran the source's limits command (%v)", err)
	}
}

// ProviderStatus is read from the store alone, as the daemon told it: the
// latest limits_read of each provider and login that the daemon carried when
// it last started or has told of since, which source answers for
// each kind, the groups that start agents and may start none, and the kinds
// whose latest not_logged_in error no login_led has answered since. It runs
// no agent and no command, and no list of it is null.
func TestProviderStatusReadsTheStoreAlone(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "yard.db"), agents.Catalogue())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	empty, err := providerStatus(ctx, st)
	must(err)
	raw, err := json.Marshal(empty)
	must(err)
	for _, list := range []string{"limits", "paused", "signed_out"} {
		if !strings.Contains(string(raw), `"`+list+`":[]`) {
			t.Errorf("a yard that has told nothing answers %s, want %s an empty array", raw, list)
		}
	}

	// A source that answers for two kinds, as a limits file of the operator's
	// does, and the kinds no source names.
	_, err = st.PutSource(ctx, "quokka.yaml", "name: quokka\nlimits:\n  command: [quokka-limits, \"{provider}\", --json]\n  kinds: { claude: anthropic, kimi: moonshot }\n", "jo")
	must(err)
	told := func(provider, login, plan, unknown string, windows ...map[string]any) {
		t.Helper()
		if windows == nil {
			windows = []map[string]any{}
		}
		must(st.LogDispatch(ctx, "", "limits_read", "yard", map[string]any{
			"source": "quokka", "provider": provider, "login": login, "plan": plan, "windows": windows, "unknown": unknown}))
	}
	// Without a daemon start only the latest 500 readings count.
	told("moonshot", "env:old", "Pro", "")
	for range 500 {
		told("anthropic", "ambient", "Max", "")
	}
	resets := "2026-12-01T17:00:00Z"
	told("anthropic", "ambient", "Max", "", map[string]any{"label": "5h", "used_percent": 42, "resets_at": resets})
	told("anthropic", "env:2f8a", "Pro", "", map[string]any{"label": "5h", "used_percent": 7})
	told("anthropic", "ambient", "Max", "", map[string]any{"label": "5h", "used_percent": 46, "resets_at": resets},
		map[string]any{"label": "weekly", "model": "Fable", "used": 38, "limit": 100})
	told("moonshot", "ambient", "", "source quokka: limits command quokka-limits moonshot --json: exit status 1")

	// A paused group is one of agents with a limit of 0: a group of a kind
	// or a herdr group that names none, and no exec group.
	must(st.SetSetting(ctx, store.DefaultKindSetting, "claude", "jo"))
	for _, g := range []store.Group{
		{Name: "builders", Runner: "herdr", Config: map[string]any{"kind": "claude"}, Limit: 2},
		{Name: "night-builders", Runner: "herdr", Config: map[string]any{"kind": "codex"}, Limit: 2},
		{Name: "plain-builders", Runner: "herdr", Limit: 2},
		{Name: "land", Runner: "exec", Config: map[string]any{"cmd": "true"}, Limit: 2},
	} {
		must(st.PutGroup(ctx, g, "jo"))
		if g.Name != "builders" {
			// A limit of 0 put with a group is the runner's default; one
			// named in an edit pauses it.
			_, err := st.SetGroup(ctx, g.Name, store.GroupEdit{Limit: new(int)}, "jo")
			must(err)
		}
	}

	// A sign-in lost, and got back, by kind: codex was lost and led back in;
	// kimi was led in and lost again; claude was lost, asked about, and met
	// another error after; copilot was lost and logged in outside the yard,
	// which the daemon saw when its session worked again; pi was logged in
	// that way and lost again; grok never met it.
	harnessError := func(kind, reason, crew, group string) {
		t.Helper()
		data := map[string]any{"kind": kind, "reason": reason}
		if crew != "" {
			data["crew"] = crew
		}
		if group != "" {
			data["group"] = group
		}
		must(st.LogDispatch(ctx, "", "session_harness_error", "yard", data))
	}
	led := func(kind, step string) {
		t.Helper()
		must(st.LogDispatch(ctx, "", "login_led", "yard", map[string]any{"kind": kind, "step": step, "crew": "coder"}))
	}
	harnessError("codex", store.ReasonNotLoggedIn, "coder", "")
	led("codex", "logged_in")
	led("kimi", "logged_in")
	harnessError("kimi", store.ReasonNotLoggedIn, "", "night-builders")
	harnessError("claude", store.ReasonNotLoggedIn, "yardmaster", "")
	led("claude", "asked")
	harnessError("claude", store.ReasonRateLimited, "", "builders")
	harnessError("copilot", store.ReasonNotLoggedIn, "", "builders")
	led("copilot", "logged_in_elsewhere")
	harnessError("pi", store.ReasonNotLoggedIn, "", "builders")
	led("pi", "logged_in_elsewhere")
	harnessError("pi", store.ReasonNotLoggedIn, "", "night-builders")
	harnessError("grok", store.ReasonRateLimited, "", "builders")

	board, err := providerStatus(ctx, st)
	must(err)

	if len(board.Limits) != 3 {
		t.Fatalf("limits = %+v, want one row for each provider and login", board.Limits)
	}
	ambient, other, failed := board.Limits[0], board.Limits[1], board.Limits[2]
	if ambient.Source != "quokka" || ambient.Provider != "anthropic" || ambient.Login != "ambient" || ambient.Plan != "Max" ||
		len(ambient.Windows) != 2 || *ambient.Windows[0].UsedPercent != 46 || ambient.Windows[1].Model != "Fable" || ambient.At.IsZero() {
		t.Errorf("the ambient login's row is %+v, want the later of its two events, windows and all", ambient)
	}
	if other.Provider != "anthropic" || other.Login != "env:2f8a" || other.Plan != "Pro" || len(other.Windows) != 1 {
		t.Errorf("the other login's row is %+v, want its own", other)
	}
	if failed.Provider != "moonshot" || failed.Windows == nil || len(failed.Windows) != 0 || failed.Plan != "" || !strings.Contains(failed.Unknown, "exit status 1") {
		t.Errorf("the failed provider's row is %+v, want its words and no windows (an empty array)", failed)
	}

	// A daemon that starts says which logins it carries, and a row of another
	// that was told before that start is left out: a login it no longer reads
	// gets no more events, which no age tells from a quiet one it does read. A
	// start that says none, or says it in no list of strings, leaves every
	// row, and the latest start decides, whether the daemon was started or
	// replaced.
	limitsAre := func(what string, want ...string) {
		t.Helper()
		board, err := providerStatus(ctx, st)
		must(err)
		var got []string
		for _, row := range board.Limits {
			got = append(got, row.Provider+" "+row.Login)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: limits rows are %v, want %v", what, got, want)
		}
	}
	start := func(kind string, data map[string]any) {
		t.Helper()
		must(st.LogDispatch(ctx, "", kind, "yard", data))
	}
	start("daemon_started", map[string]any{"to": "v1"})
	limitsAre("a start that lists no logins", "anthropic ambient", "anthropic env:2f8a", "moonshot ambient")
	start("daemon_replaced", map[string]any{"from": "v1", "to": "v2", "logins": []string{"ambient"}})
	limitsAre("a start that carries ambient alone, over the one before it", "anthropic ambient", "moonshot ambient")
	told("anthropic", "env:7b3e", "Pro", "")
	limitsAre("a login not carried, told since that start", "anthropic ambient", "anthropic env:7b3e", "moonshot ambient")
	start("daemon_started", map[string]any{"to": "v3", "logins": []string{"ambient", "env:2f8a"}})
	limitsAre("a later start that carries another login", "anthropic ambient", "anthropic env:2f8a", "moonshot ambient")
	start("daemon_replaced", map[string]any{"from": "v3", "to": "v4", "logins": []any{"ambient", 5}})
	limitsAre("a start whose logins are no list of strings", "anthropic ambient", "anthropic env:2f8a", "anthropic env:7b3e", "moonshot ambient")
	start("daemon_started", map[string]any{"to": "v5", "logins": []any{"ambient", nil}})
	limitsAre("a start whose logins contain null", "anthropic ambient", "anthropic env:2f8a", "anthropic env:7b3e", "moonshot ambient")

	start("daemon_started", map[string]any{"logins": []string{"ambient"}})
	told("moonshot", "ambient", "Pro", "")
	for range 600 {
		told("anthropic", "ambient", "Max", "")
	}
	limitsAre("a quiet provider since the last start", "anthropic ambient", "moonshot ambient")

	if len(board.Kinds) != len(agents.Harnesses) {
		t.Fatalf("kinds = %+v, want one for each of the %d harness kinds", board.Kinds, len(agents.Harnesses))
	}
	for i, row := range board.Kinds {
		if row.Kind != agents.Harnesses[i].Kind {
			t.Fatalf("kind %d is %s, want %s: the harnesses' order", i, row.Kind, agents.Harnesses[i].Kind)
		}
		switch row.Kind {
		case "claude":
			if row.Source != "quokka" || row.Provider != "anthropic" || row.Unknown != "" {
				t.Errorf("claude's row is %+v, want the source and provider that answer for it", row)
			}
		case "kimi":
			if row.Source != "quokka" || row.Provider != "moonshot" || row.Unknown != "" {
				t.Errorf("kimi's row is %+v", row)
			}
		case "agy":
			if row.Source != "" || row.Provider != "" || !strings.Contains(row.Unknown, "no source of this yard says the limits of agy") {
				t.Errorf("agy's row is %+v, want no source and the words of there being none", row)
			}
		}
	}

	if want := []PausedGroup{{Group: "night-builders", Kind: "codex"}, {Group: "plain-builders", Kind: "claude"}}; !slices.Equal(board.Paused, want) {
		t.Errorf("paused = %+v, want %+v: groups of agents at limit 0, by their kind or the yard's default", board.Paused, want)
	}

	if len(board.SignedOut) != 3 {
		t.Fatalf("signed_out = %+v, want claude, kimi and pi: not copilot, whose login was made outside the yard", board.SignedOut)
	}
	claude, kimi, pi := board.SignedOut[0], board.SignedOut[1], board.SignedOut[2]
	if claude.Kind != "claude" || claude.Login != "ambient" || claude.Crew != "yardmaster" || claude.Group != "" || claude.At.IsZero() {
		t.Errorf("claude's sign-in row is %+v: asked about is not logged in, and a later error of another reason does not say it is", claude)
	}
	if kimi.Kind != "kimi" || kimi.Crew != "" || kimi.Group != "night-builders" {
		t.Errorf("kimi's sign-in row is %+v: lost after it was led", kimi)
	}
	if pi.Kind != "pi" || pi.Group != "night-builders" {
		t.Errorf("pi's sign-in row is %+v: the error after the login made outside the yard, not the one before", pi)
	}

	// A login of its own that a group, a paused one too, or a crew session runs
	// on stands beside the machine's. Once the key in its env file is replaced,
	// nothing runs on the old one, and it is lost no more; the machine's stays.
	dir := t.TempDir()
	keyed := func(name, key string) (file, login string) {
		t.Helper()
		file = filepath.Join(dir, name+".env")
		must(os.WriteFile(file, []byte("GOMAXPROCS=2\nANTHROPIC_API_KEY="+key+"\n"), 0o600))
		return file, limits.EnvScope([]string{"ANTHROPIC_API_KEY=" + key})
	}
	claudes := func(what string, want ...string) {
		t.Helper()
		board, err := providerStatus(ctx, st)
		must(err)
		var got []string
		for _, row := range board.SignedOut {
			if row.Kind == "claude" {
				got = append(got, row.Login)
			}
		}
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: the lost logins of claude are %v, want %v", what, got, want)
		}
	}
	groupFile, groupLogin := keyed("group", "k-1")
	crewFile, crewLogin := keyed("crew", "k-2")
	must(st.PutGroup(ctx, store.Group{Name: "keyed", Runner: "herdr", Config: map[string]any{"kind": "claude", "env_file": groupFile}, Limit: 1}, "jo"))
	_, err = st.SetGroup(ctx, "keyed", store.GroupEdit{Limit: new(int)}, "jo")
	must(err)
	_, err = st.AddUser(ctx, "ada", "jo")
	must(err)
	_, err = st.PutCrew(ctx, store.CrewMember{Name: "porter", Runner: "herdr", Config: map[string]any{"kind": "claude", "env_for_ada": crewFile}}, "jo")
	must(err)
	// Each account finds its own rows of limits here, by its sources, provider
	// and login, and is lost where this lists its login.
	providers, err := providersBoard(ctx, st, agents.NewModelLists(st.HomeDir()), agents.ModelAsk{Skip: true})
	must(err)
	status, err := providerStatus(ctx, st)
	must(err)
	found := map[string]int{}
	for _, a := range providers.Accounts {
		if a.Kind != "claude" {
			continue
		}
		for _, row := range status.Limits {
			if slices.Contains(a.Sources, row.Source) && row.Provider == a.Provider && row.Login == a.Login {
				found[a.Login]++
			}
		}
		if lost := a.SignedIn == "lost"; lost != (a.Login == "ambient") || lost == a.LostAt.IsZero() {
			t.Errorf("account %+v, want the machine's login alone lost", a)
		}
	}
	if want := map[string]int{"ambient": 1}; !maps.Equal(found, want) {
		t.Errorf("rows of limits by the login of claude's accounts = %v, want %v: none is a key's", found, want)
	}
	for _, login := range []string{groupLogin, crewLogin, "env:gone"} {
		must(st.LogDispatch(ctx, "", "session_harness_error", "yard", map[string]any{"kind": "claude", "reason": store.ReasonNotLoggedIn, "login": login}))
	}
	claudes("two keys lost, and one nothing runs on", "ambient", groupLogin, crewLogin)
	keyed("group", "k-3")
	claudes("the group's key replaced", "ambient", crewLogin)
	must(st.LogDispatch(ctx, "", "login_led", "yard", map[string]any{"kind": "claude", "step": "logged_in", "login": "ambient"}))
	claudes("the machine's login made", crewLogin)
	keyed("crew", "k-4")
	claudes("the crew session's key replaced")
}

// Only the process that owns the store records webhook deliveries or logs
// events of any kind; over the socket a client may log dispatch decisions
// and nothing else, so it cannot forge a `hook` event.
func TestSocketCannotForgeEvents(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "yard.db"), agents.Catalogue())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	sock := socket(t)
	h := Handler(st, nil)
	serve(t, sock, h.ServeHTTP)
	c := NewClient(sock)
	ctx := context.Background()

	for _, m := range []string{"RecordHook", "LogEvent"} {
		err := c.call(ctx, m, nil, "linear", map[string]any{"type": "comment"}, []byte("{}"))
		if err == nil || !strings.Contains(err.Error(), "no such method "+m) {
			t.Errorf("%s over the socket: %v", m, err)
		}
	}
	if err := c.LogDispatch(ctx, "", "hook", "hook:linear", map[string]any{"source": "linear"}); err == nil {
		t.Error("LogDispatch accepted a hook event")
	}
	if err := c.LogDispatch(ctx, "", "daemon_replaced", "yard", nil); err != nil {
		t.Fatalf("dispatch event: %v", err)
	}
	evs, err := st.Events(ctx, "", 10)
	if err != nil || len(evs) != 1 || evs[0].Kind != "daemon_replaced" {
		t.Fatalf("events: %+v %v", evs, err)
	}
}

// The witness header is the user and their authentication time in seconds
// since the epoch, apart by one space; anything else refuses the call. No
// second before the epoch counts: one names no authentication time, which
// the gate refuses in its own words.
func TestParseFreshWitness(t *testing.T) {
	t.Parallel()
	at := time.Unix(1_700_000_000, 0).UTC()
	for _, c := range []struct {
		name string
		raw  string
		want store.FreshWitness
		ok   bool
	}{
		{"user and time", "jo 1700000000", store.FreshWitness{User: "jo", AuthTime: at}, true},
		{"no time before the epoch", "jo 0", store.FreshWitness{User: "jo"}, true},
		{"before the epoch", "jo -3", store.FreshWitness{User: "jo"}, true},
		{"no user", " 1700000000", store.FreshWitness{}, false},
		{"no time", "jo", store.FreshWitness{}, false},
		{"no time after the space", "jo ", store.FreshWitness{}, false},
		{"a time that is no number", "jo now", store.FreshWitness{}, false},
		{"a second space", "jo 1700000000 x", store.FreshWitness{}, false},
		{"empty", "", store.FreshWitness{}, false},
	} {
		fw, err := parseFreshWitness(c.raw)
		if ok := err == nil; ok != c.ok {
			t.Errorf("%s: err = %v, want ok %v", c.name, err, c.ok)
			continue
		}
		if c.ok && fw != c.want {
			t.Errorf("%s: witness = %+v, want %+v", c.name, fw, c.want)
		}
	}
}

// A fresh sign-in crosses the socket on its header: the store's gate reads
// it back and witnesses the approval, a stale one is refused there, and a
// header that names no user and time refuses the call before it is made.
func TestSocketCarriesAFreshWitness(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "yard.db"), agents.Catalogue())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	ctx := context.Background()
	if err := st.SetSetting(ctx, store.OperatorSetting, "jo", "jo"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, store.WebJWTPrivilegedSessionMaxAgeSetting, "15m", "jo"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutCrew(ctx, store.CrewMember{Name: "yardmaster", Runner: "herdr", Dir: "/yard",
		Config: map[string]any{"kind": "claude", "args": []string{"--careful"}}}, "jo"); err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateBead(ctx, store.NewBead{Title: "the users"}, "yardmaster")
	if err != nil {
		t.Fatal(err)
	}
	ask := func(name string) uint64 {
		t.Helper()
		seq, err := st.AddAsk(ctx, b.ID, store.Ask{Question: "Add " + name + "?",
			To: "jo", Context: []string{"they join the yard"},
			Run: &store.AskRun{Argv: []string{"user", "add", name}}}, "yardmaster")
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	sock := socket(t)
	h := Handler(st, nil)
	serve(t, sock, h.ServeHTTP)
	c := NewClient(sock)

	seq := ask("bob")
	fresh := store.WithFreshWitness(ctx, "jo", time.Now())
	if _, err := c.ApproveAsk(fresh, b.ID, seq, "jo", true, nil, 0); err != nil {
		t.Fatalf("approving over the socket under a fresh sign-in = %v", err)
	}
	if _, err := st.GetUser(ctx, "bob"); err != nil {
		t.Fatalf("the approval added no user: %v", err)
	}
	evs, err := st.Events(ctx, "", 20)
	if err != nil {
		t.Fatal(err)
	}
	witnessed := false
	for _, e := range evs {
		if w, _ := e.Data["witness"].(string); w == store.WitnessFreshSignIn {
			witnessed = true
		}
	}
	if !witnessed {
		t.Fatalf("no event is witnessed a fresh sign-in: %+v", evs)
	}

	stale := ask("carol")
	if _, err := c.ApproveAsk(store.WithFreshWitness(ctx, "jo", time.Now().Add(-time.Hour)), b.ID, stale, "jo", true, nil, 0); err == nil ||
		!strings.Contains(err.Error(), "outside the gateway's window") {
		t.Fatalf("approving over the socket under a stale sign-in = %v", err)
	}
	if _, err := st.GetUser(ctx, "carol"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("the refused approval added carol: %v", err)
	}

	// The same socket carries a local connection name through its header,
	// marking that call's write; a call without the header stays plain.
	if err := c.AddNote(store.WithConnection(ctx, "openclaw"), b.ID, "from my client", "jo"); err != nil {
		t.Fatal(err)
	}
	if err := c.AddNote(ctx, b.ID, "from a terminal", "jo"); err != nil {
		t.Fatal(err)
	}
	notes, err := st.Notes(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	var noteViasFromNotes []string
	noteViaBySeq := make(map[string]string)
	for _, n := range notes {
		if n.Kind == "note" {
			noteViasFromNotes = append(noteViasFromNotes, n.Via)
			noteViaBySeq[fmt.Sprint(n.Seq)] = n.Via
		}
	}
	if len(noteViasFromNotes) != 2 || noteViasFromNotes[0] != "openclaw" || noteViasFromNotes[1] != "" {
		t.Fatalf("the notes' via = %v, want openclaw then none", noteViasFromNotes)
	}
	noteEvents, err := st.Events(ctx, b.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	var noteVias []string
	for _, e := range noteEvents {
		if e.Kind == "noted" {
			if seq, ok := e.Data["note"]; ok {
				if _, matches := noteViaBySeq[fmt.Sprint(seq)]; matches {
					noteVias = append(noteVias, store.Via(e))
				}
			}
		}
	}
	if len(noteVias) != 2 || noteVias[0] != "openclaw" || noteVias[1] != "" {
		t.Fatalf("the noted events' via = %v, want openclaw then none", noteVias)
	}

	req := httptest.NewRequest(http.MethodPost, "/call/Head", strings.NewReader("[]"))
	req.Header.Set(FreshWitnessHeader, "bogus")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var r struct {
		Error *wireError `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Error == nil || r.Error.Message != "the call's fresh witness names no user and time" {
		t.Fatalf("a malformed witness header answers %+v", r.Error)
	}

	req = httptest.NewRequest(http.MethodPost, "/call/Head", strings.NewReader("[]"))
	req.Header.Set(DelegatedPackHeader, "0")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Error == nil || r.Error.Message != "the call's delegated apply record names no id" {
		t.Fatalf("a malformed delegated pack header answers %+v", r.Error)
	}
}
