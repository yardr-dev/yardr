package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"yardr.dev/yardr/internal/store"
)

// printSessions prints what crew show has on the sessions of r below its first
// lines: each conversation's, and how a stream member's goes on in a terminal.
// home is where a member with no directory of its own works.
func printSessions(ctx context.Context, w io.Writer, st store.API, r store.CrewMember, home string, unread map[string]int, lost bool, lostAt time.Time) {
	for _, u := range r.ConversationUsers() {
		cs := r.Session(u)
		csState := or(cs.State, "stopped")
		if lost && cs.Live() {
			csState = store.UnknownSince(lostAt)
		}
		fmt.Fprintf(w, "  for %s: %s · %s · inbox %d unread\n", u, csState, sessionAgent(cs.Handle), unread[u])
		if cs.ContextAt != nil {
			fmt.Fprintf(w, "  for %s: context %d%% of %s at %s\n", u, cs.ContextPct, shortWindow(cs.ContextWindow), cs.ContextAt.Local().Format("15:04"))
		}
		if f := sessionFailures(r.Name, r.Enabled, u, cs, time.Now()); f != "" {
			fmt.Fprintf(w, "  for %s: %s", u, f)
			if reason := lastSessionFailure(ctx, st, r, u); reason != "" {
				fmt.Fprintf(w, ", the last with: %s", reason)
			}
			fmt.Fprintln(w)
		}
	}
	// A session over the stream has no pane to take over, and Claude Code can
	// resume it in a terminal once the yard has let go of it.
	if id, _ := r.Handle[store.HandleAgentSession].(string); r.RunnerOf(r.Handle) == store.StreamRunner && id != "" {
		fmt.Fprintf(w, "  to go on with its session yourself: yardr crew stop %s, then claude --resume %s in %s; what you type there runs as you, not as %s\n",
			r.Name, id, or(r.Dir, home), r.Name)
	}
}
