//go:build darwin || linux

package herdr

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/sys/unix"

	"yardr.dev/yardr/internal/peer"
	"yardr.dev/yardr/internal/runner"
	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/internal/storetest"
	"yardr.dev/yardr/internal/testload"
)

// typedPane is a pane as Type meets it: a real shell in a real terminal, with
// herdr's API in front of it, so what reaches the shell shows in what it runs.
type typedPane struct {
	t      *testing.T
	dir    string
	h      *Herdr
	handle map[string]any
	master *os.File
	shell  int
	edits  bool // whether the shell has a line editor, which leaves line mode at each prompt

	mu      sync.Mutex
	screen  string                 // what the pane shows
	before  func(method, s string) // runs as a write reaches herdr, before the terminal has it
	reading func()                 // runs as the screen is read
	wrote   []string               // what herdr was given to write, a named key as "<key>"
	other   int                    // another shell pid to answer, 0 for the pane's own
}

var typedPanes atomic.Int32

const ownInput = "────────────────────────────────────\n❯ \n────────────────────────────────────\n"

func newTypedPane(t *testing.T, shell ...string) *typedPane {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	mustT(t, err)
	name, err := ptyName(int(master.Fd()))
	mustT(t, err)
	tty, err := os.OpenFile(name, os.O_RDWR|syscall.O_NOCTTY, 0)
	mustT(t, err)
	defer tty.Close()
	p := &typedPane{t: t, dir: t.TempDir(), master: master, screen: ownInput, edits: filepath.Base(shell[0]) != "dash"}
	cmd := exec.Command(shell[0], shell[1:]...)
	cmd.Dir = p.dir
	cmd.Env = []string{"HOME=" + p.dir, "TERM=xterm-256color", "PATH=/usr/bin:/bin", "PS1=$ "}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	mustT(t, cmd.Start())
	p.shell = cmd.Process.Pid
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		master.Close()
		_ = cmd.Wait()
	})
	go func() { // a terminal nobody reads stops its programs
		for b := make([]byte, 4096); ; {
			if _, err := master.Read(b); err != nil {
				return
			}
		}
	}()
	// A session's pane is known by its herdr session, and that by its socket.
	session := fmt.Sprintf("t%d", typedPanes.Add(1))
	p.h = &Herdr{Socket: SessionSocket(session)}
	mustT(t, os.MkdirAll(filepath.Dir(p.h.Socket), 0o700))
	mustT(t, os.Symlink(fakeHerdrAPIWith(t, filepath.Join(p.dir, "calls"), p.answer), p.h.Socket))
	st, err := peer.Describe(p.shell)
	mustT(t, err)
	p.handle = map[string]any{"pane": "p1", harnessKind: "claude", "shell_pid": p.shell, "shell_start": st.Start, "shell_tty": st.TTY,
		store.HandleHerdrSession: session}
	return p
}

func (p *typedPane) front() int {
	pgid, _ := unix.IoctlGetInt(int(p.master.Fd()), unix.TIOCGPGRP)
	return pgid
}

func (p *typedPane) answer(method string, params json.RawMessage) (result, errJSON string) {
	var q struct {
		Text string
		Keys []string
	}
	_ = json.Unmarshal(params, &q)
	p.mu.Lock()
	defer p.mu.Unlock()
	switch method {
	case "pane.process_info":
		shell := p.shell
		if p.other != 0 {
			shell = p.other
		}
		return fmt.Sprintf(`{"process_info":{"shell_pid":%d,"foreground_process_group_id":%d}}`, shell, p.front()), ""
	case "pane.read":
		if p.reading != nil {
			p.reading()
		}
		b, _ := json.Marshal(map[string]any{"read": map[string]any{"text": p.screen}})
		return string(b), ""
	case "agent.send_keys":
		q.Text = "<" + strings.Join(q.Keys, " ") + ">"
	}
	if before := p.before; before != nil {
		p.mu.Unlock() // it may wait for another call
		before(method, q.Text)
		p.mu.Lock()
	}
	p.wrote = append(p.wrote, q.Text)
	if method == "pane.send_text" {
		_, _ = p.master.WriteString(q.Text)
	}
	return "", ""
}

func (p *typedPane) write(s string) {
	p.t.Helper()
	_, err := p.master.WriteString(s)
	mustT(p.t, err)
}

// ran is the shell's word that it has read all that was typed: its line is
// emptied and a command run on it. A shell takes the foreground before it
// leaves line mode for its prompt, so the probe waits for that prompt both
// before it types and after the shell runs the mark.
func (p *typedPane) ran() {
	p.t.Helper()
	waitPrompt := func() {
		p.until("the shell's prompt", func() bool {
			set, err := unix.IoctlGetTermios(int(p.master.Fd()), ttySettings)
			return err == nil && set.Lflag&unix.ICANON == 0
		})
	}
	if p.edits {
		waitPrompt()
	}
	mark := filepath.Join(p.dir, "mark")
	p.write("\x15: >" + mark + "\r")
	p.until("the shell to read on", func() bool { _, err := os.Stat(mark); return err == nil })
	mustT(p.t, os.Remove(mark))
	if p.edits {
		waitPrompt()
	}
}

func (p *typedPane) until(what string, done func() bool) {
	p.t.Helper()
	for by := time.Now().Add(testload.Scale(10 * time.Second)); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(by) {
			p.t.Fatalf("waited in vain for %s", what)
		}
	}
}

// hit is a file a command typed into the shell would make, and whether it did.
func (p *typedPane) hit() (command string, made func() bool) {
	path := filepath.Join(p.dir, "hit")
	return "x$(: >" + path + ")", func() bool { return os.Remove(path) == nil }
}

// typeShellArgs are the shells typeShells names, as they come.
func typeShellArgs(t *testing.T) map[string][]string {
	found := map[string][]string{}
	for name, args := range map[string][]string{"bash": {"--norc", "--noprofile"}, "zsh": {"-f"}, "dash": nil} {
		if path, err := exec.LookPath(name); err == nil {
			found[name] = append([]string{path}, args...)
		} else {
			t.Logf("no %s here", name)
		}
	}
	return found
}

// typedKeyNames is every key that has a CSI u form.
func typedKeyNames() (names []string) {
	for _, mods := range []string{"", "shift+", "alt+", "alt+shift+", "ctrl+", "ctrl+shift+", "ctrl+alt+", "ctrl+alt+shift+"} {
		for _, base := range []string{"enter", "tab", "esc", "space", "backspace"} {
			names = append(names, mods+base)
		}
		for c := '!'; c < 127; c++ {
			names = append(names, mods+string(c))
		}
	}
	return names
}

// A shell that is typed a line and then any key Type sends as CSI u, with every
// check passed over, runs nothing of the line. The usual Enter, and zsh's Tab,
// run it, so the test can fail.
func TestShellsRunNothing(t *testing.T) {
	t.Parallel()
	for name, args := range typeShellArgs(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newTypedPane(t, args...)
			p.ran()
			command, made := p.hit()
			tried := 0
			for _, key := range typedKeyNames() {
				s, ok := keySend(key)
				if !ok || !strings.HasSuffix(s.bytes, "u") {
					continue
				}
				tried++
				p.write(command + s.bytes)
				p.ran()
				if made() {
					t.Errorf("%s after a line ran it in %s", key, name)
				}
			}
			if tried < 200 {
				t.Errorf("tried %d keys, want every one with a CSI u form", tried)
			}
			usual := []string{"\r"}
			if name == "zsh" {
				usual = append(usual, "\t")
			}
			for _, key := range usual {
				p.write(command + key)
				p.ran()
				if !made() {
					t.Errorf("the usual %q ran nothing in %s, so this test sees nothing", key, name)
				}
			}
		})
	}
}

// No key goes to a pane in a form a shell runs a line on: Enter, Tab, Esc and a
// key with Ctrl or Alt are CSI u, and herdr is asked by name for no such key.
func TestKeySend(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]typedSend{
		"enter": {bytes: "\x1b[13u"}, "tab": {bytes: "\x1b[9u"}, "esc": {bytes: "\x1b[27u"}, "shift+enter": {bytes: "\x1b[13;2u"},
		"ctrl+c": {bytes: "\x1b[99;5u"}, "alt+b": {bytes: "\x1b[98;3u"}, "ctrl+alt+shift+a": {bytes: "\x1b[97;8u"}, "alt+backspace": {bytes: "\x1b[127;3u"},
		"ctrl+space": {bytes: "\x1b[32;5u"}, "home": {bytes: "\x1b[H"}, "pagedown": {bytes: "\x1b[6~"},
		"shift+tab": {key: "shift+tab"}, "backspace": {key: "backspace"}, "up": {key: "up"}, "f12": {key: "f12"},
	} {
		if got, ok := keySend(name); !ok || got != want {
			t.Errorf("keySend(%q) = %+v, %v; want %+v", name, got, ok, want)
		}
	}
	for _, name := range []string{"", "a", "shift+a", "ctrl+C", "ctrl+", "ctrl+é", "ctrl+up", "return", "Enter", "f13", "space", "ctrl+enter\n", "alt+ctrl+a"} {
		if got, ok := keySend(name); ok {
			t.Errorf("keySend(%q) = %+v; want none", name, got)
		}
	}
	for _, name := range typedKeyNames() {
		s, ok := keySend(name)
		strong := strings.Contains(name, "ctrl+") || strings.Contains(name, "alt+") || strings.HasSuffix(name, "enter") || strings.HasSuffix(name, "esc") || name == "tab"
		if ok && strong && (s.key != "" || !strings.HasPrefix(s.bytes, "\x1b[") || !strings.HasSuffix(s.bytes, "u")) {
			t.Errorf("keySend(%q) = %+v; want CSI u", name, s)
		}
	}
}

// typeStandIn is the program a pane's shell runs in these tests: the test binary
// started again (TestMain). It reads keys as a harness does, with its terminal
// in raw mode, and logs them. SIGUSR1 has it put line mode back and read no
// more, as a program that winds down does, SIGUSR2 read no more or on again in
// raw mode, and SIGTERM ends it.
func typeStandIn(log string) {
	f, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(1)
	}
	old, err := unix.IoctlGetTermios(0, ttySettings)
	if err != nil {
		os.Exit(1)
	}
	raw := *old
	raw.Lflag &^= unix.ICANON | unix.ECHO | unix.ISIG | unix.IEXTEN
	raw.Iflag &^= unix.ICRNL | unix.IXON
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 0, 0
	_ = unix.IoctlSetTermios(0, ttySet, &raw)
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGTERM)
	fmt.Fprintln(f, "READY", os.Getpid())
	for b, reads := make([]byte, 4096), true; ; {
		select {
		case s := <-sigs:
			if s == syscall.SIGUSR2 {
				reads = !reads
				fmt.Fprintln(f, "READS", reads)
				continue
			}
			_ = unix.IoctlSetTermios(0, ttySet, old)
			if s == syscall.SIGTERM {
				os.Exit(0)
			}
			reads = false
			fmt.Fprintln(f, "COOKED")
		case <-time.After(time.Millisecond):
			if !reads {
				continue
			}
			if n, _ := unix.Read(0, b); n > 0 {
				fmt.Fprintf(f, "READ %q\n", b[:n])
			}
		}
	}
}

// program starts the stand-in from the pane's shell, and answers its pid, what
// it has logged and the program's name as the screen's stream would say it.
func (p *typedPane) program() (pid int, log func() string, name string) {
	p.t.Helper()
	path := filepath.Join(p.t.TempDir(), "log")
	log = func() string { b, _ := os.ReadFile(path); return string(b) }
	// On a dumb terminal a package the test binary has asks it no colours, which
	// it would wait 5 seconds for.
	p.write("TERM=dumb YARDR_TYPE_STANDIN=" + path + " " + os.Args[0] + "\r")
	p.until("the program", func() bool { return strings.HasPrefix(log(), "READY") && strings.HasSuffix(log(), "\n") })
	_, err := fmt.Sscanf(log(), "READY %d", &pid)
	mustT(p.t, err)
	name, err = p.h.Program(context.Background(), p.handle)
	mustT(p.t, err)
	return pid, log, name
}

func bashPane(t *testing.T) *typedPane { return newTypedPane(t, "/bin/bash", "--norc", "--noprofile") }

func typing(program string, keys ...store.TypedKey) store.Typing {
	return store.Typing{Kind: "key", Unlocked: true, Program: program, Keys: keys}
}

func text(s string) store.TypedKey { return store.TypedKey{Text: s} }
func key(s string) store.TypedKey  { return store.TypedKey{Key: s} }

func (p *typedPane) typed(t store.Typing) error {
	return p.h.Type(context.Background(), p.handle, t, func() error { return nil })
}

func refusedAs(err error) string {
	if r, ok := errors.AsType[*store.SessionTyped](err); ok {
		return r.Refused
	}
	return fmt.Sprint(err)
}

// The program ends by force after the yard's checks and before the terminal has
// the Enter: once with the text read, and once in line mode with the text
// unread. The shell runs nothing of the line either way. A program that has
// ended, or that another has replaced, is refused as ended though its terminal
// is in line mode too.
func TestTypeWhenTheProgramEnds(t *testing.T) {
	t.Parallel()
	t.Run("text read", func(t *testing.T) {
		t.Parallel()
		p := bashPane(t)
		pid, log, name := p.program()
		command, made := p.hit()
		p.before = func(_, s string) {
			if s == "\x1b[13u" { // the checks before the Enter have passed
				_ = syscall.Kill(pid, syscall.SIGTERM)
				p.until("the shell in front", func() bool { return p.front() == p.shell })
			}
		}
		if err := p.typed(typing(name, text(command), key("enter"), text(command), key("enter"))); refusedAs(err) != "program_ended" {
			t.Errorf("Type = %v; want program_ended for what came after the end", err)
		}
		if !strings.Contains(log(), "READ") || len(p.wrote) != 2 {
			t.Errorf("wrote %q, the program read %q; want the text read and the Enter let through", p.wrote, log())
		}
		p.ran()
		if made() {
			t.Error("the shell ran a line")
		}
	})
	t.Run("line mode, text unread", func(t *testing.T) {
		t.Parallel()
		p := bashPane(t)
		pid, log, name := p.program()
		command, made := p.hit()
		p.before = func(string, string) { // the checks before the text have passed
			_ = syscall.Kill(pid, syscall.SIGUSR1)
			p.until("line mode", func() bool { return strings.Contains(log(), "COOKED") })
		}
		if err := p.typed(typing(name, text(command), key("enter"))); refusedAs(err) != "not_reading" || len(p.wrote) != 1 {
			t.Errorf("Type = %v, wrote %q; want the Enter refused in line mode", err, p.wrote)
		}
		p.before = nil
		if err := p.typed(typing("1.2", key("enter"))); refusedAs(err) != "program_ended" || len(p.wrote) != 1 {
			t.Errorf("another program than the one named: Type = %v, wrote %q; want program_ended", err, p.wrote)
		}
		_ = syscall.Kill(pid, syscall.SIGTERM)
		p.until("the shell in front", func() bool { return p.front() == p.shell })
		p.write("\x1b[13u") // and had the look come too early, the Enter would do nothing
		p.ran()
		if made() {
			t.Error("the shell ran a line")
		}
	})
	// A shell that edits lines is in front a moment before it leaves line mode
	// for its prompt. dash never leaves it, so its pane holds that moment.
	t.Run("ended, in line mode", func(t *testing.T) {
		t.Parallel()
		dash := typeShellArgs(t)["dash"]
		if dash == nil {
			t.Skip("no dash here")
		}
		p := newTypedPane(t, dash...)
		pid, _, name := p.program()
		reads := 0
		p.reading = func() {
			if reads++; reads == 2 { // the checks are made twice, for the hold
				_ = syscall.Kill(pid, syscall.SIGTERM)
				p.until("the shell in front", func() bool { return p.front() == p.shell })
			}
		}
		// The first call finds line mode at its last look, ahead of the text, and
		// the second, with the program gone before it began, at its first.
		for _, look := range []string{"the last look", "the first look"} {
			if err := p.typed(typing(name, text("a"))); refusedAs(err) != "program_ended" || len(p.wrote) != 0 {
				t.Errorf("line mode at %s: Type = %v, wrote %q; want program_ended and nothing", look, err, p.wrote)
			}
		}
	})
}

// What Type sends reaches the program in order, and each check that fails drops
// the rest: the refusal has its word, and nothing more was written.
func TestTypeChecks(t *testing.T) {
	t.Parallel()
	p := bashPane(t)
	pid, log, name := p.program()
	question := func(command string, at int) string {
		rows := []string{strings.Repeat("─", 40), " Bash command", "", "   " + command, "", " Do you want to proceed?", "   1. Yes", "   2. No", "", " Esc to cancel"}
		rows[5+at] = " ❯ " + strings.TrimSpace(rows[5+at])
		return "⏺ blinks\n" + strings.Join(rows, "\n")
	}
	marks := func(screen string) (out []string) {
		for _, r := range strings.Split(screen, "\n") {
			out = append(out, RowMark(r))
		}
		return out
	}
	asks := question("make", 1)
	// Claude Code draws a question so, with no cursor, over the box of its input
	// while a message waits there.
	over := func(command string) string {
		return strings.Replace(strings.TrimSuffix(question(command, 1), " Esc to cancel"), "❯ 1.", "  1.", 1) + "\n" + ownInput
	}
	// None without numbers has been seen there: it is the recorded screen with the
	// numbers taken off.
	recorded, err := os.ReadFile(filepath.Join("testdata", "type", "claude-queued.ansi"))
	mustT(t, err)
	numbers := regexp.MustCompile(`([ ❯]) ?\d\. `)
	bare := numbers.ReplaceAllString(ansi.Strip(string(recorded)), "$1 ")
	if strings.Contains(bare, "1. Yes") || !strings.Contains(bare, "Yes, and switch") {
		t.Fatalf("the recorded question has its numbers still, or no answers:\n%s", bare)
	}
	clipped := strings.Split(bare, "\n")
	for i, row := range clipped {
		if questionRule(row) {
			clipped = append(clipped[:i], clipped[i+1:]...)
			break
		}
	}
	clippedScreen := strings.Join(clipped, "\n")
	ruled := strings.Replace(over("make"), "   2. No", strings.Repeat("─", 40)+"\n   2. No", 1)
	copilot := func(name string) string {
		b, err := os.ReadFile(filepath.Join("testdata", "type", "copilot-"+name+".ansi"))
		mustT(t, err)
		return ansi.Strip(string(b))
	}
	// Copilot counts the seconds over its question.
	const asking = "○ Asking user Which colour should it be?"
	seconds := func(n string) string {
		s := strings.Replace(copilot("ask"), asking, asking+" · "+n, 1)
		if !strings.Contains(s, n) {
			t.Fatalf("no %q on the recorded screen:\n%s", asking, s)
		}
		return s
	}
	listed := strings.Replace(copilot("permission"), " Step 1 of", " 1. Step 1 of", 1)
	start, _, _ := strings.Cut(copilot("trust"), " ! Model") // the box Copilot starts with
	unframed := start + " 1. Paint\n" + strings.Repeat("─", 40) + "\n Which colour?\n ❯ red\n   blue\n"
	for _, c := range []struct {
		name, screen string
		kind         string // "" for claude
		keys         []store.TypedKey
		rows         []string
		program      string
		want         string // the refusal's word, "" for none
		wrote        []string
		holds        int
	}{
		{name: "a sentence at the input", keys: []store.TypedKey{text("please stop"), key("enter")}, wrote: []string{"please stop", "\x1b[13u"}, holds: 1},
		{name: "keys herdr has a name for, and one it has not", keys: []store.TypedKey{key("up"), key("home")}, wrote: []string{"<up>", "\x1b[H"}, holds: 1},
		{name: "another program", keys: []store.TypedKey{text("a")}, program: "1.2", want: "program_ended"},
		{name: "escape at the input", keys: []store.TypedKey{key("esc")}, wrote: []string{"\x1b[27u"}, holds: 1},
		{name: "a question as shown", screen: asks, rows: marks(asks), keys: []store.TypedKey{key("enter")}, wrote: []string{"\x1b[13u"}},
		{name: "text at a question as shown", screen: asks, rows: marks(asks), keys: []store.TypedKey{text("1")}, wrote: []string{"1"}},
		{name: "the cursor moved since", screen: question("make", 2), rows: marks(asks), keys: []store.TypedKey{key("enter")}, wrote: []string{"\x1b[13u"}},
		{name: "a bullet blinked above it", screen: strings.Replace(asks, "⏺", " ", 1), rows: marks(asks), keys: []store.TypedKey{key("enter")}, wrote: []string{"\x1b[13u"}},
		{name: "another question", screen: question("rm -rf build", 1), rows: marks(asks), keys: []store.TypedKey{key("enter")}, want: "question_changed"},
		{name: "a question the window did not show", screen: asks, rows: marks(ownInput), keys: []store.TypedKey{key("enter")}, want: "question_changed"},
		{name: "a question and no rows", screen: asks, keys: []store.TypedKey{key("enter")}, want: "question_changed"},
		{name: "a question over the input as shown", screen: over("make"), rows: marks(over("make")), keys: []store.TypedKey{key("enter")}, wrote: []string{"\x1b[13u"}, holds: 1},
		{name: "another question over the input", screen: over("rm -rf build"), rows: marks(over("make")), keys: []store.TypedKey{key("enter")}, want: "question_changed"},
		{name: "a question over the input the window did not show", screen: over("make"), rows: marks(ownInput), keys: []store.TypedKey{key("enter")}, want: "question_changed"},
		{name: "a question without numbers over the input as shown", screen: bare, rows: marks(bare), keys: []store.TypedKey{key("enter")}, wrote: []string{"\x1b[13u"}, holds: 1},
		{name: "another question without numbers over the input", screen: strings.ReplaceAll(bare, "touch trial", "rm -rf trial"), rows: marks(bare), keys: []store.TypedKey{key("enter")}, want: "question_changed"},
		{name: "a question without numbers over the input the window did not show", screen: bare, rows: marks(ownInput), keys: []store.TypedKey{key("enter")}, want: "question_changed"},
		{name: "a question over the input with its top off screen", screen: strings.Replace(clippedScreen, "touch trial-88000", "rm trial-88000", 1), rows: marks(clippedScreen), keys: []store.TypedKey{key("enter")}, want: "question_changed"},
		{name: "another question over the input, with a rule between its answers", screen: strings.Replace(ruled, "make", "rm -rf build", 1), rows: marks(ruled), keys: []store.TypedKey{key("enter")}, want: "question_changed"},
		{name: "a list an agent wrote over its input", screen: "⏺ To do:\n  1. Paint\n  2. Dry\n\n" + ownInput, keys: []store.TypedKey{key("enter")}, wrote: []string{"\x1b[13u"}, holds: 1},
		{name: "Copilot's question, seconds later", kind: "copilot", screen: seconds("7s"), rows: marks(seconds("5s")), keys: []store.TypedKey{key("enter")}, wrote: []string{"\x1b[13u"}},
		{name: "Copilot's question, its cursor moved since", kind: "copilot", screen: copilot("ask-down"), rows: marks(copilot("ask")), keys: []store.TypedKey{key("enter")}, wrote: []string{"\x1b[13u"}},
		{name: "another question of Copilot's", kind: "copilot", screen: strings.ReplaceAll(copilot("ask"), "Which colour", "Which wall"), rows: marks(copilot("ask")), keys: []store.TypedKey{key("enter")}, want: "question_changed"},
		{name: "another command of Copilot's, under a list it wrote", kind: "copilot", screen: strings.Replace(listed, "touch made", "rm -rf made", 1), rows: marks(listed), keys: []store.TypedKey{key("enter")}, want: "question_changed"},
		{name: "another command of Copilot's, with a cursor's mark in it", kind: "copilot", screen: strings.Replace(copilot("permission"), "touch made", "❯ rm -r made", 1), rows: marks(copilot("permission")), keys: []store.TypedKey{key("enter")}, want: "question_changed"},
		{name: "a question of Copilot's in no frame, under the box it starts with and a list it wrote", kind: "copilot", screen: strings.Replace(unframed, "colour", "wall", 1), rows: marks(unframed), keys: []store.TypedKey{key("enter")}, want: "question_changed"},
		{name: "two lines", keys: []store.TypedKey{text("one\ntwo")}, want: "line_break"},
		{name: "an escape in text", keys: []store.TypedKey{text("a"), text("\x1b[A")}, want: "line_break"},
	} {
		p.mu.Lock()
		p.wrote, p.screen = nil, c.screen
		if c.screen == "" {
			p.screen = ownInput
		}
		p.mu.Unlock()
		p.handle[harnessKind] = cmp.Or(c.kind, "claude")
		in := typing(name, c.keys...)
		in.Rows = c.rows
		if c.program != "" {
			in.Program = c.program
		}
		holds := 0
		err := p.h.Type(context.Background(), p.handle, in, func() error { holds++; return nil })
		if got := refusedAs(err); err != nil && got != c.want || err == nil && c.want != "" {
			t.Errorf("%s: Type = %v; want %q", c.name, err, c.want)
		}
		if fmt.Sprintf("%q", p.wrote) != fmt.Sprintf("%q", c.wrote) || holds != c.holds {
			t.Errorf("%s: wrote %q and held %d times; want %q and %d", c.name, p.wrote, holds, c.wrote, c.holds)
		}
	}
	p.until("the program to read it all", func() bool { return strings.Contains(log(), `\x1b[27u`) })
	api, session := typedYard(t, p)
	if got, err := api.TypeSession(context.Background(), session, typing(name, text("one\ntwo"))); err != nil || got.Refused != "line_break" {
		t.Errorf("TypeSession with a line break = %+v, %v; want a line_break refusal", got, err)
	}

	// A crew member's own input takes a text and its Enter as any other pane does.
	p.mu.Lock()
	p.screen = ownInput
	p.mu.Unlock()
	_, err = api.PutCrew(context.Background(), store.CrewMember{Name: "yardmaster", Runner: "herdr"}, "me")
	mustT(t, err)
	mustT(t, api.CrewStartedFor(context.Background(), "yardmaster", "", maps.Clone(p.handle)))
	if got, err := api.TypeSession(context.Background(), "yardmaster", typing(name, text("good morning"), key("enter"))); err != nil || got.Refused != "" {
		t.Errorf("TypeSession at a crew member's input = %+v, %v; want it typed", got, err)
	}
	p.until("the crew member's program to read both", func() bool { return strings.HasSuffix(readBy(log()), "good morning\x1b[13u") })

	// A window that says no unlock, a call past its bounds, a key of no name.
	for want, in := range map[string]store.Typing{
		"unlock":        {Program: name, Keys: []store.TypedKey{text("a")}},
		"1 to 100":      typing(name, make([]store.TypedKey, 101)...),
		"bytes of text": typing(name, text(strings.Repeat("a", maxTypedText)), text("a")),
		"either text":   typing(name, store.TypedKey{Text: "a", Key: "up"}),
		"no such key":   typing(name, key("hunter2")),
	} {
		if err := p.typed(in); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("Type = %v; want a refusal saying %q", err, want)
		}
	}

	// A program that reads nothing, a reused pane, another shell, another kind.
	p.mu.Lock()
	p.wrote, p.screen = nil, ownInput
	p.mu.Unlock()
	dev, _ := runner.UintOf(p.handle["shell_tty"])
	tty, err := openTTY(dev)
	mustT(t, err)
	defer tty.close()
	mustT(t, tty.readUp(context.Background()))
	mustT(t, syscall.Kill(pid, syscall.SIGUSR2))
	p.until("the program to stop reading", func() bool { return strings.Contains(log(), "READS false") })
	// The text comes after the first look, as herdr's does and Linux's count.
	p.mu.Lock()
	reads := 0
	p.reading = func() {
		if reads++; reads != 2 { // the checks are made twice, for the hold
			return
		}
		_, _ = p.master.WriteString("a")
		for by := time.Now().Add(testload.Scale(10 * time.Second)); time.Now().Before(by); time.Sleep(time.Millisecond) {
			if n, err := tty.unread(); err != nil || n > 0 {
				return
			}
		}
	}
	p.mu.Unlock()
	if err := p.typed(typing(name, text("b"))); refusedAs(err) != "not_reading" || len(p.wrote) != 0 {
		t.Errorf("a program that reads nothing: Type = %v, wrote %q; want not_reading and nothing", err, p.wrote)
	}
	mustT(t, syscall.Kill(pid, syscall.SIGUSR2))
	p.mu.Lock()
	p.wrote, p.other = nil, os.Getpid()
	p.mu.Unlock()
	if err := p.typed(typing(name, text("a"))); refusedAs(err) != "program_ended" {
		t.Errorf("a reused pane: Type = %v", err)
	}
	st, err := peer.Describe(os.Getpid())
	mustT(t, err)
	p.handle["shell_pid"], p.handle["shell_start"] = os.Getpid(), st.Start
	if err := p.typed(typing(name, text("a"))); err == nil || !strings.Contains(err.Error(), "whose shell is not bash") {
		t.Errorf("another shell: Type = %v", err)
	}
	p.handle[harnessKind] = "pi"
	if err := p.typed(typing(name, text("a"))); err == nil || !strings.Contains(err.Error(), "CSI u") {
		t.Errorf("a harness that is not known to read CSI u: Type = %v", err)
	}
	if len(p.wrote) != 0 {
		t.Errorf("wrote %q past a refusal", p.wrote)
	}
}

// typedYard is a yard whose session paint runs in the pane p, with p's herdr to
// type with, and the session's id.
func typedYard(t *testing.T, p *typedPane) (st *store.Store, session string) {
	t.Helper()
	ctx := context.Background()
	api, st := storetest.NewOwned(t)
	mustT(t, api.PutGroup(ctx, store.Group{Name: "builders", Runner: "herdr", Limit: 4}, "me"))
	b, err := api.CreateBead(ctx, store.NewBead{Title: "Paint the shed"}, "me")
	mustT(t, err)
	sess, err := api.Claim(ctx, b.ID, "builders", "new", "me")
	mustT(t, err)
	handle := maps.Clone(p.handle)
	handle["agent"] = "paint"
	mustT(t, api.MarkRunning(ctx, sess.ID, handle))
	st.SetTypist(p.h)
	return st, sess.ID
}

// readBy is what the program has read, by its log, put together.
func readBy(log string) string {
	var read strings.Builder
	for line := range strings.Lines(log) {
		if q, ok := strings.CutPrefix(strings.TrimSpace(line), "READ "); ok {
			s, _ := strconv.Unquote(q)
			read.WriteString(s)
		}
	}
	return read.String()
}

// Two clients send a line and its Enter to one pane at the same moment, one by
// the session's id and one by the agent's name: the program reads each line
// with its own Enter right behind it. The same two calls without the store's
// turn at the pane reach the program mixed.
func TestTwoClientsTypeOneAfterTheOther(t *testing.T) {
	t.Parallel()
	const one, two, enter = "first line", "second line", "\x1b[13u"
	both := func(p *typedPane, name string, send func(client int, t store.Typing) error) {
		var wg sync.WaitGroup
		for i, line := range []string{one, two} {
			wg.Go(func() {
				if err := send(i, typing(name, text(line), key("enter"))); err != nil {
					t.Errorf("client %d: %v", i, err)
				}
			})
		}
		wg.Wait()
	}
	t.Run("in turn", func(t *testing.T) {
		t.Parallel()
		p := bashPane(t)
		_, log, name := p.program()
		st, id := typedYard(t, p)
		for range 20 {
			seen := len(readBy(log()))
			both(p, name, func(i int, typing store.Typing) error {
				got, err := st.TypeSession(context.Background(), []string{id, "paint"}[i], typing)
				if err == nil && got.Refused != "" {
					err = got
				}
				return err
			})
			p.until("both lines", func() bool { return len(readBy(log())) == seen+len(one+two+enter+enter) })
			if got := readBy(log())[seen:]; got != one+enter+two+enter && got != two+enter+one+enter {
				t.Fatalf("the program read %q, want each line with its own Enter behind it", got)
			}
		}
	})
	t.Run("without the turn", func(t *testing.T) {
		t.Parallel()
		p := bashPane(t)
		_, log, name := p.program()
		var lines sync.WaitGroup
		lines.Add(2)
		p.before = func(_, s string) {
			if s != enter { // neither line goes in before the other is ready to
				lines.Done()
				lines.Wait()
			}
		}
		both(p, name, func(_ int, typing store.Typing) error { return p.typed(typing) })
		p.until("both lines", func() bool { return len(readBy(log())) == len(one+two+enter+enter) })
		if got := readBy(log()); got != one+two+enter+enter && got != two+one+enter+enter {
			t.Errorf("without the turn the program read %q, want the lines mixed: this test sees nothing", got)
		}
	})
}

// A call whose caller has gone while it waited for its turn types nothing, and
// has left its event.
func TestACallerGoneWhileItWaitsTypesNothing(t *testing.T) {
	t.Parallel()
	p := bashPane(t)
	_, log, name := p.program()
	st, id := typedYard(t, p)
	sends := func() (n int) {
		events, err := st.Events(context.Background(), "", 0)
		mustT(t, err)
		for _, e := range events {
			if e.Kind == "pane_send" {
				n++
			}
		}
		return n
	}
	going, goOn := make(chan struct{}), make(chan struct{})
	p.before = func(_, s string) {
		if s == "first" {
			close(going)
			<-goOn
		}
	}
	first, second := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := st.TypeSession(context.Background(), id, typing(name, text("first"), key("enter")))
		first <- err
	}()
	<-going
	ctx, gone := context.WithCancel(context.Background())
	go func() {
		_, err := st.TypeSession(ctx, "paint", typing(name, text("second"), key("enter")))
		second <- err
	}()
	p.until("the second call's event", func() bool { return sends() == 2 })
	gone()
	close(goOn)
	if err := <-first; err != nil {
		t.Error(err)
	}
	if err := <-second; !errors.Is(err, context.Canceled) {
		t.Errorf("the call whose caller had gone answers %v", err)
	}
	p.until("the first line", func() bool { return readBy(log()) == "first\x1b[13u" })
	if len(p.wrote) != 2 {
		t.Errorf("wrote %q, want the first call's two things alone", p.wrote)
	}
	// The second call left word of it, though nobody waits for its answer.
	events, err := st.Events(context.Background(), "", 0)
	mustT(t, err)
	var refused []any
	for _, e := range events {
		if e.Kind == "pane_refused" {
			refused = append(refused, e.Data["refused"])
		}
	}
	if !slices.Equal(refused, []any{"failed"}) {
		t.Errorf("pane_refused says %v, want the one call that was gone: [failed]", refused)
	}
}

// Screens recorded from the harnesses are told apart: at the agent's own input
// nothing is compared, and at a question the rows from the line above it to its
// last answer are, the cursor's own left out.
func TestQuestionOfRecordedScreens(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		screen      string
		own         bool
		first, last string // of the rows held to the window's, without the cursor's mark
		cursor      string
	}{
		{"claude-idle", true, "", "", ""},
		{"claude-typed", true, "", "", ""},
		{"claude-trust", false, "$ claude", "enter to confirm", "No, exit"},
		{"claude-permission", false, "Bash command", "4. No", "1. Yes"},
		{"claude-permission-down", false, "Bash command", "4. No", "2. Yes"},
		// The input has the keys still, under a question it hands them to next.
		{"claude-queued", true, "Bash command", "You can answer in a moment", "Press up to edit queued messages"},
		{"claude-model", false, "Select model", "5. Haiku", "4. Sonnet"},
		{"codex-idle", true, "", "", ""},
		{"codex-typed", true, "", "", ""},
		{"codex-permission", false, "", "3. No", "1. Yes, proceed (y)"},
		{"codex-permission-down", false, "", "3. No", "2. Yes"},
		{"copilot-idle", true, "", "", ""},
		{"copilot-typed", true, "", "", ""},
		{"copilot-wrapped", true, "", "", ""},
		{"copilot-trust", false, "Confirm folder trust", "3. No (Esc)", "1. Yes"},
		{"copilot-permission", false, "wait for a while", "3. No, and tell", "1. Yes"},
		{"copilot-permission-down", false, "wait for a while", "3. No, and tell", "2. Yes, and don't"},
		{"copilot-ask", false, "Copilot needs information.", "Other (type your answer)", "red"},
		{"copilot-ask-down", false, "Copilot needs information.", "Other (type your answer)", "blue"},
		{"copilot-words", false, "Copilot needs information.", "Name", ""},
		{"copilot-words-typed", false, "Copilot needs information.", "a name", "a name"},
		// The answer to "Other" is typed in an input of its own, under the question.
		{"copilot-other-typed", true, "Copilot needs information.", "↑/↓ select", "green"},
		// With a client that has colours attached, its input is a rail.
		{"copilot-rail-idle", true, "", "", ""},
		{"copilot-rail-typed", true, "", "", ""},
		{"copilot-rail-other-typed", true, "Copilot needs information.", "↑/↓ select", "green"},
	} {
		b, err := os.ReadFile(filepath.Join("testdata", "type", c.screen+".ansi"))
		mustT(t, err)
		kind, _, _ := strings.Cut(c.screen, "-")
		q := questionOf(string(b), kind)
		var held []string
		for i := q.from; i < q.to; i++ {
			if s := strings.TrimLeft(strings.TrimSpace(q.rows[i]), "│❯› "); strings.Trim(s, "─▔╭╮╰╯│ ") != "" {
				held = append(held, s)
			}
		}
		if q.own != c.own {
			t.Errorf("%s: the agent's own input is there: %v, want %v", c.screen, q.own, c.own)
		}
		if c.own && c.first == "" {
			if len(held) > 0 {
				t.Errorf("%s: held to the window's are %q, want none", c.screen, held)
			}
			continue
		}
		if len(held) == 0 || !strings.HasPrefix(held[0], c.first) || !strings.HasPrefix(held[len(held)-1], c.last) {
			t.Errorf("%s: held to the window's are %q, want them from %q to %q", c.screen, held, c.first, c.last)
		}
		if q.cursor < 0 || !strings.ContainsAny(q.rows[q.cursor], "❯›┃") || !strings.HasPrefix(strings.TrimLeft(q.rows[q.cursor], "│┃❯› \u00a0"), c.cursor) {
			t.Errorf("%s: the cursor is on row %d, want %q", c.screen, q.cursor, c.cursor)
		}
	}
	// An answer with the cursor on it and a rule under the list is no input.
	list := strings.Repeat("─", 40) + "\n Which one?\n\n   1. Red\n❯ 2. Blue\n" + strings.Repeat("─", 40) + "\n"
	if q := questionOf(list, "claude"); q.own || q.to != 5 {
		t.Errorf("a list with a rule under it: own %v, held rows %d to %d of %q", q.own, q.from, q.to, q.rows)
	}
}

// The rows with their marks that a client holds its own to are what RowMark
// says of them.
func TestRowMarks(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("testdata", "type", "rows.json"))
	mustT(t, err)
	var rows []struct{ Row, Mark string }
	mustT(t, json.Unmarshal(b, &rows))
	marks := map[string]string{}
	for _, r := range rows {
		if got := RowMark(r.Row); got != r.Mark {
			t.Errorf("RowMark(%q) = %q, rows.json says %q", r.Row, got, r.Mark)
		}
		marks[r.Row] = r.Mark
	}
	for _, same := range [][2]string{{"❯ 1. Yes", "  1. Yes"}, {"› 1. Yes, proceed (y)   ", "  1. Yes, proceed (y)"}} {
		if m := marks[same[0]]; m == "" || m != marks[same[1]] {
			t.Errorf("rows.json has %q as %q and %q as %q, want one mark", same[0], m, same[1], marks[same[1]])
		}
	}
	if marks["  $ rm -rf /"] == marks["  $ rm -rf *"] {
		t.Error("two commands have one mark")
	}
}
