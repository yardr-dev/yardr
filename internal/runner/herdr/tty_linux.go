package herdr

import (
	"fmt"

	"golang.org/x/sys/unix"
)

const (
	ttyUnread   = unix.TIOCINQ
	ttySettings = unix.TCGETS
)

// ttyPath is the path of the terminal whose device number is dev, as the OS
// names a pseudo-terminal's.
func ttyPath(dev uint64) string { return fmt.Sprintf("/dev/pts/%d", unix.Minor(dev)) }
