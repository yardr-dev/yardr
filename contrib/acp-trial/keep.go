package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// keep is what a chat knows from one opening to the next, in a file of its
// directory. Every change is on disk before it returns.
type keep struct {
	mu   sync.Mutex
	path string
	kept
}

type kept struct {
	Session string   `json:"session,omitempty"` // to take up again, once a turn has ended in it
	Handed  int      `json:"handed,omitempty"`  // the mail the agent was given and has not answered
	Outbox  []letter `json:"outbox,omitempty"`  // what the yard does not have yet, in order
}

func openKeep(dir string) (*keep, error) {
	k := &keep{path: filepath.Join(dir, "session.json")}
	b, err := os.ReadFile(k.path)
	if errors.Is(err, fs.ErrNotExist) {
		return k, nil
	} else if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &k.kept); err != nil {
		return nil, fmt.Errorf("read %s: %w", k.path, err)
	}
	return k, nil
}

// change edits what is kept and writes it.
func (k *keep) change(edit func(*kept)) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	edit(&k.kept)
	b, err := json.Marshal(k.kept)
	if err != nil {
		return err
	}
	return putNew(k.path, b)
}

// putNew puts a file in path's place whole. A link that stands there is
// replaced and not followed.
func putNew(path string, b []byte) error {
	if err := writeNew(path+".new", b); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// writeNew writes a file that is this program's own: what stood at path, which
// may be a link to elsewhere, is taken away first and never written through.
func writeNew(path string, b []byte) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Close())
}

func (k *keep) now() kept {
	k.mu.Lock()
	defer k.mu.Unlock()
	now := k.kept
	now.Outbox = append([]letter(nil), now.Outbox...)
	return now
}

var errChatOpen = errors.New("a chat with this crew member is open already: end that one first (Ctrl-D in its window)")

// lockChat takes the directory for one chat. The lock is the kernel's, so it
// goes with the process however that ends, and a file left behind locks
// nothing.
func lockChat(dir string) (release func(), err error) {
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errChatOpen
		}
		return nil, fmt.Errorf("lock %s: %w", f.Name(), err)
	}
	return func() { f.Close() }, nil
}
