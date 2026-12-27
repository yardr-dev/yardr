//go:build darwin || linux

package herdr

import (
	"context"
	"time"

	"golang.org/x/sys/unix"
)

// unreadWait is how long a program is given to read what was typed before.
const unreadWait = 2 * time.Second

// paneTTY is the terminal of a pane, open to be looked at: it is never read
// from, since what is read there is taken from the program.
type paneTTY int

// openTTY opens the terminal whose device number is dev. A path that leads to
// another device is refused.
func openTTY(dev uint64) (paneTTY, error) {
	fd, err := unix.Open(ttyPath(dev), unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, errNoTTY
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || uint32(st.Rdev) != uint32(dev) {
		unix.Close(fd)
		return -1, errNoTTY
	}
	return paneTTY(fd), nil
}

func (t paneTTY) close() { unix.Close(int(t)) }

// unread is how many bytes the program has not read of what was typed. A
// terminal in line mode is refused: a harness's own screen never uses it, a
// program that is ending puts it back, and in it the system counts a line
// without its Enter as nothing unread.
func (t paneTTY) unread() (int, error) {
	set, err := unix.IoctlGetTermios(int(t), ttySettings)
	if err != nil {
		return 0, errProgramGone
	}
	if set.Lflag&unix.ICANON != 0 {
		return 0, errLineMode
	}
	n, err := unix.IoctlGetInt(int(t), ttyUnread)
	if err != nil {
		return 0, errProgramGone
	}
	return n, nil
}

// readUp waits until the program has read all that was typed.
func (t paneTTY) readUp(ctx context.Context) error {
	for by := time.Now().Add(unreadWait); ; {
		n, err := t.unread()
		if err != nil {
			return err
		}
		if n == 0 {
			return ctx.Err()
		}
		if time.Now().After(by) {
			return errUnread
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
}
