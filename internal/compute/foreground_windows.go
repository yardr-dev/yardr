package compute

import "os/exec"

// foreground has nothing to do: every process on a Windows console may read it.
func foreground(*exec.Cmd) (reclaim func()) { return func() {} }
