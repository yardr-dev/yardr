package limits

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/store"
)

// Account is one sign-in of one harness at a provider, with who runs on it. It
// is worked out at each call and stored nowhere, since the harness owns the
// login and tells the yard nothing when a person makes another. It holds no key
// and no path.
type Account struct {
	Provider string `json:"provider"`
	Label    string `json:"label"`
	Kind     string `json:"kind"`
	// Login is the word limits and lost sign-ins have for the login
	// (Login.Scope), or unknown: and who runs on it where it cannot be told.
	Login string `json:"login"`
	Name  string `json:"name"`
	// Unknown is why the login cannot be told, "" where it can.
	Unknown string `json:"unknown"`
	Way     string `json:"way"` // one of store's LoginBy words
	// By is login or key, "" where the yard cannot tell which.
	By       string    `json:"by"`
	User     string    `json:"user"`
	Address  string    `json:"address"`
	SignedIn string    `json:"signed_in"`
	LostAt   time.Time `json:"lost_at,omitzero"`
	Sources  []string  `json:"sources"`
	Groups   []string  `json:"groups"`
	Crew     []string  `json:"crew"`
	// CrewMain is those of Crew whose main session runs on the account. A
	// member's conversations put them in other accounts too, and a client has to
	// know which one to show as the member's own.
	CrewMain []string `json:"crew_main"`

	rank int // of what Name was made from, the lowest being the best (signedInAs)
}

// unnamed is the rank of an account that has no name yet.
const unnamed = 7

// AccountsOf is what Accounts works from, as its caller read it.
type AccountsOf struct {
	Home      string
	Settings  map[string]string
	Groups    []store.Group
	Crew      []store.CrewMember
	Answerers []Answerer
	Models    map[string]agents.KindModels // the kept lists, by kind
	Lost      []store.SignedOut            // SignedOut's
	SignedIn  map[string]string            // SignedIns', by kind
}

// Accounts is the accounts of the yard: those its groups and crew run on, a
// crew member standing in each that one of its sessions runs on, and the
// operator's own that hold and nobody runs on. It reads the files of the logins,
// runs no tool and asks no source.
func Accounts(of AccountsOf) []Account {
	operator := of.Settings[store.OperatorSetting]
	names := ProviderNames(of.Answerers)
	out := []Account{}
	add := func(u LoginUse) {
		provider, source := providerOf(of.Answerers, of.Models, u.Kind, u.Config)
		login := u.Login.Scope()
		// One that cannot be told is "" here and in no account, so it joins none.
		i := slices.IndexFunc(out, func(a Account) bool { return a.Provider == provider && a.Kind == u.Kind && a.Login == login })
		if i < 0 {
			i = len(out)
			out = append(out, Account{Sources: []string{}, Groups: []string{}, Crew: []string{}, CrewMain: []string{}, rank: unnamed})
		}
		row := &out[i]
		// An address is the best name there is, and reading one is not free
		// (Login.CrewLogin), so an account that has it is not worked out again.
		if row.rank > 0 {
			if a := u.signedInAs(operator); a.rank < row.rank {
				a.Provider, a.Label = provider, providerLabel(names, provider)
				a.Sources, a.Groups, a.Crew, a.CrewMain = row.Sources, row.Groups, row.Crew, row.CrewMain
				*row = a
			}
		}
		// No source is asked about a key, nor about a login that cannot be told.
		if source != "" && login != "" && !u.Login.Key {
			row.Sources = addName(row.Sources, source)
		}
		switch {
		case u.Name == "":
		case u.Crew:
			row.Crew = addName(row.Crew, u.Name)
			if u.For == "" {
				row.CrewMain = addName(row.CrewMain, u.Name)
			}
		default:
			row.Groups = addName(row.Groups, u.Name)
		}
	}
	for _, u := range LoginsInUse(of.Home, of.Groups, of.Crew, of.Settings) {
		add(u)
	}
	for _, h := range agents.Harnesses {
		if of.SignedIn[h.Kind] == "" || !tellsLogin(h.Kind) {
			continue // not known to hold
		}
		l, err := ReadLogin(of.Home, h.Kind, operator, "")
		if err == nil && !slices.ContainsFunc(out, func(a Account) bool { return a.Kind == h.Kind && a.Login == l.Scope() }) {
			add(LoginUse{Kind: h.Kind, User: operator, Login: l})
		}
	}
	for i := range out {
		a := &out[i]
		if a.By != "" {
			a.SignedIn = "yes"
		}
		for _, r := range of.Lost {
			if r.Kind == a.Kind && r.Login == a.Login {
				a.SignedIn, a.LostAt = "lost", r.At
			}
		}
	}
	slices.SortStableFunc(out, func(a, b Account) int {
		if (a.Provider == "") != (b.Provider == "") {
			return cmp.Compare(b.Provider, a.Provider) // the provider not known last
		}
		return cmp.Or(strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)), strings.Compare(a.Provider, b.Provider),
			strings.Compare(a.Kind, b.Kind), strings.Compare(a.Login, b.Login))
	})
	return out
}

// addName is names with name in its place, once.
func addName(names []string, name string) []string {
	i, there := slices.BinarySearch(names, name)
	if there {
		return names
	}
	return slices.Insert(names, i, name)
}

// tellsLogin is whether the yard can tell a login of kind from a key: not of one
// that takes the key of any provider from any variable, nor of one with no
// harness file.
func tellsLogin(kind string) bool {
	h, ok := agents.Lookup(kind)
	return ok && (h.Models == nil || !h.Models.Env)
}

// signedInAs is the sign-in u runs on, named by the first that is there of the
// address of the login, a key file, the machine's login and who has the env
// file.
func (u LoginUse) signedInAs(operator string) Account {
	l := u.Login
	a := Account{Kind: u.Kind, Login: l.Scope(), Way: l.Way, User: u.User}
	if a.Login == "" {
		a.Login, a.Name, a.rank = "unknown:"+u.who(), "not known", 6
		a.Unknown = "its env_command may print a login, and is not run to find out"
		if u.Err != nil {
			a.Unknown = unreadWords(u.Err)
		}
		return a
	}
	switch {
	case l.Key:
		a.By = "key"
	case tellsLogin(u.Kind):
		a.By = "login"
	}
	a.Address = l.CrewLogin().Account
	switch {
	case a.Address != "":
		a.Name, a.rank = a.Address, 0
	case l.Way == store.LoginByKey && u.User == operator:
		a.Name, a.rank = "your key", 1
	case l.Way == store.LoginByKey:
		a.Name, a.rank = u.User+"'s key", 2
	case l.Way == store.LoginByProgram:
		a.Name, a.rank = "your sign-in", 3
	case a.By == "key":
		a.Name, a.rank = "own key of "+u.who(), 4
	case a.By == "login":
		a.Name, a.rank = "own sign-in of "+u.who(), 4
	default:
		a.Name, a.rank = "env file of "+u.who(), 5
	}
	if l.Way == store.LoginByProgram {
		a.User = operator // the machine's, whoever runs on it
	}
	return a
}

// unreadWords is why a login could not be read, with no path in it.
func unreadWords(err error) string {
	var f *unreadFile
	if !errors.As(err, &f) {
		return "a file of it cannot be read"
	}
	return agents.Unread(f.error, f.what, f.path)
}

// providerOf is the provider that an agent of kind with config is paid at, by
// the first that says: its provider setting, the kinds table of a source, its
// model, and who makes the harness, who for each that has a maker is also who
// signs you in. source is the source that says its limits, which only the first
// two can name, since a source alone knows its own words.
func providerOf(as []Answerer, models map[string]agents.KindModels, kind string, config map[string]any) (provider, source string) {
	setting, _ := config["provider"].(string)
	if a, name, _ := Resolve(as, kind, setting); name != "" {
		return name, a.Source
	}
	model, _ := config["model"].(string)
	for _, list := range models[kind].Lists {
		for _, r := range list.Rows {
			if r.ID == model && r.Provider != "" {
				return r.Provider, ""
			}
		}
	}
	// Where no list with the model is kept yet, its id says what the list will:
	// a harness that reaches any provider names it at the front.
	h, _ := agents.Lookup(kind)
	if front, _, ok := strings.Cut(model, "/"); ok && h.Models != nil && h.Models.Env {
		return front, ""
	}
	return h.Maker, ""
}

// ProviderBurned is the provider an agent of kind with config burns, as the
// groups and crew pages name it: its provider setting, even where no source
// answers for it, else its kind's mapping in a source's limits table.
func ProviderBurned(as []Answerer, kind string, config map[string]any) string {
	setting, _ := config["provider"].(string)
	_, name, _ := Resolve(as, kind, setting)
	return name
}

// ProviderName is a provider word a source's limits table maps a kind to, and
// the maker a client shows for it, the word being its fallback.
type ProviderName struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

// ProviderNames is each word a source's limits table maps a kind to, by name,
// with the maker of the first such kind that has one, the sources read by name
// as Resolve reads them and each one's kinds by name. A word none of whose
// kinds has a maker has no entry, nor has a provider setting no source maps.
func ProviderNames(as []Answerer) []ProviderName {
	label := map[string]string{}
	for _, a := range as {
		for _, kind := range a.Limits.KindNames() {
			word := a.Limits.Kinds[kind]
			if h, _ := agents.Lookup(kind); h.Maker != "" && label[word] == "" {
				label[word] = h.Maker
			}
		}
	}
	names := []ProviderName{}
	for _, word := range slices.Sorted(maps.Keys(label)) {
		names = append(names, ProviderName{Name: word, Label: label[word]})
	}
	return names
}

// providerLabel is what a person reads for the provider word: the maker names
// has for it, else the maker of that name whatever its capitals, else the word.
func providerLabel(names []ProviderName, word string) string {
	for _, n := range names {
		if n.Name == word {
			return n.Label
		}
	}
	for _, h := range agents.Harnesses {
		if strings.EqualFold(h.Maker, word) {
			return h.Maker
		}
	}
	return word
}
