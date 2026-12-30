//go:build unix

package sys

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
)

const (
	// NoFollow is the open flag that refuses a symbolic link at the path.
	NoFollow = syscall.O_NOFOLLOW

	// FileModes says whether a file's mode tells who may read or run it.
	FileModes = true
)

// The errors of a socket.
const (
	EACCES       = syscall.EACCES
	EADDRINUSE   = syscall.EADDRINUSE
	EAFNOSUPPORT = syscall.EAFNOSUPPORT
	ECONNREFUSED = syscall.ECONNREFUSED
	EHOSTUNREACH = syscall.EHOSTUNREACH
	ENETUNREACH  = syscall.ENETUNREACH
)

// CreateTemp is os.CreateTemp for a file that is renamed or removed while it is
// open, and Open is os.Open beside one.
func CreateTemp(dir, pattern string) (*os.File, error) { return os.CreateTemp(dir, pattern) }

// Open opens the file at path for reading; see CreateTemp.
func Open(path string) (*os.File, error) { return os.Open(path) }

// OpenLog opens the file at path, made where there is none, for a command to
// write its output to the end of.
func OpenLog(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

func flock(f *os.File, how int) error {
	err := syscall.Flock(int(f.Fd()), how)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return ErrHeld
	}
	return err
}

// Lock takes the exclusive lock on f's file, waiting while another holds it.
func Lock(f *os.File) error { return flock(f, syscall.LOCK_EX) }

// TryLock takes the exclusive lock on f's file, or answers ErrHeld.
func TryLock(f *os.File) error { return flock(f, syscall.LOCK_EX|syscall.LOCK_NB) }

// TryRLock takes a shared lock on f's file, or answers ErrHeld.
func TryRLock(f *os.File) error { return flock(f, syscall.LOCK_SH|syscall.LOCK_NB) }

// Unlock lets go of the lock f holds. Closing f does too.
func Unlock(f *os.File) error { return flock(f, syscall.LOCK_UN) }

// OwnGroup has cmd start in a process group of its own, whose id is its pid.
func OwnGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// OwnSession has cmd start in a session of its own, so that it outlives the
// terminal it was started from.
func OwnSession(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// Kill sends sig to the process pid, or to the process group -pid; sig 0 asks
// whether it is there. ESRCH says that it is not.
func Kill(pid int, sig syscall.Signal) error { return syscall.Kill(pid, sig) }

// Getpgid is the process group of pid.
func Getpgid(pid int) (int, error) { return syscall.Getpgid(pid) }

// StopContext is parent, ended by an interrupt or by a Kill with SIGTERM.
func StopContext(parent context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
}

// Reap collects the exit of the child pid, waiting for it where wait is set.
// ok is false where pid is no child that has exited.
func Reap(pid int, wait bool) (status syscall.WaitStatus, ok bool) {
	how := syscall.WNOHANG
	if wait {
		how = 0
	}
	got, _ := syscall.Wait4(pid, &status, how, nil)
	return status, got == pid
}

// Niceness is the niceness of the process pid. The Linux system call answers
// 20 less than the niceness, so that none of its answers is negative; the
// others answer the niceness.
func Niceness(pid int) (int, error) {
	n, err := syscall.Getpriority(syscall.PRIO_PROCESS, pid)
	if err != nil {
		return 0, err
	}
	if runtime.GOOS == "linux" {
		n = 20 - n
	}
	return n, nil
}

// Renice sets the niceness of the process pid.
func Renice(pid, want int) error { return syscall.Setpriority(syscall.PRIO_PROCESS, pid, want) }

// FileID is the device and inode of the file fi describes.
func FileID(fi fs.FileInfo) (dev, ino uint64) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev), st.Ino
	}
	return 0, 0
}

// CloseOnExec has the descriptor fd close in a process this one execs.
func CloseOnExec(fd int) { syscall.CloseOnExec(fd) }

// DiskFree is the bytes free for an unprivileged process on the volume of path.
func DiskFree(path string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}

// NoReuseAddr clears SO_REUSEADDR on a socket about to be bound.
func NoReuseAddr(c syscall.RawConn) error {
	var serr error
	err := c.Control(func(fd uintptr) {
		serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 0)
	})
	return errors.Join(err, serr)
}

// PrivateDir makes sure that the modes yardr writes the files in dir with keep
// others out. On Unix they do, and there is nothing to do.
func PrivateDir(string) error { return nil }

// Mkfifo makes a named pipe at path, for the tests of what must not wait on one.
func Mkfifo(path string, mode uint32) error { return syscall.Mkfifo(path, mode) }

// IsSystemVar is false: a Unix program needs PATH and HOME alone.
func IsSystemVar(string) bool { return false }
