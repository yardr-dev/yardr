package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// family is the process groups an agent's commands run in. Claude Code gives
// each command a group of its own, and what a command leaves in the
// background loses its parent, so neither the agent's group nor its children
// name them all at the end. The agent's shell is therefore a script that
// writes down its group and becomes the real shell.
type family struct {
	dir   string // of the script and of the list it writes
	shell string // the script
	list  func() []process
	stop  chan struct{}

	mu     sync.Mutex
	agent  int
	read   int // bytes of the list
	groups map[int]bool
}

type process struct{ pid, parent, group int }

const (
	familyEvery = 2 * time.Second
	familyMercy = time.Second // between being asked to end and being killed
)

// newFamily makes the script for shell, the person's own where Claude Code
// takes it.
func newFamily(shell string) (*family, error) {
	if name := filepath.Base(shell); name != "bash" && name != "zsh" {
		shell = "/bin/bash"
	}
	dir, err := os.MkdirTemp("", "acp-trial-")
	if err != nil {
		return nil, err
	}
	f := &family{dir: dir, shell: filepath.Join(dir, filepath.Base(shell)), list: processes, stop: make(chan struct{}), groups: map[int]bool{}}
	script := fmt.Sprintf("#!/bin/sh\necho $$ >>\"${0%%/*}/groups\"\nexec %s \"$@\"\n", shell)
	if err := os.WriteFile(f.shell, []byte(script), 0o700); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return f, nil
}

// watch follows the family of the process agent, until close.
func (f *family) watch(agent int) {
	f.agent = agent
	go func() {
		for {
			select {
			case <-f.stop:
				return
			case <-time.After(familyEvery):
				f.look()
			}
		}
	}()
}

func (f *family) close() {
	close(f.stop)
	if f.agent != 0 { // else none was started, and there is nothing to end
		f.end()
	}
	os.RemoveAll(f.dir)
}

// look adds the groups that run now, and forgets one with nobody left in it:
// its number may be given to a stranger. It returns how many run.
func (f *family) look() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	written, _ := os.ReadFile(filepath.Join(f.dir, "groups")) // none before the first command
	for _, word := range strings.Fields(string(written[f.read:])) {
		if group, err := strconv.Atoi(word); err == nil && group > 1 {
			f.groups[group] = true
		}
	}
	f.read = len(written)
	all := f.list()
	if all == nil {
		return len(f.groups) // the list failed: what is known stays known
	}
	f.groups = groupsOf(f.agent, f.groups, all)
	return len(f.groups)
}

// groupsOf is the groups that the agent's descendants are in, and those of
// known that still run, with their descendants. Every process descends from 0
// and 1, so neither they nor their groups are ever anybody's.
func groupsOf(agent int, known map[int]bool, all []process) map[int]bool {
	ours := map[int]bool{}
	if agent > 1 {
		ours[agent] = true
	}
	for _, p := range all {
		if p.pid > 1 && p.group > 1 && known[p.group] {
			ours[p.pid] = true
		}
	}
	for grew := true; grew; {
		grew = false
		for _, p := range all {
			if !ours[p.pid] && ours[p.parent] {
				ours[p.pid], grew = true, true
			}
		}
	}
	groups := map[int]bool{}
	for _, p := range all {
		if ours[p.pid] && p.group > 1 && p.group != agent && p.group != syscall.Getpgrp() {
			groups[p.group] = true
		}
	}
	return groups
}

// end stops every group but the agent's own and waits until they are gone.
func (f *family) end() {
	f.signal(syscall.SIGTERM)
	for deadline := time.Now().Add(familyMercy); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if f.look() == 0 {
			return
		}
	}
	f.signal(syscall.SIGKILL)
}

func (f *family) signal(sig syscall.Signal) {
	f.look()
	f.mu.Lock()
	defer f.mu.Unlock()
	for group := range f.groups {
		_ = syscall.Kill(-group, sig) // gone already is as good
	}
}

// processes are the machine's, less the dead ones nobody has waited for.
func processes() []process {
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,pgid=,stat=").Output()
	if err != nil {
		return nil
	}
	var all []process
	for _, line := range strings.Split(string(out), "\n") {
		w := strings.Fields(line)
		if len(w) < 4 || strings.HasPrefix(w[3], "Z") {
			continue
		}
		pid, _ := strconv.Atoi(w[0])
		parent, _ := strconv.Atoi(w[1])
		group, _ := strconv.Atoi(w[2])
		all = append(all, process{pid, parent, group})
	}
	return all
}
