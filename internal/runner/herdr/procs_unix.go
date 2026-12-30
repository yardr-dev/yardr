//go:build unix

package herdr

import (
	"context"
	"os/exec"
)

// listProcesses reads the current process table in one ps call.
func listProcesses(ctx context.Context) ([]procEntry, error) {
	psCtx, cancel := context.WithTimeout(ctx, stopSnapshotTimeout)
	defer cancel()
	out, err := exec.CommandContext(psCtx, "ps", "-A", "-o", "pid=,ppid=").Output()
	if err != nil {
		return nil, err
	}
	return parseProcessTable(out), nil
}
