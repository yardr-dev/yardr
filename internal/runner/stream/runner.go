package stream

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/config"
	"yardr.dev/yardr/internal/dispatch"
	"yardr.dev/yardr/internal/peer"
	"yardr.dev/yardr/internal/runner"
	"yardr.dev/yardr/internal/runner/herdr"
	"yardr.dev/yardr/internal/store"
)

// Runner runs crew members over the stream, each session in a holder. What the
// session is started with, and what is read of Claude Code's own files, is
// herdr's to say: a member is the same one in a pane and here.
type Runner struct {
	Home string // the yard's
	Bin  string // the yardr that is the holder
	// Herdr is a field and not embedded: the dispatcher asks a runner for what
	// it can do, and this one can do nothing with a pane.
	Herdr *herdr.Herdr
	Store interface {
		CrewStartingFor(ctx context.Context, name, user string, handle map[string]any) error
	}
}

const (
	// handleDir is the handle key of the session's directory.
	handleDir = "stream_dir"
	// stopWait is how long a holder has to end its session. It gives Claude
	// Code twice endWait, and its commands two seconds more.
	stopWait = 20 * time.Second
	// killWait is how long a killed holder is waited for.
	killWait = 5 * time.Second
	// resumed is the first message of a session that was cut off, in place of
	// the one that has the agent read its prime: it has read it.
	resumed = "yardr: this session was cut off, and is taken up again. Your last turn may have done part of its work: " +
		"look at what is done before you do it again. Whatever is unread in your inbox is handed to you again."
)

// Start refuses a bead: what a bead's session needs beyond a crew member's (a
// worktree, a screen to look into) is not here.
func (r *Runner) Start(context.Context, dispatch.Job) (map[string]any, error) {
	return nil, dispatch.Blocked(errors.New("the stream runner runs crew members only"))
}

// StartCrew starts the member's session. The store knows the holder before
// Claude Code runs, which the first message starts: so the first command the
// agent runs is known as the member's by its process, like every later one.
func (r *Runner) StartCrew(ctx context.Context, m store.CrewMember, user string) (map[string]any, error) {
	kind := agents.Kind(m.Config)
	if kind != "claude" {
		return nil, dispatch.Blocked(fmt.Errorf("crew member %s: the stream runner runs the kind claude only, not %q", m.Name, kind))
	}
	l, err := r.Herdr.CrewLaunch(ctx, m, user)
	if err != nil {
		return nil, err
	}
	handle := l.Handle
	name := config.SessionName(m.Name, user)
	id, try := r.cutOff(name, m.Session(user)) // before its directory goes
	if err := r.clear(ctx, name); err != nil {
		return handle, err
	}
	first := resumed
	if try == 0 {
		id, first = newUUID(), l.Prompt
	}
	args := append([]string{agents.Executable(kind)}, l.Args...)
	if m.Config["trust"] == false {
		// No dialog asks here whether the folder is trusted, so what the
		// project brings is left out instead.
		args = append(args, "--setting-sources", "user")
	}
	d, p, err := Start(Launch{Bin: r.Bin, Home: r.Home, Session: name + "." + id, Claude: id, Resume: try,
		Argv: args, Dir: l.Dir, Env: append(baseEnv(os.Environ()), l.Env...)})
	if err != nil {
		return handle, err
	}
	handle["runner"], handle[handleDir], handle[store.HandleAgentSession] = store.StreamRunner, string(d), id
	handle["log"] = d.logFile() // which stands for a screen where there is no pane
	handle["shell_pid"], handle["shell_start"] = p.PID, p.Start
	if p.Start == 0 && peer.HaveStat() {
		err = errors.New("the holder's start time cannot be read, and without it the member's commands would not be known as its own")
	} else if err = r.Store.CrewStartingFor(ctx, m.Name, user, handle); err != nil {
		err = fmt.Errorf("recording the holder before Claude Code starts: %w", err)
	} else {
		err = d.Message(p, first)
	}
	if err != nil {
		// Also where ctx is what ended: the holder must not wait for a message
		// that does not come.
		err = errors.Join(err, stop(context.WithoutCancel(ctx), d, p))
	}
	return handle, err
}

// baseEnv is what the session has of environ, this process's: not the yard's
// settings nor who started the daemon, which may have been an agent. Its
// herdr pane or its Claude Code are not the member's.
func baseEnv(environ []string) []string {
	return runner.WithUser(slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return config.IsVar(k) || slices.Contains([]string{"HERDR_PANE_ID", "HERDR_TAB_ID", "HERDR_WORKSPACE_ID",
			"CLAUDECODE", "CLAUDE_PID", "CLAUDE_EFFORT", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_CHILD_SESSION",
			"CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN", shellVariable}, k)
	}))
}

// cutOff is Claude Code's id of the last session called name where that one was
// cut off and is to be taken up again, and which try that is; 0 is for a new
// session. The status is read for this alone: the agent can write it, and
// decides with it only whether its own next session is a new one.
func (r *Runner) cutOff(name string, cs store.CrewSession) (id string, try int) {
	dirs, _ := r.dirsOf(name)
	var last time.Time
	var s Status
	for _, d := range dirs {
		// By the name, which is what the holder was started with.
		of := string(d[strings.LastIndexByte(string(d), '.')+1:])
		is, err := d.Status()
		info, serr := os.Stat(d.statusFile())
		if err == nil && serr == nil && uuid.MatchString(of) && info.ModTime().After(last) {
			id, s, last = of, is, info.ModTime()
		}
	}
	switch {
	case s.End != nil && s.End.Asked:
	case cs.LastHandoffAt != nil && (cs.StartedAt == nil || cs.LastHandoffAt.After(*cs.StartedAt)):
	case s.Turns > 0:
		return id, 1
	case s.Resumed == 1:
		return id, 2
	}
	return "", 0
}

// clear ends every holder that the session called name still has and removes
// their directories. One can be left whose record was lost, and two would act as
// one member.
func (r *Runner) clear(ctx context.Context, name string) error {
	left, err := holders(ctx, filepath.Join(r.Home, "stream", name)+".")
	if err != nil {
		return fmt.Errorf("look for a session the crew member still has: %w", err)
	}
	for d, p := range left {
		if err := stop(ctx, d, p); err != nil {
			return err
		}
	}
	dirs, err := r.dirsOf(name)
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if err := os.RemoveAll(string(d)); err != nil {
			return err
		}
	}
	return nil
}

// dirsOf are the directories of the session called name, one for each time it was
// started, and not those of one whose name begins alike.
func (r *Runner) dirsOf(name string) (dirs []Dir, err error) {
	root := filepath.Join(r.Home, "stream")
	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		if i := strings.LastIndexByte(e.Name(), '.'); i >= 0 && e.Name()[:i] == name {
			dirs = append(dirs, Dir(filepath.Join(root, e.Name())))
		}
	}
	return dirs, nil
}

// holders are the holders that run for the directories prefix begins, by their
// command lines. Not by their status files, which the agent can write.
func holders(ctx context.Context, prefix string) (map[Dir]Process, error) {
	ctx, cancel := context.WithTimeout(ctx, psWait)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-A", "-ww", "-o", "pid=,args=").Output()
	if err != nil {
		return nil, fmt.Errorf("list the processes: %w", err)
	}
	found := map[Dir]Process{}
	for l := range strings.Lines(string(out)) {
		pid, args, _ := strings.Cut(strings.TrimSpace(l), " ")
		_, rest, ok := strings.Cut(args, " "+Subcommand+" "+prefix)
		id, _, _ := strings.Cut(rest, " ")
		// A dot is of a longer name: "a.b" is another member than "a".
		if n, err := strconv.Atoi(pid); ok && err == nil && !strings.Contains(id, ".") {
			found[Dir(prefix+id)] = processOf(n)
		}
	}
	return found, nil
}

// stop ends the session, and kills a holder that does not. What ends the
// session's commands acts then as well (groups).
func stop(ctx context.Context, d Dir, p Process) error {
	asked, cancel := context.WithTimeout(ctx, stopWait)
	defer cancel()
	err := d.End(asked, p)
	if err != nil && ctx.Err() != nil {
		return err // whoever asked is ending, not the holder failing
	}
	for until := time.Now().Add(killWait); err != nil && p.Alive(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(until) {
			return fmt.Errorf("the holder of %s does not end: %w", d, err)
		}
		_ = syscall.Kill(p.PID, syscall.SIGKILL)
	}
	p.reap()
	return nil
}

// reap takes the dead holder off the process table where this process started
// it and has replaced itself since, so that Start's own wait is gone.
func (p Process) reap() {
	if st, err := peer.Describe(p.PID); err == nil && st.State == 'Z' && st.Start == p.Start {
		_, _ = syscall.Wait4(p.PID, nil, syscall.WNOHANG, nil)
	}
}

// holderOf is the session of handle, which alone says who the holder is.
func holderOf(handle map[string]any) (Dir, Process) {
	dir, _ := handle[handleDir].(string)
	pid, _ := runner.UintOf(handle["shell_pid"])
	start, _ := runner.UintOf(handle["shell_start"])
	return Dir(dir), Process{PID: int(pid), Start: start}
}

func (r *Runner) Alive(_ context.Context, handle map[string]any) (bool, error) {
	_, p := holderOf(handle)
	alive := p.Alive()
	if !alive {
		p.reap()
	}
	return alive, nil
}

// Status is idle, working or, while the operator is asked for a permission,
// blocked, and "" once the holder is gone.
func (r *Runner) Status(ctx context.Context, handle map[string]any) (string, error) {
	if alive, err := r.Alive(ctx, handle); !alive {
		return "", err
	}
	d, _ := holderOf(handle)
	s, err := d.Status()
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "", err
	case s.State == StateIdle:
		return "idle", nil
	case s.State == StateAsking:
		return "blocked", nil
	}
	return "working", nil
}

// InterruptAgent has the holder stop the turn that runs (store.Interrupter). A
// session with no turn running, or whose holder is gone, is sent nothing.
func (r *Runner) InterruptAgent(_ context.Context, handle map[string]any) (bool, error) {
	d, p := holderOf(handle)
	if !p.Alive() {
		return false, nil
	}
	s, err := d.Status()
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return false, err
	case s.State != StateRunning && s.State != StateAsking:
		return false, nil
	}
	return true, d.Stop(p)
}

// OpenAsk is the first card the session waits for (dispatch.OwnAsker).
func (r *Runner) OpenAsk(_ context.Context, handle map[string]any) uint64 {
	d, _ := holderOf(handle)
	if s, err := d.Status(); err == nil && len(s.Asks) > 0 {
		return s.Asks[0]
	}
	return 0
}

func (r *Runner) Nudge(_ context.Context, handle map[string]any, text string) error {
	d, p := holderOf(handle)
	return d.Message(p, text)
}

// TakeInbox has the session take its inbox up to the entry through
// (dispatch.InboxTaker).
func (r *Runner) TakeInbox(_ context.Context, handle map[string]any, through uint64) error {
	d, p := holderOf(handle)
	if s, err := d.Status(); err == nil && s.Version < 2 {
		// It runs the yardr from before an upgrade, and its agent has read the
		// prime of that one.
		return d.Message(p, "yardr: there is something new in your inbox. Read it with yardr inbox, answer mail with yardr reply <seq>, and mark what you have handled with yardr inbox --ack <seq>.")
	}
	return d.Inbox(p, through)
}

func (r *Runner) Stop(ctx context.Context, handle map[string]any) error {
	if d, p := holderOf(handle); d != "" {
		if err := stop(ctx, d, p); err != nil {
			return err
		}
		r.dropLive(ctx, d)
	}
	return herdr.RemoveSessionTmp(handle)
}

// CloseLeft has nothing open to close, but what a session that ended by itself
// left goes as after a Stop.
func (r *Runner) CloseLeft(ctx context.Context, _ store.CrewMember, handle map[string]any) (bool, error) {
	if d, _ := holderOf(handle); d != "" {
		r.dropLive(ctx, d)
	}
	return false, herdr.RemoveSessionTmp(handle)
}

// dropLive removes the live text that a killed holder left; one that ended
// removed its own. The next start of the session writes the same file, and
// CloseLeft is asked about an old one once the next has started, so it stays
// where a holder of the session runs.
func (r *Runner) dropLive(ctx context.Context, d Dir) {
	left, err := holders(ctx, string(d)[:strings.LastIndexByte(string(d), '.')+1])
	if err == nil && len(left) == 0 {
		removeLive(d.liveFile())
	}
}

// Tail is why the last turn failed, or why Claude Code ended by itself: what a
// pane would show as its last lines. A turn that went well leaves nothing. A
// terminal prints it, and the agent can write the status, so its control
// characters are codes, as the log's are.
func (r *Runner) Tail(_ context.Context, handle map[string]any, _ int) (string, error) {
	d, _ := holderOf(handle)
	s, err := d.Status()
	switch {
	case err != nil:
		return "", err
	case s.End != nil && !s.End.Asked && s.End.Reason != "":
		return shown(s.End.Reason), nil
	case s.Turn != nil && s.Turn.Failed && !s.Turn.Stopped:
		return shown(s.Turn.Reason), nil
	}
	return "", nil
}

// Answered reports whether the session of handle has answered: its holder runs,
// its last turn did not fail, and a turn has ended well or the agent has run a
// command, as its first prompt tells it to. Neither the state "working", which
// the holder says once it has handed the prompt over, nor a printed line is
// enough: a Claude Code that is not logged in prints one before its turn fails.
// A turn that was stopped did not fail.
func Answered(handle map[string]any) bool {
	d, p := holderOf(handle)
	s, err := d.Status()
	if err != nil || !p.Alive() || s.Turn != nil && s.Turn.Failed && !s.Turn.Stopped {
		return false
	}
	return s.Turns > 0 || d.ranCommand()
}

func (r *Runner) Context(ctx context.Context, handle map[string]any, startedAt time.Time) (used, window int, ok bool, err error) {
	return r.Herdr.Context(ctx, handle, startedAt)
}

func (r *Runner) Model(ctx context.Context, handle map[string]any, startedAt time.Time) (string, error) {
	return r.Herdr.Model(ctx, handle, startedAt)
}

func (r *Runner) Usage(ctx context.Context, handle map[string]any, startedAt time.Time, fallback bool) (u store.Usage, partial bool, missing string, err error) {
	return r.Herdr.Usage(ctx, handle, startedAt, fallback)
}

var uuid = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// newUUID is a random UUID, the form Claude Code takes the id of a session in.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // it never fails (crypto/rand)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
