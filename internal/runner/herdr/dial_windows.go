package herdr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// dial opens herdr's API, which on Windows is a named pipe whose name is the
// path of the socket it has elsewhere; the file at that path is a marker.
//
// The names of pipes are one space for every account of the machine, and what
// goes through this one holds an env_file's secrets, so another account could
// take the name first and read them. The owner of the pipe has to be this user,
// or the Administrators, who own what an elevated process of the user's makes,
// and until that is known the other end may not act as this user either
// (SECURITY_IDENTIFICATION).
func dial(ctx context.Context, socket string) (io.ReadWriteCloser, error) {
	name := `\\.\pipe\` + socket
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	const flags = windows.FILE_FLAG_OVERLAPPED | windows.SECURITY_SQOS_PRESENT | windows.SECURITY_IDENTIFICATION
	for {
		h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, flags, 0)
		if err == nil {
			if err := ownPipe(h); err != nil {
				windows.CloseHandle(h)
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			return os.NewFile(uintptr(h), name), nil
		}
		// Every instance of the pipe is taken until herdr makes the next one.
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, &os.PathError{Op: "open", Path: name, Err: err}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// ownPipe is an error unless the pipe h is this user's.
func ownPipe(h windows.Handle) error {
	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read who owns it: %w", err)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return fmt.Errorf("it names no owner (%v)", err)
	}
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if !owner.Equals(me.User.Sid) && !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return fmt.Errorf("it belongs to %s and not to this user: refusing to send it anything", owner)
	}
	return nil
}
