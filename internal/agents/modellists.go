package agents

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"yardr.dev/yardr/internal/store"
)

// modelsFresh is how long after a read a list is answered with no other.
const modelsFresh = 10 * time.Minute

// ModelLists keeps the last good list of models of each harness kind and
// login in models.json of the yard's home, and reads one again only when a
// call asks for it. The server makes one for all it serves, so two calls at
// once share one run of a tool, and nothing else writes the file. The file is
// a copy of what the tools say: one that is gone or does not read costs a
// slow answer.
type ModelLists struct {
	home   string
	mu     sync.Mutex
	people []modelUser             // as the last call found them
	runs   map[listState]*modelRun // the reads that are out
}

// NewModelLists is the keeper of the lists of the yard whose home is home.
func NewModelLists(home string) *ModelLists {
	return &ModelLists{home: home, runs: map[listState]*modelRun{}}
}

// listID is whose list a list is: its kind, and the env file and the key file
// that its login comes from, "" for one that has no part in it.
type listID struct {
	Kind    string `json:"kind"`
	EnvFile string `json:"env_file,omitempty"`
	KeyFile string `json:"key_file,omitempty"`
}

// listState is a list and when its files and its kind's program last changed,
// in nanoseconds since the epoch, 0 for none: a list read in another state is
// read again before it is answered.
type listState struct {
	listID
	EnvAt     int64 `json:"env_changed,omitempty"`
	KeyAt     int64 `json:"key_changed,omitempty"`
	ProgramAt int64 `json:"program_changed,omitempty"`
}

// keptList is a list as the file holds it: paths and times, and no value of a
// file. Unknown is why the last read failed, whose rows are then the earlier
// ones, with their time.
type keptList struct {
	listState
	ReadAt  time.Time  `json:"read_at"`
	Unknown string     `json:"unknown,omitempty"`
	Rows    []ModelRow `json:"rows"`
}

// modelRun is one read of a list; list is its outcome once done is closed.
type modelRun struct {
	done chan struct{}
	list keptList
}

// ModelAsk is what a call asks of the lists: the one list of Kind that Group
// or Crew would have, or with neither the one a member not made yet would; with
// Skip none, and with nothing set the list of everybody under the kind they run.
type ModelAsk struct {
	Skip              bool
	Kind, Group, Crew string
}

// ListedModels is a list as it is answered. Groups and Crew are those who
// would have it under its kind, whichever kind they run, and New says that a
// member not made yet would. ReadAt is when the rows were read, zero where
// there are none, and Unknown is why the last read gave none.
type ListedModels struct {
	New     bool       `json:"new"`
	Groups  []string   `json:"groups"`
	Crew    []string   `json:"crew"`
	ReadAt  time.Time  `json:"read_at,omitzero"`
	Unknown string     `json:"unknown"`
	Partial bool       `json:"partial"`
	Rows    []ModelRow `json:"rows"`
}

// KindModels is what the lists say of one kind. Models, Unknown and Earlier
// are the list with New for a client from before Lists: its ids, why there are
// none, and why they are earlier ones. Groups and Crew are, for each that runs
// the kind, its settings that its list lacks.
type KindModels struct {
	Lists            []ListedModels
	Models           []string
	Unknown, Earlier string
	Groups, Crew     map[string][]string
}

// modelUser is somebody a list can be for, with what their settings say.
type modelUser struct {
	name           string
	crew           bool
	kind           string // the one they run
	envFile, login string
	envCommand     bool
	model, effort  string
}

// modelUsers are the yard's groups and crew members that run a harness, after
// the one who has no name: a member not made yet, on the operator's login.
func modelUsers(settings map[string]string, groups []store.Group, crew []store.CrewMember) []modelUser {
	operator, def := settings[store.OperatorSetting], settings[store.DefaultKindSetting]
	people := []modelUser{{login: operator}}
	add := func(u modelUser, cfg map[string]any) {
		u.envFile, _ = cfg["env_file"].(string)
		if full, err := store.ExpandPath(u.envFile); err == nil && u.envFile != "" {
			u.envFile = full
		}
		u.model, _ = cfg["model"].(string)
		u.effort, _ = cfg["effort"].(string)
		u.envCommand = cfg["env_command"] != nil
		people = append(people, u)
	}
	for _, g := range groups {
		if g.Runner == "herdr" {
			add(modelUser{name: g.Name, kind: g.Kind(def), login: g.EffectiveLogin(operator)}, g.Config)
		}
	}
	for _, m := range crew {
		if store.RunsHarness(m.Runner) {
			add(modelUser{name: m.Name, crew: true, kind: cmp.Or(m.Kind, def), login: operator}, m.Config)
		}
	}
	return people
}

// unlisted are the settings of u that rows, its list under h, lacks. Nothing
// is told of a list that is empty or holds examples, nor of one whose login an
// env_command may change. The effort is held to the row of the model, or to
// the kind's levels where the row names none.
func (u modelUser) unlisted(h store.Harness, rows []ModelRow) []string {
	if len(rows) == 0 || h.Models.Partial || u.envCommand || u.model == "" {
		return []string{}
	}
	i := slices.IndexFunc(rows, func(r ModelRow) bool { return r.ID == u.model })
	if i < 0 {
		return []string{"model"}
	}
	levels := rows[i].Efforts
	if len(levels) == 0 && h.Flags.Effort != nil {
		levels = h.Flags.Effort.Levels
	}
	if u.effort != "" && len(levels) > 0 && !slices.Contains(levels, u.effort) {
		return []string{"effort"}
	}
	return []string{}
}

// of is the place in people of the one a asks a list for, the first for
// nobody by name, and makes a's kind the one its file is named for.
func (a *ModelAsk) of(people []modelUser) (int, error) {
	named := a.Group != "" || a.Crew != ""
	switch {
	case a.Skip && (a.Kind != "" || named):
		return 0, errors.New("skip_models runs no tool, so it takes no kind, group or crew")
	case a.Group != "" && a.Crew != "":
		return 0, errors.New("a list is asked for a group or for a crew member, not for both")
	case a.Kind == "" && named:
		return 0, errors.New("the list of a group or crew member is asked for with a kind")
	case a.Kind == "":
		return 0, nil
	}
	h, ok := Lookup(a.Kind)
	if !ok {
		return 0, fmt.Errorf("harness kind %s: %w", a.Kind, store.ErrNotFound)
	}
	a.Kind = h.Kind
	i := slices.IndexFunc(people, func(u modelUser) bool { return u.name == a.Group+a.Crew && u.crew == (a.Crew != "") })
	if i < 0 && a.Crew != "" {
		return 0, fmt.Errorf("crew member %s that runs a harness: %w", a.Crew, store.ErrNotFound)
	} else if i < 0 {
		return 0, fmt.Errorf("group %s that runs a harness: %w", a.Group, store.ErrNotFound)
	}
	return i, nil
}

// Answer reads the lists that ask names, each as its state asks for (read),
// and answers what is kept of every kind, by kind. Whose list is whose is
// worked out from the settings and the files as they stand, at each call.
func (l *ModelLists) Answer(ctx context.Context, ask ModelAsk, settings map[string]string, groups []store.Group, crew []store.CrewMember, installed func(kind string) bool) (map[string]KindModels, error) {
	people := modelUsers(settings, groups, crew)
	who, err := ask.of(people)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	l.people = people
	l.mu.Unlock()
	files := envFiles{}
	wanted := map[string][]wantedList{} // by kind, one for each of people
	runs := map[listID]*modelRun{}
	inUse := map[string]bool{}
	for _, u := range people {
		inUse[u.kind] = true
	}
	for _, h := range Harnesses {
		if h.Models == nil || !installed(h.Kind) {
			continue
		}
		program, _ := exec.LookPath(Executable(h.Kind))
		programAt := changedAt(program)
		for i, u := range people {
			w := l.want(h, u, files)
			w.ProgramAt = programAt
			wanted[h.Kind] = append(wanted[h.Kind], w)
			asked := h.Kind == ask.Kind && i == who
			if ask.Kind == "" && !ask.Skip {
				asked = u.kind == h.Kind || i == 0 && inUse[h.Kind]
			}
			if _, met := runs[w.listID]; asked && !met && w.unread == "" {
				runs[w.listID] = l.read(ctx, w)
			}
		}
	}
	got := map[listID]keptList{}
	for id, run := range runs {
		if run == nil {
			continue
		}
		select {
		case <-run.done:
			got[id] = run.list
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	l.mu.Lock()
	kept := l.load()
	l.mu.Unlock()
	maps.Copy(kept, got)

	out := map[string]KindModels{}
	for _, h := range Harnesses {
		k := KindModels{Lists: []ListedModels{}, Models: []string{}, Groups: map[string][]string{}, Crew: map[string][]string{}}
		place := map[listID]int{}
		for i, u := range people {
			var have keptList
			if i < len(wanted[h.Kind]) {
				w := wanted[h.Kind][i]
				ok := false
				if have, ok = kept[w.listID]; w.unread != "" {
					have, ok = keptList{Unknown: w.unread}, true
				}
				if ok {
					n, met := place[w.listID]
					if !met {
						n = len(k.Lists)
						place[w.listID] = n
						k.Lists = append(k.Lists, ListedModels{Groups: []string{}, Crew: []string{}, ReadAt: have.ReadAt,
							Unknown: have.Unknown, Partial: h.Models.Partial, Rows: append([]ModelRow{}, have.Rows...)})
					}
					k.Lists[n].add(u)
				}
			}
			if u.kind != h.Kind {
				continue
			}
			if u.crew {
				k.Crew[u.name] = u.unlisted(h, have.Rows)
			} else {
				k.Groups[u.name] = u.unlisted(h, have.Rows)
			}
		}
		switch {
		case ask.Skip:
			k.Unknown = "not asked"
		case !inUse[h.Kind] && h.Kind != ask.Kind:
			k.Unknown = "not in use"
		case h.Models == nil:
			k.Unknown = "no model lister"
		case wanted[h.Kind] == nil:
			k.Unknown = "not installed"
		case len(k.Lists) == 0 || !k.Lists[0].New: // the first of people is the one with no name
			k.Unknown = "not asked"
		case len(k.Lists[0].Rows) == 0:
			k.Unknown = k.Lists[0].Unknown
		default:
			k.Models, k.Earlier = ModelIDs(k.Lists[0].Rows), k.Lists[0].Unknown
		}
		out[h.Kind] = k
	}
	return out, nil
}

// add names u as one who would have the list.
func (m *ListedModels) add(u modelUser) {
	switch {
	case u.name == "":
		m.New = true
	case u.crew:
		m.Crew = append(m.Crew, u.name)
	default:
		m.Groups = append(m.Groups, u.name)
	}
}

// wantedList is the list somebody would have under a kind as things stand:
// the entries its tool is given over the server's environment, or why a file
// of theirs does not read, when no tool is run, as no session would start.
type wantedList struct {
	listState
	h      store.Harness
	env    []string
	unread string
}

// want is the list of u under h. An env file has a part in it where it has
// entries that carry the login (LoginEntries), and a key file where the kind
// takes a key that the env file does not set (KeyEntries), as the limits of a
// login are read (limits.ReadLogin, which this package cannot import). The
// entries stand in the order of a session's (herdr's withHarnessKey), the env
// file's last, so that they win.
func (l *ModelLists) want(h store.Harness, u modelUser, files envFiles) wantedList {
	w := wantedList{h: h, listState: listState{listID: listID{Kind: h.Kind}}}
	var own envFile
	if u.envFile != "" {
		if own = files.read(u.envFile, "the env file"); own.unread != "" {
			w.EnvFile, w.unread = u.envFile, own.unread
			return w
		}
		if w.env = LoginEntries(h.Kind, own.env); h.Models.Env || len(w.env) > 0 {
			w.EnvFile, w.EnvAt = u.envFile, own.at
		}
	}
	path, err := store.HarnessKeyFile(l.home, h.Kind, u.login)
	if err != nil || !slices.ContainsFunc(h.LoginEnv, func(name string) bool { return !setsName(own.env, name) }) {
		return w
	}
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return w
	}
	key := files.read(path, "the key file")
	entries := KeyEntries(h, own.env, key.env)
	if len(entries) > 0 || key.unread != "" {
		w.KeyFile, w.KeyAt, w.unread = path, key.at, key.unread
		w.env = append(entries, w.env...)
	}
	return w
}

// setsName reports whether env has an entry for name.
func setsName(env []string, name string) bool {
	return slices.ContainsFunc(env, func(entry string) bool { return strings.HasPrefix(entry, name+"=") })
}

// envFiles are the env files and key files one call has read, by path.
type envFiles map[string]envFile

type envFile struct {
	env    []string
	at     int64
	unread string // why it does not read, with no path in it
}

func (m envFiles) read(path, what string) envFile {
	if f, ok := m[path]; ok {
		return f
	}
	// The time first: a file written between the two reads as changed since.
	f := envFile{at: changedAt(path)}
	if read, err := store.ReadEnvFile(path); err == nil {
		f.env = read.Env
	} else {
		f.unread = Unread(err, what, path)
	}
	m[path] = f
	return f
}

// Unread is err, why store.ReadEnvFile did not read the file at path, for an
// answer that may hold no path: what stands in its place.
func Unread(err error, what, path string) string {
	if pe := (*fs.PathError)(nil); errors.As(err, &pe) {
		return what + ": " + pe.Err.Error()
	}
	if full, err := store.ExpandPath(path); err == nil {
		path = full // as the error names it
	}
	return strings.ReplaceAll(err.Error(), "env_file "+path, what)
}

// changedAt is when the file at path last changed, 0 where there is none.
func changedAt(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.ModTime().UnixNano()
}

// read has the list w read again as what is kept of it asks for: a run to
// wait for where there is none, or it was read in another state; nil where
// the kept one is the answer, with a run behind it once that is no longer
// fresh. No run ends with the call that began it, since others may wait for it.
func (l *ModelLists) read(ctx context.Context, w wantedList) *modelRun {
	l.mu.Lock()
	defer l.mu.Unlock()
	kept, ok := l.load()[w.listID]
	stands := ok && kept.listState == w.listState
	if age := time.Since(kept.ReadAt); stands && age >= 0 && age < modelsFresh {
		return nil
	}
	run := l.runs[w.listState]
	if run == nil {
		run = &modelRun{done: make(chan struct{})}
		l.runs[w.listState] = run
		go l.run(context.WithoutCancel(ctx), w, run)
	}
	if stands {
		return nil
	}
	return run
}

// run reads the list w from its tool and keeps it. A read that gives no rows
// leaves those that were there, with their time and state, and says why; with
// none there it is answered and not kept, so the next call asks again.
func (l *ModelLists) run(ctx context.Context, w wantedList, run *modelRun) {
	rows, err := Models(w.h, ctx, w.env)
	l.mu.Lock()
	defer l.mu.Unlock()
	defer close(run.done)
	delete(l.runs, w.listState)
	lists := l.load()
	run.list = keptList{listState: w.listState, ReadAt: time.Now().UTC(), Rows: rows}
	if len(rows) == 0 {
		run.list = lists[w.listID]
		run.list.Unknown = "it listed no models"
		if pe := (*fs.PathError)(nil); errors.As(err, &pe) {
			run.list.Unknown = pe.Err.Error()
		} else if err != nil {
			run.list.Unknown = err.Error()
		}
	}
	if len(run.list.Rows) == 0 {
		return
	}
	lists[w.listID] = run.list
	if l.save(lists) != nil && run.list.Unknown == "" {
		run.list.Unknown = "read, but the yard could not keep it in its home"
	}
}

func (l *ModelLists) path() string { return filepath.Join(l.home, "models.json") }

// load is the kept lists; a file that does not read is as none.
func (l *ModelLists) load() map[listID]keptList {
	lists := map[listID]keptList{}
	var file struct{ Lists []keptList }
	if body, err := os.ReadFile(l.path()); err == nil && json.Unmarshal(body, &file) == nil {
		for _, k := range file.Lists {
			lists[k.listID] = k
		}
	}
	return lists
}

// Listed is the model ids and the effort levels that the kept lists of kind
// name, those of every login, each once: what store.Catalogue.Listed asks. It
// takes no lock, as the file is replaced whole by a rename, so that a write of
// the store never waits for the keeper.
func (l *ModelLists) Listed(kind string) (models, efforts []string) {
	for id, list := range l.load() {
		if id.Kind != kind {
			continue
		}
		for _, r := range list.Rows {
			models, efforts = append(models, r.ID), append(efforts, r.Efforts...)
		}
	}
	slices.Sort(models)
	slices.Sort(efforts)
	return slices.Compact(models), slices.Compact(efforts)
}

// save writes lists whole, by a rename, less those whose files nobody of the
// yard has any more. That is judged by the paths, so that a file which does
// not read for a while loses no list.
func (l *ModelLists) save(lists map[listID]keptList) error {
	maps.DeleteFunc(lists, func(id listID, _ keptList) bool {
		return !slices.ContainsFunc(l.people, func(u modelUser) bool {
			key, _ := store.HarnessKeyFile(l.home, id.Kind, u.login)
			return (id.EnvFile == "" || id.EnvFile == u.envFile) && (id.KeyFile == "" || id.KeyFile == key)
		})
	})
	sorted := slices.SortedFunc(maps.Values(lists), func(a, b keptList) int {
		return cmp.Or(strings.Compare(a.Kind, b.Kind), strings.Compare(a.EnvFile, b.EnvFile), strings.Compare(a.KeyFile, b.KeyFile))
	})
	body, err := json.MarshalIndent(map[string]any{"lists": sorted}, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(l.home, ".models-*.tmp") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(body, '\n'))
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), l.path())
}
