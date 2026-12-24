//go:build unix

package dispatch

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// The quiet run's tests start with no descriptor above 2 that the daemon
// holds, as a landing's do (the exec runner's test of it is
// TestExecStartsWithNoInheritedFile in internal/runner): nothing sits between
// the daemon and the depot's command here, as the landing script does for a
// landing, so the run itself keeps them out. The test holds files open with
// close-on-exec cleared, as libc leaves its own, and the depot's command
// probes every one.
func TestExecQuietRunStartsTestsWithNoInheritedFile(t *testing.T) {
	// Serial: it sets HOME, and clears close-on-exec on files of the process,
	// which the sweep of any other start would mark again before this one's.
	record := filepath.Join(t.TempDir(), "fds")
	var probes []string
	for i := 0; i < 3; i++ {
		f, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		// Place probes above the low descriptors shells reserve for script
		// inputs and saved redirections (e.g. fd 10 in dash/bash) and below
		// bash's fd 255. F_DUPFD leaves close-on-exec cleared by POSIX.
		fd, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_DUPFD, 64)
		f.Close()
		if errno != 0 {
			t.Fatal(errno)
		}
		dup := os.NewFile(fd, os.DevNull)
		t.Cleanup(func() { dup.Close() })
		probes = append(probes, strconv.Itoa(int(fd)))
	}
	t.Setenv("RECORD", record)
	depot, _ := quietDepot(t, "for probe in "+strings.Join(probes, " ")+"; do"+
		` [ -e /dev/fd/$probe ] || [ -L /dev/fd/$probe ] || continue; echo "leaked $probe" >>"$RECORD"; done`+"\n"+
		`echo done >>"$RECORD"`+"\n")

	if _, err := (&Dispatcher{}).execQuietRun(context.Background(), depot); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(record); err != nil || string(got) != "done\n" {
		t.Errorf("the tests held descriptors %s open, and the probe says %q (%v), want only done", strings.Join(probes, ", "), got, err)
	}
}
