package stream

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// groups is the process groups that Claude Code and its commands run in.
// Claude Code gives each command a group of its own, and what a command leaves
// in the background loses its parent, so at the end neither Claude Code's group
// nor its children name them all.
//
// So the shell Claude Code runs its commands with is a script (shellScript)
// that says it starts, waits until the holder has looked, and becomes the real
// shell. The agent can write what the script writes, so that is only a reason
// to look: a group is taken when a process in it descends from Claude Code
// then.
//
// What ends the groups is not the holder but a script beside it (endScript),
// which hears each change of them over a pipe and acts when the pipe closes.
// A holder that is killed closes it too, and could end nothing itself.
type groups struct {
	dir    string      // of the shell's script
	claude int         // Claude Code's process, which leads a group of its own
	busy   atomic.Bool // a turn runs
	errs   io.Writer

	started *os.File // the pipe commands say they start in
	ender   *exec.Cmd
	tell    io.WriteCloser // to the ender

	mu     sync.Mutex
	known  map[int]bool
	told   string
	looked time.Time
	stop   chan struct{}
}

const (
	lookBusy = 2 * time.Second // between two looks while a turn runs
	// lookIdle is the same while none does but a command was left running. A
	// group nobody is left in has to be forgotten before its number is given
	// to a stranger.
	lookIdle = 30 * time.Second
	psWait   = 5 * time.Second // a ps that hangs must not hang the holder
)

// shellScript is given the real shell and the holder's pid. A command cannot
// start until the holder has recorded its group for the ender to signal.
const shellScript = `#!/bin/sh
dir=${0%%/*}
echo $$ 1<>"$dir/started"
while [ ! -e "$dir/seen.$$" ]; do
  if [ ! -p "$dir/started" ] || ! kill -0 %[2]d 2>/dev/null; then
    echo "the session has ended" >&2
    exit 1
  fi
  sleep 0.025
done
rm -f "$dir/seen.$$"
if [ ! -p "$dir/started" ] || ! kill -0 %[2]d 2>/dev/null; then
  echo "the session has ended" >&2
  exit 1
fi
exec '%[1]s' "$@"
`

// endScript reads the groups, all of them on each line, until the holder
// closes the pipe or is gone. Then it asks the last ones it was told of to end,
// and kills those that have not two seconds later.
const endScript = `groups=
while read -r line; do groups=$line; done
signal() {
  some=
  for group in $groups; do
    kill -s "$1" -- "-$group" 2>/dev/null && some=1
  done
  [ -n "$some" ]
}
signal TERM
tries=0
while [ $tries -lt 20 ] && signal 0; do
  sleep 0.1
  tries=$((tries + 1))
done
signal KILL
exit 0
`

// newGroups makes the shell's script in dir and starts the ender. env is Claude
// Code's environment, which says what shell the person has.
func newGroups(dir string, env []string, errs io.Writer) (*groups, error) {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, err
	}
	g := &groups{dir: dir, errs: errs, known: map[int]bool{}, stop: make(chan struct{})}
	theirs := shellOf(env)
	// Claude Code takes bash and zsh alone, and knows them by the file's name.
	script := fmt.Sprintf(shellScript, strings.ReplaceAll(theirs, "'", `'\''`), os.Getpid())
	if err := os.WriteFile(g.shell(theirs), []byte(script), 0o700); err != nil {
		return nil, err
	}
	err := syscall.Mkfifo(g.pipe(), 0o600)
	if err == nil {
		// Open for writing too: the pipe then never ends, whoever closes it.
		g.started, err = os.OpenFile(g.pipe(), os.O_RDWR, 0)
	}
	if err != nil {
		return nil, fmt.Errorf("make the pipe commands say they start in: %w", err)
	}
	g.ender = exec.Command("/bin/sh", "-c", endScript)
	// Apart from the holder's group, so that what ends that leaves it to act.
	g.ender.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if g.tell, err = g.ender.StdinPipe(); err != nil {
		return nil, err
	}
	if err := g.ender.Start(); err != nil {
		return nil, fmt.Errorf("start what ends the session's commands: %w", err)
	}
	return g, nil
}

func (g *groups) shell(theirs string) string { return filepath.Join(g.dir, filepath.Base(theirs)) }
func (g *groups) pipe() string               { return filepath.Join(g.dir, "started") }

// shellVariable is where Claude Code reads the shell of its commands from.
// $SHELL would do as well, but the commands see that one themselves.
const shellVariable = "CLAUDE_CODE_SHELL"

// shellOf is the shell Claude Code would take in env, where it is one that it
// takes.
func shellOf(env []string) string {
	var shell, named string
	for _, kv := range env {
		switch k, v, _ := strings.Cut(kv, "="); k {
		case "SHELL":
			shell = v
		case shellVariable:
			named = v
		}
	}
	for _, s := range []string{named, shell} {
		if name := filepath.Base(s); filepath.IsAbs(s) && (name == "bash" || name == "zsh") {
			return s
		}
	}
	return "/bin/bash"
}

// follow keeps the groups of the process claude until end.
func (g *groups) follow(claude int) {
	g.mu.Lock()
	g.claude = claude
	g.tellEnder() // at once: the first look takes a moment
	g.mu.Unlock()
	go func() {
		defer g.started.Close()
		lines := bufio.NewScanner(g.started)
		for lines.Scan() {
			select {
			case <-g.stop:
				return
			default:
			}
			if pid, err := strconv.Atoi(lines.Text()); err == nil {
				g.look(pid)
			}
		}
	}()
	go func() {
		tick := time.NewTicker(lookBusy)
		defer tick.Stop()
		for {
			select {
			case <-g.stop:
				return
			case <-tick.C:
				if g.due() {
					g.look(0)
				}
			}
		}
	}()
}

func (g *groups) due() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.busy.Load() || len(g.known) > 0 && time.Since(g.looked) >= lookIdle
}

// look learns the groups that run now, tells the ender of a change, and lets
// the command started go on if it is Claude Code's. 0 is no command.
func (g *groups) look(started int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	all, err := processes()
	if err != nil { // what is known stays known
		fmt.Fprintln(g.errs, "list the processes:", err)
		return
	}
	var ours map[int]bool
	ours, g.known = groupsOf(g.claude, g.known, all)
	g.looked = time.Now()
	// Told before the command goes on: were the holder killed in between, the
	// ender would not know of it.
	if !g.tellEnder() {
		return
	}
	if !ours[started] {
		return
	}
	// Not through a link that stands there.
	if f, err := os.OpenFile(filepath.Join(g.dir, fmt.Sprintf("seen.%d", started)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
		f.Close()
	}
}

func (g *groups) tellEnder() bool {
	// Claude Code's own group stays named after it has ended: what it started
	// without a group of its own is in it.
	now := strconv.Itoa(g.claude)
	for _, group := range slices.Sorted(maps.Keys(g.known)) {
		now += " " + strconv.Itoa(group)
	}
	if now == g.told {
		return true
	}
	if _, err := io.WriteString(g.tell, now+"\n"); err != nil {
		fmt.Fprintln(g.errs, "tell what ends the session's commands:", err)
		return false
	}
	g.told = now
	return true
}

// end ends every group and returns once they are gone. Without a Claude Code
// that was followed there is none.
func (g *groups) end() {
	if g.claude != 0 {
		close(g.stop)
		_, _ = g.started.WriteString("\n") // wakes who reads it, to stop
		// Before the last look, so that a command it misses does not run.
		_ = os.Remove(g.pipe())
		g.look(0)
	}
	g.mu.Lock() // no look tells the ender after this
	defer g.mu.Unlock()
	_ = g.tell.Close()
	_ = g.ender.Wait()
	_ = os.RemoveAll(g.dir)
}

// groupsOf is Claude Code's process with its descendants, and the groups they
// are in beside its own; with them those of known that still run, and their
// descendants. Every process descends from 0 and 1, so neither they nor their
// groups are ever anybody's.
func groupsOf(claude int, known map[int]bool, all []process) (ours, groups map[int]bool) {
	ours = map[int]bool{claude: true}
	children := map[int][]process{}
	var next []process
	for _, p := range all {
		if p.pid <= 1 || p.group <= 1 {
			continue
		}
		children[p.parent] = append(children[p.parent], p)
		if p.pid == claude || p.group == claude || known[p.group] {
			next = append(next, p)
		}
	}
	groups = map[int]bool{}
	for done := map[int]bool{}; len(next) > 0; {
		p := next[0]
		next = next[1:]
		if done[p.pid] {
			continue
		}
		done[p.pid], ours[p.pid] = true, true
		if p.group != claude && p.group != syscall.Getpgrp() {
			groups[p.group] = true
		}
		next = append(next, children[p.pid]...)
	}
	return ours, groups
}

type process struct{ pid, parent, group int }

// processes are the machine's, less the dead ones nobody has waited for.
func processes() ([]process, error) {
	ctx, cancel := context.WithTimeout(context.Background(), psWait)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,pgid=,stat=").Output()
	if err != nil {
		return nil, err
	}
	var all []process
	for l := range strings.Lines(string(out)) {
		var p process
		var state string
		if _, err := fmt.Sscan(l, &p.pid, &p.parent, &p.group, &state); err == nil && state[0] != 'Z' {
			all = append(all, p)
		}
	}
	if len(all) == 0 {
		return nil, errors.New("ps lists none")
	}
	return all, nil
}
