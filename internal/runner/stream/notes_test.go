package stream

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"yardr.dev/yardr/internal/store"
)

// Each thing Claude Code no longer does is a note of its own, and a session in
// which it does them all has none, one with a refused question among them.
func TestNotes(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		env, message string
		late         bool
		want         []string
	}{
		"all is there":               {message: "talk hello"},
		"a rule refused":             {message: "refuse rule"},
		"a question asked":           {message: "helper"},
		"nobody asked":               {message: "refuse", want: []string{"did not ask the yard"}},
		"no states":                  {env: "STANDIN_NO_STATES=1", message: "talk hello", want: []string{"no longer tells its state"}},
		"not trusted":                {message: "untrusted", want: []string{"nobody has trusted its folder"}},
		"not trusted after the turn": {message: "untrusted late", late: true, want: []string{"nobody has trusted its folder"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var h *holder
			d, work, _, wait := inProcess(t, func(set *holder) {
				h = set
				h.env = append(h.env, c.env)
			})
			say(t, d, c.message)
			if c.message == "untrusted" {
				// The error output is another pipe than the lines, so the turn
				// ends only once the holder has what was said there.
				eventually(t, "the line on the error output", func() bool { return h.last.has(untrusted) })
				must(t, os.WriteFile(filepath.Join(work, "go"), nil, 0o600))
			}
			if c.late {
				eventually(t, "the turn ends before the error output", func() bool {
					s, err := d.Status()
					return err == nil && s.Turn != nil
				})
				must(t, os.WriteFile(filepath.Join(work, "go"), nil, 0o600))
				eventually(t, "the untrusted-folder mark", func() bool {
					s, err := d.Status()
					return err == nil && s.Untrusted
				})
			}
			waitStatus(t, d, "the end of the turn", turned)
			got := Notes(map[string]any{"runner": store.StreamRunner, handleDir: string(d)})
			ok := len(got) == len(c.want)
			for i := range c.want {
				ok = ok && strings.Contains(got[i], c.want[i])
			}
			if !ok {
				t.Errorf("notes %q, want %q", got, c.want)
			}
			must(t, d.send(me(), command{Do: doEnd}))
			must(t, wait())
		})
	}
	for _, handle := range []map[string]any{nil, {"runner": "herdr"}, {"runner": store.StreamRunner}, {"runner": store.StreamRunner, handleDir: t.TempDir()}} {
		if got := Notes(handle); got != nil {
			t.Errorf("notes on %v: %q", handle, got)
		}
	}
}

func TestNewerNote(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]bool{newestRun + " (Claude Code)": false, "2.1.99 (Claude Code)": false, "1.9.400": false, "": false, "a mess": false,
		"2.1.359 (Claude Code)": true, "2.2.0 (Claude Code)": true, "10.0.0": true} {
		if got := NewerNote(line); (got != "") != want {
			t.Errorf("NewerNote(%q) = %q", line, got)
		}
	}
}
