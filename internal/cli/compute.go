package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"yardr.dev/yardr/internal/compute"
	"yardr.dev/yardr/internal/limits"
	"yardr.dev/yardr/internal/peer"
	"yardr.dev/yardr/internal/rpc"
	"yardr.dev/yardr/internal/store"
)

func computePool() *compute.Pool {
	home, _ := os.UserHomeDir()
	return limits.ComputePool(home)
}

// The queue works through a server replacement. Ask the socket directly
// so a missing server neither starts one nor costs the usual retry wait.
func (a *app) computeOrder(ctx context.Context, r *compute.Request, explicit bool) {
	if r.Session == "" {
		return
	}
	cfg, err := a.configReadOnly()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	client := rpc.NewClient(cfg.Socket())
	client.Session, client.Retry = r.Session, 0
	// The worktree can name a different session than the shell's, so
	// take both the group and the bead from the resolved session.
	s, err := client.GetSession(ctx, r.Session)
	if err != nil {
		return
	}
	r.Bead = s.Bead
	if !explicit {
		if g, err := client.GetGroup(ctx, s.Group); err == nil {
			r.Class = g.ComputeClass()
		}
	}
	if b, err := client.GetBead(ctx, s.Bead); err == nil {
		r.Urgent = b.Priority == 0
	}
}

// commandExit carries a child's status past cobra without a second
// diagnostic or a JSON envelope around the command's own output.
type commandExit int

func (e commandExit) Error() string { return fmt.Sprintf("command exited %d", e) }

func (a *app) computeCmd() *cobra.Command {
	var r compute.Request
	cmd := &cobra.Command{
		Use:   "compute [flags] -- <command> [args...]",
		Short: "Run a command under a compute ticket shared across yards",
		Long: `Wait for room in the user's compute queue, then run the command
with its own arguments, streams and exit status. The queue works without
a yard server. When the server answers, a session takes its group's
compute class and a priority 0 bead goes first. See yardr docs compute
for the count and order.`,
		Args: func(c *cobra.Command, args []string) error {
			if c.ArgsLenAtDash() < 0 {
				return groupArgs(c, args)
			}
			if c.ArgsLenAtDash() != 0 || len(args) == 0 {
				return fmt.Errorf("compute needs -- followed by a command")
			}
			return nil
		},
		RunE: func(c *cobra.Command, args []string) error {
			id := a.identity()
			r.Bead, r.Session = id.bead, id.session
			a.computeOrder(c.Context(), &r, c.Flags().Changed("class"))
			stat, _ := peer.Describe(os.Getpid())
			r.Start = stat.Start
			child := exec.Command(args[0], args[1:]...)
			child.Stdin, child.Stdout, child.Stderr = a.stdin, c.OutOrStdout(), c.ErrOrStderr()
			child.Env = a.environ()
			code, err := computePool().Run(c.Context(), r, child)
			if code != 0 {
				return commandExit(code)
			}
			return err
		},
	}
	cmd.Flags().IntVar(&r.Weight, "weight", 1, "how many tickets the command needs")
	cmd.Flags().StringVar(&r.Class, "class", "build", "override the group's queue class (landing, review or build)")
	cmd.Flags().StringVar(&r.Command, "why", "", "show this text in the queue and log in place of the command's first words")
	cmd.AddCommand(&cobra.Command{
		Use: "list", Aliases: []string{"status"}, Short: "Show holders and waiters in queue order", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error { return a.showCompute(c, true) },
	}, &cobra.Command{
		Use: "tickets [N|off|auto]", Short: "Show or set the ticket count for all your yards", Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if len(args) > 0 {
				if err := computePool().Set(c.Context(), args[0], a.who(), a.identity().session); err != nil {
					return err
				}
			}
			return a.showCompute(c, false)
		},
	})
	var reason string
	var timeout time.Duration
	standby := &cobra.Command{
		Use: "standby", Short: "Pause new claims and quiet runs across your yards", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			s, err := computePool().EnterStandby(c.Context(), reason)
			if err != nil {
				return err
			}
			return a.out(c.OutOrStdout(), s, func(w io.Writer) { fmt.Fprintln(w, s) })
		},
	}
	drain := &cobra.Command{
		Use: "drain", Short: "Enter standby and wait for held tickets and this yard's work to finish", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if timeout < 0 {
				return fmt.Errorf("drain timeout cannot be negative")
			}
			ctx := c.Context()
			if timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, timeout)
				defer cancel()
			}
			if err := a.drainCompute(ctx, reason); err != nil {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return fmt.Errorf("compute drain timed out after %s", timeout)
				}
				return err
			}
			return a.out(c.OutOrStdout(), "drained", func(w io.Writer) { fmt.Fprintln(w, "drained") })
		},
	}
	for _, sub := range []*cobra.Command{standby, drain} {
		sub.Flags().StringVar(&reason, "reason", "manual", "standby reason ("+compute.StandbyReasons+")")
	}
	drain.Flags().DurationVar(&timeout, "timeout", 0, "how long to wait (0 waits indefinitely)")
	var ifReason string
	resume := &cobra.Command{
		Use: "resume", Short: "Lift compute standby across your yards", Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			var match *string
			if c.Flags().Changed("if-reason") {
				match = &ifReason
			}
			cleared, err := computePool().ResumeStandby(c.Context(), match)
			if err != nil {
				return err
			}
			result := "unchanged"
			if cleared {
				result = "resumed"
			}
			return a.out(c.OutOrStdout(), result, func(w io.Writer) { fmt.Fprintln(w, result) })
		},
	}
	resume.Flags().StringVar(&ifReason, "if-reason", "", "resume only this standby reason")
	cmd.AddCommand(standby, drain, resume)
	return cmd
}

// Never start a server to drain. Only a missing listener means tickets
// alone suffice. Once a server answered, losing it cannot prove work ended.
func (a *app) drainCompute(ctx context.Context, reason string) error {
	cfg, err := a.configReadOnly()
	if err != nil {
		return err
	}
	pool := computePool().ForYard(cfg.Home)
	if _, err := pool.EnterStandby(ctx, reason); err != nil {
		return err
	}
	client := rpc.NewClient(cfg.Socket())
	defer client.Close(ctx)
	client.Retry = 0
	return pool.WaitDrained(ctx, func(ctx context.Context) (bool, error) {
		live, err := client.ListSessions(ctx, store.SessionFilter{Running: true, Limit: 1})
		if client.Retry == 0 && (errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED)) {
			return false, nil
		}
		if err != nil || live == nil {
			return false, fmt.Errorf("cannot read live sessions for compute drain")
		}
		client.Retry = rpc.ReplaceRetry
		return len(live) > 0, nil
	})
}

func (a *app) showCompute(c *cobra.Command, all bool) error {
	l, err := computePool().List(c.Context())
	if err != nil {
		return err
	}
	if l.Invalid {
		fmt.Fprintln(c.ErrOrStderr(), compute.InvalidCount)
	}
	var view fmt.Stringer = l.Count
	if all {
		view = l
	}
	return a.out(c.OutOrStdout(), view, func(w io.Writer) { fmt.Fprintln(w, view) })
}
