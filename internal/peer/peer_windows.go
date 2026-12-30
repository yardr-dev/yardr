package peer

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

// sioAFUnixGetPeerPID is SIO_AF_UNIX_GETPEERPID of the Windows SDK's afunix.h,
// _WSAIOR(IOC_VENDOR, 256), which x/sys/windows does not have.
const sioAFUnixGetPeerPID = windows.IOC_OUT | windows.IOC_VENDOR | 256

// Windows reports the pid of the process that connected through a socket
// ioctl. The pid alone proves nothing once its process is gone, so a peer that
// has exited, that the OS will not describe, or whose pane's job cannot be
// asked is no known peer.
func peerPID(fd int) (int, error) {
	var pid uint32
	// The length it answers is 0 on the builds that have been tried, so it
	// says nothing of whether the pid was written; a pid of 0 does.
	var n uint32
	if err := windows.WSAIoctl(windows.Handle(fd), sioAFUnixGetPeerPID, nil, 0,
		(*byte)(unsafe.Pointer(&pid)), uint32(unsafe.Sizeof(pid)), &n, nil, 0); err != nil {
		return 0, err
	}
	if pid == 0 {
		return 0, nil
	}
	st, err := stat(int(pid))
	if err != nil {
		return 0, err
	}
	if st.State == 'Z' {
		return 0, fmt.Errorf("pid %d has exited", pid)
	}
	if _, err := tiedTo(int(pid)); err != nil {
		return 0, err
	}
	return int(pid), nil
}

func HaveStat() bool { return true }

// proc is one row of the system's process table: the pid the process was
// created under, and when it was created, as a FILETIME.
type proc struct {
	ppid    int
	created int64
}

// start is a FILETIME (100 ns units since 1601) as microseconds since 1970. A
// start time is kept in a session's handle, which is JSON read back as
// float64s: a FILETIME has more digits than one holds, this has not.
func start(filetime int64) uint64 {
	return uint64(max(0, filetime-116444736000000000) / 10)
}

// processes is the system's process table. It is one read that needs no
// access to any of the processes, so none can hide its parent from it by
// denying access to itself, as it could where each is opened and asked.
func processes() (map[int]proc, error) {
	// Words, not bytes, so that the rows are aligned; and not a slice of rows,
	// since a row holds addresses that are no pointers of this process.
	buf := make([]uint64, 1<<16)
	for {
		size := uint32(len(buf) * 8)
		var need uint32
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), size, &need)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) {
			return nil, fmt.Errorf("the process table: %w", err)
		}
		// Room for the processes that start before the next read.
		buf = make([]uint64, max(need, size)/8+1<<13)
	}
	ps := map[int]proc{}
	for at := uintptr(0); ; {
		row := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Add(unsafe.Pointer(&buf[0]), at))
		ps[int(row.UniqueProcessID)] = proc{ppid: int(row.InheritedFromUniqueProcessID), created: row.CreateTime}
		if row.NextEntryOffset == 0 {
			return ps, nil
		}
		at += uintptr(row.NextEntryOffset)
	}
}

// Parents is the parent of every process that has one, by pid. A process keeps
// the pid of a parent that is gone, so one younger than its child is another
// process that got the pid.
func Parents() (map[int]int, error) {
	ps, err := processes()
	if err != nil {
		return nil, err
	}
	parents := map[int]int{}
	for pid, p := range ps {
		if above, ok := ps[p.ppid]; ok && p.ppid != pid && above.created <= p.created {
			parents[pid] = p.ppid
		}
	}
	return parents, nil
}

// open opens the process pid. OpenProcess takes a pid that is up to three
// above a process's for that process's, so the pid is checked.
func open(pid int, access uint32) (windows.Handle, error) {
	h, err := windows.OpenProcess(access|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, err
	}
	if id, err := windows.GetProcessId(h); err != nil || int(id) != pid {
		windows.CloseHandle(h)
		return 0, fmt.Errorf("pid %d: %w", pid, fs.ErrNotExist)
	}
	return h, nil
}

// created is when the process h was created, as a FILETIME.
func created(h windows.Handle) (int64, error) {
	var c, e, k, u windows.Filetime
	if err := windows.GetProcessTimes(h, &c, &e, &k, &u); err != nil {
		return 0, err
	}
	return int64(c.HighDateTime)<<32 | int64(c.LowDateTime), nil
}

// stat reads the process table. A process is running (R) or has exited while
// someone still holds a handle to it (Z), which is Windows's zombie. Windows
// gives an orphan no new parent: it keeps the pid of the one that is gone,
// which may be another process's by now. So a parent is one only where it is
// there and is no younger than the child; otherwise there is none (0).
func stat(pid int) (Stat, error) {
	if pid <= 0 {
		return Stat{}, fmt.Errorf("pid %d: %w", pid, fs.ErrNotExist)
	}
	var tty uint64
	// While the handle is open no other process can get the pid. A process
	// that may not be opened is described by the table alone.
	if h, err := open(pid, windows.SYNCHRONIZE); err == nil {
		defer windows.CloseHandle(h)
		if ev, err := windows.WaitForSingleObject(h, 0); err == nil && ev == windows.WAIT_OBJECT_0 {
			c, err := created(h)
			if err != nil {
				return Stat{}, fmt.Errorf("pid %d: %w", pid, err)
			}
			return Stat{State: 'Z', Start: start(c)}, nil
		}
		tty = console(h)
	}
	ps, err := processes()
	if err != nil {
		return Stat{}, err
	}
	p, ok := ps[pid]
	if !ok {
		return Stat{}, fmt.Errorf("pid %d: %w", pid, fs.ErrNotExist)
	}
	st := Stat{State: 'R', Start: start(p.created), TTY: tty}
	if above, ok := ps[p.ppid]; ok && p.ppid != pid && above.created <= p.created {
		st.PPID = p.ppid
	}
	return st, nil
}

// console is the pid of the process that hosts h's console, 0 where it has
// none. The two low bits are flags. Microsoft does not document this query,
// so a failure is no console, which ties the process to no pane.
func console(h windows.Handle) uint64 {
	var host uintptr
	if err := windows.NtQueryInformationProcess(h, windows.ProcessConsoleHostProcess, unsafe.Pointer(&host), uint32(unsafe.Sizeof(host)), nil); err != nil {
		return 0
	}
	return uint64(host &^ 3)
}

// maxEnviron bounds what is read of an environment, whose size is what its
// process says it is.
const maxEnviron = 1 << 20

// environ reads the environment out of the process's own memory, through its
// PEB, and answers it as UTF-8. It is the environment the process has now: it
// can change what is read here, as it can on Unix by writing over it.
func environ(pid int) ([]byte, error) {
	h, err := open(pid, windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ)
	if err != nil {
		return nil, fmt.Errorf("pid %d: environment: %w", pid, err)
	}
	defer windows.CloseHandle(h)
	// PROCESS_BASIC_INFORMATION, with the other process's addresses as
	// numbers: as pointers the garbage collector would take them for its own.
	var info struct{ exit, peb, affinity, priority, pid, ppid uintptr }
	if err := windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation, unsafe.Pointer(&info), uint32(unsafe.Sizeof(info)), nil); err != nil {
		return nil, fmt.Errorf("pid %d: environment: %w", pid, err)
	}
	word := func(at uintptr) (v uintptr) {
		if err == nil {
			err = windows.ReadProcessMemory(h, at, (*byte)(unsafe.Pointer(&v)), unsafe.Sizeof(v), nil)
		}
		return v
	}
	params := word(info.peb + unsafe.Offsetof(windows.PEB{}.ProcessParameters))
	at := word(params + unsafe.Offsetof(windows.RTL_USER_PROCESS_PARAMETERS{}.Environment))
	size := word(params + unsafe.Offsetof(windows.RTL_USER_PROCESS_PARAMETERS{}.EnvironmentSize))
	if err != nil {
		return nil, fmt.Errorf("pid %d: environment: %w", pid, err)
	}
	units := make([]uint16, min(size, maxEnviron)/2)
	if len(units) == 0 {
		return nil, nil
	}
	defer clear(units)
	if err := windows.ReadProcessMemory(h, at, (*byte)(unsafe.Pointer(&units[0])), uintptr(len(units)*2), nil); err != nil {
		return nil, fmt.Errorf("pid %d: environment: %w", pid, err)
	}
	// Room for the longest encoding, so that no copy is left behind uncleared.
	out := make([]byte, 0, len(units)*utf8.UTFMax)
	for i := 0; i < len(units); i++ {
		r := rune(units[i])
		if utf16.IsSurrogate(r) && i+1 < len(units) {
			i++
			r = utf16.DecodeRune(r, rune(units[i]))
		}
		out = utf8.AppendRune(out, r)
	}
	return out, nil
}

func envBlock(b []byte) []byte { return b }

// group is unsupported: Windows has no process group that can be listed.
func group(int) ([]Member, error) { return nil, errors.ErrUnsupported }

// A pane's job object stands in for the session its shell would lead on Unix.
// What a process in a job starts is in the job, whatever becomes of its
// parent, and a job that does not allow a breakaway is left by none of them.

const jobObjectQuery = 0x0004 // JOB_OBJECT_QUERY

var (
	kernel32            = windows.NewLazySystemDLL("kernel32.dll")
	procOpenJobObject   = kernel32.NewProc("OpenJobObjectW")
	procCreateJobObject = kernel32.NewProc("CreateJobObjectW")
)

// jobName names the job of the pane whose shell is pid. It is a global name,
// since a yard's server may run in another logon session than the pane, and
// has the start time in it, so that a later process with the pid has another.
func jobName(pid int, start uint64) *uint16 {
	name, _ := windows.UTF16PtrFromString(`Global\yardr-pane-` + strconv.Itoa(pid) + "-" + strconv.FormatUint(start, 10))
	return name
}

// Tie puts the shell of a pane in a job of its own, so that what it starts
// from then on is known as the pane's (Lineage) after its parents have exited.
// Call it before an agent is started in the shell, and start none where it
// fails. The shell is given a handle to the job, which keeps the name for as
// long as the shell runs, whatever becomes of the process that called Tie.
func Tie(pid int) error {
	fail := func(err error) error { return fmt.Errorf("tying pane shell %d to a job: %w", pid, err) }
	h, err := open(pid, windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_DUP_HANDLE)
	if err != nil {
		return fail(err)
	}
	defer windows.CloseHandle(h)
	c, err := created(h)
	if err != nil {
		return fail(err)
	}
	in, err := jobMembers(pid, start(c))
	if err != nil {
		return fail(err)
	}
	if slices.Contains(in, pid) {
		return nil
	}
	job, err := createJob(jobName(pid, start(c)))
	if err != nil {
		return fail(err)
	}
	defer windows.CloseHandle(job)
	var kept windows.Handle
	if err := windows.DuplicateHandle(windows.CurrentProcess(), job, h, &kept, jobObjectQuery, false, 0); err != nil {
		return fail(err)
	}
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		return fail(err)
	}
	return nil
}

// createJob makes a job of this name and refuses one that is there already.
// It is called itself, since x/sys's wrapper drops the error that says so.
func createJob(name *uint16) (windows.Handle, error) {
	r, _, err := procCreateJobObject.Call(0, uintptr(unsafe.Pointer(name)))
	if r == 0 {
		return 0, err
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		windows.CloseHandle(windows.Handle(r))
		return 0, err
	}
	return windows.Handle(r), nil
}

// leaders are the shells tiedTo answers, and none where it fails: a caller for
// which it fails is refused when it connects (peerPID).
func leaders(pid int) []int {
	out, _ := tiedTo(pid)
	return out
}

// tiedTo are the shells whose pane's job (Tie) the process pid is in, the
// innermost, which is the one started last, first.
func tiedTo(pid int) ([]int, error) {
	ps, err := processes()
	if err != nil {
		return nil, err
	}
	var out []int
	for p, pr := range ps {
		in, err := jobMembers(p, start(pr.created))
		if err != nil {
			return nil, err
		}
		if slices.Contains(in, pid) && slices.Contains(in, p) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b int) int {
		if ps[a].created != ps[b].created {
			return int(max(-1, min(1, ps[b].created-ps[a].created)))
		}
		return b - a
	})
	return out, nil
}

// jobMembers are the processes in the job of the pane whose shell is pid,
// those in a job within it too; none where there is no such job. The job is
// asked, not the process, which could deny access to itself.
func jobMembers(pid int, start uint64) ([]int, error) {
	r, _, err := procOpenJobObject.Call(jobObjectQuery, 0, uintptr(unsafe.Pointer(jobName(pid, start))))
	if r == 0 {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil, nil
		}
		return nil, fmt.Errorf("the job of pane shell %d: %w", pid, err)
	}
	job := windows.Handle(r)
	defer windows.CloseHandle(job)
	// JOBOBJECT_BASIC_PROCESS_ID_LIST: two 32-bit counts, of the processes
	// there are and of those listed, then the pids, each a word.
	const head = 8 / unsafe.Sizeof(uintptr(0))
	for n := head + 256; n < 1<<20; n *= 2 {
		buf := make([]uintptr, n)
		err := windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&buf[0])), uint32(n*unsafe.Sizeof(buf[0])), nil)
		counts := (*[2]uint32)(unsafe.Pointer(&buf[0]))
		if errors.Is(err, windows.ERROR_MORE_DATA) || err == nil && counts[1] < counts[0] {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("the job of pane shell %d: %w", pid, err)
		}
		out := make([]int, counts[1])
		for i := range out {
			out[i] = int(buf[int(head)+i])
		}
		return out, nil
	}
	return nil, fmt.Errorf("the job of pane shell %d lists no end of processes", pid)
}
