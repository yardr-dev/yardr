package cli

import (
	"os"
	"strings"
	"testing"

	"yardr.dev/yardr/internal/runner/stream"
)

// The holder's subcommand, and the one it runs, are there and out of help. The
// holder's takes Claude Code's flags for
// nobody's but its own, and leaves nothing in the home of whoever types it.
func TestStreamHoldIsHidden(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	run := func(args ...string) (string, int) {
		var errs strings.Builder
		out, code := executeOut(&app{env: map[string]string{"YARDR_HOME": home}, stderr: &errs}, args...)
		return out + errs.String(), code
	}
	if out, code := run("--help"); code != 0 || strings.Contains(out, stream.Subcommand) || strings.Contains(out, stream.InboxSubcommand) {
		t.Errorf("exit %d, help names the subcommand:\n%s", code, out)
	}
	if out, code := run(stream.Subcommand, "--model", "x"); code != 1 || !strings.Contains(out, "nothing to be typed") {
		t.Errorf("exit %d, %q, want its refusal", code, out)
	}
	if out, code := run(stream.InboxSubcommand, "next", "--through", "1"); code == 0 || strings.Contains(out, "unknown command") {
		t.Errorf("exit %d, %q, want it refused to whoever is no member", code, out)
	}
	if left, err := os.ReadDir(home); err != nil || len(left) != 0 {
		t.Errorf("left %v in the home (%v)", left, err)
	}
}
