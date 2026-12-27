package store

// HarnessWords are what a harness file says of the kind's own program that
// the yard once wrote as Go for each kind: how it lists its models, the
// first-start state it keeps in its home, the switch for its own memory and
// the flags that let it read a brief. internal/agents holds them to their
// form when it loads the file; a kind whose file names none of them has no
// model list, no seeding, no memory switch and no brief flags.
type HarnessWords struct {
	// Models is how the installed program's models are listed; nil lists
	// none.
	Models *ModelList `yaml:"models" json:"models,omitempty"`
	// Seed is the JSON file in a session's home that keeps the harness's
	// first-start state, and the keys the yard sets true in it; nil seeds
	// nothing.
	Seed *HomeSeed `yaml:"seed" json:"seed,omitempty"`
	// MemoryOff switches the harness's own memory off in a session the yard
	// starts, so the yard's memory is the only one it has; nil switches
	// nothing.
	MemoryOff *MemoryOff `yaml:"memory_off" json:"memory_off,omitempty"`
	// MemoryDir is where the harness keeps its own memory of a project,
	// under the home, with {project} in it; "" when no such place is known.
	MemoryDir string `yaml:"memory_dir" json:"memory_dir,omitempty"`
	// BriefArgs are the arguments that let a session read its brief from a
	// directory outside its tree, with {dir} in them; nil for none.
	BriefArgs []string `yaml:"brief_args" json:"brief_args,omitempty"`
}

// ModelList lists a kind's models from exactly one of the output of Run, the
// text of File (a clean path or glob under the home, written ~/...) or the
// fixed List. From and To bound the lines of what Run or File gives, which
// Pick reads as text or JSON as JSON, never both (internal/agents).
type ModelList struct {
	Run  []string `yaml:"run" json:"run,omitempty"`
	File string   `yaml:"file" json:"file,omitempty"`
	List []string `yaml:"list" json:"list,omitempty"`
	From string   `yaml:"from" json:"from,omitempty"`
	To   string   `yaml:"to" json:"to,omitempty"`
	// Every match of Pick is a model. Groups named id, label, effort and
	// subscription are its fields; with none named id, the rest make its id.
	Pick string     `yaml:"pick" json:"pick,omitempty"`
	JSON *ModelJSON `yaml:"json" json:"json,omitempty"`
	// Env: the list depends on the environment. Partial: it holds examples.
	Env     bool `yaml:"env" json:"env,omitempty"`
	Partial bool `yaml:"partial" json:"partial,omitempty"`
}

// ModelJSON are the paths that read the models of a JSON text: keys joined by
// dots, a step through a list going through each entry. Rows leads to the
// models, the other paths are within one, and Where keeps those that match.
type ModelJSON struct {
	Rows    string            `yaml:"rows" json:"rows"`
	ID      string            `yaml:"id" json:"id"`
	Label   string            `yaml:"label" json:"label,omitempty"`
	Efforts string            `yaml:"efforts" json:"efforts,omitempty"`
	Effort  string            `yaml:"effort" json:"effort,omitempty"`
	Where   map[string]string `yaml:"where" json:"where,omitempty"`
}

// HomeSeed is a JSON file under a session's home and the key paths the yard
// sets true in it: Trusted, with {dir} for the folder a session starts in,
// before a start in the home, and Onboarded once a login the yard led is
// made.
type HomeSeed struct {
	File      string   `yaml:"file" json:"file"`
	Trusted   []string `yaml:"trusted" json:"trusted,omitempty"`
	Onboarded []string `yaml:"onboarded" json:"onboarded,omitempty"`
}

// MemoryOff is what a session starts with to switch the harness's memory
// off: environment entries, and arguments left out when the group's own
// arguments hold Unless (or its two words joined with "=").
type MemoryOff struct {
	Env    []string `yaml:"env" json:"env,omitempty"`
	Args   []string `yaml:"args" json:"args,omitempty"`
	Unless []string `yaml:"unless" json:"unless,omitempty"`
}
