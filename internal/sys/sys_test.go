package sys

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary is also the processes these tests start and stop.
func TestMain(m *testing.M) {
	switch os.Getenv("SYS_TEST_AS") {
	case "stop": // runs until it is asked to stop
		ctx, stop := StopContext(context.Background())
		defer stop()
		fmt.Println("ready")
		select {
		case <-ctx.Done():
			fmt.Println("asked")
		case <-time.After(time.Minute):
		}
		return
	case "parent": // starts a child, names it, and waits
		child := as("sleep")
		if err := child.Start(); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Println(child.Process.Pid)
		time.Sleep(time.Minute)
		return
	case "sleep":
		time.Sleep(time.Minute)
		return
	}
	os.Exit(m.Run())
}

func as(role string) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "SYS_TEST_AS="+role)
	return cmd
}

// start starts cmd and answers the first line it prints and the rest.
func start(t *testing.T, cmd *exec.Cmd) (string, io.Reader) {
	t.Helper()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	r := bufio.NewReader(out)
	line, err := r.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(line), r
}

func openLock(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// A held lock refuses others, and its holder's pid stays readable.
func TestLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	a, b := openLock(t, path), openLock(t, path)
	if err := Lock(a); err != nil {
		t.Fatal(err)
	}
	if err := TryLock(b); !errors.Is(err, ErrHeld) {
		t.Errorf("TryLock of a held lock: %v", err)
	}
	if err := TryRLock(b); !errors.Is(err, ErrHeld) {
		t.Errorf("TryRLock of a held lock: %v", err)
	}
	if _, err := a.WriteString("42\n"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "42\n" {
		t.Errorf("read while locked: %q, %v", got, err)
	}
	if err := Unlock(a); err != nil {
		t.Fatal(err)
	}
	if err := TryLock(b); err != nil {
		t.Errorf("TryLock of a free lock: %v", err)
	}
	b.Close()
	if err := TryRLock(a); err != nil {
		t.Errorf("TryRLock after the holder closed its file: %v", err)
	}
}

// A file of CreateTemp is renamed and removed while it, and a reader's Open of
// it, are open.
func TestRenameOpen(t *testing.T) {
	dir := t.TempDir()
	f, err := CreateTemp(dir, ".new-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	path := filepath.Join(dir, "named")
	if err := os.Rename(f.Name(), path); err != nil {
		t.Fatal(err)
	}
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := os.Remove(path); err != nil {
		t.Error(err)
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("left after the remove: %v, %v", left, err)
	}
}

// Kill of a group ends the child its leader started too.
func TestKillGroup(t *testing.T) {
	cmd := as("parent")
	OwnGroup(cmd)
	line, _ := start(t, cmd)
	child, err := strconv.Atoi(line)
	if err != nil {
		t.Fatal(line)
	}
	if err := Kill(child, 0); err != nil {
		t.Fatalf("the child is not there: %v", err)
	}
	if err := Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	for _, pid := range []int{cmd.Process.Pid, child} {
		gone := func() bool {
			// Where nothing reaps an orphan, a killed one still takes a signal.
			stat, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
			return errors.Is(Kill(pid, 0), syscall.ESRCH) || strings.Contains(string(stat), ") Z ")
		}
		for deadline := time.Now().Add(20 * time.Second); !gone(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("process %d still runs", pid)
			}
		}
	}
}

// What a command of sh prints goes to the end of the log it is given.
func TestOpenLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	for _, word := range []string{"one", "two"} {
		f, err := OpenLog(path)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sh", "-c", "echo "+word+"; echo "+word+" >&2")
		cmd.Stdout, cmd.Stderr = f, f
		err = cmd.Run()
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "one\none\ntwo\ntwo\n" {
		t.Errorf("the log holds %q, %v", b, err)
	}
}

// A process with a StopContext is asked to stop, and gets to finish.
func TestStop(t *testing.T) {
	cmd := as("stop")
	OwnSession(cmd)
	line, rest := start(t, cmd)
	if line != "ready" {
		t.Fatal(line)
	}
	if err := Kill(cmd.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	said, _ := io.ReadAll(rest)
	if err := cmd.Wait(); err != nil || strings.TrimSpace(string(said)) != "asked" {
		t.Errorf("it ended with %v, having said %q", err, said)
	}
}

// A link at the path is refused at the open or known by the open file's mode.
func TestNoFollow(t *testing.T) {
	dir := t.TempDir()
	file, link := filepath.Join(dir, "file"), filepath.Join(dir, "link")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, link); err != nil {
		t.Skipf("this user may make no link: %v", err)
	}
	f, err := os.OpenFile(link, os.O_RDONLY|NoFollow, 0)
	if err != nil {
		return
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || fi.Mode().IsRegular() {
		t.Errorf("a link opened as a regular file: %v, %v", fi, err)
	}
}

func TestPrivateDir(t *testing.T) {
	dir := t.TempDir()
	for range 2 { // the second finds it done
		if err := PrivateDir(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "file"), nil, 0o600); err != nil {
		t.Errorf("this user is kept out too: %v", err)
	}
}

func TestDiskFree(t *testing.T) {
	if free, err := DiskFree(t.TempDir()); err != nil || free == 0 {
		t.Errorf("DiskFree: %d, %v", free, err)
	}
}
