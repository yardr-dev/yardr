package stream

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"yardr.dev/yardr/internal/version"
)

// Subcommand is yardr's hidden subcommand that is the holder. Its arguments are
// Launch's to write and Hold's to read.
const Subcommand = "stream-hold"

// The words that say whether a session is a new one. The second goes on with
// the number of the try.
const (
	argNew    = "new"
	argResume = "resume="
)

// Launch is what a holder is started with.
type Launch struct {
	Bin     string // the yardr to run
	Home    string // the yard's
	Session string // the yard's session, which names the directory
	// Claude is Claude Code's own id of its session, a UUID. Resume above 0
	// takes up the one it names (Status.Resumed), else a new one begins under it.
	Claude string
	Resume int
	Argv   []string // Claude Code's program and the member's arguments for it
	Dir    string   // where it works
	// Env is the whole environment of the holder and of Claude Code. It can
	// hold a login, so it goes from process to process and is in no file.
	Env []string
}

// Start starts the holder, detached: it goes on when whoever started it ends.
// The holder starts Claude Code at the first message.
func Start(l Launch) (Dir, Process, error) {
	dir, err := DirOf(l.Home, l.Session)
	if err != nil {
		return "", Process{}, err
	}
	if len(l.Argv) == 0 || l.Claude == "" {
		return "", Process{}, errors.New("a holder needs a program to start and the id of its session")
	}
	if err := os.MkdirAll(filepath.Dir(string(dir)), 0o700); err != nil {
		return "", Process{}, err
	}
	// Not MkdirAll: a directory that is there belongs to a holder that had the
	// session before, and its commands and status are not this one's.
	if err := os.Mkdir(string(dir), 0o700); err != nil {
		return "", Process{}, fmt.Errorf("make the session's directory: %w", err)
	}
	p, err := l.start(dir)
	if err != nil {
		_ = os.RemoveAll(string(dir)) // nobody has it, and the next try needs it
		return "", Process{}, err
	}
	return dir, p, nil
}

func (l Launch) start(dir Dir) (Process, error) {
	if err := os.Mkdir(dir.commands(), 0o700); err != nil {
		return Process{}, err
	}
	errs, err := os.OpenFile(dir.errorsFile(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return Process{}, err
	}
	defer errs.Close()
	how := argNew
	if l.Resume > 0 {
		how = argResume + strconv.Itoa(l.Resume)
	}
	cmd := exec.Command(l.Bin, append([]string{Subcommand, string(dir), how, l.Claude}, l.Argv...)...)
	cmd.Dir = l.Dir
	cmd.Env = append(l.Env[:len(l.Env):len(l.Env)], "PWD="+l.Dir) // os/exec sets it only with an inherited environment
	cmd.Stdout, cmd.Stderr = errs, errs
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// Else what this process's C library has open would go along, for as long
	// as the session runs.
	version.CloseOnExecAboveStdio()
	if err := cmd.Start(); err != nil {
		return Process{}, fmt.Errorf("start the holder: %w", err)
	}
	p := processOf(cmd.Process.Pid)
	// So that it does not stay as a zombie while this process runs.
	go func() { _ = cmd.Wait() }()
	return p, nil
}

// Hold is the holder's process, with the arguments Launch gave it. It returns
// when the session has ended.
func Hold(args []string) error {
	resumed := 0
	if len(args) > 1 {
		if try, ok := strings.CutPrefix(args[1], argResume); ok {
			resumed, _ = strconv.Atoi(try)
		}
	}
	if len(args) < 4 || args[1] != argNew && resumed < 1 {
		return fmt.Errorf("yardr %s is how yardr runs Claude Code for a crew member, and nothing to be typed", Subcommand)
	}
	// os.Args and not os.Executable, which on Linux names the file this process
	// runs, gone after an upgrade: the path has the new yardr then.
	h := &holder{dir: Dir(args[0]), argv: args[3:], yard: os.Args[0],
		env: os.Environ(), errs: os.Stderr, firstWait: firstWait, endWait: endWait, dirWait: dirWait,
		tryEvery: tryEvery, tryFor: tryFor}
	h.status.Session, h.status.Resumed = args[2], resumed
	return h.run()
}
