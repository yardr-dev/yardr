//go:build !windows

package herdr

// panePath adds nothing here: a pane's shell has the PATH of herdr's server and
// what the account's own files make of it.
func panePath() []string { return nil }
