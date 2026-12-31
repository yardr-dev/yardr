package herdr

import "os"

// panePath is the PATH a pane is given. Herdr's pseudo terminal takes the
// variables the registry holds over those of its own process, so without it a
// pane finds neither a harness nor a sh that only the yard's PATH names. Claude
// Code's installer leaves its directory off the registry's.
func panePath() []string { return []string{"PATH=" + os.Getenv("PATH")} }
