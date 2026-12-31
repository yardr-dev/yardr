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

// yardNames finds a command that says who acts or which yard is meant. The
// quotes and backslashes a shell takes out are out already.
var yardNames = regexp.MustCompile(`--(actor|home)($|[^\w-])|YARDR_(ACTOR|CREW|HOME)`)

func namesTheYard(command string) bool {
	return yardNames.MatchString(strings.NewReplacer(`"`, "", `'`, "", `\`, "").Replace(command))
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
