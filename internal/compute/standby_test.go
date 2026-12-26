package compute

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStandby(t *testing.T) {
	t.Parallel()
	ctx, home := t.Context(), t.TempDir()
	p := New(home, idle).ForYard(t.TempDir())
	other := New(home, idle).ForYard(t.TempDir())
	path := filepath.Join(p.dir, "standby")
	for _, why := range []string{"", "BUSY", " manual", "busy\n", "tv", "idle", "private-canary"} {
		if _, err := p.EnterStandby(ctx, why); err == nil || strings.Contains(err.Error(), "canary") || other.Standby() {
			t.Fatalf("accepted or echoed an invalid reason: %v", err)
		}
	}
	check(t, p.Set(ctx, "2", "me", ""))
	now := time.Now().UTC()
	p.now = func() time.Time { return now }
	s, err := p.EnterStandby(ctx, "manual")
	check(t, err)
	if !other.Standby() || s.Since != now || s.Reason != "manual" {
		t.Fatal(s)
	}
	before, err := os.Open(path)
	check(t, err)
	defer before.Close()
	old, err := before.Stat()
	check(t, err)
	now = now.Add(time.Hour)
	for _, why := range []string{"manual", "busy", "battery", "maintenance"} {
		got, err := p.EnterStandby(ctx, why)
		check(t, err)
		info, err := os.Stat(path)
		check(t, err)
		if os.SameFile(old, info) != (why == "manual") || got.Since != s.Since || got.Reason != why {
			t.Fatalf("standby update: %v", got)
		}
	}
	var first Standby
	check(t, json.NewDecoder(before).Decode(&first))
	if first != *s {
		t.Fatalf("overwrote a published marker: %v", first)
	}
	data, err := os.ReadFile(path)
	check(t, err)
	var fields map[string]any
	check(t, json.Unmarshal(data, &fields))
	if len(fields) != 2 || fields["reason"] != "maintenance" || fields["since"] != s.Since.Format(time.RFC3339Nano) {
		t.Fatalf("unexpected marker fields: %v", fields)
	}
	// A final gate can take even the whole count during standby.
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, release, err := other.TakeAll(wait, "gate")
	check(t, err)
	status, err := p.Status(ctx)
	check(t, err)
	check(t, release())
	if status.Held != 1 || status.Effective != 2 || status.Standby == nil || status.Standby.Reason != "maintenance" {
		t.Fatal(status)
	}
	check(t, other.Resume(ctx))
	check(t, p.Resume(ctx))
	if l := list(t, p); p.Standby() || l.Standby != nil || l.Effective != 2 || l.Auto {
		t.Fatal(l)
	}
}

func TestWaitDrainedWaitsForWaiters(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := New(t.TempDir(), idle).ForYard(t.TempDir())
	if _, err := p.EnterStandby(ctx, "maintenance"); err != nil {
		t.Fatal(err)
	}
	list(t, p) // Create the locks Status reads before the waiter arrives.
	waiter := p.ask(Request{Class: "build", Weight: 1, Command: "queued"})
	waiter.path = filepath.Join(p.dir, "waiting", waiter.key())
	if err := waiter.publish(p); err != nil {
		t.Fatal(err)
	}
	// A queued waiter holds its file locked, as a blocked Take does; closing
	// the file and removing it is the waiter leaving the queue.
	leave := func() {
		t.Helper()
		if err := waiter.file.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(waiter.path); err != nil {
			t.Fatal(err)
		}
	}
	if s, err := p.Status(ctx); err != nil || s.Held != 0 || s.Waiting != 1 {
		t.Fatalf("waiter not queued: %v %v", s, err)
	}
	quiet := func(context.Context) (bool, error) { return false, nil }
	blocked, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := p.WaitDrained(blocked, quiet); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("drained with a waiter queued: %v", err)
	}
	leave()
	clear, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := p.WaitDrained(clear, quiet); err != nil {
		t.Fatalf("not drained after the waiter left: %v", err)
	}
}

func TestStandbyLockAndDamage(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := New(t.TempDir(), idle).ForYard(t.TempDir())
	_, err := p.EnterStandby(ctx, "busy")
	check(t, err)
	lock, err := p.grantLock(ctx)
	check(t, err)
	defer lock.Close()
	stop, cancel := context.WithCancel(ctx)
	cancel()
	_, err = p.EnterStandby(stop, "battery")
	if !errors.Is(err, context.Canceled) || !errors.Is(p.Resume(stop), context.Canceled) || !p.Standby() {
		t.Fatal("standby and resume must take the grant lock")
	}
	check(t, lock.Close())
	path := filepath.Join(p.dir, "standby")
	check(t, os.WriteFile(path, []byte(`{"since":"2026-01-01T00:00:00Z","reason":"private-canary"}`), 0600))
	if l, err := p.List(ctx); err == nil || strings.Contains(err.Error()+l.String(), "canary") || !p.Standby() {
		t.Fatalf("damaged marker: %v %v", l, err)
	}
	if release, err := p.BeginIntake(); release != nil || err != nil {
		t.Fatal("damaged marker let work through", err)
	}
	// Reading the marker is never part of a grant.
	_, release, err := p.TakeAll(ctx, "gate")
	check(t, err)
	check(t, release())
	check(t, p.Resume(ctx))
	if l := list(t, p); l.Standby != nil || !l.Auto || l.Effective < 1 {
		t.Fatal(l)
	}
}
