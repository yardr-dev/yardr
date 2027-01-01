package stream

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"unicode"
)

// A session over the stream has no pane to look into. The holder keeps a plain
// text log of what it did in the session's directory instead, which the yard
// shows as the member's Screen.

const (
	// logMax is the size at which the log is written anew, with its last
	// logKept bytes: as much of a log as the yard shows.
	logMax  = 1 << 20
	logKept = 64 << 10
	// The log has the first resultLines lines of a tool's result, and of those,
	// or of a tool's input, no more than heldBytes.
	resultLines = 10
	heldBytes   = 1 << 10
)

// stoppedLine says that a turn was stopped, in the log and in the letter of one.
const stoppedLine = "(This turn was stopped before it ended.)"

// sessionLog is the log of one session, in the file at path.
type sessionLog struct {
	path   string
	failed func(error) // told of the first entry that cannot be written
	told   bool
}

// message notes a message that was handed over. Each of its lines is quoted,
// so that no line of a mail reads as one of the agent's calls.
func (l *sessionLog) message(text string) {
	l.add("> " + strings.ReplaceAll(strings.TrimRight(text, "\n"), "\n", "\n> "))
}

// block notes a part of a message of Claude Code's.
func (l *sessionLog) block(b Block) {
	switch b.Kind {
	case BlockText:
		l.add(strings.TrimRight(b.Text, "\n"))
	case BlockCall:
		l.add(callLine(b.Tool, b.Input))
	case BlockResult:
		l.add(indented(b.Text))
	}
}

// end notes how a turn ended where it did not end well.
func (l *sessionLog) end(t *Turn) {
	switch {
	case !t.Failed:
	case t.Stopped:
		l.add(stoppedLine)
	default:
		l.add("(This turn failed: " + cmp.Or(t.Reason, t.Result) + ")")
	}
}

// callLine is a call as the log has it: a command whole, as it is typed, which is
// what a person looks for, and any other tool with the beginning of what it is
// used with, on one line, so that one large call does not push the rest out.
func callLine(tool string, input json.RawMessage) string {
	var bash struct {
		Command string `json:"command"`
	}
	if tool == "Bash" && json.Unmarshal(input, &bash) == nil && bash.Command != "" {
		return "$ " + bash.Command
	}
	var one bytes.Buffer
	if json.Compact(&one, input) != nil {
		return tool
	}
	return tool + " " + held(one.String())
}

// ranCommand reports whether the log has a command the agent ran: a line that
// callLine wrote. A mail's lines are quoted and a result's are indented.
func (d Dir) ranCommand() bool {
	b, err := os.ReadFile(d.logFile())
	return err == nil && (bytes.HasPrefix(b, []byte("$ ")) || bytes.Contains(b, []byte("\n$ ")))
}

// indented is the beginning of a tool's result, behind two spaces: its first
// lines, and no more of them than heldBytes.
func indented(result string) string {
	result = strings.TrimRight(result, "\n")
	if result == "" {
		return ""
	}
	lines := strings.SplitN(result, "\n", resultLines+1)
	result = held(strings.Join(lines[:min(len(lines), resultLines)], "\n"))
	return "  " + strings.ReplaceAll(result, "\n", "\n  ")
}

// held is the first heldBytes of s, in whole letters.
func held(s string) string {
	if len(s) > heldBytes {
		s = strings.ToValidUTF8(s[:heldBytes], "")
	}
	return s
}

// add appends entry on lines of its own, and does nothing with an empty one.
func (l *sessionLog) add(entry string) {
	if entry == "" {
		return
	}
	if err := l.write(shown(entry) + "\n"); err != nil && !l.told {
		l.told = true
		l.failed(err)
	}
}

func (l *sessionLog) write(s string) error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil || info.Size() < logMax {
		return err
	}
	// One byte early, which tells whether the cut falls inside a line.
	end := make([]byte, logKept+1)
	if _, err := f.ReadAt(end, info.Size()-int64(len(end))); err != nil {
		return err
	}
	// Where no line begins in it, it is the end of one long line, which is all
	// there is to keep.
	if _, rest, _ := bytes.Cut(end, []byte{'\n'}); len(rest) > 0 {
		end = rest
	} else {
		end = end[1:]
	}
	return putWhole(l.path, end)
}

// shown is s with a code in place of each control character but a line break
// and a tab, and of each that turns the direction of text: nothing the agent
// read may steer the terminal or the app that draws the log.
func shown(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)) {
			fmt.Fprintf(&b, `\u{%x}`, r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
