package peer

import "errors"

// unixKill has no counterpart on Windows, which has no signal 0 to ask with.
// Nothing asks: HaveStat is true there, and Alive goes by the process's start
// time. An error reads as not alive.
func unixKill(int, int) error { return errors.ErrUnsupported }
