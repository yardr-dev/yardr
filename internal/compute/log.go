package compute

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type record struct {
	Ticket
	Ended   int64  `json:"ended"`
	Actor   string `json:"actor,omitempty"`
	Tickets string `json:"tickets,omitempty"`
}

func (p *Pool) end(path string, t Ticket) error {
	if err := p.appendLog(record{Ticket: t}); err != nil {
		return err
	}
	return os.Remove(path)
}

func (p *Pool) appendLog(r record) error {
	f, err := os.OpenFile(filepath.Join(p.dir, "log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	r.Ended = p.now().UnixNano()
	return json.NewEncoder(f).Encode(r)
}

// A process can die after appending but before removing its ticket.
// Keep the first end for each id. Count changes have no ticket id.
func readLog(lines *bufio.Scanner, since int64) ([]record, error) {
	seen := make(map[string]bool)
	var records []record
	for lines.Scan() {
		var r record
		if json.Unmarshal(lines.Bytes(), &r) != nil || r.Ended < since {
			continue
		}
		if r.ID != "" {
			if seen[r.ID] {
				continue
			}
			seen[r.ID] = true
		}
		records = append(records, r)
	}
	return records, lines.Err()
}

// A ticket cleared as dead by the scan must already be in the log we
// read. Copy the log under the same locks, then let callers take and
// release tickets while we decode it.
func (p *Pool) history(ctx context.Context) (List, []byte, error) {
	grant, err := p.grantLock(ctx)
	if err != nil {
		return List{}, nil, err
	}
	defer grant.Close()
	log, err := p.lock(ctx, "log.lock")
	if err != nil {
		return List{}, nil, err
	}
	defer log.Close()
	l, err := p.tickets()
	if err != nil {
		return List{}, nil, err
	}
	b, err := os.ReadFile(filepath.Join(p.dir, "log"))
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return l, b, err
}

// Queued returns the time session spent waiting for tickets up to now.
// Several commands can wait through the same stretch of a session.
func (p *Pool) Queued(ctx context.Context, session string, now time.Time) (time.Duration, error) {
	l, b, err := p.history(ctx)
	if err != nil {
		return 0, err
	}
	rows, err := readLog(bufio.NewScanner(bytes.NewReader(b)), 0)
	if err != nil {
		return 0, err
	}
	type wait struct{ start, end int64 }
	var waits []wait
	until := now.UnixNano()
	add := func(t Ticket, end int64) {
		if t.ID == "" || t.Session != session {
			return
		}
		waits = append(waits, wait{t.Asked, min(end, until)})
	}
	for _, t := range l.Waiting {
		add(t, until)
	}
	for _, t := range l.Held {
		add(t, t.Granted)
	}
	for _, r := range rows {
		add(r.Ticket, cmp.Or(r.Granted, r.Ended))
	}
	slices.SortFunc(waits, func(a, b wait) int { return cmp.Compare(a.start, b.start) })
	var total, through int64
	for _, w := range waits {
		if start := max(through, w.start); w.end > start {
			total += w.end - start
			through = w.end
		}
	}
	return time.Duration(total), nil
}

// Standing is the line as it stands: the waiter first in it, who holds the
// tickets, and how long nothing has moved it.
type Standing struct {
	First Ticket
	Held  []Ticket
	For   time.Duration
}

// Standing reads the line at now. It is the zero value with nobody waiting or
// with the queue turned off. The line has stood since the first waiter asked,
// or since the latest grant if that came later: a grant is what moves it, the
// one a changed count lets through included. Completed grants stay in the log,
// so a ticket that finishes before the next read still starts the line anew.
// Like history it takes no reading of the machine.
func (p *Pool) Standing(ctx context.Context, now time.Time) (Standing, error) {
	l, history, err := p.history(ctx)
	if err != nil || len(l.Waiting) == 0 {
		return Standing{}, err
	}
	// count would take a reading of the machine, and off is all that is asked.
	setting, err := os.ReadFile(filepath.Join(p.dir, "tickets"))
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil || strings.TrimSpace(string(setting)) == "off" {
		return Standing{}, err
	}
	since := l.Waiting[0].Asked
	for _, t := range l.Held {
		since = max(since, t.Granted)
	}
	rows, err := readLog(bufio.NewScanner(bytes.NewReader(history)), 0)
	if err != nil {
		return Standing{}, err
	}
	for _, row := range rows {
		since = max(since, row.Granted)
	}
	return Standing{First: l.Waiting[0], Held: l.Held, For: max(0, now.Sub(time.Unix(0, since)))}, nil
}

// Most scans need only the oldest line. Replace the log under log.lock
// so no append can be lost while the retained lines are copied.
func (p *Pool) trimLog() error {
	path := filepath.Join(p.dir, "log")
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	cutoff := p.now().Add(-7 * 24 * time.Hour).UnixNano()
	lines := bufio.NewScanner(f)
	var first record
	if !lines.Scan() {
		return lines.Err()
	}
	if json.Unmarshal(lines.Bytes(), &first) == nil && first.Ended >= cutoff {
		return nil
	}
	records, err := readLog(lines, cutoff)
	if err != nil {
		return err
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, r := range records {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	return p.replace(path, b.Bytes())
}
