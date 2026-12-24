//go:build !windows

package peer

// leaders is the leader of pid's session, or nothing where the OS does not
// tell it.
func leaders(pid int) []int {
	lead, err := session(pid)
	if err != nil {
		return nil
	}
	return []int{lead}
}

// Tie makes what the shell of a pane starts known as the pane's (Lineage)
// after its parents have exited. On Unix the shell's session does that
// already, and there is nothing to do.
func Tie(int) error { return nil }
