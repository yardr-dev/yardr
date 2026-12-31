package cli

import (
	"github.com/spf13/cobra"

	"yardr.dev/yardr/internal/runner/stream"
)

// streamHoldCmd is the process that keeps a session's stream (stream.Hold),
// which yardr starts and nobody types.
func (a *app) streamHoldCmd() *cobra.Command {
	return &cobra.Command{
		Use:    stream.Subcommand,
		Short:  "Hold Claude Code's stream for one session",
		Hidden: true,
		// What follows is Claude Code's, flags and all.
		DisableFlagParsing: true,
		// In place of the root's: the holder reads no yard, asks for no actor,
		// and is no command a person ran.
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
		RunE:              func(_ *cobra.Command, args []string) error { return stream.Hold(args) },
	}
}
