package herdr

import (
	"context"

	"yardr.dev/yardr/internal/peer"
)

// listProcesses reads the current process table from Windows itself: the ps of
// Git for Windows lists the programs of its own runtime alone.
func listProcesses(context.Context) ([]procEntry, error) {
	parents, err := peer.Parents()
	if err != nil {
		return nil, err
	}
	var entries []procEntry
	for pid, ppid := range parents {
		entries = append(entries, procEntry{pid: pid, ppid: ppid})
	}
	return entries, nil
}
