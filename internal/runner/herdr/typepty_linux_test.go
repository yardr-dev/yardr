package herdr

import (
	"fmt"

	"golang.org/x/sys/unix"
)

const ttySet = unix.TCSETS

// ptyName unlocks the terminal behind the master fd and names it.
func ptyName(fd int) (string, error) {
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		return "", err
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	return fmt.Sprintf("/dev/pts/%d", n), err
}
