package cli

import (
	"os"
	"os/user"

	"yardr.dev/yardr/internal/config"
	"yardr.dev/yardr/internal/store"
)

// fallbackOperator is the operator of a yard that was told no name where
// the environment gives none.
const fallbackOperator = "operator"

// osUserLookup is user.Current as a variable, so a test can be a machine
// whose user lookup blocks (yardr-8ms7).
var osUserLookup = user.Current

// loginName is the OS's name for the user running yardr, "" when it has
// none (a uid without a passwd entry, as in a container) or when its
// lookup does not answer in time. Under Codex's sandbox getpwuid can hang
// past signals, so the lookup runs bounded, through the helper Actor uses
// (yardr-tbm4, yardr-8ms7). A variable so a test can be a machine that
// does not know its user.
var loginName = func() string {
	name, err := config.LookupUsername(osUserLookup)
	if err != nil {
		return ""
	}
	return name
}

// defaultOperator is who the role prompts name when the onboarding was not
// told: the login name ($USER, then $LOGNAME, then the OS's own). The
// operator is a user, so only a name a user may have is taken (Windows'
// DOMAIN\name is none), and without one it is "operator": init under
// env -i, in a container or in a service unit must not fail for want of a
// login name. Each name is tried only when the ones before it gave none:
// with $USER set the OS is never asked, where its lookup can hang past
// signals (yardr-8ms7).
func defaultOperator() string {
	if name := os.Getenv("USER"); store.ValidUserName(name) {
		return name
	}
	if name := os.Getenv("LOGNAME"); store.ValidUserName(name) {
		return name
	}
	if name := loginName(); store.ValidUserName(name) {
		return name
	}
	return fallbackOperator
}
