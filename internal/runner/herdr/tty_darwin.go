package herdr

import (
	"fmt"

	"golang.org/x/sys/unix"
)

const (
	ttyUnread   = 0x4004667f // FIONREAD, which x/sys does not name for macOS
	ttySettings = unix.TIOCGETA
)

// ttyPath is the path of the terminal whose device number is dev, as the OS
// names a pseudo-terminal's.
func ttyPath(dev uint64) string { return fmt.Sprintf("/dev/ttys%03d", unix.Minor(dev)) }
