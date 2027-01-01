// Package stream runs Claude Code over its own stream: JSON lines on its
// standard input and output (claude -p with stream-json both ways), with no
// terminal between. The holder is a small process, yardr itself under a hidden
// subcommand, that keeps the two pipes of one session. It outlives whoever
// started it, so that the daemon and the server can replace themselves under a
// turn. The two speak through the session's directory (Dir).
//
// The design is docs/design/2026-12-31-yardr-svhy-crew-over-the-stream.md.
package stream

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// flags keep one claude open for many turns, print the text as it is written
// and send permission questions out as requests on the stream. The value stdio
// stands on no page of Claude Code's documentation. What the member may do
// without asking is not said here: it is what the same member may in a pane.
var flags = []string{"-p", "--verbose",
	"--input-format", "stream-json", "--output-format", "stream-json", "--include-partial-messages",
	"--permission-prompt-tool", "stdio"}

// stateEvents has the state told in lines of its own (session_state_changed).
const stateEvents = "CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS=1"

const (
	// firstWait is how long the holder waits for the first message. One whose
	// starter died before it sent any would otherwise wait for good.
	firstWait = time.Minute
	// endWait is how long Claude Code has to end by itself once its input is
	// closed, and again once it was asked to with a signal.
	endWait = 5 * time.Second
	// drainWait is how long the rest of its output is read for once it and its
	// commands have ended. Only a process that left them all holds it open.
	drainWait = time.Second
	// dirWait is how long between two looks for the session's directory. The
	// commands come from files in it, so where somebody removed it nothing else
	// can end the session.
	dirWait = 30 * time.Second
)

// holder keeps one session. All of it but the groups is the business of the
// one goroutine that runs run.
type holder struct {
	dir       Dir
	argv      []string // Claude Code's program and its arguments
	yard      string   // the yardr that deals with the member's inbox and cards
	env       []string
	errs      io.Writer
	firstWait time.Duration
	endWait   time.Duration
	dirWait   time.Duration
	tryEvery  time.Duration
	tryFor    time.Duration
	saw       func(Event) // each event, once it was dealt with; nil for nobody

	status        Status
	groups        *groups
	decoder       Decoder
	log           sessionLog
	unsent        [][]byte      // lines for Claude Code that its pipe has not taken yet
	stopping      bool          // the turn was asked to stop
	states        bool          // Claude Code tells its state
	last          tail          // the last it printed as an error
	untrustedLine chan struct{} // its error output left the project's allow rules out
	told          string        // that state, told or taken from the end of a turn
	ending        bool          // nothing new is begun
	inbox
	asks
	writes
}

// run starts Claude Code once the first message is there, and returns when it
// has ended, with everything it left running. The starter sends that message
// when the store knows the holder: a command the agent ran before would not be
// known as the crew member's. Only what kept it from being the session's holder is an error:
// how the session ended is in the status.
func (h *holder) run() error {
	// Before the first status, which says that commands may be sent.
	woken, asked := make(chan os.Signal, 1), make(chan os.Signal, 1)
	signal.Notify(woken, syscall.SIGUSR1)
	signal.Notify(asked, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer signal.Stop(woken)
	defer signal.Stop(asked)

	h.told, h.back = StateIdle, make(chan returned, 1)
	h.untrustedLine = make(chan struct{}, 1)
	h.carded, h.judged = make(chan carded), make(chan judged)
	h.live = newLive(h.dir.liveFile())
	h.log = sessionLog{path: h.dir.logFile(), failed: func(err error) { h.complain("keep the log:", err) }}
	ctx, cancel := context.WithCancel(context.Background())
	h.ctx = ctx
	defer func() { // no errand outlives the holder
		cancel()
		if h.out != nil {
			<-h.back
		}
		h.waits.Wait()
	}()
	h.status.Version, h.status.Holder, h.status.State = Version, processOf(os.Getpid()), StateStarting
	// A holder nobody can find must not run anything.
	if err := h.dir.writeStatus(h.status); err != nil {
		return err
	}
	var err error
	if h.groups, err = newGroups(h.dir.shell(), h.env, h.errs); err != nil {
		h.ended(&End{Code: -1, Reason: err.Error()})
		return err
	}
	h.send(Initialize())
	if how := h.await(woken, asked); how != nil {
		h.groups.end()
		h.ended(how)
		return nil
	}
	// A holder that was killed can have left cards. The store knows this one as
	// the member only since the first message came.
	h.stale = true
	h.card()
	c, err := h.start()
	if err != nil {
		h.groups.end()
		h.ended(&End{Code: -1, Reason: err.Error()})
		return err
	}
	h.groups.follow(c.cmd.Process.Pid)
	h.status.Claude = processOf(c.cmd.Process.Pid)
	h.write()
	h.waits.Go(func() {
		h.live.run(h.ctx, func(err error) { h.complain("what is written here cannot be followed in the apps:", err) })
	})

	var late <-chan time.Time    // an answer was to have been sent by then
	var overdue <-chan time.Time // Claude Code was to have ended by then
	sig := syscall.SIGTERM
	end := func() {
		if !h.ending {
			h.beginNothing()
			late = time.After(h.endWait)
		}
	}
	look := time.NewTicker(h.dirWait)
	defer look.Stop()
	for running := true; running; {
		h.live.set(h.says()) // what came of the step before
		if h.ending && overdue == nil && (late == nil || !h.answering()) {
			_ = c.stdin.Close() // it ends once it has nothing left to do
			overdue = time.After(h.endWait)
		}
		var next []byte
		var out chan<- []byte
		if len(h.unsent) > 0 {
			next, out = h.unsent[0], c.out
		}
		select {
		case out <- next:
			h.unsent = h.unsent[1:]
		case line, ok := <-c.lines:
			if !ok {
				c.lines = nil // its end is told by the process alone
				continue
			}
			h.hear(line)
		case <-h.untrustedLine:
			h.markUntrusted()
		case <-woken:
			if h.obey() {
				end()
			}
		case <-asked:
			end()
		case r := <-h.back:
			h.returned(r)
		case d := <-h.carded:
			h.wasCarded(d)
		case j := <-h.judged:
			h.wasJudged(j)
		case <-late:
			late = nil
		case <-look.C:
			// Only a look that says it is gone: a disk that cannot answer is no
			// reason to end a session.
			if _, err := os.Stat(string(h.dir)); errors.Is(err, fs.ErrNotExist) {
				end()
			}
		case <-overdue:
			_ = syscall.Kill(-c.cmd.Process.Pid, sig)
			sig, overdue = syscall.SIGKILL, time.After(h.endWait)
		case <-c.gone:
			running = false
		}
	}
	h.groups.end()
	// What it said last may still be in the pipe, the end of a turn among it.
	for drained := time.After(drainWait); c.lines != nil; {
		select {
		case line, ok := <-c.lines:
			if !ok {
				c.lines = nil
				continue
			}
			h.hear(line)
		case <-drained:
			c.lines = nil
		}
	}
	c.close()
	// Claude Code may have ended by itself right after a turn.
	if !h.ending {
		h.beginNothing()
		late = time.After(h.endWait)
	}
	for late != nil && h.answering() {
		select {
		case r := <-h.back:
			h.returned(r)
		case d := <-h.carded:
			h.wasCarded(d)
		case <-late:
			late = nil
		}
	}
	how := howEnded(c.cmd.ProcessState, h.last.String())
	how.Asked = h.status.End != nil
	h.ended(how)
	return nil
}

// await takes commands until the first message is there. An end is what came in
// its place.
func (h *holder) await(woken, asked <-chan os.Signal) *End {
	overdue := time.After(h.firstWait)
	for {
		if h.obey() {
			return &End{Asked: true}
		}
		if h.status.State != StateStarting {
			return nil
		}
		select {
		case <-woken:
		case <-asked:
			return &End{}
		case <-overdue:
			return &End{Code: -1, Reason: "no first message came, so Claude Code was not started"}
		}
	}
}

// ended writes that Claude Code has ended, or never began, as the last thing
// the status says.
func (h *holder) ended(how *End) {
	h.status.State, h.status.Asks, h.status.End = StateEnded, nil, how
	h.write()
}

func howEnded(ps *os.ProcessState, last string) *End {
	how := &End{Code: ps.ExitCode()}
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		how.Signal = ws.Signal().String()
	}
	if !ps.Success() {
		how.Reason = last
	}
	return how
}

// write keeps the status file true. One that cannot be written, on a full
// disk, is no reason to end a session: the next change writes it again.
func (h *holder) write() {
	if err := h.dir.writeStatus(h.status); err != nil {
		h.complain("write the status:", err)
	}
}

func (h *holder) complain(what string, err error) { fmt.Fprintln(h.errs, what, err) }

func (h *holder) send(line []byte) { h.unsent = append(h.unsent, line) }

// show notes the state, and has the groups looked at while a turn runs. Idle
// is a session with nothing left to do: the daemon must not nudge or end it
// between two mails. That it waits for an answer goes by the questions that are
// open here: Claude Code says so of one that was refused at once, too.
func (h *holder) show() {
	state, cards := h.told, h.cards()
	switch {
	case len(h.open) > 0:
		state = StateAsking
	case state == StateAsking, state == StateIdle && h.busy():
		state = StateRunning
	}
	h.groups.busy.Store(state != StateIdle)
	if h.status.State != state || !slices.Equal(h.status.Asks, cards) {
		h.status.State, h.status.Asks = state, cards
		h.write()
	}
}

// obey carries out the commands that wait, and says whether one was to end.
func (h *holder) obey() (end bool) {
	cs, err := h.dir.take()
	if err != nil {
		h.complain("read the commands:", err)
	}
	for _, c := range cs {
		if h.ending && c.Do != doEnd {
			continue // it takes nothing any more
		}
		switch c.Do {
		// Both are shown at once: a reader that has just sent one must not find
		// the session idle.
		case doMessage:
			h.queue = append(h.queue, Handing{Text: c.Text})
			h.pump()
		case doInbox:
			h.through = max(h.through, c.Through)
			h.pump()
		case doStop:
			// Sent where no turn seems to run, too. That may be the state from
			// before a message, and to an idle session it does nothing.
			h.stopping = h.told != StateIdle
			h.send(Interrupt())
		case doEnd:
			// At once: the holder may be killed before Claude Code has ended.
			if h.status.End == nil {
				h.status.End = &End{Asked: true}
				h.write()
			}
			return true
		default:
			h.complain("a command this holder does not know:", errors.New(c.Do))
		}
	}
	return false
}

// hear deals with one line of Claude Code's.
func (h *holder) hear(line []byte) {
	e := h.decoder.Decode(line)
	if h.began.IsZero() && (e.Kind == EventMessage || e.Kind == EventState && e.Text == StateRunning) {
		h.began = time.Now()
	}
	for _, b := range e.Blocks {
		h.log.block(b)
	}
	switch e.Kind {
	case EventMessage:
		h.text.Reset()
		h.answers, h.tool = 0, ""
		if h.turn != nil && h.turn.Answer {
			h.answers = h.turn.Seq
		}
	case EventText:
		h.text.WriteString(e.Text)
	case EventTool:
		h.tool = e.Text
	case EventState:
		h.states, h.told = true, e.Text
		if e.Text == StateIdle {
			h.unfold()
		}
		h.pump()
	case EventUnasked:
		h.status.Unasked = true
		h.write()
	case EventRun:
		h.started = append(h.started, e.Text)
	case EventQuestion:
		h.ask(e.Question)
	case EventWithdrawn:
		h.withdrawn(e.Request)
	case EventAsked:
		h.send(NotSupported(e.Request))
	case EventTurnEnd:
		e.Turn.Stopped, h.stopping = h.stopping, false
		e.Turn.Reason = short(e.Turn.Reason)
		h.log.end(e.Turn)
		h.status.Turn = e.Turn
		if !e.Turn.Failed {
			h.status.Turns++
			h.status.Stateless = !h.states
		}
		if h.last.has(untrusted) {
			h.status.Untrusted = true
		}
		h.write()
		if !h.states { // else the state comes in a line of its own
			h.told = StateIdle
		}
		h.tool = ""
		h.over(every)
		h.turnEnded(e.Turn)
		h.pump()
	}
	h.live.set(h.says()) // the last lines are heard after the loop has ended
	if h.saw != nil {
		h.saw(e)
	}
}

// claude is the running program with its pipes.
type claude struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *os.File
	out    chan []byte   // lines for its input
	lines  chan []byte   // of its output, closed at the end of it
	gone   chan struct{} // closed once it has ended
	quit   chan struct{} // closed when nobody reads lines any more
}

func (h *holder) start() (*claude, error) {
	session := "--session-id"
	if h.status.Resumed > 0 {
		session = "--resume"
	}
	args := append(h.argv[1:len(h.argv):len(h.argv)], flags...)
	cmd := exec.Command(h.argv[0], append(args, session, h.status.Session)...)
	cmd.Env = append(h.env[:len(h.env):len(h.env)], stateEvents,
		shellVariable+"="+h.groups.shell(shellOf(h.env)))
	// A group of its own, which the end of the session is sent to.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c := &claude{cmd: cmd, out: make(chan []byte), lines: make(chan []byte), gone: make(chan struct{}), quit: make(chan struct{})}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// Pipes of the holder's own, not StdoutPipe: Wait would close that one with
	// the last lines unread, and would wait for a command that holds one open.
	stdout, theirs, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stderr, theirErr, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = theirs, theirErr
	err = cmd.Start()
	theirs.Close()
	theirErr.Close()
	if err != nil {
		return nil, fmt.Errorf("start Claude Code: %w", err)
	}
	c.stdin, c.stdout = stdin, stdout
	go func() {
		for line := range c.out {
			// A pipe nobody reads is the end of Claude Code, told by gone.
			_, _ = stdin.Write(line)
		}
	}()
	go c.read()
	go func() {
		defer stderr.Close()
		h.readErrors(stderr)
	}()
	go func() {
		_ = cmd.Wait() // how it ended is in ProcessState
		close(c.gone)
	}()
	return c, nil
}

// readErrors keeps the reason Claude Code last printed and tells the holder
// when it left the project's allow rules out. The warning and the turn's end
// use different pipes, so the warning may reach this reader after the turn.
func (h *holder) readErrors(r io.Reader) {
	b := make([]byte, 32*1024)
	needle := []byte(untrusted)
	var recent []byte
	found := false
	for {
		n, err := r.Read(b)
		if n > 0 {
			chunk := b[:n]
			_, _ = h.last.Write(chunk)
			if !found {
				joined := append(recent, chunk...)
				if bytes.Contains(joined, needle) {
					found = true
					select {
					case h.untrustedLine <- struct{}{}:
					default:
					}
				}
				keep := len(needle) - 1
				if len(joined) > keep {
					recent = bytes.Clone(joined[len(joined)-keep:])
				} else {
					recent = bytes.Clone(joined)
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (h *holder) markUntrusted() {
	if h.status.Untrusted {
		return
	}
	h.status.Untrusted = true
	h.write()
}

// read hands over the lines until the pipe ends. A line can be long: a tool's
// result holds whole files.
func (c *claude) read() {
	defer close(c.lines)
	in := bufio.NewReader(c.stdout)
	for {
		line, err := in.ReadBytes('\n')
		if len(line) > 0 {
			select {
			case c.lines <- line:
			case <-c.quit:
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *claude) close() {
	close(c.quit)
	close(c.out)
	c.stdout.Close()
}

// reasonBytes bounds what the status holds of an error.
const reasonBytes = 500

// short is the end of s, where a program's error says what is wrong.
func short(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > reasonBytes {
		s = strings.ToValidUTF8(s[len(s)-reasonBytes:], "")
	}
	return s
}

// tail keeps the end of what is written to it.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, b...)
	if over := len(t.b) - 2*reasonBytes; over > 0 {
		t.b = bytes.Clone(t.b[over:])
	}
	return len(b), nil
}

func (t *tail) has(s string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return bytes.Contains(t.b, []byte(s))
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return short(string(t.b))
}
