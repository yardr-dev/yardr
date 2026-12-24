//go:build unix

package cli

import (
	"context"
	"io"
	"path/filepath"
	"syscall"
	"testing"
)

// The new file is 0755 whatever the umask of the process that upgrades, as
// install(1), which the docs have the operator use, leaves it. The umask is
// the process's, so this test does not run beside the others.
func TestUpgradeScriptsModeIgnoresUmask(t *testing.T) {
	was := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(was) })
	checkout := scriptsCheckout(t, map[string]string{"merge-local": scriptNew})
	home := scriptsHome(t, map[string]string{"merge-local": scriptOld})

	upgradeScriptsInstall(context.Background(), checkout, []string{home}, nil, io.Discard)

	if mode := scriptStat(t, filepath.Join(home, "scripts", "merge-local")).Mode().Perm(); mode != 0o755 {
		t.Fatalf("mode = %v under umask 077, want 0755", mode)
	}
}
