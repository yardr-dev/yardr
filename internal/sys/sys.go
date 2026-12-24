// Package sys is what yardr asks of the operating system where Unix and
// Windows differ: a lock on a file, a command's process group, the request to
// a process to stop, the errors of a socket. It is a leaf with one file for
// Unix, whose functions are the system calls themselves, and one for Windows,
// which says of each what stands in for it there. What Windows has nothing
// for is an error that says so.
package sys

import "errors"

// ErrHeld is TryLock's and TryRLock's error where another open file holds the
// lock.
var ErrHeld = errors.New("the lock is held")
