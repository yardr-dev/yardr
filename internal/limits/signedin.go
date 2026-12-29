package limits

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/store"
)

// signInEvents is how many of the latest events of each kind a sign-in is
// read from.
const signInEvents = 500

// EnvScope is the word the yard tells a login by: store.LoginAmbient for the
// machine's, which no entry carries, else a digest of the entries env that
// carry it (Login.Entries). Only the digest is told or kept, since the entries
// can be secrets. Sessions with the same entries are on one login, and a file
// whose login entries change names another.
func EnvScope(env []string) string {
	if len(env) == 0 {
		return store.LoginAmbient
	}
	return fmt.Sprintf("env:%x", sha256.Sum256([]byte(strings.Join(env, "\x00"))))
}

// Scope is the word for l (EnvScope), "" where it cannot be told which login l
// is: its file could not be read, or an env_command may print another.
func (l Login) Scope() string {
	if l.Way == "" || l.Way == store.LoginByEnvCommand {
		return ""
	}
	return EnvScope(l.Entries)
}

// LoginUse is one place of the yard that runs agents, with the login its
// sessions start on: a group, or one session of a crew member.
type LoginUse struct {
	Kind   string
	Config map[string]any // of the group or the crew member
	Name   string         // the group's or the crew member's
	Crew   bool
	// For is the user of a crew member's conversation session, "" for its main
	// one and for a group. User is whose login the session is meant to be on:
	// For, else what the group's login_for says, else the operator.
	For, User string
	Login     Login // the zero Login where a file of it cannot be read
	Err       error // why it cannot
}

// who is what a person calls the place: a conversation session by its user too,
// since a crew member has one for each.
func (u LoginUse) who() string {
	if u.For != "" {
		return u.Name + " for " + u.For
	}
	return u.Name
}

// LoginsInUse is the logins that the groups which start agents and the crew's
// sessions, conversations too, run on now, a paused group's included.
func LoginsInUse(home string, groups []store.Group, crew []store.CrewMember, settings map[string]string) []LoginUse {
	def, operator := settings[store.DefaultKindSetting], settings[store.OperatorSetting]
	var out []LoginUse
	for _, g := range groups {
		if !g.StartsAgents(def) {
			continue
		}
		kind := cmp.Or(g.Kind(def), agents.DefaultKind)
		l, err := GroupLogin(home, kind, operator, g)
		out = append(out, LoginUse{Kind: kind, Config: g.Config, Name: g.Name, User: g.EffectiveLogin(operator), Login: l, Err: err})
	}
	for _, m := range crew {
		kind := agents.Kind(m.Config)
		for _, user := range append([]string{""}, m.ConversationUsers()...) {
			l, err := MemberLogin(home, kind, operator, m, user)
			out = append(out, LoginUse{Kind: kind, Config: m.Config, Name: m.Name, Crew: true, For: user, User: cmp.Or(user, operator), Login: l, Err: err})
		}
	}
	return out
}

// SignedOut is the logins of the yard whose home is home that were lost and not
// made again (store.SignedOutKinds), less those nothing runs on any more: no
// session would ever be seen working on a key that was replaced, or on the
// machine's login once the kind runs on a key, and it would stand as lost for
// good. The machine's stays where nothing runs the kind at all, since no other
// login took its place. A use whose login cannot be told counts as the
// machine's, as its events do (store.EventLogin).
func SignedOut(ctx context.Context, st store.API, home string) ([]store.SignedOut, error) {
	rows, err := st.SignedOutKinds(ctx, signInEvents)
	if err != nil || len(rows) == 0 {
		return rows, err
	}
	groups, err := st.Groups(ctx)
	if err != nil {
		return nil, err
	}
	crew, err := st.Crew(ctx)
	if err != nil {
		return nil, err
	}
	settings, err := st.Settings(ctx)
	if err != nil {
		return nil, err
	}
	uses := LoginsInUse(home, groups, crew, settings)
	return slices.DeleteFunc(rows, func(r store.SignedOut) bool {
		used := false
		for _, u := range uses {
			if u.Kind != r.Kind {
				continue
			}
			if cmp.Or(u.Login.Scope(), store.LoginAmbient) == r.Login {
				return false
			}
			used = true
		}
		return used || r.Login != store.LoginAmbient
	}), nil
}

// SignedIns is how the operator is signed in to each harness kind of inUse,
// which says whether a group or crew member runs the kind: "key" where their
// key file sets every variable of its login_env, "login" where the machine's
// login was made, or the kind is in use, and that login is not lost. A kind that
// neither is known of has no entry. A login of a session's own, lost or made,
// says nothing of the operator's.
func SignedIns(ctx context.Context, st store.API, home string, inUse map[string]bool) (map[string]string, error) {
	settings, err := st.Settings(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := st.SignedOutKinds(ctx, signInEvents)
	if err != nil {
		return nil, err
	}
	leds, err := st.EventsOfKind(ctx, "login_led", signInEvents)
	if err != nil {
		return nil, err
	}
	made, lost := map[string]bool{}, map[string]bool{}
	for _, e := range leds {
		kind, _ := e.Data["kind"].(string)
		if step := e.Data["step"]; (step == "logged_in" || step == "logged_in_elsewhere") && store.EventLogin(e) == store.LoginAmbient {
			made[kind] = true
		}
	}
	for _, r := range rows {
		lost[r.Kind] = lost[r.Kind] || r.Login == store.LoginAmbient
	}
	out := make(map[string]string, len(inUse))
	for kind, used := range inUse {
		switch {
		case operatorKeySet(home, kind, settings[store.OperatorSetting]):
			out[kind] = "key"
		case (used || made[kind]) && !lost[kind]:
			out[kind] = "login"
		}
	}
	return out, nil
}

// operatorKeySet is whether operator's key file of kind sets every variable of
// the kind's login_env.
func operatorKeySet(home, kind, operator string) bool {
	h, _ := agents.Lookup(kind)
	if operator == "" || len(h.LoginEnv) == 0 {
		return false
	}
	key, err := readKeyFile(home, h, operator)
	return err == nil && !slices.ContainsFunc(h.LoginEnv, func(name string) bool { return envValue(key, name) == "" })
}
