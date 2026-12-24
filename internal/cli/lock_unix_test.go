//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

// The lock's descriptor is close-on-exec: a self-replacing exec releases
// it for the new image, and runner children never inherit (and so never
// keep) it.
func TestDaemonLockClosedOnExec(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "daemon.lock")
	unlock, err := lockDaemon(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	// Find the descriptor holding path among ours.
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skip("no /proc:", err)
	}
	found := false
	for _, e := range fds {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name()))
		if err != nil || target != path {
			continue
		}
		fd, _ := strconv.Atoi(e.Name())
		flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
		if errno != 0 {
			t.Fatal(errno)
		}
		if flags&syscall.FD_CLOEXEC == 0 {
			t.Fatalf("fd %d on %s is inherited across exec", fd, path)
		}
		found = true
	}
	if !found {
		t.Fatalf("no descriptor open on %s", path)
	}
}
