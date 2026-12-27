package store

// ActionSource is where an agent's latest tool call is read, in a line of its
// session file or an entry its program prints (ReadsSource): Calls is the path
// to it, or to a list, in one whose type is one of Types.
type ActionSource struct {
	TypeField string                `yaml:"type_field" json:"type_field,omitempty"`
	Types     []string              `yaml:"types" json:"types"`
	Calls     string                `yaml:"calls" json:"calls"`
	Name      string                `yaml:"name" json:"name"`
	Input     string                `yaml:"input" json:"input"`
	At        string                `yaml:"at" json:"at"`
	AtUnit    string                `yaml:"at_unit" json:"at_unit,omitempty"`
	Words     []string              `yaml:"words" json:"words,omitempty"`
	Command   []string              `yaml:"command" json:"command,omitempty"`
	Tools     map[string]ActionTool `yaml:"tools" json:"tools"`
}

// ReadsSource is what yardr reads of a session by running the kind's own
// program, for a harness that keeps its sessions in no file yardr reads.
type ReadsSource struct {
	// HomeEnv is the variable that moves the harness's data directory: the
	// read is given the value the session started with.
	HomeEnv string      `yaml:"home_env" json:"home_env,omitempty"`
	Latest  *ReadSource `yaml:"latest" json:"latest,omitempty"`
	Whole   *ReadSource `yaml:"whole" json:"whole,omitempty"`
}

// ReadSource is one run of the kind's program, never a shell: Args, with the
// agent's session id where {session} stands, and in the JSON it prints the
// list of entries at Rows, which NewestFirst says the order of.
type ReadSource struct {
	Args        []string `yaml:"args" json:"args"`
	Rows        string   `yaml:"rows" json:"rows"`
	NewestFirst bool     `yaml:"newest_first" json:"newest_first,omitempty"`
}

// ActionTool is what a call of one tool says. On a text input the first Match
// whose Pattern matches wins, its group "file" or "command" naming what for.
type ActionTool struct {
	Pattern string       `yaml:"pattern" json:"pattern,omitempty"`
	Say     string       `yaml:"say" json:"say,omitempty"`
	File    string       `yaml:"file" json:"file,omitempty"`
	Skip    bool         `yaml:"skip" json:"skip,omitempty"`
	Match   []ActionTool `yaml:"match" json:"match,omitempty"`
}
