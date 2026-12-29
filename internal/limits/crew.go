package limits

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/store"
)

// heldSources are the yard's sources as a write of the store read them, for
// Answerers to read without asking the store, which that write holds.
type heldSources []store.Source

func (h heldSources) Sources(context.Context) ([]store.Source, error) { return h, nil }

// CrewReader is the store's reading of what a crew member's sessions run on
// (store.SetCrewReader), for the yard whose home is home. It says how each
// session's login reaches it as the runner makes the session's environment
// (herdr's crewSessionEnv), from the files alone: it reads no store, starts no
// command and asks no provider. No value it reads is in what it answers but the
// address an account goes by.
func CrewReader(home string) store.CrewReader {
	return func(m store.CrewMember, sources []store.Source, operator string) (string, []store.CrewLogin) {
		kind := agents.Kind(m.Config)
		setting, _ := m.Config["provider"].(string)
		provider := ""
		if as, err := Answerers(context.Background(), heldSources(sources), home); err == nil {
			_, provider, _ = Resolve(as, kind, setting)
		}
		var logins []store.CrewLogin
		for _, user := range append([]string{""}, m.ConversationUsers()...) {
			// A file that cannot be read leaves the login unknown: the
			// session's start will say why.
			login, _ := MemberLogin(home, kind, operator, m, user)
			l := login.CrewLogin()
			l.User = user
			logins = append(logins, l)
		}
		return provider, logins
	}
}

// ErrKey is why nothing is known of the limits of a login that is an API key:
// a key is billed by use and has no windows, and the windows a source would
// answer with are those of another login.
var ErrKey = errors.New("the session runs on an API key, which no source is asked about")

// Login is what signs a session of a harness in. The zero Login is one that is
// not known.
type Login struct {
	// Way is how it reaches the session, one of store's LoginBy words.
	Way string
	// Key is whether it is an API key, which is never asked about (ErrKey). It
	// is said only of a kind whose harness file names the variables of one
	// (login_env): of any other the yard cannot tell which entry is the key.
	Key bool
	// Entries are the environment entries that carry it, for a read of its
	// limits: nil for the machine's login. They can be secrets.
	Entries []string

	kind string
	own  []string // the session's env file, whole
}

// ReadLogin is the login of a session of kind whose own env file is file, ""
// for none, on the login of the yard's user, as the runner makes the session's
// environment (herdr's withHarnessKey). A key signs an agent in before the
// login its folder holds does, and an entry of the session's own file stands
// over the one of the yard's key file, an empty one too. The error names the
// file that cannot be read.
func ReadLogin(home, kind, user, file string) (Login, error) {
	l := Login{Way: store.LoginByProgram, kind: kind}
	if file != "" {
		f, err := store.ReadEnvFile(file)
		if err != nil {
			return Login{}, &unreadFile{err, "the env file", file}
		}
		l.own = f.Env
	}
	l.Entries = agents.LoginEntries(kind, l.own)
	h, _ := agents.Lookup(kind)
	if slices.ContainsFunc(l.Entries, hasValue) {
		l.Way = store.LoginByEnvFile
	}
	if slices.ContainsFunc(h.LoginEnv, func(name string) bool { return envValue(l.own, name) != "" }) {
		l.Key = true
		return l, nil
	}
	key, err := readKeyFile(home, h, user)
	if err != nil {
		return Login{}, fmt.Errorf("the %s key of %s's login: %w", kind, user, err)
	}
	if entries := agents.KeyEntries(h, l.own, key); slices.ContainsFunc(entries, hasValue) {
		l.Way, l.Key, l.Entries = store.LoginByKey, true, append(entries, l.Entries...)
	}
	return l, nil
}

// readKeyFile is the entries of the yard's key file of h for user, none where
// the yard keeps none.
func readKeyFile(home string, h store.Harness, user string) ([]string, error) {
	if home == "" || len(h.LoginEnv) == 0 {
		return nil, nil
	}
	path, err := store.HarnessKeyFile(home, h.Kind, user)
	if err != nil {
		return nil, nil // a name the yard keeps no file for
	}
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	f, err := store.ReadEnvFile(path)
	if err != nil {
		return nil, &unreadFile{err, "the key file", path}
	}
	return f.Env, nil
}

// unreadFile is a file of a login that cannot be read: the error, which names
// its path, with what to call the file where no path may stand.
type unreadFile struct {
	error
	what, path string
}

func (e *unreadFile) Unwrap() error { return e.error }

// GroupLogin is the login the sessions of g, which run kind, start on. Only the
// herdr runner gives a session the yard's key file, so a group of another
// runner has its env file alone.
func GroupLogin(home, kind, operator string, g store.Group) (Login, error) {
	user := ""
	if g.Runner == "herdr" {
		user = g.EffectiveLogin(operator)
	}
	file, _ := g.Config["env_file"].(string)
	l, err := ReadLogin(home, kind, user, file)
	if err != nil {
		return Login{}, fmt.Errorf("group %s: %w", g.Name, err)
	}
	return l, nil
}

// MemberLogin is the login m's session for user, "" for the main one, starts
// on when it runs kind. What an env_command prints wins over the main session's
// file, and only running it says what that is: such a session's login may be
// the command's and is not known, so it has no entries and its limits are read
// as the machine's login.
func MemberLogin(home, kind, operator string, m store.CrewMember, user string) (Login, error) {
	who, file := user, m.EnvFor(user)
	if user == "" {
		if m.Config["env_command"] != nil {
			return Login{Way: store.LoginByEnvCommand}, nil
		}
		who = operator
		file, _ = m.Config["env_file"].(string)
	}
	l, err := ReadLogin(home, kind, who, file)
	if err != nil {
		return Login{}, fmt.Errorf("crew member %s: %w", m.Name, err)
	}
	return l, nil
}

// EntriesFor is the entries a read of the limits of kind is made under, for the
// login l, or ErrKey where they are those of a key. Another kind than the one l
// signs in is read as the machine's login where l is a key, so that no key is
// handed to a source's command.
func (l Login) EntriesFor(kind string) ([]string, error) {
	switch {
	case !l.Key:
		return l.Entries, nil
	case kind == l.kind:
		return nil, ErrKey
	}
	return nil, nil
}

// CrewLogin is l as a crew member's settings show it, with the account it
// names. The account is read here and not with the login, since Claude Code
// keeps it in a file that grows to a megabyte and a route reads a group's login
// for every bead that is ready.
func (l Login) CrewLogin() store.CrewLogin {
	out := store.CrewLogin{Way: l.Way}
	switch {
	case l.kind != "claude" || l.Key: // no other login names an address yardr reads
	case l.Way == store.LoginByEnvFile:
		out.Account = agents.LoginFolderAccount(l.own)
	case !slices.ContainsFunc(l.own, func(entry string) bool { return strings.HasPrefix(entry, "HOME=") }):
		// In another home the machine's own login is not the one it finds.
		out.Account = agents.DefaultClaudeAccount()
	}
	return out
}

// hasValue is whether entry sets its variable to something.
func hasValue(entry string) bool {
	_, value, ok := strings.Cut(entry, "=")
	return ok && value != ""
}

// envValue is the value of the last entry of env for name, which is the one a
// process gets.
func envValue(env []string, name string) string {
	value := ""
	for _, entry := range env {
		if k, v, _ := strings.Cut(entry, "="); k == name {
			value = v
		}
	}
	return value
}
