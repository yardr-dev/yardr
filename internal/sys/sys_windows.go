package sys

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// NoFollow opens a symbolic link itself and not what it names
	// (FILE_FLAG_OPEN_REPARSE_POINT). Unlike Unix's flag it does not fail: the
	// caller must look at the mode of the open file, as every one does.
	NoFollow = windows.FILE_FLAG_OPEN_REPARSE_POINT

	// FileModes says whether a file's mode tells who may read or run it. Go
	// makes a mode up on Windows from the read-only attribute alone, and
	// Chmod sets nothing else. A check of who may read a file must refuse
	// where this is false.
	FileModes = false
)

// The errors of a socket. The syscall package's constants of these names are
// invented on Windows, and no call there returns them.
const (
	EACCES       = windows.WSAEACCES
	EADDRINUSE   = windows.WSAEADDRINUSE
	EAFNOSUPPORT = windows.WSAEAFNOSUPPORT
	ECONNREFUSED = windows.WSAECONNREFUSED
	EHOSTUNREACH = windows.WSAEHOSTUNREACH
	ENETUNREACH  = windows.WSAENETUNREACH
)

// CreateTemp is os.CreateTemp for a file that is renamed or removed while it is
// open. Go opens a file so that Windows refuses both until every handle on it
// is closed; the files of CreateTemp and Open allow them.
func CreateTemp(dir, pattern string) (*os.File, error) {
	before, after, _ := strings.Cut(pattern, "*")
	path := filepath.Join(dir, before+rand.Text()+after)
	return openShared(path, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.CREATE_NEW)
}

// Open opens the file at path for reading; see CreateTemp.
func Open(path string) (*os.File, error) {
	return openShared(path, windows.GENERIC_READ, windows.OPEN_EXISTING)
}

// OpenLog opens the file at path, made where there is none, for a command to
// write its output to the end of. Go's O_APPEND asks Windows for the right to
// append alone, and the sh of Git for Windows takes a stdout with no right to
// write for one it cannot write to. So this handle may write, and stands at
// the end: two commands that share a log at one time would write over each
// other.
func OpenLog(path string) (*os.File, error) {
	f, err := openShared(path, windows.GENERIC_WRITE, windows.OPEN_ALWAYS)
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func openShared(path string, access, create uint32) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err == nil {
		var h windows.Handle
		const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
		h, err = windows.CreateFile(p, access, share, nil, create, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err == nil {
			return os.NewFile(uintptr(h), path), nil
		}
	}
	return nil, &fs.PathError{Op: "open", Path: path, Err: err}
}

// lockAt is the one byte a lock covers. A lock on Windows keeps others from
// reading what it covers, and yardr's lock files hold a pid that others read,
// so it stands past the end of any file, as bbolt's does.
func lockAt() *windows.Overlapped {
	return &windows.Overlapped{Offset: 1<<32 - 1, OffsetHigh: 1<<32 - 1}
}

func lock(f *os.File, flags uint32) error {
	err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, lockAt())
	if err == windows.ERROR_LOCK_VIOLATION {
		return ErrHeld
	}
	return err
}

// Lock takes the exclusive lock on f's file, waiting while another holds it.
func Lock(f *os.File) error { return lock(f, windows.LOCKFILE_EXCLUSIVE_LOCK) }

// TryLock takes the exclusive lock on f's file, or answers ErrHeld.
func TryLock(f *os.File) error {
	return lock(f, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY)
}

// TryRLock takes a shared lock on f's file, or answers ErrHeld.
func TryRLock(f *os.File) error { return lock(f, windows.LOCKFILE_FAIL_IMMEDIATELY) }

// Unlock lets go of the lock f holds. Closing f does too, though Windows may
// take a moment over it.
func Unlock(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, lockAt())
}

// OwnGroup keeps a Ctrl+C in the console from reaching cmd, which the one that
// started it then stops. Kill finds the group by who started whom.
func OwnGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

// OwnSession has cmd start with a console of its own that shows no window, so
// that it outlives the console it was started from and what it starts in turn
// opens none.
func OwnSession(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
}

// Kill stands in for kill(2). Windows has no signals: a process is asked to
// stop by the event its StopContext waits on, and all else can only be ended,
// with no chance to clean up. So SIGTERM to one process is that event, and an
// error where the process has none; SIGKILL ends it; and any signal to a group
// ends the process that leads it and what descends from it. A group whose
// leader is gone is ESRCH: what the leader left running is not found, since a
// parent's pid that is free may be another process's. Sig 0 asks whether the
// process, or the group's leader, is there.
func Kill(pid int, sig syscall.Signal) error {
	group := pid < 0
	if group {
		pid = -pid
	}
	if pid <= 0 {
		return syscall.EINVAL
	}
	access := uint32(windows.SYNCHRONIZE | windows.PROCESS_QUERY_LIMITED_INFORMATION)
	if sig != 0 {
		access |= windows.PROCESS_TERMINATE
	}
	if !group && sig == syscall.SIGTERM {
		return askStop(pid)
	}
	leader, err := open(uint32(pid), access)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(leader)
	switch {
	case sig == 0:
		return nil
	case group:
		return endTree(uint32(pid), leader, access)
	case sig == syscall.SIGKILL:
		return windows.TerminateProcess(leader, 1)
	}
	return fmt.Errorf("signal %d to process %d on Windows: %w", int(sig), pid, errors.ErrUnsupported)
}

// open is a handle on the running process pid; ESRCH where there is none. A
// process that has ended still opens while anyone holds a handle on it.
func open(pid, access uint32) (windows.Handle, error) {
	h, err := windows.OpenProcess(access, false, pid)
	switch {
	case err == windows.ERROR_INVALID_PARAMETER:
		return 0, syscall.ESRCH
	case err == windows.ERROR_ACCESS_DENIED:
		return 0, syscall.EPERM
	case err != nil:
		return 0, err
	}
	// OpenProcess takes a pid up to three above a process's for that process's.
	id, iderr := windows.GetProcessId(h)
	ev, everr := windows.WaitForSingleObject(h, 0)
	if iderr != nil || id != pid || everr == nil && ev == windows.WAIT_OBJECT_0 {
		windows.CloseHandle(h)
		return 0, syscall.ESRCH
	}
	return h, nil
}

// born is when the process of h was created, 0 where that cannot be read.
func born(h windows.Handle) int64 {
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return 0
	}
	return created.Nanoseconds()
}

// endTree ends the process pid, open as leader, and its descendants. A process
// names its parent by pid alone, so one older than the parent it names is the
// child of an earlier process of that pid and is left alone. Each is held open
// from the look at its age to its end, so its pid cannot change hands between.
// A process started while this runs, or whose own parent has ended, is missed:
// only a job object would hold those.
func endTree(pid uint32, leader windows.Handle, access uint32) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap)
	children := map[uint32][]uint32{}
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		children[e.ParentProcessID] = append(children[e.ParentProcessID], e.ProcessID)
	}
	if err != windows.ERROR_NO_MORE_FILES {
		return err
	}
	type proc struct {
		pid uint32
		h   windows.Handle
	}
	tree := []proc{{pid, leader}}
	for i := 0; i < len(tree); i++ {
		since := born(tree[i].h)
		for _, c := range children[tree[i].pid] {
			h, err := open(c, access)
			if err != nil {
				continue
			}
			defer windows.CloseHandle(h)
			if at := born(h); c != tree[i].pid && since != 0 && at >= since {
				tree = append(tree, proc{c, h})
			}
		}
	}
	err = windows.TerminateProcess(leader, 1)
	for _, p := range tree[1:] {
		err = errors.Join(err, windows.TerminateProcess(p.h, 1))
	}
	return err
}

// Getpgid is the process group of pid: OwnGroup's is named by its leader.
func Getpgid(pid int) (int, error) { return pid, nil }

// stopEvent names the event that asks the process pid to stop. It is a global
// name, so that a command in another logon session of the user finds it.
func stopEvent(pid int) (*uint16, error) {
	return windows.UTF16PtrFromString(`Global\yardr-stop-` + strconv.Itoa(pid))
}

func askStop(pid int) error {
	h, err := open(uint32(pid), windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	name, err := stopEvent(pid)
	if err != nil {
		return err
	}
	ev, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
	if err != nil {
		return fmt.Errorf("process %d cannot be asked to stop, and Windows has no signal for it: %w", pid, err)
	}
	defer windows.CloseHandle(ev)
	return windows.SetEvent(ev)
}

// StopContext is parent, ended by an interrupt, by the console closing or by a
// Kill with SIGTERM. The event is this process's own or none: one that stands
// already is another's to set, so it is not waited on, and a second
// StopContext beside a first one hears interrupts alone.
func StopContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	name, err := stopEvent(os.Getpid())
	if err != nil {
		return ctx, cancel
	}
	ev, err := windows.CreateEvent(nil, 1, 0, name)
	if err != nil {
		if ev != 0 {
			windows.CloseHandle(ev)
		}
		return ctx, cancel
	}
	// The end of ctx sets the event too, so that the wait ends with it.
	set := make(chan struct{})
	context.AfterFunc(ctx, func() {
		defer close(set)
		_ = windows.SetEvent(ev)
	})
	go func() {
		_, _ = windows.WaitForSingleObject(ev, windows.INFINITE)
		cancel()
		<-set
		windows.CloseHandle(ev)
	}()
	return ctx, cancel
}

// Reap finds nothing: Windows keeps the exit of a process for whoever holds a
// handle on it, and leaves no zombie.
func Reap(int, bool) (status syscall.WaitStatus, ok bool) { return status, false }

var errNice = fmt.Errorf("a process's niceness on Windows: %w", errors.ErrUnsupported)

// Niceness is an error: Windows has priority classes and no niceness.
func Niceness(int) (int, error) { return 0, errNice }

// Renice is an error, as Niceness is.
func Renice(int, int) error { return errNice }

// FileID is zero: what os.Stat answers on Windows does not name the file.
func FileID(fs.FileInfo) (dev, ino uint64) { return 0, 0 }

// CloseOnExec does nothing: os/exec names the handles a child inherits.
func CloseOnExec(int) {}

// DiskFree is the bytes free for this user on the volume of the directory path.
func DiskFree(path string) (uint64, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var free uint64
	err = windows.GetDiskFreeSpaceEx(p, &free, nil, nil)
	return free, err
}

// NoReuseAddr does nothing: Go sets no SO_REUSEADDR on Windows.
func NoReuseAddr(syscall.RawConn) error { return nil }

// PrivateDir gives dir an access list that lets in this user, the
// Administrators and the system alone and that what is in dir inherits, in
// place of the modes that keep others out on Unix. It is an error where the
// volume keeps no access lists.
func PrivateDir(dir string) error {
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	const full = "(A;OICI;FA;;;"
	sd, err := windows.SecurityDescriptorFromString("D:P" + full + "SY)" + full + "BA)" + full + me.User.Sid.String() + ")")
	if err != nil {
		return err
	}
	// A home that has it already is left: setting it again would walk every
	// file below.
	got, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read who may use %s: %w", dir, err)
	}
	// An owner may always change the list.
	owner, _, err := got.Owner()
	if err != nil {
		return fmt.Errorf("read who owns %s: %w", dir, err)
	}
	if owner == nil || !owner.Equals(me.User.Sid) && !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) && !owner.IsWellKnown(windows.WinLocalSystemSid) {
		return fmt.Errorf("%s belongs to another account", dir)
	}
	if control, _, err := got.Control(); err == nil && control&windows.SE_DACL_PROTECTED != 0 && entries(got) == entries(sd) {
		return nil
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	const what = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, what, nil, nil, dacl, nil); err != nil {
		return fmt.Errorf("keep others out of %s: %w", dir, err)
	}
	// Read back: a volume without access lists may take one and keep none.
	got, err = windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("keep others out of %s: %w", dir, err)
	}
	control, _, err := got.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		return fmt.Errorf("keep others out of %s: its volume kept no access list", dir)
	}
	return nil
}

// entries is the access list of sd as text, without the flags before it.
func entries(sd *windows.SECURITY_DESCRIPTOR) string {
	s := sd.String()
	return s[strings.IndexByte(s+"(", '('):]
}

// Mkfifo is an error: Windows keeps no named pipe in a directory.
func Mkfifo(path string, _ uint32) error {
	return &fs.PathError{Op: "mkfifo", Path: path, Err: errors.ErrUnsupported}
}

// IsSystemVar says whether name is a variable that programs need to start and
// to find their files on Windows, where names are the same in either case.
func IsSystemVar(name string) bool {
	return slices.ContainsFunc(systemVars, func(v string) bool { return strings.EqualFold(v, name) })
}

var systemVars = []string{"PATH", "PATHEXT", "SystemRoot", "SystemDrive", "windir", "ComSpec", "USERPROFILE", "USERNAME", "APPDATA", "LOCALAPPDATA", "ProgramData", "ProgramFiles", "TEMP", "TMP"}
