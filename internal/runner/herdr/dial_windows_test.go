package herdr

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// servePipe has serve answer one client of the pipe that stands for socket.
func servePipe(t *testing.T, socket string, serve func(*os.File)) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(`\\.\pipe\` + socket)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED, windows.PIPE_TYPE_BYTE, 1, 4096, 4096, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	// A client that is there before the first read is connected without a
	// ConnectNamedPipe, which would only wait for one.
	f := os.NewFile(uintptr(h), "server")
	t.Cleanup(func() { f.Close() })
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	o := &windows.Overlapped{HEvent: ev}
	if err := windows.ConnectNamedPipe(h, o); err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
		t.Fatal(err)
	}
	go func() {
		if _, err := windows.WaitForSingleObject(ev, 30_000); err == nil {
			serve(f)
		}
	}()
}

// A call goes over herdr's named pipe and comes back, and a pipe that is not
// there is an error that says so.
func TestCallOverAPipe(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "herdr.sock")
	h := &Herdr{Socket: socket}
	if _, err := h.call(context.Background(), "ping", nil); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("with no pipe: %v", err)
	}
	servePipe(t, socket, func(f *os.File) {
		line, err := bufio.NewReader(f).ReadString('\n')
		if err != nil {
			t.Errorf("the request: %v", err)
		}
		fmt.Fprintf(f, `{"id":"yard-ping","result":{"got":%q}}`+"\n", line)
	})
	got, err := h.call(context.Background(), "ping", map[string]any{"a": 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("answer %s", got)
}

// The end of a call's context ends its wait for an answer that never comes.
func TestCallOverAPipeEndsWithItsContext(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "herdr.sock")
	over := make(chan struct{})
	defer close(over)
	servePipe(t, socket, func(*os.File) { <-over })
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	ended := make(chan error, 1)
	go func() {
		_, err := (&Herdr{Socket: socket}).call(ctx, "ping", nil)
		ended <- err
	}()
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("a call nothing answered succeeded")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the call outlived its context")
	}
}
