package stream

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"

	"yardr.dev/yardr/internal/store"
)

// newestRun is the newest Claude Code this package was run with. A newer one
// may drop what the package stands on, above all the value stdio of
// --permission-prompt-tool, which is on no page of its documentation.
const newestRun = "2.1.358"

// untrusted is what Claude Code prints as an error where it leaves out the allow
// rules of a project whose folder nobody has trusted.
const untrusted = "this workspace has not been trusted"

// Notes are what Claude Code showed to be missing in the session of handle, for
// the operator to read: nothing for one that is not over the stream. The words
// are all written here, since the agent can write the status.
func Notes(handle map[string]any) (notes []string) {
	d, _ := holderOf(handle)
	if d == "" || handle["runner"] != store.StreamRunner {
		return nil
	}
	s, err := d.Status()
	if err != nil {
		return nil
	}
	if s.Unasked {
		notes = append(notes, "Claude Code refused a call that needs a permission and did not ask the yard for it. "+
			"Allow what the member works with in its args, or run it in a pane (--runner herdr)")
	}
	if s.Stateless {
		notes = append(notes, "Claude Code no longer tells its state, so the yard takes it from the end of each turn")
	}
	if s.Untrusted {
		notes = append(notes, "nobody has trusted its folder, so the allow rules in the project's settings do not hold. "+
			"Run claude there once and accept, then restart the member")
	}
	return notes
}

var release = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)`)

// releaseOf are the three numbers line begins with, none where it does not.
func releaseOf(line string) (numbers []int) {
	if m := release.FindStringSubmatch(line); m != nil {
		for _, s := range m[1:] {
			n, _ := strconv.Atoi(s)
			numbers = append(numbers, n)
		}
	}
	return numbers
}

// NewerNote says that the Claude Code whose version flag printed line is newer
// than any this was run with, "" where it is not or line names no version.
func NewerNote(line string) string {
	if slices.Compare(releaseOf(line), releaseOf(newestRun)) <= 0 {
		return ""
	}
	return fmt.Sprintf("Claude Code %s is newer than %s, the newest yardr ran a crew member over the stream with. "+
		"Nothing is known to be wrong; a note says so if it stops asking for permissions or telling its state", release.FindString(line), newestRun)
}
