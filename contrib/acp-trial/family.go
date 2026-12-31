package main

import (
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// family is the process groups an agent's commands run in. Claude Code gives
// each command a group of its own, and one that a command leaves behind loses
// its parent, so neither the agent's group nor its children name them all at
// the end. They are noted while they run.
type family struct {
	agent int
	list  func() []process
	soon  chan struct{}
	stop  chan struct{}

	mu     sync.Mutex
	groups map[int]bool
}

type process struct{ pid, parent, group int }

// A command is looked for closely just after it may start, since a shell that
// puts something in the background and ends is there for a moment only.
const (
	familyEvery = 2 * time.Second
	familyClose = 50 * time.Millisecond
	familyLooks = 40
	familyMercy = time.Second // between being asked to end and being killed
)

func watchFamily(agent int) *family {
	f := &family{agent: agent, list: processes, soon: make(chan struct{}, 1), stop: make(chan struct{}), groups: map[int]bool{}}
	go func() {
		looks := 0
		for {
			wait := familyEvery
			if looks > 0 {
				looks--
				wait = familyClose
			}
			select {
			case <-f.stop:
				return
			case <-f.soon:
				looks = familyLooks
			case <-time.After(wait):
			}
			f.look()
		}
	}()
	return f
}

// started says that a command is about to run.
func (f *family) started() {
	select {
	case f.soon <- struct{}{}:
	default:
	}
}

// look adds the groups that run now, and forgets one with nobody left in it:
// its number may be given to a stranger. It returns how many run.
func (f *family) look() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	all := f.list()
	if all == nil {
		return len(f.groups) // the list failed: what is known stays known
	}
	ours := map[int]bool{f.agent: true}
	for _, p := range all {
		if f.groups[p.group] {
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
	f.groups = map[int]bool{}
	for _, p := range all {
		if ours[p.pid] && p.group != f.agent && p.group != syscall.Getpgrp() {
			f.groups[p.group] = true
		}
	}
	return len(f.groups)
}

// end stops every group but the agent's own and waits until they are gone.
func (f *family) end() {
	f.signal(syscall.SIGTERM)
	for deadline := time.Now().Add(familyMercy); time.Now().Before(deadline); time.Sleep(familyClose) {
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
