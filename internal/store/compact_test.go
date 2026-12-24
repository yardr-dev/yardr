package store_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/store"
)

// Whoever waits for the store file's lock while a compaction replaces the
// file goes on with the file that is at the path, not with the one it
// opened, which by then has no name and is gone with its last reader.
func TestWaitingForTheLockFollowsTheReplacedFile(t *testing.T) {
	t.Parallel()
	// Each finishes with the store closed; "written after" must then be in
	// the file the path names.
	for name, wait := range map[string]func(path string) error{
		"open": func(path string) error {
			s, err := store.Open(path, agents.Catalogue())
			if err != nil {
				return err
			}
			_, err = s.CreateBead(context.Background(), store.NewBead{Title: "written after"}, "me")
			return errors.Join(err, s.Close(context.Background()))
		},
		// The replacement already holds the bead: a compaction of the old
		// file would put a store without it in its place.
		"compact": func(path string) error {
			_, err := store.Compact(path)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "yard.db")
			replacement := path + ".replacement"
			writeStore(t, path, "written before")
			titles := []string{"written before"}
			if name == "compact" {
				titles = append(titles, "written after")
			}
			writeStore(t, replacement, titles...)

			// The lock a compaction holds until its copy is in place.
			holder, err := bolt.Open(path, 0o600, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Close()
			old, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- wait(path) }()
			// The holder's descriptor and the waiter's.
			for openDescriptors(t, old) < 2 {
				select {
				case err := <-done:
					t.Fatalf("returned while the file was locked: %v", err)
				case <-time.After(time.Millisecond):
				}
			}
			if err := os.Rename(replacement, path); err != nil {
				t.Fatal(err)
			}
			if err := holder.Close(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}

			s, err := store.Open(path, agents.Catalogue())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close(context.Background())
			beads, err := s.ListBeads(context.Background(), store.BeadFilter{})
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]bool{}
			for _, b := range beads {
				got[b.Title] = true
			}
			if !got["written before"] || !got["written after"] {
				t.Fatalf("the store at the path holds %v, want the beads written before and after", got)
			}
		})
	}
}

// A compaction shares the file with nobody, a reader included: two that
// read it side by side would each put a copy in its place, the second over
// whatever a server had written to the first.
func TestCompactRefusesAFileBeingRead(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "yard.db")
	writeStore(t, path, "kept")
	reader, err := bolt.Open(path, 0o600, &bolt.Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := store.Compact(path); !errors.Is(err, store.ErrLocked) {
		t.Fatalf("compact of a file being read: %v, want ErrLocked", err)
	}
}

// writeStore makes a store file at path with a bead of each title.
func writeStore(t *testing.T, path string, titles ...string) {
	t.Helper()
	s, err := store.Open(path, agents.Catalogue())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	for _, title := range titles {
		if _, err := s.CreateBead(context.Background(), store.NewBead{Title: title}, "me"); err != nil {
			t.Fatal(err)
		}
	}
}

// openDescriptors counts this process's descriptors of the file: how a
// test sees that a call waiting for a lock has opened the file already.
func openDescriptors(t *testing.T, file os.FileInfo) int {
	t.Helper()
	want := file.Sys().(*syscall.Stat_t)
	// Linux and macOS both list a process's own descriptors here.
	fds, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range fds {
		fd, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		var st syscall.Stat_t
		if syscall.Fstat(fd, &st) == nil && st.Dev == want.Dev && st.Ino == want.Ino {
			n++
		}
	}
	return n
}
