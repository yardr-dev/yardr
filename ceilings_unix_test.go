//go:build unix

package main

import (
	"maps"
	"path/filepath"
	"testing"
)

// Two beads that raise the same packages, each from the same commit, merge with
// no conflict, since each writes a file of its own, and the ceiling read after
// is the sum of both, which an edit of the table's one row would not give.
func TestCeilingRaisesMergeWithoutConflict(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, dir, "docs/contracts/core.md", corePage(corePageList, corePageTypes,
		"| `internal/store` | 1,000 | 990 lines at abc1234 |", "| `internal/dispatch` | 500 | 490 lines at abc1234 |"))
	commitBase(t, dir)
	for _, bead := range []string{"yardr-1", "yardr-2"} {
		gitT(t, dir, "checkout", "-q", "-b", bead, "main")
		writeFile(t, dir, raisesPath+bead+".md", "`internal/store` +40: ask 1\n`internal/dispatch` +10: ask 1\n")
		gitT(t, dir, "add", "-A")
		gitT(t, dir, "commit", "-q", "-m", bead)
	}
	gitT(t, dir, "checkout", "-q", "main")
	// gitT fails the test on a conflict.
	gitT(t, dir, "merge", "-q", "--no-ff", "-m", "one", "yardr-1")
	gitT(t, dir, "merge", "-q", "--no-ff", "-m", "two", "yardr-2")
	p, err := readCeilingPage(filepath.Join(dir, "docs", "contracts"))
	if err != nil {
		t.Fatal(err)
	}
	ceilings, problems := ceilingRows(p)
	if want := map[string]int{"internal/store": 1080, "internal/dispatch": 520}; !maps.Equal(ceilings, want) || len(problems) != 0 {
		t.Errorf("the merged ceilings are %v with problems %q, want %v and none", ceilings, problems, want)
	}
}
