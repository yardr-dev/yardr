// Package agents knows the coding-agent CLIs herdr can start: what yardr
// knows of each kind beyond what herdr does, read from the kind's file
// (store.Harness), and how each lists its models. Model lists are read live
// from the installed tool, so they stay current.
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"yardr.dev/yardr/internal/store"
)

// modelsWait is how long a tool has to list its models, and modelsSaid the
// characters kept of what one says when it fails.
const (
	modelsWait = 20 * time.Second
	modelsSaid = 200
)

// ModelRow is one model of a kind's list: the id that model= takes, the name a
// person reads, the levels of effort the model takes and the one it runs at
// when nobody sets one, and the subscription whose allowance it burns. A field
// the tool does not say is empty, and with no levels the kind's hold.
type ModelRow struct {
	ID           string   `json:"id"`
	Label        string   `json:"label"`
	Efforts      []string `json:"efforts"`
	Effort       string   `json:"effort"`
	Subscription string   `json:"subscription"`
}

// ModelIDs are the ids of rows, for a caller that shows names alone; nil for
// none.
func ModelIDs(rows []ModelRow) []string {
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids
}

// Models lists the installed agent's models as its file's models word says,
// bounded in time, a command being given env, a login's entries, over the
// yard's own environment. A kind whose file names no way lists none, with no
// error. Whatever the way, one rule for errors holds for every kind: a
// command that fails with no model in what it printed returns its error, and
// one that printed some has that read as if it had succeeded (a tool that
// lists its models and then complains of a login still lists them); a single
// file that cannot be read returns its error, a glob skips a file it cannot
// read and returns an error when it matches none; a text read as JSON that is
// none returns an error; and nothing picked from what was read is an empty
// list, not an error.
func Models(h store.Harness, ctx context.Context, env []string) ([]ModelRow, error) {
	m := h.Models
	if m == nil {
		return nil, nil
	}
	if len(m.List) > 0 {
		var rows []ModelRow
		for _, id := range m.List {
			rows = append(rows, ModelRow{ID: id, Efforts: []string{}})
		}
		return uniqRows(rows), nil
	}
	ctx, cancel := context.WithTimeout(ctx, modelsWait)
	defer cancel()
	text, err := modelText(ctx, m, env)
	rows, unread := readModels(m, text)
	if err != nil && len(rows) == 0 {
		return nil, err
	}
	return rows, unread
}

// modelText is what m's command, given env, prints or its files hold. A
// command that fails gives what it printed beside its error.
func modelText(ctx context.Context, m *store.ModelList, env []string) (string, error) {
	if len(m.Run) > 0 {
		cmd := exec.CommandContext(ctx, m.Run[0], m.Run[1:]...)
		cmd.Env = append(os.Environ(), env...)
		// A process the tool left behind may hold its output open for good, and
		// every call for the list waits for this one run.
		cmd.WaitDelay = 2 * time.Second
		out, err := cmd.Output()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("%s did not answer within %s", m.Run[0], modelsWait)
		}
		return string(out), toolError(err, cmd.Env)
	}
	path := homePath(m.File)
	if !strings.ContainsAny(path, `*?[\`) {
		body, err := os.ReadFile(path)
		return string(body), err
	}
	files, err := filepath.Glob(path)
	if err != nil || len(files) == 0 {
		return "", fmt.Errorf("no file matches %s", m.File)
	}
	var b strings.Builder
	for _, f := range files {
		if body, err := os.ReadFile(f); err == nil {
			b.Write(body)
			b.WriteByte('\n')
		}
	}
	return b.String(), nil
}

// toolError is err with the last line the tool said on its stderr for its
// words, where it said one. A line that holds a value of env is passed over:
// the words are kept and shown, and env is a login's.
func toolError(err error, env []string) error {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return err
	}
	for _, line := range slices.Backward(strings.Split(string(exit.Stderr), "\n")) {
		said := strings.TrimSpace(store.OneLine(line))
		if said == "" || slices.ContainsFunc(env, func(entry string) bool {
			_, value, _ := strings.Cut(entry, "=")
			return value != "" && (strings.Contains(line, value) || strings.Contains(said, value))
		}) {
			continue
		}
		if r := []rune(said); len(r) > modelsSaid {
			said = string(r[:modelsSaid])
		}
		return errors.New(said)
	}
	return err
}

// homePath is path with a leading ~ read as the user's home.
func homePath(path string) string {
	if rest, ok := strings.CutPrefix(path, "~"); ok && (rest == "" || rest[0] == '/') {
		home, _ := os.UserHomeDir()
		return home + rest
	}
	return path
}

// readModels is each model of the lines of text that m.From and m.To bound,
// picked by m.Pick or read as m.JSON, with no row that has no id and no id
// twice. The block begins at the first line From matches, that
// line included, since a help text names the models on the line of the flag
// itself; To is tried from the line after it, and the line it matches is left
// out.
func readModels(m *store.ModelList, text string) ([]ModelRow, error) {
	lines := strings.Split(text, "\n")
	if m.From != "" {
		from, err := regexp.Compile(m.From)
		if err != nil {
			return nil, err
		}
		start := len(lines)
		for i, l := range lines {
			if from.MatchString(l) {
				start = i
				break
			}
		}
		lines = lines[start:]
	}
	if m.To != "" && len(lines) > 1 {
		to, err := regexp.Compile(m.To)
		if err != nil {
			return nil, err
		}
		for i := 1; i < len(lines); i++ {
			if to.MatchString(lines[i]) {
				lines = lines[:i]
				break
			}
		}
	}
	text = strings.Join(lines, "\n")
	var rows []ModelRow
	var err error
	if m.JSON != nil {
		rows, err = jsonRows(m.JSON, text)
	} else {
		rows, err = pickRows(m.Pick, text)
	}
	if err != nil {
		return nil, err
	}
	return uniqRows(rows), nil
}

// pickRows is a row for each match of the pattern pick in text. A group named
// id, label, effort or subscription is that field of the row. With none named
// id, the id is every group but label and effort (a subscription among them)
// joined with "/", or the whole match where the pattern has no group. An id
// that carries its effort stays whole: that level is the row's one level and
// its default.
func pickRows(pick, text string) ([]ModelRow, error) {
	re, err := regexp.Compile(pick)
	if err != nil {
		return nil, err
	}
	names, hasID := re.SubexpNames()[1:], re.SubexpIndex("id") >= 0
	var rows []ModelRow
	for _, match := range re.FindAllStringSubmatch(text, -1) {
		row := ModelRow{Efforts: []string{}}
		var rest []string
		for i, name := range names {
			group := match[i+1]
			if name != "id" && name != "label" && name != "effort" {
				rest = append(rest, group)
			}
			if group == "" {
				continue
			}
			switch name {
			case "id":
				row.ID = group
			case "label":
				row.Label = strings.TrimSpace(group)
			case "effort":
				row.Effort, row.Efforts = group, []string{group}
			case "subscription":
				row.Subscription = group
			}
		}
		if !hasID {
			if len(names) == 0 {
				rest = match
			}
			row.ID = strings.Join(rest, "/")
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// jsonRows is a row for each model that the paths of j find in text, read as
// JSON values one after the other: a tool prints one, and the files of a glob
// follow one another in the text.
func jsonRows(j *store.ModelJSON, text string) ([]ModelRow, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	var rows []ModelRow
	for read := 0; ; read++ {
		var v any
		err := dec.Decode(&v)
		if errors.Is(err, io.EOF) && read > 0 {
			return rows, nil
		}
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		if err != nil {
			return nil, fmt.Errorf("the models are not JSON: %w", err)
		}
		for _, model := range valuesAt(v, strings.Split(j.Rows, ".")) {
			if hasValues(model, j.Where) {
				rows = append(rows, ModelRow{
					ID: stringAt(model, j.ID), Label: stringAt(model, j.Label),
					Efforts: stringsAt(model, j.Efforts), Effort: stringAt(model, j.Effort),
				})
			}
		}
	}
}

// valuesAt are the values in v at keys, the steps of a path: a step through a
// list goes through each of its entries, so a list at the end is its entries.
// A step that is missing, or that goes into what is no object, gives none.
func valuesAt(v any, keys []string) (out []any) {
	if list, ok := v.([]any); ok {
		for _, x := range list {
			out = append(out, valuesAt(x, keys)...)
		}
		return out
	}
	if len(keys) == 0 {
		return []any{v}
	}
	if m, ok := v.(map[string]any); ok {
		if x, ok := m[keys[0]]; ok {
			return valuesAt(x, keys[1:])
		}
	}
	return nil
}

// stringsAt are the strings at path in v, each once; a path that is unset, or
// leads to none, gives an empty list and never nil.
func stringsAt(v any, path string) []string {
	out := []string{}
	for _, x := range valuesAt(v, strings.Split(path, ".")) {
		if s, ok := x.(string); ok && s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// stringAt is the first string at path in v, "" for none.
func stringAt(v any, path string) string {
	if s := stringsAt(v, path); len(s) > 0 {
		return s[0]
	}
	return ""
}

// hasValues reports whether model has each value of where at its path.
func hasValues(model any, where map[string]string) bool {
	for path, want := range where {
		if !slices.ContainsFunc(valuesAt(model, strings.Split(path, ".")), func(x any) bool { return fmt.Sprint(x) == want }) {
			return false
		}
	}
	return true
}

// uniqRows is rows without those that have no id and those of an id that an
// earlier row has.
func uniqRows(rows []ModelRow) []ModelRow {
	seen := map[string]bool{}
	var out []ModelRow
	for _, r := range rows {
		if r.ID != "" && !seen[r.ID] {
			seen[r.ID] = true
			out = append(out, r)
		}
	}
	return out
}

// ModelContextWindow returns the harness's default window for the model,
// or zero if the window is unknown.
func ModelContextWindow(kind, model string) int {
	if kind != "claude" {
		return 0
	}
	// An API snapshot uses the same default as its undated model ID.
	if strings.HasPrefix(model, "claude-") {
		i := strings.LastIndexByte(model, '-')
		if _, err := time.Parse("20060102", model[i+1:]); err == nil {
			model = model[:i]
		}
	}
	// Claude Code auto-compacts these models at 400k by default. For
	// claude-opus-5-6 and claude-sonnet-5-6 the number comes from the automatic
	// compactions in Claude Code's transcripts, versions up to 2.1.358, read
	// 26 Dec 2026.
	// Sonnet and Haiku aliases can resolve to 200k models on some providers.
	switch model {
	case "opus", "best", "claude-opus-5-6", "claude-opus-5-5", "claude-opus-5", "claude-opus-4-8", "claude-opus-4-7",
		"fable", "claude-fable-5-2", "claude-fable-5-1", "claude-fable-5",
		"claude-sonnet-5-6", "claude-sonnet-5-5", "claude-sonnet-5", "claude-haiku-5-5":
		return 400_000
	}
	return 0
}

// Kinds are the herdr kinds, those yardr has a file for first, in their
// display order.
func Kinds() []string {
	var out []string
	for _, h := range Harnesses {
		out = append(out, h.Kind)
	}
	for _, k := range HerdrKinds {
		if _, ok := Lookup(k); !ok {
			out = append(out, k)
		}
	}
	return out
}

// IsKind reports whether herdr can start kind.
func IsKind(kind string) bool {
	for _, k := range HerdrKinds {
		if k == kind {
			return true
		}
	}
	return false
}
