package cli

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/store"
)

// strayMemoryNotes names, one line per crew member whose kind's harness
// keeps a memory of its own (its file's memory_dir), the markdown files that
// memory holds for its working dir. Only names are counted, every one of
// them; nothing is read, moved or deleted. home is the operator's, and
// yardHome the default a crew member without a dir runs in.
func strayMemoryNotes(home, def, yardHome string, crew []store.CrewMember) []string {
	if home == "" {
		return nil
	}
	var out []string
	for _, r := range crew {
		kind := loginKindOf(def, r)
		if _, ok := agents.MemoryDir(kind, home, ""); !ok {
			continue
		}
		dir := cmp.Or(r.Dir, yardHome)
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		mem, _ := agents.MemoryDir(kind, home, projectDir(dir))
		entries, err := os.ReadDir(mem)
		if err != nil {
			continue
		}
		n := 0
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
				n++
			}
		}
		if n == 0 {
			continue
		}
		files, them := fmt.Sprintf("%d memory files", n), "them"
		if n == 1 {
			files, them = "1 memory file", "it"
		}
		out = append(out, fmt.Sprintf("crew %s: %s in %s that the yard has no memory for; move %s with yardr remember", r.Name, files, mem, them))
	}
	return out
}

// projectDir is the project a harness keeps its memory of dir by: the
// repository, shared between its worktrees and subdirectories. Its git
// common directory is <repository>/.git for a normal clone and for linked
// worktrees, so the parent is the shared project path. Outside git, dir
// itself is the project path.
func projectDir(dir string) string {
	common, err := exec.Command("git", "-C", dir, "rev-parse", "--git-common-dir").Output()
	if err != nil {
		return dir
	}
	path := strings.TrimSpace(string(common))
	if path == "" {
		return dir
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	path, err = filepath.Abs(path)
	if err != nil || filepath.Base(path) != ".git" {
		return dir
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	return filepath.Dir(path)
}
