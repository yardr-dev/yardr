package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// The states of an agent, in ACP v2's words. Every driver translates to them.
const (
	stateIdle    = "idle"
	stateRunning = "running"
	stateAsking  = "requires_action"
)

// Agent is one session with an agent, whatever it speaks.
type Agent interface {
	// Open starts a session, or takes up the one named resume, and returns
	// the id to resume it by.
	Open(resume string) (session string, err error)
	// Prompt hands the agent a message. The turn's end is an event.
	Prompt(text string) error
	// Answer picks a choice of an open question.
	Answer(ask *Ask, choice Choice) error
	// Events carries what the agent says, closed when it is gone.
	Events() <-chan Event
	// Close ends the agent's process and waits for it.
	Close()
}

// EventKind says which fields of an Event count.
type EventKind int

const (
	EventText    EventKind = iota // Text of message Message was written
	EventTool                     // a tool call named Text began
	EventState                    // the agent is in State
	EventAsk                      // the agent waits for an answer to Ask
	EventEnd                      // a turn ended, because of Text; Err when it failed
	EventReady                    // the agent has started and takes prompts
	EventMessage                  // the agent began a new message
	EventCancel                   // the question Ask.id no longer waits
	EventRefused                  // Ask was refused without being put to anyone
)

// Event is one thing an agent said.
type Event struct {
	Kind    EventKind
	Text    string
	Message string
	State   string
	Err     string // in words for a person
	Ask     *Ask
}

// Ask is a permission question.
type Ask struct {
	Title   string
	Detail  string
	Choices []Choice
	Tool    string          // the tool to be used, over the stream alone
	Input   json.RawMessage // what it is to be used with, likewise

	id json.RawMessage // of the request an answer goes to
}

// Choice is one answer an Ask offers.
type Choice struct {
	ID, Name, Kind string
}

// Record writes every message, in both directions, as one JSON line with its
// time. The page and the timings are worked out from it alone.
type Record struct {
	mu    sync.Mutex
	w     io.Writer
	start time.Time
}

func newRecord(w io.Writer) *Record { return &Record{w: w, start: time.Now()} }

// add writes msg: dir is "out" (to the agent), "in" (from it), "err" (its
// stderr) or "note" (this program's own).
func (r *Record) add(dir string, msg any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	line, err := json.Marshal(struct {
		At  time.Time `json:"at"`
		MS  int64     `json:"ms"`
		Dir string    `json:"dir"`
		Msg any       `json:"msg"`
	}{now, now.Sub(r.start).Milliseconds(), dir, msg})
	if err != nil {
		line, _ = json.Marshal(map[string]string{"dir": "note", "msg": "unwritable message: " + err.Error()})
	}
	_, _ = r.w.Write(append(line, '\n'))
}

// proc is an agent's process, spoken to in lines of JSON.
type proc struct {
	cmd   *exec.Cmd
	rec   *Record
	mu    sync.Mutex // one writer of stdin at a time
	stdin io.WriteCloser
	done  chan struct{} // closed when the last line was handled
}

// ownGroup starts a program in a group of its own, so that ending the group
// also reaches what the program started in it.
var ownGroup = &syscall.SysProcAttr{Setpgid: true}

// startProc starts argv and calls handle, in order, with each line it prints.
func startProc(argv, env []string, dir string, rec *Record, handle func(json.RawMessage), gone func()) (*proc, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, env
	cmd.SysProcAttr = ownGroup
	cmd.WaitDelay = 2 * time.Second // a child of its own may hold its stderr open
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = stderrRecord{rec}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start the agent: %w", err)
	}
	p := &proc{cmd: cmd, rec: rec, stdin: stdin, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		defer gone()
		in := bufio.NewReader(stdout)
		for {
			line, err := in.ReadBytes('\n')
			if json.Valid(line) {
				rec.add("in", json.RawMessage(line))
				handle(line)
			} else if len(line) > 0 {
				rec.add("err", string(line))
			}
			if err != nil {
				return
			}
		}
	}()
	return p, nil
}

type stderrRecord struct{ rec *Record }

func (s stderrRecord) Write(b []byte) (int, error) {
	s.rec.add("err", string(b))
	return len(b), nil
}

func (p *proc) send(msg any) error {
	line, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rec.add("out", json.RawMessage(line))
	if _, err := p.stdin.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("write to the agent: %w", err)
	}
	return nil
}

// close shuts the agent's stdin, which ends a well-behaved one, and kills the
// group of one that stays.
func (p *proc) close() {
	p.mu.Lock()
	_ = p.stdin.Close()
	p.mu.Unlock()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		p.killGroup()
		<-p.done
	}
	_ = p.cmd.Wait()
	p.killGroup() // what outlived the agent itself
}

func (p *proc) killGroup() {
	if err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		fmt.Fprintln(os.Stderr, "acp-trial: kill the agent's group:", err)
	}
}
