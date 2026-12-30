// How a bead ask carries a --run command's bytes beside argv: the file
// --run-file names, for the commands that take a text, the prompt file a
// group add, group set or crew set ask carries, and the declaration file a
// source add ask carries.
package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"yardr.dev/yardr/internal/pack"
	"yardr.dev/yardr/internal/source"
	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/packs"
)

// checkShellAskFlags enforces the --run-shell and --run-dir rules: neither
// goes beside another run, depot-push or secret flag, and each needs the
// other. Clashes are checked first so either flag beside another card's
// flag names the clash rather than asking for its pair.
func checkShellAskFlags(c *cobra.Command) error {
	shell := c.Flags().Changed("run-shell")
	dir := c.Flags().Changed("run-dir")
	if !shell && !dir {
		return nil
	}
	which := "--run-shell"
	if !shell {
		which = "--run-dir"
	} else if dir {
		which = "--run-shell/--run-dir"
	}
	switch {
	case c.Flags().Changed("depot-push") || c.Flags().Changed("depot-push-off"):
		return fmt.Errorf("--depot-push turns a depot's push on or off and %s files a shell card: one of the two", which)
	case c.Flags().Changed("run"):
		return fmt.Errorf("--run proposes a command of the list and %s files a shell card: one of the two", which)
	case c.Flags().Changed("run-word"):
		return fmt.Errorf("--run-word gives a general card's words and %s files a shell card: one of the two", which)
	case c.Flags().Changed("secret") || c.Flags().Changed("secret-login") || c.Flags().Changed("secret-hook") || c.Flags().Changed("secret-group"):
		return fmt.Errorf("%s files a shell card and a secret flag asks for a value: one of the two", which)
	case c.Flags().Changed("run-cmd") || c.Flags().Changed("run-file"):
		return fmt.Errorf("%s files a shell card: --run-cmd and --run-file go beside --run, not beside it", which)
	case shell && !dir:
		return fmt.Errorf("--run-shell needs --run-dir <dir>: the absolute directory the line runs in (D: on stdin)")
	case dir && !shell:
		return fmt.Errorf("--run-dir names the directory a shell card runs in: it goes with --run-shell <line> (X: on stdin)")
	}
	return nil
}

// askRunCarried is the run ask --run names, as it is sent: the command as
// typed, in one string, for the yard to split and parse, and what that
// command carries beside it, each read once here so the store holds the
// bytes the card shows. file is what --run-file names, "" for none. Words
// given (the --run-word values, in order) make a general run ask instead:
// the verbatim words whole, with nothing read beside them, and the two
// forms together are refused. A leading line or connector word (after an
// optional yardr) is turned into pack for both --run and --run-word, so the
// store matches its pack rows, never-list and alone rules and the card shows
// yardr pack. A pack apply of a relative directory is sent absolute, against
// the directory the ask is typed in, since a relative path means nothing to
// the yard's server.
func askRunCarried(ctx context.Context, st store.API, command string, words []string, file string) (*store.AskRun, error) {
	if len(words) > 0 {
		if command != "" {
			return nil, fmt.Errorf("--run proposes a command of the list and --run-word gives a general card's words: one of the two")
		}
		return &store.AskRun{General: normalizePackWords(words)}, nil
	}
	command, err := packApplyAbsDir(ctx, st, command)
	if err != nil {
		return nil, err
	}
	command = normalizePackCommand(command)
	run := &store.AskRun{Argv: []string{command}}
	// Source add carries its file: read once here, beside the ask, so the
	// store holds the bytes the card shows.
	carried, err := sourceAddCarried(command)
	if err != nil {
		return nil, err
	}
	run.Carried = carried
	// Crew add takes its role from the file prompt= names where --run-file
	// names none, so the card shows the text either way.
	if file == "" && crewAddCommand(command) && plainRunLine(command) {
		file = crewPromptFile(command)
	}
	// What --run-file holds is the command's: where it goes in the ask, the
	// most a card shows of it and what a refusal calls it. A command that
	// takes none is refused with the flag, and one that needs a text and has
	// none is refused by the store.
	if file != "" {
		var data []byte
		switch {
		case flowSetCommand(command):
			data, err = readCardText(file, store.MaxRunFlow, "flow", "make it shorter, or keep it in the depot's repository as .yardr/flows/<flow>.flow")
			run.Flow = string(data)
		case flowSetStageCommand(command):
			data, err = readCardText(file, store.MaxRunFlow, "stage file", "make it shorter, and have it name a file of the depot's repository that says the rest")
			run.Flow = string(data)
		case crewAddCommand(command):
			data, err = readCrewRoleFile(file, store.PromptPlain)
			run.Role = string(data)
		case depotTestCommand(command), depotAddCommand(command):
			data, err = readCardText(file, store.MaxRunFlow, "test command", "")
			// The line break that ends a file is no part of the command.
			run.Test = strings.TrimRight(string(data), "\r\n")
		case hookAddCommand(command):
			if data, err = readCardText(file, store.MaxRunFlow, "hook table", ""); err == nil {
				run.HookTable, err = hookTableCarried(file, string(data))
			}
		}
		if err != nil {
			return nil, err
		}
		// Depot add and hook add file a card with no text where they name
		// none, so a blank file, which is a mistake about the file meant,
		// would file one in silence.
		if strings.TrimSpace(string(data)) == "" {
			return nil, fmt.Errorf("%s is blank: it holds no text for the ask to carry", store.OneLine(file))
		}
	}
	// Group add carries the text of the prompt file its --set prompt=
	// names, the same way: the store holds the approval to a file that
	// still holds those bytes, and the yard reads no file for the card.
	if groupAddCommand(command) {
		if run.Role, err = groupAddPrompt(command); err != nil {
			return nil, err
		}
	}
	// Group set and crew set carry the text of the prompt file their prompt=
	// names the same way, when they name one.
	if setPromptCommand(command) {
		if run.Role, err = promptFileText(command, store.PromptPlain); err != nil {
			return nil, err
		}
	}
	return run, nil
}

// runFileCommand reports whether the run ask of command takes a text from
// --run-file: the commands of askRunCarried's switch.
func runFileCommand(command string) bool {
	return flowSetCommand(command) || flowSetStageCommand(command) || crewAddCommand(command) ||
		depotTestCommand(command) || depotAddCommand(command) || hookAddCommand(command)
}

// flowSetStageCommand reports whether command is the run ask flow set-stage
// <flow> <stage> ...: those words, with or without the leading yardr. The
// store parses it; this only says the ask may carry a stage file's text
// beside it.
func flowSetStageCommand(command string) bool {
	words := strings.Fields(command)
	if len(words) > 0 && words[0] == "yardr" {
		words = words[1:]
	}
	return len(words) >= 4 && words[0] == "flow" && words[1] == "set-stage"
}

// flowSetCommand reports whether command is the run ask flow set
// <name>: those words, with or without the leading yardr. The store
// parses it; this only says the ask may carry a flow beside it.
func flowSetCommand(command string) bool {
	words := strings.Fields(command)
	if len(words) > 0 && words[0] == "yardr" {
		words = words[1:]
	}
	return len(words) == 3 && words[0] == "flow" && words[1] == "set"
}

// hookAddCommand reports whether command is the run ask hook add <name>
// ...: those words, with or without the leading yardr. The store parses
// it; this only says the ask may carry says and makes lines beside it.
func hookAddCommand(command string) bool {
	words := strings.Fields(command)
	if len(words) > 0 && words[0] == "yardr" {
		words = words[1:]
	}
	return len(words) >= 3 && words[0] == "hook" && words[1] == "add"
}

// hookTableCarried reads the table a hook add ask carries from the text of
// file: a line "S: <says>" or "M: <makes>" each, as the card shows the
// table. A line of no shape is refused here with its number, and nothing is
// stored; what the yard's records refuse is the card's.
func hookTableCarried(file, text string) (*store.AskHookTable, error) {
	var table store.AskHookTable
	for i, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		label, value, _ := askLabel(line)
		var err error
		switch label {
		case 'S':
			table.Says = append(table.Says, value)
			_, err = store.ParseSay(value)
		case 'M':
			table.Makes = append(table.Makes, value)
			_, err = store.ParseMake(value)
		default:
			err = fmt.Errorf("%q: want S: <says> or M: <makes>", line)
		}
		if err != nil {
			return nil, fmt.Errorf("%s line %d: %w", store.OneLine(file), i+1, err)
		}
	}
	return &table, nil
}

// normalizePackWords clones words and turns a leading "line" or "connector"
// word (after an optional "yardr") into "pack" so the store reads and stores
// the pack words its run-ask rules key on.
func normalizePackWords(words []string) []string {
	out := slices.Clone(words)
	at := 0
	if len(out) > 0 && out[0] == "yardr" {
		at = 1
	}
	if at < len(out) && (out[at] == "line" || out[at] == "connector") {
		out[at] = "pack"
	}
	return out
}

// normalizePackCommand rewrites a leading "line" or "connector" word (after
// an optional "yardr") in command to "pack", leaving the rest of the line
// untouched so any shape the store refuses stays refused.
func normalizePackCommand(command string) string {
	nextWord := func(pos int) (start, end int) {
		s := strings.IndexFunc(command[pos:], func(r rune) bool { return !unicode.IsSpace(r) })
		if s < 0 {
			return -1, -1
		}
		start = pos + s
		e := strings.IndexFunc(command[start:], unicode.IsSpace)
		if e < 0 {
			return start, len(command)
		}
		return start, start + e
	}
	start, end := nextWord(0)
	if start < 0 {
		return command
	}
	if command[start:end] == "yardr" {
		start, end = nextWord(end)
		if start < 0 {
			return command
		}
	}
	if w := command[start:end]; w == "line" || w == "connector" {
		return command[:start] + "pack" + command[end:]
	}
	return command
}

// unnamedLineDepot finds --depot only when no positional name was given.
// Every flag on this row takes a value. The store checks the flags.
func unnamedLineDepot(args []string) string {
	var depot string
	for i := 0; i < len(args); i++ {
		flag, value, set := strings.Cut(args[i], "=")
		if !strings.HasPrefix(flag, "--") {
			return ""
		}
		if !set {
			i++
			if i == len(args) {
				return ""
			}
			value = args[i]
		}
		if flag == "--depot" {
			depot = value
		}
	}
	return depot
}

// packApplyAbsDir is a pack apply run ask's command with a relative
// directory made absolute, against the directory the ask is typed in: the
// yard stores the command as its server reads it, and a relative path
// means nothing there. A bare name, a URL and an absolute directory stand
// as typed, as does any other command, and a line the store will refuse
// is refused there, rewritten or not. With --depot alone a line names
// the depot's own directory, so the card shows the command in full.
func packApplyAbsDir(ctx context.Context, st store.API, command string) (string, error) {
	if !plainRunLine(command) {
		return command, nil
	}
	words := strings.Fields(command)
	at := 0
	if len(words) > 0 && words[0] == "yardr" {
		at = 1
	}
	if len(words)-at < 3 || words[at+1] != "apply" || !slices.Contains([]string{"pack", "line", "connector"}, words[at]) {
		return command, nil
	}
	dir := words[at+2]
	if name := unnamedLineDepot(words[at+2:]); name != "" && words[at] != "connector" {
		r, err := st.GetDepot(ctx, name)
		if err != nil {
			return "", err
		}
		dir = filepath.Join(r.Path, store.RepoLineDir)
		if !filepath.IsAbs(dir) || len(strings.Fields(dir)) != 1 || !plainRunLine(dir) {
			return "", fmt.Errorf("depot %s: %q is not an absolute directory a run ask can name", name, dir)
		}
		return strings.Join(slices.Insert(words, at+2, dir), " "), nil
	}
	if !store.IsPackDir(dir) || pack.IsURL(dir) || filepath.IsAbs(dir) {
		return command, nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	words[at+2] = abs
	return strings.Join(words, " "), nil
}

// plainRunLine reports whether command has only the characters a run ask's
// line takes (the store's parseRow). A command the store will refuse is
// refused there, carried or not, so no file is read for it.
func plainRunLine(command string) bool {
	if strings.ContainsRune(command, ',') {
		return false
	}
	for _, r := range command {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(" \t._/=-@:[]", r) {
			continue
		}
		return false
	}
	return true
}

// groupAddCommand reports whether command is the run ask group add <name>
// ...: those words, with or without the leading yardr. The store parses
// it; this only says the ask may carry a prompt file's text beside it.
func groupAddCommand(command string) bool {
	words := strings.Fields(command)
	if len(words) > 0 && words[0] == "yardr" {
		words = words[1:]
	}
	return len(words) >= 3 && words[0] == "group" && words[1] == "add"
}

// groupSetCommand reports whether command is the run ask group set <name>
// ...: those words, with or without the leading yardr.
func groupSetCommand(command string) bool {
	words := strings.Fields(command)
	if len(words) > 0 && words[0] == "yardr" {
		words = words[1:]
	}
	return len(words) >= 3 && words[0] == "group" && words[1] == "set"
}

// groupAddPrompt reads what a run ask of group add ... carries: the text
// of the file its --set prompt=<file> names, once, so the store holds the
// bytes the card shows. It answers "" for any other command, for a group
// add that names no prompt, and for a relative prompt such as a role name.
// A file that cannot be read or is past a card's bound is refused here, and
// nothing is stored.
func groupAddPrompt(command string) (string, error) {
	if !groupAddCommand(command) {
		return "", nil
	}
	return promptFileText(command, "name a role as --set prompt=roles/<name>.md, or "+store.PromptPlain)
}

// setPromptCommand reports whether command is the run ask group set <name>
// ... or crew set <name> ...: those words, with or without the leading
// yardr. The store parses it; this only says the ask may carry a prompt
// file's text beside it, when it names one.
func setPromptCommand(command string) bool {
	words := strings.Fields(command)
	if len(words) > 0 && words[0] == "yardr" {
		words = words[1:]
	}
	return len(words) >= 3 && (words[0] == "group" || words[0] == "crew") && words[1] == "set"
}

// promptFileText is the text of the file the prompt= of a --run command
// names, once, so the store holds the bytes the card shows. It answers ""
// for a command that names no prompt, for a relative prompt (the store
// decides whether a relative value such as a role name is allowed), and
// for one the store will refuse before it reads any file. A file that
// cannot be read or is past a card's bound is refused here, and nothing
// is stored.
func promptFileText(command, otherwise string) (string, error) {
	if !plainRunLine(command) {
		return "", nil
	}
	file := crewPromptFile(command)
	if file == "" || !filepath.IsAbs(file) {
		return "", nil
	}
	data, err := readCrewRoleFile(file, otherwise)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// crewAddCommand reports whether command is the run ask crew add <name>
// ...: those words, with or without the leading yardr. The store parses
// it; this only says the ask carries a role file beside it.
func crewAddCommand(command string) bool {
	words := strings.Fields(command)
	if len(words) > 0 && words[0] == "yardr" {
		words = words[1:]
	}
	return len(words) >= 3 && words[0] == "crew" && words[1] == "add"
}

// crewPromptFile is the file prompt= names in a crew add command, as
// typed: a bare prompt=<file>, or the terminal's --set prompt=<file>.
// "" where the command names none.
func crewPromptFile(command string) string {
	words := strings.Fields(command)
	if len(words) > 0 && words[0] == "yardr" {
		words = words[1:]
	}
	for i := 0; i < len(words); i++ {
		word := words[i]
		if word == "--set" && i+1 < len(words) {
			i++
			word = words[i]
		} else if v, ok := strings.CutPrefix(word, "--set="); ok {
			word = v
		}
		if v, ok := strings.CutPrefix(word, "prompt="); ok {
			return v
		}
	}
	return ""
}

func readCrewRoleFile(file, otherwise string) ([]byte, error) {
	return readCardText(file, store.MaxRunCrewRole, "role", otherwise)
}

// readCardText reads the file a card carries as text, named what in its
// refusals: a regular file, opened without blocking so that a pipe cannot
// hold the ask, and at most limit bytes, held to be UTF-8, which a card
// shows whole. A file past limit is refused here with its true size, naming
// otherwise where given, instead of handing limit+1 bytes to the store.
func readCardText(file string, limit int, what, otherwise string) ([]byte, error) {
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %s", store.OneLine(file), store.OneLine(err.Error()))
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%s: %s", store.OneLine(file), store.OneLine(err.Error()))
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: the %s is not a regular file", store.OneLine(file), what)
	}
	tooBig := func(size int64) error {
		if otherwise != "" {
			return fmt.Errorf("%s %s is %d bytes, past the %d a card holds and shows whole: %s", what, store.OneLine(file), size, limit, otherwise)
		}
		return fmt.Errorf("%s %s is %d bytes, past the %d a card holds and shows whole", what, store.OneLine(file), size, limit)
	}
	if info.Size() > int64(limit) {
		return nil, tooBig(info.Size())
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %s", store.OneLine(file), store.OneLine(err.Error()))
	}
	if len(data) > limit {
		size := int64(len(data))
		if after, err := f.Stat(); err == nil && after.Size() > size {
			size = after.Size()
		}
		return nil, tooBig(size)
	}
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("the %s in %s is not valid UTF-8 text: a card carries text only", what, store.OneLine(file))
	}
	return data, nil
}

// depotAddCommand reports whether command is the run ask depot add
// <name> ...: those words, with or without the leading yardr. The store
// parses it; this only says the ask may carry a test command beside it.
func depotAddCommand(command string) bool {
	words := strings.Fields(command)
	if len(words) > 0 && words[0] == "yardr" {
		words = words[1:]
	}
	return len(words) >= 3 && words[0] == "depot" && words[1] == "add"
}

// depotTestCommand reports whether command is the run ask depot test
// <depot>: exactly those three words, with or without the leading yardr. The
// store parses it; this only says the ask may carry a test command beside
// it, so no character gate goes here: a command the store refuses is refused
// there, carried or not.
func depotTestCommand(command string) bool {
	words := strings.Fields(command)
	if len(words) > 0 && words[0] == "yardr" {
		words = words[1:]
	}
	return len(words) == 3 && words[0] == "depot" && words[1] == "test"
}

// sourceAddCarried reads what a run ask of source add <file> carries:
// the declaration file once, resolved as yardr source add resolves it
// (a name yardr carries a source under, where no file stands), and each
// relative program's bytes from beside it as CopyCommandFiles reads
// them, each with its SHA-256. It answers nil for any other command. A
// file that cannot be read or does not parse is refused here, in the
// parser's words, and nothing is stored.
func sourceAddCarried(command string) ([]store.AskSource, error) {
	// Match parseRow's character gate before touching a path: a command
	// the store will reject must not make the CLI read a file first.
	if strings.ContainsRune(command, ',') {
		return nil, nil
	}
	for _, r := range command {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(" \t._/=-@:[]", r) {
			continue
		}
		return nil, nil
	}
	words := strings.Fields(command)
	if len(words) > 0 && words[0] == "yardr" {
		words = words[1:]
	}
	if len(words) != 3 || words[0] != "source" || words[1] != "add" {
		return nil, nil
	}
	file := words[2]
	text, known, err := sourceAskDeclaration(file)
	if err != nil {
		return nil, err
	}
	d, err := source.Parse(file, text)
	if err != nil {
		return nil, fmt.Errorf("%s", store.OneLine(err.Error()))
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	declDir := filepath.Dir(abs)
	total := len(text)
	var programs []string
	seen := map[string]bool{}
	for _, c := range d.Commands() {
		if c.Relative() && !seen[c.Argv[0]] {
			seen[c.Argv[0]] = true
			programs = append(programs, c.Argv[0])
		}
	}
	var files []store.AskFile
	for _, prog := range programs {
		data, err := sourceAskCommandFile(known, declDir, prog, d.Name)
		if err != nil {
			return nil, fmt.Errorf("source %s: a command's program %s is a file beside the declaration's file: %v", d.Name, store.OneLine(prog), err)
		}
		total += len(data)
		if total > store.MaxRunSourceTexts {
			return nil, fmt.Errorf("source %s: its declaration with command files exceeds %d bytes together: a card carries at most that, so make its files shorter, or split it into two sources", d.Name, store.MaxRunSourceTexts)
		}
		sum := sha256.Sum256(data)
		files = append(files, store.AskFile{Program: prog, Text: string(data), SHA256: hex.EncodeToString(sum[:])})
	}
	return []store.AskSource{{Name: d.Name, Text: string(text), Files: files}}, nil
}

// sourceAskDeclaration reads the declaration a source add ask names the way
// yardr source add reads its argument: the file, or where no file stands,
// the source yardr carries under that name, whose command files stand in
// known. A file is read as an ask reads one (readSourceAskFile), since this
// runs in a pane on a path the crew member chose.
func sourceAskDeclaration(file string) (text []byte, known fs.FS, err error) {
	if text, known, ok := knownFor(file); ok {
		return text, known, nil
	}
	text, err = readSourceAskFile(file, store.MaxRunSourceDeclaration, "the declaration")
	return text, nil, err
}

// sourceAskCommandFile reads the file the program prog of the source name
// names: from the source yardr carries (known), else from beside the
// declaration's file, where one of yardr's packs in a checkout shows the files
// it shares too (packs.Checkout).
func sourceAskCommandFile(known fs.FS, declDir, prog, name string) ([]byte, error) {
	if known != nil {
		return fs.ReadFile(known, prog)
	}
	if files := packs.Checkout(declDir); files != nil {
		// Looked at first: opening a pipe would wait for its writer.
		if info, err := fs.Stat(files, prog); err == nil && info.Mode().IsRegular() {
			return fs.ReadFile(files, prog)
		}
	}
	return readSourceAskFile(filepath.Join(declDir, prog), store.MaxRunSourceCommandFile, "source "+name+" command file "+store.OneLine(prog))
}

func readSourceAskFile(file string, limit int, what string) ([]byte, error) {
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %s", store.OneLine(file), store.OneLine(err.Error()))
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%s: %s", store.OneLine(file), store.OneLine(err.Error()))
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %s is not a regular file", store.OneLine(file), what)
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %s", store.OneLine(file), store.OneLine(err.Error()))
	}
	if len(data) > limit {
		advice := "make it shorter"
		if what == "the declaration" {
			advice += ", or split the source in two"
		}
		return nil, fmt.Errorf("%s exceeds %d bytes: a run ask carries at most that, so %s", what, limit, advice)
	}
	return data, nil
}

// followsArg reads --follows <ask>[:<option>]: the lead's ask, and the option
// whose pick runs the follow-on, 0 for a lead that is a run ask.
func followsArg(arg string) (*store.AskFollows, error) {
	lead, option, picked := strings.Cut(arg, ":")
	f := &store.AskFollows{}
	var err error
	if f.Lead, err = strconv.ParseUint(lead, 10, 64); err != nil || f.Lead == 0 {
		return nil, fmt.Errorf("--follows %q: want <ask>[:<option>], the lead's ask on this bead and the option whose pick runs this one", arg)
	}
	if picked {
		if f.Option, err = strconv.Atoi(option); err != nil || f.Option < 1 {
			return nil, fmt.Errorf("--follows %q: want <ask>[:<option>], the lead's ask on this bead and the option whose pick runs this one", arg)
		}
	}
	return f, nil
}
