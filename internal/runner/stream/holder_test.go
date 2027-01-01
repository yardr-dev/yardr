package stream

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"yardr.dev/yardr/internal/testload"
)

// eventually waits until ok, as long as an idle machine never needs.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(testload.Scale(15 * time.Second)); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not in time: %s", what)
		}
	}
}

func waitStatus(t *testing.T, d Dir, what string, ok func(Status) bool) Status {
	t.Helper()
	var s Status
	eventually(t, what, func() bool {
		var err error
		s, err = d.Status()
		return err == nil && ok(s)
	})
	return s
}

// say sends the session a message, as its starter would.
func say(t *testing.T, d Dir, text string) {
	t.Helper()
	s := waitStatus(t, d, "a holder", func(Status) bool { return true })
	if err := d.Message(s.Holder, text); err != nil {
		t.Fatal(err)
	}
}

// me is the holder of a session that inProcess runs.
func me() Process { return processOf(os.Getpid()) }

func turned(s Status) bool { return s.Turn != nil && s.State == StateIdle }

// left is the process a command of the stand-in left in the background.
func left(t *testing.T, dir string) int {
	t.Helper()
	var pid int
	eventually(t, "a command left in the background", func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "left"))
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return pid > 0
	})
	if !testload.Running(pid) {
		t.Fatal("the command left in the background does not run")
	}
	return pid
}

func gone(t *testing.T, pids ...int) {
	t.Helper()
	for _, pid := range pids {
		eventually(t, fmt.Sprintf("process %d has ended", pid), func() bool { return !testload.Running(pid) })
	}
}

// endAfter ends the holder of d where a test fails on its way.
func endAfter(t *testing.T, d Dir) {
	t.Cleanup(func() {
		if s, err := d.Status(); err == nil && s.Holder.PID != os.Getpid() && s.Holder.Alive() {
			_ = syscall.Kill(s.Holder.PID, syscall.SIGKILL)
			gone(t, s.Holder.PID, s.Claude.PID)
		}
	})
}

func end(t *testing.T, d Dir) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testload.Scale(30*time.Second))
	defer cancel()
	s, err := d.Status()
	if err != nil {
		t.Fatal(err)
	}
	if err := d.End(ctx, s.Holder); err != nil {
		t.Fatal(err)
	}
}

// inProcess runs a holder in the test's own process and hands on what it
// hears. wait returns what run did.
func inProcess(t *testing.T, set func(*holder)) (d Dir, work string, saw chan Event, wait func() error) {
	t.Helper()
	d, err := DirOf(t.TempDir(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(d.commands(), 0o700); err != nil {
		t.Fatal(err)
	}
	work = t.TempDir()
	saw = make(chan Event, 1000)
	h := &holder{dir: d, argv: []string{self(), "standin", work}, env: noYard(os.Environ()), errs: t.Output(), yard: "true",
		firstWait: testload.Scale(firstWait), endWait: testload.Scale(endWait), dirWait: dirWait,
		tryEvery: 20 * time.Millisecond, tryFor: time.Minute, saw: func(e Event) { saw <- e }}
	h.status.Session = claudeSession
	if set != nil {
		set(h)
	}
	ran := make(chan error, 1)
	go func() { ran <- h.run() }()
	return d, work, saw, func() error {
		select {
		case err := <-ran:
			return err
		case <-time.After(testload.Scale(30 * time.Second)):
			t.Fatal("the holder has not ended")
			return nil
		}
	}
}

func TestHolderTurns(t *testing.T) {
	t.Parallel()
	d, work, saw, wait := inProcess(t, nil)
	// turn gives the text and the tools up to the end of a turn, and that end.
	turn := func(message string) (said string, end Turn) {
		t.Helper()
		for {
			select {
			case e := <-saw:
				switch e.Kind {
				case EventText:
					said += e.Text
				case EventTool:
					said += "[" + e.Text + "]"
				case EventTurnEnd:
					end := *e.Turn
					if !end.Failed && strings.HasPrefix(message, "talk ") && end.Text != said {
						t.Errorf("the turn's text is %.200q, want %.200q", end.Text, said)
					}
					end.Text = "" // it is in no file
					return said, end
				}
			case <-time.After(testload.Scale(15 * time.Second)):
				t.Fatal("no end of the turn")
			}
		}
	}
	good := Turn{Result: "success"}
	var background int
	for _, step := range []struct {
		message, said string
		stop          bool
		end           Turn
	}{
		{message: "talk Hello, <b>you</b>", said: "Hello, <b>you</b>", end: good},
		{message: "talk " + strings.Repeat("long ", 50_000), said: strings.Repeat("long ", 50_000), end: good},
		{message: "tool echo ran >ran", said: "[Bash]", end: good},
		{message: `tool printf 'walnut\n\033[31mred\n'`, said: "[Bash]", end: good},
		{message: "ask", said: "deny: " + cannotAsk, end: good},
		{message: "helper", said: "deny: " + helperCannotAsk, end: good},
		{message: "slow", said: "begun", stop: true, end: Turn{Result: "error_during_execution", Failed: true, Reason: "interrupted", Stopped: true}},
		{message: "fail", end: Turn{Result: "success", Failed: true, Kind: "authentication_failed", Reason: "Not logged in"}},
		{message: "talk again", said: "again", end: good},
	} {
		say(t, d, step.message)
		if step.stop {
			background = left(t, work) // the turn is in its middle
			if err := d.Stop(me()); err != nil {
				t.Fatal(err)
			}
		}
		said, end := turn(step.message)
		if said != step.said || end != step.end {
			t.Errorf("%.40s: said %.200q and ended %+v, want %.200q and %+v", step.message, said, end, step.said, step.end)
		}
		s := waitStatus(t, d, fmt.Sprintf("idle after %.10s", step.message), turned)
		if *s.Turn != step.end || s.Session != claudeSession || s.Version != Version || !s.Holder.Alive() || !s.Claude.Alive() {
			t.Errorf("%.40s: status %+v, turn %+v", step.message, s, s.Turn)
		}
	}
	if b, err := os.ReadFile(filepath.Join(work, "ran")); err != nil || string(b) != "ran\n" {
		t.Errorf("the tool's command left %q, %v", b, err)
	}
	// The log, which stands for the screen, says what was done in those turns.
	log, err := os.ReadFile(d.logFile())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"> talk Hello, <b>you</b>\nHello, <b>you</b>\n",
		`> tool printf 'walnut\n\033[31mred\n'` + "\n" + `$ printf 'walnut\n\033[31mred\n'` + "\n  walnut\n" + `  \u{1b}[31mred` + "\n",
		"> slow\nbegun\n" + stoppedLine + "\n> fail\n(This turn failed: Not logged in)\n> talk again\nagain\n",
	} {
		if !strings.Contains(string(log), want) {
			t.Errorf("the log lacks %q; its end is %q", want, log[max(0, len(log)-600):])
		}
	}
	if info, err := os.Stat(d.logFile()); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the log's mode is %v, %v, want the user's alone", info.Mode(), err)
	}
	// The process here is the holder, so Dir.End would wait for it.
	if err := d.send(me(), command{Do: doEnd}); err != nil {
		t.Fatal(err)
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	s, err := d.Status()
	if want := (End{Asked: true}); err != nil || s.State != StateEnded || s.End == nil || *s.End != want {
		t.Errorf("status at the end %+v, end %+v, %v", s, s.End, err)
	}
	gone(t, background)
}

// Claude Code is started by the first message and by nothing else.
func TestHolderWaitsForItsFirstMessage(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		wait time.Duration
		send []command
		want End
	}{
		"no message":              {wait: 50 * time.Millisecond, want: End{Code: -1, Reason: "no first message came, so Claude Code was not started"}},
		"an end":                  {wait: time.Minute, send: []command{{Do: doEnd}}, want: End{Asked: true}},
		"an end behind the first": {wait: time.Minute, send: []command{{Do: doMessage, Text: "talk"}, {Do: doEnd}}, want: End{Asked: true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, work, _, wait := inProcess(t, func(h *holder) {
				h.firstWait = c.wait
				for _, c := range c.send { // before it runs, so that it finds them together
					if err := h.dir.send(me(), c); err != nil {
						t.Fatal(err)
					}
				}
			})
			if err := wait(); err != nil {
				t.Fatal(err)
			}
			s, err := d.Status()
			if err != nil || s.State != StateEnded || s.End == nil || *s.End != c.want || s.Claude.PID != 0 {
				t.Errorf("status %+v, end %+v, %v, want the end %+v and no Claude Code", s, s.End, err, c.want)
			}
			if _, err := os.Stat(filepath.Join(work, "args")); err == nil {
				t.Error("Claude Code was started")
			}
		})
	}
}

// Where Claude Code tells no state, the end of the turn stands for idle.
func TestHolderWithoutStates(t *testing.T) {
	t.Parallel()
	d, _, _, wait := inProcess(t, func(h *holder) { h.env = append(h.env, "STANDIN_NO_STATES=1") })
	say(t, d, "talk hello")
	waitStatus(t, d, "idle after the turn", turned)
	if err := d.send(me(), command{Do: doEnd}); err != nil {
		t.Fatal(err)
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
}

// A Claude Code that neither the end of its input nor a signal moves is
// killed.
func TestHolderEndsADeafClaude(t *testing.T) {
	t.Parallel()
	d, _, _, wait := inProcess(t, func(h *holder) { h.endWait = 200 * time.Millisecond })
	say(t, d, "deaf")
	s := waitStatus(t, d, "the end of the turn", turned)
	if err := d.send(me(), command{Do: doEnd}); err != nil {
		t.Fatal(err)
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	gone(t, s.Claude.PID)
	s, err := d.Status()
	if err != nil || s.End == nil || !s.End.Asked || s.End.Signal != syscall.SIGKILL.String() {
		t.Errorf("end %+v, %v, want one asked for, by a kill", s.End, err)
	}
}

// A program that is not there is told in the status, where the starter looks,
// and nothing is left of the start.
func TestHolderWithoutAProgram(t *testing.T) {
	t.Parallel()
	d, _, _, wait := inProcess(t, func(h *holder) { h.argv = []string{"/nowhere/claude"} })
	say(t, d, "talk")
	if err := wait(); err == nil {
		t.Error("no error")
	}
	s, err := d.Status()
	if err != nil || s.State != StateEnded || s.End == nil || !strings.Contains(s.End.Reason, "/nowhere/claude") {
		t.Errorf("status %+v, end %+v, %v", s, s.End, err)
	}
}

// Whoever started the holder is killed in the middle of a turn. The turn ends
// as it would have, and another process finds the holder and ends it.
func TestHolderOutlivesItsStarter(t *testing.T) {
	t.Parallel()
	home, work := t.TempDir(), t.TempDir()
	starter := exec.Command(self(), "starter", home, work)
	starter.Stderr = t.Output()
	if err := starter.Start(); err != nil {
		t.Fatal(err)
	}
	d, err := DirOf(home, "s1")
	if err != nil {
		t.Fatal(err)
	}
	endAfter(t, d)
	t.Cleanup(func() { _ = starter.Process.Kill() })
	say(t, d, "slow")
	background := left(t, work)
	before := waitStatus(t, d, "a turn", func(s Status) bool { return s.State == StateRunning && s.Claude.PID != 0 })
	if err := starter.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = starter.Wait()
	if s := waitStatus(t, d, "a status", func(Status) bool { return true }); s.State != StateRunning || !s.Holder.Alive() {
		t.Fatalf("status %+v after the starter was killed, want the turn running", s)
	}
	if err := os.WriteFile(filepath.Join(work, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := waitStatus(t, d, "the end of the turn", turned)
	if want := (Turn{Result: "success"}); *s.Turn != want || s.Holder != before.Holder || s.Claude != before.Claude {
		t.Errorf("status %+v, turn %+v, want the holder and Claude Code of %+v", s, s.Turn, before)
	}
	end(t, d)
	gone(t, s.Holder.PID, s.Claude.PID, background)
	if s, err := d.Status(); err != nil || s.End == nil || !s.End.Asked || s.End.Code != 0 {
		t.Errorf("end %+v, %v", s.End, err)
	}
}

// Whatever is killed in the middle of a turn, or if the session's directory is
// removed then, nothing of the session is left running, a command in the
// background included.
func TestNothingIsLeftRunning(t *testing.T) {
	t.Parallel()
	for name, of := range map[string]func(Status) int{
		"Claude Code killed": func(s Status) int { return s.Claude.PID },
		"the holder killed":  func(s Status) int { return s.Holder.PID },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			work := t.TempDir()
			d, p, err := Start(launch(t.TempDir(), work))
			if err != nil {
				t.Fatal(err)
			}
			endAfter(t, d)
			say(t, d, "slow")
			background := left(t, work)
			s := waitStatus(t, d, "the turn", func(s Status) bool { return s.State == StateRunning && s.Claude.PID != 0 })
			if s.Holder != p {
				t.Errorf("the status names the holder %+v, Start %+v", s.Holder, p)
			}
			if err := syscall.Kill(of(s), syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			gone(t, s.Holder.PID, s.Claude.PID, background)
			after, err := d.Status()
			if err != nil {
				t.Fatal(err)
			}
			if of(s) == s.Holder.PID {
				if after.State != StateRunning || after.Holder.Alive() {
					t.Errorf("status %+v, want the one from before, of a holder that is gone", after)
				}
				if err := d.Message(p, "talk"); err == nil {
					t.Error("a message to a holder that is gone was taken")
				}
				end(t, d) // there is nothing to end, which is no error
				return
			}
			if want := (End{Code: -1, Signal: syscall.SIGKILL.String()}); after.End == nil || *after.End != want {
				t.Errorf("end %+v, want %+v", after.End, want)
			}
		})
	}

	t.Run("holder killed before the command group is seen", func(t *testing.T) {
		t.Parallel()
		home, work, tools := t.TempDir(), t.TempDir(), t.TempDir()
		psStarted := filepath.Join(tools, "ps.pid")
		ps := filepath.Join(tools, "ps")
		if err := os.WriteFile(ps, []byte("#!/bin/sh\nprintf '%s\\n' \"$$\" > \""+psStarted+"\"\nexec /bin/sleep 10\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		l := launch(home, work)
		env := make([]string, 0, len(l.Env)+1)
		for _, kv := range l.Env {
			if !strings.HasPrefix(kv, "PATH=") {
				env = append(env, kv)
			}
		}
		l.Env = append(env, "PATH="+tools+":"+os.Getenv("PATH"))
		d, p, err := Start(l)
		if err != nil {
			t.Fatal(err)
		}
		endAfter(t, d)
		var psPID, background int
		t.Cleanup(func() {
			for _, pid := range []int{psPID, background} {
				if pid > 1 {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			}
		})
		say(t, d, "tool sleep 300 >/dev/null 2>&1 & echo $! >left")
		eventually(t, "the delayed process scan", func() bool {
			b, err := os.ReadFile(psStarted)
			if err != nil {
				return false
			}
			psPID, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			return psPID > 1
		})
		// The old wrapper's two-second fallback could start an unrecorded
		// command while this process scan is still blocked.
		time.Sleep(testload.Scale(2300 * time.Millisecond))
		if b, err := os.ReadFile(filepath.Join(work, "left")); err == nil {
			background, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		s, err := d.Status()
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(p.PID, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		gone(t, p.PID, s.Claude.PID)
		if background != 0 {
			t.Errorf("the command ran before the holder recorded its group, leaving process %d", background)
		}
		if !testload.Running(psPID) {
			psPID = 0
		}
	})

	t.Run("the session's directory removed", func(t *testing.T) {
		t.Parallel()
		d, work, _, wait := inProcess(t, func(h *holder) {
			h.dirWait, h.endWait = 50*time.Millisecond, 200*time.Millisecond
		})
		say(t, d, "slow")
		background := left(t, work)
		s := waitStatus(t, d, "the turn", func(s Status) bool { return s.State == StateRunning && s.Claude.PID != 0 })
		// The holder is this process, so a failure ends it by its Claude Code.
		t.Cleanup(func() {
			if s.Claude.Alive() {
				_ = syscall.Kill(s.Claude.PID, syscall.SIGKILL)
			}
		})
		if err := os.RemoveAll(string(d)); err != nil {
			t.Fatal(err)
		}
		if err := wait(); err != nil {
			t.Fatal(err)
		}
		gone(t, s.Claude.PID, background)
	})
}

// What Claude Code says as it dies is kept, and the login the environment
// holds is in no file.
func TestStatusOfAFailure(t *testing.T) {
	t.Parallel()
	home, work := t.TempDir(), t.TempDir()
	l := launch(home, work)
	const secret = "sk-not-to-be-written"
	l.Env = append(l.Env, "ANTHROPIC_API_KEY="+secret)
	d, _, err := Start(l)
	if err != nil {
		t.Fatal(err)
	}
	endAfter(t, d)
	if _, _, err := Start(l); err == nil {
		t.Error("a second holder was started for the session")
	}
	say(t, d, "tool echo $ANTHROPIC_API_KEY | tr a-z A-Z >had")
	waitStatus(t, d, "the turn", turned)
	if b, _ := os.ReadFile(filepath.Join(work, "had")); strings.TrimSpace(string(b)) != strings.ToUpper(secret) {
		t.Errorf("a command had the login %q", b)
	}
	say(t, d, "die")
	s := waitStatus(t, d, "the end", func(s Status) bool { return s.State == StateEnded })
	if want := (End{Code: 3, Reason: "out of luck"}); *s.End != want {
		t.Errorf("end %+v, want %+v", *s.End, want)
	}
	gone(t, s.Holder.PID)
	if err := filepath.WalkDir(home, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if path != home && info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s has mode %v, open to others", path, info.Mode())
		}
		if e.IsDir() {
			return nil
		}
		b, err := os.ReadFile(path)
		if strings.Contains(string(b), secret) {
			t.Errorf("%s holds the login", path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDirOf(t *testing.T) {
	t.Parallel()
	for _, bad := range [][2]string{{"/home", ""}, {"/home", ".."}, {"/home", "a/b"}, {"home", "s1"}} {
		if d, err := DirOf(bad[0], bad[1]); err == nil {
			t.Errorf("DirOf(%q, %q) = %q", bad[0], bad[1], d)
		}
	}
}

func TestGroupsOf(t *testing.T) {
	t.Parallel()
	all := []process{
		{1, 0, 1}, {5, 1, 5}, // init and a stranger
		{10, 1, 10}, {11, 10, 10}, // Claude Code and a helper program of its own
		{20, 10, 20}, {21, 20, 21}, // a command, and what it started in another group
		{31, 1, 30}, {32, 31, 32}, // what a command that has ended left, and its child
	}
	ours, groups := groupsOf(10, map[int]bool{30: true, 40: true}, all)
	if want := map[int]bool{10: true, 11: true, 20: true, 21: true, 31: true, 32: true}; !reflect.DeepEqual(ours, want) {
		t.Errorf("ours %v, want %v", ours, want)
	}
	if want := map[int]bool{20: true, 21: true, 30: true, 32: true}; !reflect.DeepEqual(groups, want) {
		t.Errorf("groups %v, want %v", groups, want)
	}
}

func TestShellOf(t *testing.T) {
	t.Parallel()
	for want, env := range map[string][]string{
		"/bin/zsh":            {"SHELL=/bin/zsh"},
		"/usr/local/bin/bash": {"SHELL=/bin/zsh", "CLAUDE_CODE_SHELL=/usr/local/bin/bash"},
		"/bin/bash":           {"SHELL=/usr/bin/fish"},
	} {
		if got := shellOf(env); got != want {
			t.Errorf("shellOf(%v) = %s, want %s", env, got, want)
		}
	}
}
