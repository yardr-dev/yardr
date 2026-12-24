package store_test

import (
	"os"
	"testing"
)

// openDescriptors skips the test: no directory lists a process's own handles.
func openDescriptors(t *testing.T, _ os.FileInfo) int {
	t.Helper()
	t.Skip("Windows lists no process's open files in a directory")
	return 0
}
