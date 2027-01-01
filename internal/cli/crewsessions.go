package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"time"

	"yardr.dev/yardr/internal/runner/stream"
	"yardr.dev/yardr/internal/store"
)

// printSessions prints what crew show has on the sessions of r below its first
// lines: the notes on those over the stream, each conversation's, and how a
// stream member's goes on in a terminal.
// home is where a member with no directory of its own works.
func printSessions(ctx context.Context, w io.Writer, st store.API, r store.CrewMember, home string, unread map[string]int, lost bool, lostAt time.Time) {
	for _, n := range streamNotes(r) {
		fmt.Fprintln(w, "  "+n)
	}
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

// streamNotes are the notes on each session of r that runs over the stream
// (stream.Notes).
func streamNotes(r store.CrewMember) (notes []string) {
	for _, u := range append([]string{""}, r.ConversationUsers()...) {
		cs, who := r.Session(u), "crew "+r.Name
		if u != "" {
			who += " for " + u
		}
		if !cs.Live() {
			continue
		}
		for _, n := range stream.Notes(cs.Handle) {
			notes = append(notes, who+": "+n)
		}
	}
	return notes
}

// newerClaudeNote is stream.NewerNote of the Claude Code on this machine, where
// a crew member runs over the stream.
func newerClaudeNote(crew []store.CrewMember, machine []need) []string {
	if slices.ContainsFunc(crew, func(r store.CrewMember) bool { return r.Runner == store.StreamRunner }) {
		for _, n := range machine {
			// What another program of that name printed says nothing of Claude Code.
			if n.Harness == "claude" && n.Version != nil && n.Version.State == versionAnswers {
				if note := stream.NewerNote(n.Version.Output); note != "" {
					return []string{note}
				}
			}
		}
	}
	return nil
}

// sessionAgent says where the session of handle runs: its herdr agent's name,
// or that it is over the stream; "-" where none runs.
func sessionAgent(handle map[string]any) string {
	if overStream(handle) {
		return "over Claude Code's own stream"
	}
	return or(herdrAgent(handle), "-")
}

// herdrAgent is herdr's name for the agent of handle; "" for a session that has
// none. One over the stream has a name in its handle too, which herdr does not
// know.
func herdrAgent(handle map[string]any) string {
	if overStream(handle) {
		return ""
	}
	agent, _ := handle["agent"].(string)
	return agent
}
