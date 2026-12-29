package limits

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/store"
)

// The accounts of a yard: what makes two sign-ins one, who is paid for each,
// what it is called, which sources say its limits and which of a source's rows
// are its own. jo is the operator. No key and no path is in any answer.
func TestAccounts(t *testing.T) {
	const key = "not-a-key-but-stands-for-one"
	dir, user := t.TempDir(), t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	ran := filepath.Join(dir, "ran")
	write := func(path, text string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	env := func(name string, entries ...string) string {
		t.Helper()
		return write(filepath.Join(dir, name+".env"), strings.Join(entries, "\n")+"\n")
	}
	keyFile := func(home, kind, who, entry string) {
		t.Helper()
		path, err := store.HarnessKeyFile(home, kind, who)
		if err != nil {
			t.Fatal(err)
		}
		write(path, entry+"\n")
	}
	write(filepath.Join(user, ".claude.json"), `{"oauthAccount":{"emailAddress":"jo@example.com"}}`)
	write(filepath.Join(dir, "work", ".claude.json"), `{"oauthAccount":{"emailAddress":"jo@studio.example"}}`)
	workFolder := "CLAUDE_CONFIG_DIR=" + filepath.Join(dir, "work")
	bareFolder := "CLAUDE_CONFIG_DIR=" + filepath.Join(dir, "bare")
	claudeKey, zaiKey, otherKey := "ANTHROPIC_API_KEY="+key, "ZAI_API_KEY="+key, "ZAI_API_KEY="+key+"-2"
	work, bare, claudeEnv := env("work", workFolder), env("bare", bareFolder), env("claude", claudeKey)
	zai, zaiToo, zaiOther := env("zai", zaiKey), env("zai-too", zaiKey), env("zai-other", otherKey)
	open := env("open", workFolder)
	if err := os.Chmod(open, 0o644); err != nil {
		t.Fatal(err)
	}
	broken := env("broken", "no entry")

	type cfg = map[string]any
	group := func(name string, c cfg) store.Group {
		return store.Group{Name: name, Runner: "herdr", Config: c, Limit: 1}
	}
	member := func(name string, c cfg) store.CrewMember {
		return store.CrewMember{Name: name, Runner: "herdr", Config: c}
	}
	source := func(name, kinds string) store.Source {
		return store.Source{Name: name, Text: "name: " + name + "\nlimits:\n  command: [touch, " + ran + ", \"{provider}\"]\n  kinds: " + kinds + "\n"}
	}
	quokka := source("quokka", "{ claude: claude, codex: codex }")
	const zaiModel = "zai/glm-5.3-flash"
	lostAt := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)

	for _, c := range []struct {
		name     string
		sources  []store.Source
		groups   []store.Group
		crew     []store.CrewMember
		keys     [][3]string // kind, user and entry of a key file
		models   map[string]agents.KindModels
		lost     []store.SignedOut
		signedIn map[string]string
		// want is each account as said below, by label. rows is how many rows
		// of limits all of them lead to.
		want []string
		rows int
	}{
		{name: "a yard nothing runs in"},
		{
			name: "two accounts at one provider, one of them lost", sources: []store.Source{quokka},
			groups: []store.Group{group("builders", cfg{"kind": "claude"}), group("nightshift", cfg{"kind": "claude", "env_file": work})},
			crew:   []store.CrewMember{member("yardmaster", cfg{"kind": "claude"})},
			lost:   []store.SignedOut{{Kind: "claude", Login: EnvScope([]string{workFolder}), At: lostAt}},
			want: []string{
				"claude (Anthropic) claude ambient: jo@example.com, program login of jo, yes; sources quokka; groups builders; crew yardmaster*",
				"claude (Anthropic) claude " + EnvScope([]string{workFolder}) + ": jo@studio.example, env_file login of jo, lost 2026-12-28T09:00:00Z; sources quokka; groups nightshift; crew ",
			},
			rows: 2,
		},
		{
			name: "a harness that serves several providers' models", sources: []store.Source{quokka},
			groups: []store.Group{
				group("builders", cfg{"kind": "opencode", "model": zaiModel}),
				group("drafts", cfg{"kind": "opencode", "model": zaiModel, "env_file": zai}),
				group("gemini", cfg{"kind": "agy", "model": "claude-opus"}),
				group("reviewers", cfg{"kind": "opencode", "model": "deepseek/deepseek-v4-pro"}),
				group("unset", cfg{"kind": "opencode"}),
			},
			want: []string{
				"deepseek (deepseek) opencode ambient: your sign-in, program  of jo, ; sources ; groups reviewers; crew ",
				"Google (Google) agy ambient: your sign-in, program login of jo, yes; sources ; groups gemini; crew ",
				"zai (zai) opencode ambient: your sign-in, program  of jo, ; sources ; groups builders; crew ",
				"zai (zai) opencode " + EnvScope([]string{zaiKey}) + ": env file of drafts, env_file  of jo, ; sources ; groups drafts; crew ",
				" () opencode ambient: your sign-in, program  of jo, ; sources ; groups unset; crew ",
			},
		},
		{
			name: "a key in place of a subscription", sources: []store.Source{quokka},
			groups: []store.Group{group("adas", cfg{"kind": "claude", "login_for": "ada"}), group("builders", cfg{"kind": "claude"}),
				group("nightshift", cfg{"kind": "claude", "env_file": claudeEnv})},
			keys: [][3]string{{"claude", "ada", claudeKey + "-ada"}},
			want: []string{
				"claude (Anthropic) claude ambient: jo@example.com, program login of jo, yes; sources quokka; groups builders; crew ",
				"claude (Anthropic) claude " + EnvScope([]string{claudeKey}) + ": own key of nightshift, env_file key of jo, yes; sources ; groups nightshift; crew ",
				"claude (Anthropic) claude " + EnvScope([]string{claudeKey + "-ada"}) + ": ada's key, key key of ada, yes; sources ; groups adas; crew ",
			},
			rows: 1,
		},
		{
			name: "one key in a key file and in an env file is one account, by the better name",
			groups: []store.Group{group("a-file", cfg{"kind": "claude", "env_file": claudeEnv}), group("adas", cfg{"kind": "claude", "login_for": "ada"}),
				group("builders", cfg{"kind": "claude"})},
			keys: [][3]string{{"claude", "ada", claudeKey}, {"claude", "jo", claudeKey}},
			want: []string{
				"Anthropic (Anthropic) claude " + EnvScope([]string{claudeKey}) + ": your key, key key of jo, yes; sources ; groups a-file,adas,builders; crew ",
			},
		},
		{
			name: "two harnesses on the machine's logins at one provider", sources: []store.Source{source("quokka", "{ claude: anthropic, opencode: anthropic }")},
			groups: []store.Group{group("builders", cfg{"kind": "claude"}), group("drafts", cfg{"kind": "opencode", "model": "zai/glm"})},
			want: []string{
				"anthropic (Anthropic) claude ambient: jo@example.com, program login of jo, yes; sources quokka; groups builders; crew ",
				"anthropic (Anthropic) opencode ambient: your sign-in, program  of jo, ; sources quokka; groups drafts; crew ",
			},
			rows: 1,
		},
		{
			name: "opencode with the same entries in two files, and with others",
			groups: []store.Group{group("one", cfg{"kind": "opencode", "model": zaiModel, "env_file": zai}), group("two", cfg{"kind": "opencode", "model": zaiModel, "env_file": zaiToo}),
				group("three", cfg{"kind": "opencode", "model": zaiModel, "env_file": zaiOther})},
			want: []string{
				"zai (zai) opencode " + EnvScope([]string{zaiKey}) + ": env file of one, env_file  of jo, ; sources ; groups one,two; crew ",
				"zai (zai) opencode " + EnvScope([]string{otherKey}) + ": env file of three, env_file  of jo, ; sources ; groups three; crew ",
			},
		},
		{
			name: "one account two sources answer for", sources: []store.Source{source("ant", "{ codex: claude }"), source("bee", "{ claude: claude }")},
			groups: []store.Group{group("by-kind", cfg{"kind": "claude"}), group("by-setting", cfg{"kind": "claude", "provider": "claude"})},
			want:   []string{"claude (OpenAI) claude ambient: jo@example.com, program login of jo, yes; sources ant,bee; groups by-kind,by-setting; crew "},
			rows:   2,
		},
		{
			// The store takes an env_command for crew alone.
			name: "logins that cannot be told are joined with no other", sources: []store.Source{quokka},
			groups: []store.Group{group("broken", cfg{"kind": "claude", "env_file": broken}), group("gone", cfg{"kind": "claude", "env_file": filepath.Join(dir, "gone.env")}),
				group("open", cfg{"kind": "claude", "env_file": open})},
			crew: []store.CrewMember{member("porter", cfg{"kind": "claude", "env_command": []any{"touch", ran}}), member("signalman", cfg{"kind": "claude", "env_command": []any{"touch", ran}})},
			lost: []store.SignedOut{{Kind: "claude", Login: store.LoginAmbient, At: lostAt}},
			want: []string{
				"claude (Anthropic) claude unknown:broken: not known (the env file line 1: want KEY=VALUE),   of jo, ; sources ; groups broken; crew ",
				"claude (Anthropic) claude unknown:gone: not known (the env file: no such file or directory),   of jo, ; sources ; groups gone; crew ",
				"claude (Anthropic) claude unknown:open: not known (the env file is open to others (mode 0644); chmod 600 it),   of jo, ; sources ; groups open; crew ",
				"claude (Anthropic) claude unknown:porter: not known (its env_command may print a login, and is not run to find out), env_command  of jo, ; sources ; groups ; crew porter*",
				"claude (Anthropic) claude unknown:signalman: not known (its env_command may print a login, and is not run to find out), env_command  of jo, ; sources ; groups ; crew signalman*",
			},
		},
		{
			name:   "a key file that cannot be read",
			groups: []store.Group{group("adas", cfg{"kind": "claude", "login_for": "ada"})},
			keys:   [][3]string{{"claude", "ada", "no entry"}},
			want:   []string{"Anthropic (Anthropic) claude unknown:adas: not known (the key file line 1: want KEY=VALUE),   of ada, ; sources ; groups adas; crew "},
		},
		{
			name: "a crew member with conversations on other logins",
			crew: []store.CrewMember{member("porter", cfg{"kind": "claude", "env_for_ada": bare, "env_for_hal": env("caps", "GOMAXPROCS=2"), "env_for_sam": broken})},
			want: []string{
				"Anthropic (Anthropic) claude ambient: jo@example.com, program login of jo, yes; sources ; groups ; crew porter*",
				"Anthropic (Anthropic) claude " + EnvScope([]string{bareFolder}) + ": own sign-in of porter for ada, env_file login of ada, yes; sources ; groups ; crew porter",
				"Anthropic (Anthropic) claude unknown:porter for sam: not known (the env file line 1: want KEY=VALUE),   of sam, ; sources ; groups ; crew porter",
			},
		},
		{
			name: "the operator's conversation on a login of its own",
			crew: []store.CrewMember{member("porter", cfg{"kind": "claude", "env_for_jo": work})},
			want: []string{
				"Anthropic (Anthropic) claude ambient: jo@example.com, program login of jo, yes; sources ; groups ; crew porter*",
				"Anthropic (Anthropic) claude " + EnvScope([]string{workFolder}) + ": jo@studio.example, env_file login of jo, yes; sources ; groups ; crew porter",
			},
		},
		{
			name: "a conversation that names the main session's account better",
			crew: []store.CrewMember{member("porter", cfg{"kind": "claude", "env_file": claudeEnv, "env_for_ada": env("caps", "GOMAXPROCS=2")})},
			keys: [][3]string{{"claude", "ada", claudeKey}},
			want: []string{"Anthropic (Anthropic) claude " + EnvScope([]string{claudeKey}) + ": ada's key, key key of ada, yes; sources ; groups ; crew porter*"},
		},
		{
			name: "each line of the rule for the provider", sources: []store.Source{source("quokka", "{ claude: claude, pi: claude }")},
			groups: []store.Group{
				group("1-setting", cfg{"kind": "pi", "provider": "house", "model": "zai/glm"}),
				group("2-kinds", cfg{"kind": "pi", "model": "zai/glm"}),
				group("3-row", cfg{"kind": "opencode", "model": "listed"}),
				group("3-id", cfg{"kind": "opencode", "model": "Anthropic/opus"}),
				group("4-maker", cfg{"kind": "codex", "model": "openai/gpt"}),
				group("none", cfg{"kind": "opencode", "model": "no-front"}),
			},
			models: map[string]agents.KindModels{"opencode": {Lists: []agents.ListedModels{{Rows: []agents.ModelRow{{ID: "other", Provider: "wrong"}, {ID: "listed", Provider: "moonshot"}}}}}},
			want: []string{
				"Anthropic (Anthropic) opencode ambient: your sign-in, program  of jo, ; sources ; groups 3-id; crew ",
				"claude (Anthropic) pi ambient: your sign-in, program  of jo, ; sources quokka; groups 2-kinds; crew ",
				"house (house) pi ambient: your sign-in, program  of jo, ; sources ; groups 1-setting; crew ",
				"moonshot (Moonshot) opencode ambient: your sign-in, program  of jo, ; sources ; groups 3-row; crew ",
				"OpenAI (OpenAI) codex ambient: your sign-in, program login of jo, yes; sources ; groups 4-maker; crew ",
				" () opencode ambient: your sign-in, program  of jo, ; sources ; groups none; crew ",
			},
			rows: 1,
		},
		{
			name: "sign-ins nobody runs on, and groups that start no agents", sources: []store.Source{quokka},
			groups: []store.Group{{Name: "land", Runner: "exec", Config: cfg{"cmd": "true"}}, {Name: "byhand", Runner: "manual"},
				group("house", cfg{"kind": "claude", "provider": "house"}), group("drafts", cfg{"kind": "opencode", "env_file": zai, "model": zaiModel})},
			keys: [][3]string{{"codex", "jo", "CODEX_API_KEY=" + key}},
			// claude's is the one the group has, by whatever provider, and
			// opencode's is not known to hold.
			signedIn: map[string]string{"claude": "login", "codex": "key", "copilot": "login", "opencode": "login"},
			want: []string{
				"GitHub (GitHub) copilot ambient: your sign-in, program login of jo, yes; sources ; groups ; crew ",
				"house (house) claude ambient: jo@example.com, program login of jo, yes; sources ; groups house; crew ",
				"codex (OpenAI) codex " + EnvScope([]string{"CODEX_API_KEY=" + key}) + ": your key, key key of jo, yes; sources ; groups ; crew ",
				"zai (zai) opencode " + EnvScope([]string{zaiKey}) + ": env file of drafts, env_file  of jo, ; sources ; groups drafts; crew ",
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			for _, k := range c.keys {
				keyFile(home, k[0], k[1], k[2])
			}
			as, err := Answerers(context.Background(), heldSources(c.sources), "")
			if err != nil {
				t.Fatal(err)
			}
			settings := map[string]string{store.OperatorSetting: "jo", store.DefaultKindSetting: "claude"}
			accounts := Accounts(AccountsOf{Home: home, Settings: settings, Groups: c.groups, Crew: c.crew, Answerers: as, Models: c.models, Lost: c.lost, SignedIn: c.signedIn})
			got := []string{}
			for i, a := range accounts {
				if i > 0 && accounts[i-1].Provider == "" && a.Provider != "" {
					t.Errorf("%s stands after an account whose provider is not known", a.Provider)
				}
				why, lost := "", ""
				if a.Unknown != "" {
					why = " (" + a.Unknown + ")"
				}
				if !a.LostAt.IsZero() {
					lost = " " + a.LostAt.Format(time.RFC3339)
				}
				crew := slices.Clone(a.Crew) // a star marks the main session's
				for _, name := range a.CrewMain {
					if at := slices.Index(crew, name); at < 0 {
						t.Errorf("%s has %s in crew_main and not in crew", a.Name, name)
					} else {
						crew[at] += "*"
					}
				}
				got = append(got, fmt.Sprintf("%s (%s) %s %s: %s%s, %s %s of %s, %s%s; sources %s; groups %s; crew %s", a.Provider, a.Label, a.Kind, a.Login,
					a.Name, why, a.Way, a.By, a.User, a.SignedIn, lost, strings.Join(a.Sources, ","), strings.Join(a.Groups, ","), strings.Join(crew, ",")))
			}
			// Two logins of one harness stand by their digests, which say
			// nothing, so the order of the two is not held here.
			slices.Sort(got)
			slices.Sort(c.want)
			if !slices.Equal(got, c.want) {
				t.Errorf("accounts:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}

			// The rows of limits the daemon tells: one for each source, provider
			// and login that somebody's read is made under.
			told := map[[3]string]bool{}
			for _, u := range LoginsInUse(home, c.groups, c.crew, settings) {
				entries, err := u.Login.EntriesFor(u.Kind)
				setting, _ := u.Config["provider"].(string)
				if a, name, ok := Resolve(as, u.Kind, setting); ok && err == nil && u.Login.Way != "" {
					told[[3]string{a.Source, name, EnvScope(entries)}] = true
				}
			}
			led := map[[3]string]bool{}
			for _, a := range accounts {
				for _, s := range a.Sources {
					row := [3]string{s, a.Provider, a.Login}
					if led[row] = true; !told[row] {
						t.Errorf("%s finds no row of source %s", a.Name, s)
					}
				}
			}
			if len(led) != c.rows {
				t.Errorf("the accounts lead to %d rows of limits, want %d: %v", len(led), c.rows, led)
			}

			raw, err := json.Marshal(accounts)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{key, dir, home, user} {
				if strings.Contains(string(raw), secret) {
					t.Errorf("the answer holds %s: %s", secret, raw)
				}
			}
			if strings.Contains(string(raw), "null") {
				t.Errorf("a list is null: %s", raw)
			}
		})
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("a command ran: %v", err)
	}
}
