package peer

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The processes of these tests are this test binary started with helperArg,
// a role and the role's arguments. A role is given by arguments and not by the
// environment, since a process a service starts has another environment.
const helperArg = "peer-helper"

func TestMain(m *testing.M) {
	if len(os.Args) > 3 && os.Args[1] == helperArg {
		if err := helper(os.Args[2], os.Args[3:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func self(args ...string) *exec.Cmd {
	return exec.Command(os.Args[0], append([]string{helperArg}, args...)...)
}

// helper is what a process of a test does:
//
//	connect <socket>       connects, and stays until it is hung up on
//	touch <socket>         connects and exits
//	shell <socket> <how>   stands for a pane's shell: connects, and when told
//	                       to has a process start a connect <how> and exit; it
//	                       says how that went, and stays until hung up on
//	start <socket> <how>   is that process
//	env <drop>             says "up"; on a line it drops the variable <drop>
//	                       and says "dropped"; on another it ends
func helper(role string, args []string) error {
	if role == "env" {
		in := bufio.NewReader(os.Stdin)
		fmt.Println("up")
		_, _ = in.ReadString('\n')
		os.Unsetenv(args[0])
		fmt.Println("dropped")
		_, _ = in.ReadString('\n')
		return nil
	}
	if role == "start" {
		return startConnect(args[0], args[1])
	}
	c, err := net.Dial("unix", args[0])
	if err != nil {
		return err
	}
	defer c.Close()
	if role == "shell" {
		if _, err := bufio.NewReader(io.LimitReader(c, 3)).ReadString('\n'); err != nil {
			return err
		}
		said := "started"
		if out, err := self("start", args[0], args[1]).CombinedOutput(); err != nil {
			said = strings.ReplaceAll(fmt.Sprintf("refused: %v: %s", err, out), "\n", " ")
		}
		fmt.Fprintln(c, said)
	}
	if role != "touch" {
		_, _ = io.Copy(io.Discard, c)
	}
	return nil
}

// startConnect starts a connect to socket in the way how names, and does not
// wait for it.
func startConnect(socket, how string) error {
	cmd := self("connect", socket)
	attr := &syscall.SysProcAttr{}
	cmd.SysProcAttr = attr
	switch how {
	case "plain":
	case "detached":
		attr.CreationFlags = windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP
	case "new-console":
		attr.CreationFlags = windows.CREATE_NEW_CONSOLE
	case "no-window":
		attr.CreationFlags = windows.CREATE_NO_WINDOW
	case "breakaway":
		attr.CreationFlags = windows.CREATE_BREAKAWAY_FROM_JOB
	default:
		return fmt.Errorf("no way %q to start a process", how)
	}
	return cmd.Start()
}

// hang is a fuse against a hang, long enough for a cold machine.
const hang = 90 * time.Second

func listen(t *testing.T) *net.UnixListener {
	t.Helper()
	dir, err := os.MkdirTemp("", "yp") // t.TempDir is too long for a socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln.(*net.UnixListener)
}

func accept(t *testing.T, ln *net.UnixListener) net.Conn {
	t.Helper()
	if err := ln.SetDeadline(time.Now().Add(hang)); err != nil {
		t.Fatal(err)
	}
	c, err := ln.Accept()
	if err != nil {
		t.Fatalf("no process connected: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func begin(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
}

func peerOf(t *testing.T, c net.Conn) int {
	t.Helper()
	pid, err := PID(c)
	if err != nil {
		t.Fatalf("PID: %v", err)
	}
	return pid
}

// The peer of a unix connection is the process that connected, its start time
// is the one its handle tells, and its ancestors begin with it and this one.
func TestPIDAndAncestors(t *testing.T) {
	ln := listen(t)
	child := self("connect", ln.Addr().String())
	begin(t, child)
	c := accept(t, ln)
	pid := peerOf(t, c)
	if pid != child.Process.Pid {
		t.Fatalf("peer pid %d, want the child %d", pid, child.Process.Pid)
	}
	st, err := Describe(pid)
	if err != nil {
		t.Fatal(err)
	}
	h, err := open(pid, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	at, err := created(h)
	if err != nil {
		t.Fatal(err)
	}
	// Tie names a job by the handle's time and leaders by the table's.
	if st.Start != start(at) || st.Start == 0 || st.PPID != os.Getpid() || st.State != 'R' {
		t.Fatalf("the child is %+v, want it running, started at %d by %d", st, start(at), os.Getpid())
	}
	if d := time.Since(time.UnixMicro(int64(st.Start))); d < -time.Minute || d > hang {
		t.Errorf("the child started %v ago", d)
	}
	// A handle's numbers come back from JSON as float64s.
	if uint64(float64(st.Start)) != st.Start {
		t.Errorf("the start time %d does not survive a float64", st.Start)
	}
	if anc := Ancestors(pid); len(anc) < 2 || !slices.Equal(anc[:2], []int{pid, os.Getpid()}) {
		t.Fatalf("ancestors %v, want to begin with %d, %d", anc, pid, os.Getpid())
	}
	began := time.Now()
	lin := Lineage(pid)
	t.Logf("lineage %v, read in %v", lin, time.Since(began))
	if _, err := PID(nil); err == nil {
		t.Fatal("a connection that is none has a peer")
	}
}

// A process that has exited by the time it is asked for is no known peer.
func TestPeerThatExitedIsUnknown(t *testing.T) {
	ln := listen(t)
	child := self("touch", ln.Addr().String())
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	c := accept(t, ln)
	// Its handle is still held here, so its pid is still its own.
	if s, err := windows.WaitForSingleObject(mustOpen(t, child.Process.Pid), uint32(hang/time.Millisecond)); err != nil || s != windows.WAIT_OBJECT_0 {
		t.Fatalf("the child did not exit: %d, %v", s, err)
	}
	if pid, err := PID(c); !errors.Is(err, ErrUnknown) {
		t.Fatalf("PID = %d, %v for an exited peer whose handle is held, want %v", pid, err, ErrUnknown)
	}
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
	if pid, err := PID(c); !errors.Is(err, ErrUnknown) {
		t.Fatalf("PID = %d, %v for an exited peer, want %v", pid, err, ErrUnknown)
	}
}

func mustOpen(t *testing.T, pid int) windows.Handle {
	t.Helper()
	h, err := open(pid, windows.SYNCHRONIZE)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
	return h
}

// Alive tells a process from a later one with its pid by the start time, and
// knows one that has exited as gone, though a handle to it is held.
func TestAlive(t *testing.T) {
	ln := listen(t)
	child := self("connect", ln.Addr().String())
	begin(t, child)
	accept(t, ln)
	pid := child.Process.Pid
	st, err := Describe(pid)
	if err != nil {
		t.Fatal(err)
	}
	if !Alive(pid, st.Start) || Alive(pid, st.Start+1) {
		t.Fatalf("alive %v at its start time and %v at another", Alive(pid, st.Start), Alive(pid, st.Start+1))
	}
	if _, err := Describe(pid + 1); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("pid %d, which OpenProcess takes for %d: %v, want %v", pid+1, pid, err, fs.ErrNotExist)
	}
	h := mustOpen(t, pid)
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if _, err := windows.WaitForSingleObject(h, uint32(hang/time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if got, err := Describe(pid); err != nil || got.State != 'Z' || got.Start != st.Start {
		t.Fatalf("an exited process whose handle is held is %+v, %v, want state Z and start %d", got, err, st.Start)
	}
	if Alive(pid, st.Start) {
		t.Fatal("an exited process is alive")
	}
}

// pane starts a shell that has a process start a connect in the way how names
// and exit. It answers the shell's pid and, once that process has exited, the
// connection of what it started, or what the shell says of why it did not.
func pane(t *testing.T, tie bool, how string, begin func(shell *exec.Cmd)) (shell int, c net.Conn, refused string) {
	t.Helper()
	ln := listen(t)
	begin(self("shell", ln.Addr().String(), how))
	sh := accept(t, ln)
	shell = peerOf(t, sh)
	if tie {
		for range 2 { // the second finds it done
			if err := Tie(shell); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := io.WriteString(sh, "go\n"); err != nil {
		t.Fatal(err)
	}
	if err := sh.SetReadDeadline(time.Now().Add(hang)); err != nil {
		t.Fatal(err)
	}
	said, err := bufio.NewReader(sh).ReadString('\n')
	if err != nil {
		t.Fatalf("the shell: %v", err)
	}
	if said = strings.TrimSpace(said); said != "started" {
		return shell, nil, said
	}
	return shell, accept(t, ln), ""
}

// What a pane starts and leaves running has no parent once the process that
// started it has exited. Without a job nothing leads to the pane; with one the
// lineage does, however it was started.
func TestLineageFollowsAnOrphanToItsPane(t *testing.T) {
	for _, tc := range []struct {
		how  string
		tied bool
	}{
		{"plain", false},
		{"plain", true},
		{"detached", true},
		{"new-console", true},
		{"no-window", true},
	} {
		t.Run(fmt.Sprintf("%s tied=%v", tc.how, tc.tied), func(t *testing.T) {
			shell, c, refused := pane(t, tc.tied, tc.how, func(sh *exec.Cmd) { begin(t, sh) })
			if refused != "" {
				t.Fatal(refused)
			}
			pid := peerOf(t, c)
			if anc := Ancestors(pid); !slices.Equal(anc, []int{pid}) {
				t.Fatalf("ancestors of the orphan %d are %v, want it alone", pid, anc)
			}
			lin := Lineage(pid)
			i, j := slices.Index(lin, shell), slices.Index(lin, os.Getpid())
			if tc.tied && (i < 0 || j < i) || !tc.tied && i >= 0 {
				t.Fatalf("lineage of the orphan %d is %v; its pane's shell is %d, below this process %d", pid, lin, shell, os.Getpid())
			}
		})
	}
}

// A process of a pane cannot ask to be left out of the pane's job.
func TestNoBreakawayFromAPane(t *testing.T) {
	shell, c, refused := pane(t, true, "breakaway", func(sh *exec.Cmd) { begin(t, sh) })
	if refused != "" {
		t.Logf("the shell says %q", refused)
		return
	}
	if lin := Lineage(peerOf(t, c)); !slices.Contains(lin, shell) {
		t.Fatalf("lineage %v leaves out the pane's shell %d: its job was left", lin, shell)
	}
}

// The host of the console stands for the pane's terminal: a process keeps it
// when its parent is gone, and has none, or another, when it was started so.
// The shell runs in a pseudoconsole, as a pane's does.
func TestConsoleIsThePanes(t *testing.T) {
	for _, tc := range []struct {
		how  string
		same bool
	}{{"plain", true}, {"detached", false}, {"new-console", false}} {
		t.Run(tc.how, func(t *testing.T) {
			shell, c, refused := pane(t, false, tc.how, func(sh *exec.Cmd) { inPseudoConsole(t, sh) })
			if refused != "" {
				t.Fatal(refused)
			}
			st, err := Describe(shell)
			if err != nil {
				t.Fatal(err)
			}
			orphan, err := Describe(peerOf(t, c))
			if err != nil {
				t.Fatal(err)
			}
			if st.TTY == 0 || (orphan.TTY == st.TTY) != tc.same {
				t.Fatalf("the shell's console is hosted by %d, the orphan's by %d; want the same: %v", st.TTY, orphan.TTY, tc.same)
			}
		})
	}
}

// inPseudoConsole starts cmd's program in a pseudoconsole of its own, which
// os/exec cannot.
func inPseudoConsole(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var inR, inW, outR, outW, pc windows.Handle
	must(windows.CreatePipe(&inR, &inW, nil, 0))
	must(windows.CreatePipe(&outR, &outW, nil, 0))
	must(windows.CreatePseudoConsole(windows.Coord{X: 80, Y: 25}, inR, outW, 0, &pc))
	windows.CloseHandle(inR)
	windows.CloseHandle(outW)
	// Its output is read until it is closed, or closing it can wait forever.
	out := os.NewFile(uintptr(outR), "pseudoconsole")
	go func() { _, _ = io.Copy(io.Discard, out) }()

	attrs, err := windows.NewProcThreadAttributeList(1)
	must(err)
	defer attrs.Delete()
	// The attribute's value is the handle itself, not a pointer to it.
	must(attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&pc)), unsafe.Sizeof(pc)))
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	// Without this the child is given this process's own standard handles.
	si.Flags = windows.STARTF_USESTDHANDLES
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(cmd.Args))
	must(err)
	var pi windows.ProcessInformation
	must(windows.CreateProcess(nil, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, nil, &si.StartupInfo, &pi))
	windows.CloseHandle(pi.Thread)
	t.Cleanup(func() {
		_ = windows.TerminateProcess(pi.Process, 1)
		windows.CloseHandle(pi.Process)
		windows.ClosePseudoConsole(pc)
		windows.CloseHandle(inW)
	})
}

// Env answers the named variables that are set and nothing of the others. It
// is the environment of now: a process that drops a variable no longer shows
// it, where Linux still shows what it was started with.
func TestEnv(t *testing.T) {
	cmd := self("env", "PEER_TEST_NAME")
	cmd.Env = append(os.Environ(), "PEER_TEST_SECRET=hush", "PEER_TEST_NAME=a=b", "PEER_TEST_WIDE=é漢😀")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	begin(t, cmd)
	r := bufio.NewReader(out)
	names := []string{"PEER_TEST_NAME", "PEER_TEST_WIDE", "PEER_TEST_UNSET"}
	for _, step := range []struct {
		says string
		want map[string]string
	}{
		{"up", map[string]string{"PEER_TEST_NAME": "a=b", "PEER_TEST_WIDE": "é漢😀"}},
		{"dropped", map[string]string{"PEER_TEST_WIDE": "é漢😀"}},
	} {
		if line, err := r.ReadString('\n'); err != nil || strings.TrimSpace(line) != step.says {
			t.Fatalf("the child says %q, %v, want %q", line, err, step.says)
		}
		if got, err := Env(cmd.Process.Pid, names...); err != nil || !maps.Equal(got, step.want) {
			t.Fatalf("Env once it is %s = %v, %v; want %v", step.says, got, err, step.want)
		}
		if _, err := io.WriteString(in, "\n"); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := Env(1<<30, "PATH"); err == nil {
		t.Fatalf("Env of no process = %v, want an error", got)
	}
}

// BenchmarkLineage is what recognising one caller costs.
func BenchmarkLineage(b *testing.B) {
	for b.Loop() {
		Lineage(os.Getpid())
	}
}
