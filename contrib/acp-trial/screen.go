package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	personStyle   = lipgloss.NewStyle().Bold(true)
	questionStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("3"))
	noticeStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	quietStyle    = lipgloss.NewStyle().Faint(true)
	plainStyle    = lipgloss.NewStyle()
	cursorStyle   = lipgloss.NewStyle().Reverse(true)
)

// firstRow takes the first row of width cells off a line that does not fit in
// one. While the line still fits, more text may follow on it and full is
// false. With words it breaks at a space where the row has one; without, no
// character is dropped.
func firstRow(line string, width int, words bool) (row, rest string, full bool) {
	if ansi.StringWidth(line) <= width {
		return line, "", false
	}
	row = ansi.Truncate(line, width, "")
	if row == "" { // a character wider than the window
		_, size := utf8.DecodeRuneInString(line)
		return line[:size], line[size:], true
	}
	if words {
		if line[len(row)] == ' ' {
			return row, line[len(row)+1:], true
		}
		if i := strings.LastIndexByte(row, ' '); i > 0 && strings.TrimSpace(row[:i]) != "" {
			return row[:i], line[i+1:], true
		}
	}
	return row, line[len(row):], true
}

// rows are the rows text takes in a window.
func rows(text string, width int, words bool) []string {
	var all []string
	for _, line := range strings.Split(text, "\n") {
		for full := true; full; {
			var row string
			row, line, full = firstRow(line, width, words)
			all = append(all, row)
		}
	}
	return all
}

// spoken is an agent's text without what would steer the terminal.
func spoken(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' {
			if r == '\t' {
				return ' '
			}
			return -1
		}
		return r
	}, text)
}

// visible is text with every character that does not show written out, so
// that what a person says yes to is all there to read.
func visible(text string) string {
	var b strings.Builder
	for _, r := range text {
		switch {
		case r == '\t':
			b.WriteString("    ")
		case r == '\n' || unicode.IsPrint(r):
			b.WriteRune(r)
		default:
			fmt.Fprintf(&b, "<%U>", r)
		}
	}
	return b.String()
}

// callOf splits what a tool is to be used with: the command, what the agent
// says it is for, and every other field by its name.
func callOf(input json.RawMessage) (command, purpose, others string) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(input, &fields) != nil {
		return "", "", string(input)
	}
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		var text string
		if json.Unmarshal(fields[name], &text) != nil {
			var flat bytes.Buffer
			_ = json.Compact(&flat, fields[name]) // it came out of valid JSON
			text = flat.String()
		}
		switch name {
		case "command":
			command = text
		case "description":
			purpose = text
		default:
			if strings.Contains(text, "\n") {
				text = "\n" + text
			}
			lines = append(lines, name+": "+text)
		}
	}
	return command, purpose, strings.Join(lines, "\n")
}

// yardNames finds text that says who acts or which yard is meant.
var yardNames = regexp.MustCompile(`--(actor|home)($|[^\w-])|YARDR_(ACTOR|CREW|HOME)`)

// yardAround finds what takes the crew member's name out of a command's
// environment, after which yardr takes the login user for the actor, and what
// speaks to the yard's socket without yardr. It counts only beside the yard.
var yardAround = regexp.MustCompile(`(^|[^\w.-])env([ \t]+-[^\s;&|]*([ \t]+[^\s;&|-][^\s;&|]*)?)*?[ \t]+(-($|[\s;&|])|-[A-Za-z0]*[iu]|--[iu])` +
	`|(^|[^\w-])unset($|[^\w-])|--unix-socket`)

// namesTheYard says whether text, a command or a file's, would act as another
// than the crew member in the yard at home. It is a hint to an agent that
// means well: there is always another way to write the same.
func namesTheYard(text, home string) bool {
	text = strings.ReplaceAll(text, "\\\n", "") // first, as a shell does
	text = strings.NewReplacer(`"`, "", `'`, "", `\`, "").Replace(text)
	if yardNames.MatchString(text) {
		return true
	}
	beside := strings.Contains(strings.ToLower(text), "yardr") || home != "" && strings.Contains(text, home)
	return beside && yardAround.MatchString(text)
}

// forbidden is the first part of a tool's input that namesTheYard, under the
// field it is in, or "". The agent's description of the call runs nothing, so
// what it names is no matter.
func forbidden(input json.RawMessage, home string) string {
	var fields map[string]any
	if json.Unmarshal(input, &fields) != nil {
		return forbiddenIn(string(input), home)
	}
	delete(fields, "description")
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		part := forbiddenIn(fields[name], home)
		switch {
		case part == "" && namesTheYard(name, home):
			return name
		case part != "" && name != "command":
			return name + ": " + part
		case part != "":
			return part
		}
	}
	return ""
}

// forbiddenIn looks through a decoded value, and through JSON written in a
// string, where a letter may be escaped.
func forbiddenIn(value any, home string) string {
	switch v := value.(type) {
	case string:
		if namesTheYard(v, home) {
			return v
		}
		var inner any
		if t := strings.TrimSpace(v); t != "" && strings.Contains(`{["`, t[:1]) && json.Unmarshal([]byte(t), &inner) == nil {
			return forbiddenIn(inner, home)
		}
	case []any:
		for _, one := range v {
			if part := forbiddenIn(one, home); part != "" {
				return part
			}
		}
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(v)) {
			if namesTheYard(name, home) {
				return name
			}
			if part := forbiddenIn(v[name], home); part != "" {
				return part
			}
		}
	}
	return ""
}

// oneLine is text that cannot begin a row of its own.
func oneLine(text string) string { return visible(strings.ReplaceAll(text, "\n", " ")) }

// toolName is a tool's name, short enough to stand in a line of the chat's.
func toolName(name string) string {
	return ansi.Truncate(strings.Join(strings.Fields(oneLine(name)), " "), 40, "…")
}

// bar puts a line in front of every row, so that no text of the agent's can
// pass for the chat's own.
func bar(text string, width int) []string {
	all := rows(visible(text), max(width-4, 1), false)
	for i := range all {
		all[i] = "  │ " + all[i]
	}
	return all
}
