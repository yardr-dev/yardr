package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Standby is shared across yards. Only the fixed reasons can cross that boundary.
type Standby struct {
	Since  time.Time `json:"since"`
	Reason string    `json:"reason"`
}

const StandbyReasons = "manual, busy, battery or maintenance"

var errReason = errors.New("standby reason must be " + StandbyReasons)

func validReason(reason string) bool {
	switch reason {
	case "manual", "busy", "battery", "maintenance":
		return true
	}
	return false
}

// Standby checks only the name. Even a damaged marker pauses intake.
// A dispatcher without a compute pool has no host gate.
func (p *Pool) Standby() bool {
	if p == nil || p.dir == "" {
		return false
	}
	_, err := os.Lstat(filepath.Join(p.dir, "standby"))
	return !errors.Is(err, os.ErrNotExist)
}

func openSnapshot(path string, limit int64) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		f.Close()
		return nil, errors.New("invalid compute snapshot")
	}
	return f, nil
}

func (p *Pool) readStandby() (*Standby, error) {
	f, err := openSnapshot(filepath.Join(p.dir, "standby"), 1024)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read compute standby: %w", err)
	}
	defer f.Close()
	var s Standby
	dec := json.NewDecoder(io.LimitReader(f, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(&s) != nil || dec.Decode(new(any)) != io.EOF || s.Since.IsZero() || !validReason(s.Reason) {
		return nil, errors.New("invalid compute standby marker")
	}
	return &s, nil
}

func (p *Pool) EnterStandby(ctx context.Context, reason string) (*Standby, error) {
	if !validReason(reason) {
		return nil, errReason
	}
	lock, err := p.grantLock(ctx)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	s, err := p.readStandby()
	if err != nil {
		return nil, err
	}
	if s == nil {
		s = &Standby{Since: p.now().UTC()}
	} else if s.Reason == reason {
		return s, nil
	}
	s.Reason = reason
	data, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	return s, p.replace(filepath.Join(p.dir, "standby"), data)
}

func (p *Pool) Resume(ctx context.Context) error {
	_, err := p.ResumeStandby(ctx, nil)
	return err
}

// ResumeStandby reports whether the marker was removed. An unconditional
// resume can clear a damaged marker without reading it.
func (p *Pool) ResumeStandby(ctx context.Context, ifReason *string) (bool, error) {
	if ifReason != nil && !validReason(*ifReason) {
		return false, errReason
	}
	lock, err := p.grantLock(ctx)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	if ifReason != nil {
		s, err := p.readStandby()
		if err != nil || s == nil || s.Reason != *ifReason {
			return false, err
		}
	}
	dir, err := os.Open(p.dir)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	err = os.Remove(filepath.Join(p.dir, "standby"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, dir.Sync()
}

const intakeLock = "compute-intake.lock"

// BeginIntake covers the gap between checking standby and publishing a
// session. Quiet runs have no session, so keep their lock until they end.
// Both can proceed together. Neither holds grant.lock across a store call
// or a ticket wait. A nil release means standby won the race.
func (p *Pool) BeginIntake() (release func(), err error) {
	if p == nil {
		return func() {}, nil
	}
	f, err := os.OpenFile(filepath.Join(p.yard, intakeLock), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		f.Close()
		return nil, err
	}
	if p.Standby() {
		f.Close()
		return nil, nil
	}
	return func() { f.Close() }, nil
}

// IntakeBusy is checked before reading live sessions, so a claim that
// passed the gate is either holding the lock or visible in the store.
func (p *Pool) IntakeBusy() (bool, error) {
	f, err := openSnapshot(filepath.Join(p.yard, intakeLock), 0)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true, nil
	}
	return false, err
}

// WaitDrained takes no ticket and releases every lock between checks.
// Drained means no held ticket, no queued waiter and no pending intake.
// A finishing session may still need the whole pool for its gate.
func (p *Pool) WaitDrained(ctx context.Context, running func(context.Context) (bool, error)) error {
	for {
		if !p.Standby() {
			return errors.New("compute standby ended during drain")
		}
		busy, err := p.IntakeBusy()
		if err != nil {
			return err
		}
		if !busy {
			busy, err = running(ctx)
			if err != nil {
				return err
			}
		}
		if !busy {
			status, err := p.Status(ctx)
			if err != nil {
				return err
			}
			if status.Held == 0 && status.Waiting == 0 && status.Standby != nil {
				return ctx.Err()
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
