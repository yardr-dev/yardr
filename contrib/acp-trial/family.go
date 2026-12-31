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
// name them all at the end. The agent's shell is therefore a script that says
// it starts, waits until the family has looked, and becomes the real shell.
// The agent can write what the script writes, so that is only a reason to
// look: a group is taken when a process in it descends from the agent then.
type family struct {
	dir   string // of the script and of the list it writes
	shell string // the script
	list  func() []process
	stop  chan struct{}

	mu     sync.Mutex
	agent  int
	read   int64 // bytes of the list
	groups map[int]bool
}

type process struct{ pid, parent, group int }

const (
	familyEvery  = 2 * time.Second
	familyGlance = 50 * time.Millisecond // at the list: a command waits for it
	familyMercy  = time.Second           // between being asked to end and being killed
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
	if err := os.WriteFile(f.shell, []byte(fmt.Sprintf(familyScript, shell)), 0o700); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return f, nil
}

// familyScript waits two seconds at most: a command runs also when nobody
// looks. An empty ZDOTDIR keeps zsh from the person's .zshenv, which could name
// another actor or put another yardr first on PATH.
const familyScript = `#!/bin/sh
dir=${0%%/*}
echo $$ >>"$dir/groups"
tries=0
while [ ! -e "$dir/seen.$$" ] && [ $tries -lt 80 ]; do
  sleep 0.025
  tries=$((tries + 1))
done
ZDOTDIR=$dir
export ZDOTDIR
exec %s "$@"
`

// watch follows the family of the process agent, until close.
func (f *family) watch(agent int) {
	f.agent = agent
	go func() {
		looked := time.Now()
		for {
			select {
			case <-f.stop:
				return
			case <-time.After(familyGlance):
				if f.unread() || time.Since(looked) >= familyEvery {
					f.look()
					looked = time.Now()
				}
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
	written, read := f.written() // before the processes, so that who wrote is among them
	all := f.list()
	if all == nil {
		return len(f.groups) // the list failed: what is known stays known
	}
	f.read = read
	var ours map[int]bool
	ours, f.groups = groupsOf(f.agent, f.groups, all)
	for _, pid := range written {
		if ours[pid] {
			// Not through a link that stands there; one there already is as good.
			if seen, err := os.OpenFile(filepath.Join(f.dir, fmt.Sprintf("seen.%d", pid)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
				seen.Close()
			}
		}
	}
	return len(f.groups)
}

// openList opens the list for reading, and says how long it is. What stands
// there may be the agent's: a link is not followed, a pipe not waited for.
func (f *family) openList() (*os.File, int64) {
	file, err := os.OpenFile(filepath.Join(f.dir, "groups"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0 // none before the first command
	}
	if info, err := file.Stat(); err == nil && info.Mode().IsRegular() {
		return file, info.Size()
	}
	file.Close()
	return nil, 0
}

// unread says whether the list has changed since it was read.
func (f *family) unread() bool {
	file, size := f.openList()
	if file == nil {
		return false
	}
	file.Close()
	f.mu.Lock()
	defer f.mu.Unlock()
	return size != f.read
}

// written is the processes added to the list since it was read, and how far
// that is. A list that shrank is another one, and is read from its start.
func (f *family) written() (pids []int, read int64) {
	file, size := f.openList()
	if file == nil {
		return nil, 0
	}
	defer file.Close()
	from := f.read
	if size < from {
		from = 0
	}
	b := make([]byte, min(size-from, 1<<16))
	n, _ := file.ReadAt(b, from)
	for _, word := range strings.Fields(string(b[:n])) {
		if pid, err := strconv.Atoi(word); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids, from + int64(n)
}

// groupsOf is the agent's descendants and the groups they are in, with those
// of known that still run and their descendants. Every process descends from 0
// and 1, so neither they nor their groups are ever anybody's.
func groupsOf(agent int, known map[int]bool, all []process) (ours, groups map[int]bool) {
	ours = map[int]bool{}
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
	groups = map[int]bool{}
	for _, p := range all {
		if ours[p.pid] && p.group > 1 && p.group != agent && p.group != syscall.Getpgrp() {
			groups[p.group] = true
		}
	}
	return ours, groups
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
