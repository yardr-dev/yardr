//go:build unix

package store_test

import (
	"os"
	"strconv"
	"syscall"
	"testing"
)

// openDescriptors counts this process's descriptors of the file: how a
// test sees that a call waiting for a lock has opened the file already.
func openDescriptors(t *testing.T, file os.FileInfo) int {
	t.Helper()
	want := file.Sys().(*syscall.Stat_t)
	// Linux and macOS both list a process's own descriptors here.
	fds, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range fds {
		fd, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		var st syscall.Stat_t
		if syscall.Fstat(fd, &st) == nil && st.Dev == want.Dev && st.Ino == want.Ino {
			n++
		}
	}
	return n
}
