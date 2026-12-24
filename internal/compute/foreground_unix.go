//go:build unix

package compute

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
)

// foreground has cmd, about to start in a group of its own, own the terminal
// where this process does now, and answers what takes the terminal back.
func foreground(cmd *exec.Cmd) (reclaim func()) {
	in, ok := cmd.Stdin.(*os.File)
	if !ok {
		return func() {}
	}
	fd := int(in.Fd())
	group, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
	if err != nil || group != syscall.Getpgrp() {
		return func() {}
	}
	cmd.SysProcAttr.Foreground, cmd.SysProcAttr.Ctty = true, fd
	return func() {
		// Reclaiming the terminal is itself a background terminal write.
		signal.Ignore(syscall.SIGTTOU)
		_ = unix.IoctlSetPointerInt(fd, unix.TIOCSPGRP, group)
		signal.Reset(syscall.SIGTTOU)
	}
}
