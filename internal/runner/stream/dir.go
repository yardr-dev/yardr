package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"yardr.dev/yardr/internal/config"
	"yardr.dev/yardr/internal/peer"
)

// Version is the version of the words a holder and its starter say to each
// other: the status file and the commands. A holder runs the yardr it was
// started from until its session ends, so a newer starter reads this from the
// status and goes on speaking the older words. The second version has the
// command for the inbox.
const Version = 2

// Dir is the directory of one session, which its holder and whoever started
// it speak through. The agent runs as the same user of the machine and can
// write here too. So no command may ever carry the answer to a permission
// question, and nothing here says who somebody is.
type Dir string

// DirOf is the directory of the yard's session in the yard at home. A session
// has one holder, and so has its directory.
func DirOf(home, session string) (Dir, error) {
	if session == "" || session == "." || session == ".." || strings.ContainsAny(session, "/\x00") {
		return "", fmt.Errorf("%q cannot name the directory of a session", session)
	}
	if !filepath.IsAbs(home) { // the holder may work in another directory than who asks
		return "", fmt.Errorf("the yard's home %q is not an absolute path", home)
	}
	return Dir(filepath.Join(home, "stream", session)), nil
}

func (d Dir) statusFile() string { return filepath.Join(string(d), "status.json") }
func (d Dir) commands() string   { return filepath.Join(string(d), "commands") }
func (d Dir) shell() string      { return filepath.Join(string(d), "shell") }

// errorsFile gets what the holder itself prints, a crash's trace among it. It
// holds nothing of the session's.
func (d Dir) errorsFile() string { return filepath.Join(string(d), "holder.err") }

// logFile is what the session did, in plain text, for the member's Screen.
func (d Dir) logFile() string { return filepath.Join(string(d), "log") }

// liveFile is where the yard reads what this session is writing. The directory
// is named <config.SessionName>.<Claude Code's id>, and the file by the first
// alone, so that the next start of the session takes this one's place.
func (d Dir) liveFile() string {
	name := filepath.Base(string(d))
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[:i]
	}
	return config.LiveFile(filepath.Dir(filepath.Dir(string(d))), name)
}

// Process is a process, told by its start time from a later one with its pid.
type Process struct {
	PID   int    `json:"pid"`
	Start uint64 `json:"start"`
}

// Alive says whether the process still runs.
func (p Process) Alive() bool { return p.PID > 1 && peer.Alive(p.PID, p.Start) }

func processOf(pid int) Process {
	st, _ := peer.Describe(pid) // no start time where the OS tells none
	return Process{PID: pid, Start: st.Start}
}

// The states a holder adds to Claude Code's own.
const (
	StateStarting = "starting" // no message has come yet
	StateEnded    = "ended"    // End says how
)

// Status is what a holder says of its session. One whose holder was killed
// stays as it was written last, and the agent can write one too, so whether the
// holder runs is asked of the process its starter was given.
type Status struct {
	Version int     `json:"version"`
	Holder  Process `json:"holder"`
	Claude  Process `json:"claude"`
	// Session is Claude Code's own id of the session, which resumes it.
	Session string `json:"session"`
	// Resumed says which try to take that session up again this is: 0 for a
	// new session, 1 where a turn had ended well before, else one more than
	// the try before it.
	Resumed int    `json:"resumed,omitempty"`
	State   string `json:"state"`
	// Asks are the cards with the operator that wait for an answer. What was
	// answered never stands here, since the agent can write this file.
	Asks []uint64 `json:"asks,omitempty"`
	Turn *Turn    `json:"turn,omitempty"` // how the last turn ended
	// Turns counts the turns that ended well. Turn does not say whether there
	// was one: a session that cannot be resumed ends in a failed turn too.
	Turns int `json:"turns,omitempty"`
	// What Claude Code showed to be missing (Notes).
	Unasked   bool `json:"unasked,omitempty"`   // it refused a call and did not ask
	Stateless bool `json:"stateless,omitempty"` // a turn ended well in which it told no state
	Untrusted bool `json:"untrusted,omitempty"` // it left out the project's allow rules
	End       *End `json:"end,omitempty"`       // before StateEnded, that the end was asked for
}

// End is how Claude Code's process ended.
type End struct {
	Asked  bool   `json:"asked,omitempty"`  // End asked for it, and not a signal
	Code   int    `json:"code"`             // its exit status, -1 where a signal ended it
	Signal string `json:"signal,omitempty"` // that signal
	Reason string `json:"reason,omitempty"` // why it did not start, or the last it printed as an error
}

// Status reads the status. Before the holder has written the first it is
// fs.ErrNotExist.
func (d Dir) Status() (Status, error) {
	b, err := os.ReadFile(d.statusFile())
	if err != nil {
		return Status{}, err
	}
	var s Status
	if err := json.Unmarshal(b, &s); err != nil {
		return Status{}, fmt.Errorf("%s: %w", d.statusFile(), err)
	}
	return s, nil
}

func (d Dir) writeStatus(s Status) error {
	return writeWhole(d.statusFile(), s)
}

// writeWhole puts v at path as JSON, whole or not at all.
func writeWhole(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return putWhole(path, append(b, '\n'))
}

// putWhole puts b at path, whole or not at all: a reader never sees half of it.
func putWhole(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".new-") // made with mode 0600
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// The commands a holder takes.
const (
	doMessage = "message"
	doInbox   = "inbox"
	doStop    = "stop"
	doEnd     = "end"
)

type command struct {
	Do      string `json:"do"`
	Text    string `json:"text,omitempty"`
	Through uint64 `json:"through,omitempty"`
}

// Each command is for the holder the caller names, from its own record: the
// agent can write the status, and must not choose whom the caller signals.

// Message hands the session a message, which begins a turn. The first one has
// Claude Code started.
func (d Dir) Message(holder Process, text string) error {
	return d.send(holder, command{Do: doMessage, Text: text})
}

// Inbox has the session take the member's inbox up to the entry through, a turn
// for each mail of a person, whose answer is what the agent writes last in it.
func (d Dir) Inbox(holder Process, through uint64) error {
	return d.send(holder, command{Do: doInbox, Through: through})
}

// Stop stops the turn. The session goes on.
func (d Dir) Stop(holder Process) error { return d.send(holder, command{Do: doStop}) }

// End ends the session and waits until its holder is gone, and with it Claude
// Code and what its commands left running.
func (d Dir) End(ctx context.Context, holder Process) error {
	if !holder.Alive() {
		return nil
	}
	if err := d.send(holder, command{Do: doEnd}); err != nil {
		return err
	}
	for {
		if !holder.Alive() {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the holder of %s has not ended: %w", d, ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

var sent atomic.Uint64

// send leaves c for the holder and wakes it. A holder that has written no
// status yet looks for commands once it has, so nobody has to wait for it, and
// the signal would end it.
func (d Dir) send(holder Process, c command) error {
	// Asked first: a message left to a holder that is gone is lost.
	if !holder.Alive() {
		return fmt.Errorf("the holder of %s has ended", d)
	}
	// The names sort in the order the commands were given. The clock can stand
	// still between two of them, so the count tells them apart.
	name := fmt.Sprintf("%020d-%d-%d.json", time.Now().UnixNano(), os.Getpid(), sent.Add(1))
	if err := writeWhole(filepath.Join(d.commands(), name), c); err != nil {
		return err
	}
	if _, err := os.Stat(d.statusFile()); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	// Again right before the signal: one to a stranger that has the pid now
	// would end that stranger.
	if !holder.Alive() {
		if c.Do == doEnd {
			return nil
		}
		return fmt.Errorf("the holder of %s has ended", d)
	}
	if err := syscall.Kill(holder.PID, syscall.SIGUSR1); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("wake the holder of %s: %w", d, err)
	}
	return nil
}

// take reads the commands that wait, in their order, and removes each. One
// that cannot be removed is not taken, since it would be carried out again.
func (d Dir) take() (cs []command, err error) {
	entries, err := os.ReadDir(d.commands()) // sorted by name
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue // still being written
		}
		path := filepath.Join(d.commands(), e.Name())
		b, rerr := os.ReadFile(path)
		if rerr == nil {
			rerr = os.Remove(path)
		}
		var c command
		if rerr == nil {
			rerr = json.Unmarshal(b, &c)
		}
		if rerr != nil {
			err = errors.Join(err, rerr)
			continue
		}
		cs = append(cs, c)
	}
	return cs, err
}
