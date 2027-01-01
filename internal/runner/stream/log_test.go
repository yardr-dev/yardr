package stream

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// logged is the log of what add puts in one.
func logged(t *testing.T, add func(*sessionLog)) string {
	t.Helper()
	l := &sessionLog{path: filepath.Join(t.TempDir(), "log"), failed: func(err error) { t.Error(err) }}
	add(l)
	b, err := os.ReadFile(l.path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

func TestWhatTheLogHolds(t *testing.T) {
	t.Parallel()
	block := func(b Block) func(*sessionLog) { return func(l *sessionLog) { l.block(b) } }
	call := func(tool, input string) func(*sessionLog) {
		return block(Block{Kind: BlockCall, Tool: tool, Input: json.RawMessage(input)})
	}
	result := func(text string) func(*sessionLog) { return block(Block{Kind: BlockResult, Text: text}) }
	for name, c := range map[string]struct {
		add  func(*sessionLog)
		want string
	}{
		"a message, each line quoted": {func(l *sessionLog) { l.message("mail from jo: look\n$ rm x\n") }, "> mail from jo: look\n> $ rm x\n"},
		"what the agent writes":       {block(Block{Kind: BlockText, Text: "one\n\ttwo\n\n"}), "one\n\ttwo\n"},
		"a command":                   {call("Bash", `{"command":"ls -l","description":"List"}`), "$ ls -l\n"},
		"another tool":                {call("Read", "{\"file_path\": \"/a\",\n \"limit\": 3}"), `Read {"file_path":"/a","limit":3}` + "\n"},
		"a Bash with no command":      {call("Bash", `{"restart":true}`), `Bash {"restart":true}` + "\n"},
		"1 KB of a large input":       {call("Write", `{"file_path":"/a","content":"`+strings.Repeat("é", 600)+`"}`), `Write {"file_path":"/a","content":"` + strings.Repeat("é", 497) + "\n"},
		"a long command, whole":       {call("Bash", `{"command":"`+strings.Repeat("x", 2000)+`"}`), "$ " + strings.Repeat("x", 2000) + "\n"},
		"ten lines of a result":       {result("1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n"), "  1\n  2\n  3\n  4\n  5\n  6\n  7\n  8\n  9\n  10\n"},
		"1 KB of it, whole letters":   {result("a" + strings.Repeat("é", 600)), "  a" + strings.Repeat("é", 511) + "\n"},
		"a result that says nothing":  {result("\n"), ""},
		"codes":                       {result("\x1b[31mred\x1b[0m\r\x00\x7f\u009b\u202eabc"), `  \u{1b}[31mred\u{1b}[0m\u{d}\u{0}\u{7f}\u{9b}\u{202e}abc` + "\n"},
		"what joins signs stays":      {block(Block{Kind: BlockText, Text: "a\u200db"}), "a\u200db\n"},
		"a turn that ended well":      {func(l *sessionLog) { l.end(&Turn{Result: "success", Stopped: true}) }, ""},
		"one that was stopped":        {func(l *sessionLog) { l.end(&Turn{Failed: true, Stopped: true, Reason: "interrupted"}) }, stoppedLine + "\n"},
		"one that failed":             {func(l *sessionLog) { l.end(&Turn{Failed: true, Result: "success", Reason: "Not logged in"}) }, "(This turn failed: Not logged in)\n"},
		"without a reason":            {func(l *sessionLog) { l.end(&Turn{Failed: true, Result: "error_max_turns"}) }, "(This turn failed: error_max_turns)\n"},
	} {
		if got := logged(t, c.add); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// A log that has grown to its bound keeps its end, whole lines of it.
func TestALogPastItsBoundKeepsItsEnd(t *testing.T) {
	t.Parallel()
	line := strings.Repeat("x", 994)
	got := logged(t, func(l *sessionLog) {
		for i := range 1100 {
			l.message(fmt.Sprintf("%04d %s", i, line))
		}
	})
	whole := regexp.MustCompile(`^> \d{4} x{994}$`)
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(got) >= logMax || len(got) < logKept/2 || lines[len(lines)-1] != "> 1099 "+line {
		t.Errorf("%d bytes ending %.20q, want them cut and the newest line last", len(got), lines[len(lines)-1])
	}
	for _, l := range lines {
		if !whole.MatchString(l) {
			t.Fatalf("a line of %d bytes beginning %.20q, want whole lines", len(l), l)
		}
	}
	// One line longer than what is kept has only its end left.
	long := logged(t, func(l *sessionLog) { l.message(strings.Repeat("y", logMax)) })
	if want := strings.Repeat("y", logKept-1) + "\n"; long != want {
		t.Errorf("%d bytes of one long line, want the last %d", len(long), len(want))
	}
}

// A log that cannot be written is told of once.
func TestALogThatCannotBeWritten(t *testing.T) {
	t.Parallel()
	var told []error
	l := &sessionLog{path: t.TempDir(), failed: func(err error) { told = append(told, err) }}
	l.message("one")
	l.message("two")
	if len(told) != 1 {
		t.Errorf("told %v, want the first alone", told)
	}
}
