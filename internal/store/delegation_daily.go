package store

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

// What the yardmaster changed on its own word reaches the operator in one mail at
// the next 08:00, a timer of the yard's own (design yardr-6g18 3.1). Its one row
// has the first record the mail tells: <due RFC3339> NUL NUL <id> -> askDefaultRow.
var bOwnRuns = []byte("own_runs")

func init() { allBuckets = append(allBuckets, bOwnRuns) }

// nextMorning is the first 08:00 after at in at's zone, by the calendar and not by
// hours added, so that a change of the clocks moves nothing.
func nextMorning(at time.Time) time.Time {
	y, m, d := at.Date()
	if due := time.Date(y, m, d, 8, 0, 0, 0, at.Location()); due.After(at) {
		return due
	}
	return time.Date(y, m, d+1, 8, 0, 0, 0, at.Location())
}

// ownRunWaits leaves the record id to the daily mail: one that waits already reads
// every record from its first on.
func (w *wtx) ownRunWaits(id uint64) error {
	if k, _ := w.Bucket(bOwnRuns).Cursor().First(); k != nil {
		return nil
	}
	by := nextMorning(now().Local()).UTC()
	return put(w.Tx, bOwnRuns, askDefaultKey(by, "", id), askDefaultRow{Ask: id, By: by})
}

// raiseOwnRuns is FireTimers' part that sends the daily mail due at at, or says when
// it is due. The row goes in the write that sends it, so two passes send one.
func (s *Store) raiseOwnRuns(at time.Time) (next *time.Time, err error) {
	var due []askDefaultDue
	if err := s.read(func(tx *bolt.Tx) (err error) {
		due, next, err = askRowsDue(tx, bOwnRuns, at)
		return err
	}); err != nil || len(due) == 0 {
		return next, err
	}
	return nil, s.write(func(w *wtx) error { return w.tellOwnRuns(due[0]) })
}

func (w *wtx) tellOwnRuns(d askDefaultDue) error {
	if w.Bucket(bOwnRuns).Get([]byte(d.key)) == nil {
		return nil // another pass has sent it since this one read it
	}
	to, err := operatorIn(w.Tx)
	if err != nil {
		return err
	}
	var recs []Delegation
	c := w.Bucket(bDelegations).Cursor()
	for k, raw := c.Seek([]byte(seqKey(d.Ask))); k != nil; k, raw = c.Next() {
		var rec Delegation
		if err := json.Unmarshal(raw, &rec); err != nil {
			return fmt.Errorf("%s/%q: %w", bDelegations, k, err)
		}
		if rec.Mail == 0 && w.store.hasWayBack(rec) {
			recs = append(recs, rec)
		}
	}
	if len(recs) > 0 {
		to = or(to, recs[len(recs)-1].For)
		if err := w.event("", "mail", "yard", map[string]any{"to": to, "to_user": true, "text": ownRunsMail(recs)}); err != nil {
			return err
		}
	}
	return w.Bucket(bOwnRuns).Delete([]byte(d.key))
}

// hasWayBack reads whether rec has a way back, from its blob where that holds the
// body. A record with none was mailed at once. A blob that does not read is told.
func (s *Store) hasWayBack(rec Delegation) bool {
	if rec.Blob == nil {
		return rec.Back != ""
	}
	var body DelegatedBody
	raw, err := os.ReadFile(s.BlobPath(rec.Blob.Hash))
	return err != nil || json.Unmarshal(raw, &body) != nil || body.Back != ""
}

// ownRunsMail is the daily mail: a line to a record, within MaxMailBytes. A line
// that does not fit is left out whole, and counted.
func ownRunsMail(recs []Delegation) string {
	const more, tail = "\nand %d more: yardr delegation list", "\nEach one whole, with its way back: yardr delegation show <number>"
	text, left := fmt.Sprintf("The yardmaster changed %s on its own since the last mail:", countNoun(len(recs), "thing")), 0
	for _, rec := range recs {
		what := rec.Of + ": " + rec.changed()
		if !plainLine(what) {
			what = strconv.Quote(what) // a value forges no line of the mail
		}
		line := fmt.Sprintf("\n  %d  %s    %s", rec.ID, what, rec.Reason())
		if len(text)+len(line)+len(more)+len(tail)+len(strconv.Itoa(len(recs))) > MaxMailBytes {
			left++
			continue
		}
		text += line
	}
	if left > 0 {
		text += fmt.Sprintf(more, left)
	}
	return text + tail
}

// changed is what rec changed, in the words of the daily mail. Only the settings
// named here show their values: free args that stood before can hold anything.
func (rec Delegation) changed() string {
	if rec.Blob != nil {
		return "in the record"
	}
	var words []string
	for _, c := range rec.Changes {
		was, is := "unset", "unset"
		if c.Had && c.Was != "" {
			was = c.Was
		}
		if c.Has && c.Is != "" {
			is = c.Is
		}
		switch {
		case c.Key == "--runner" && !c.Had:
			return "new"
		case c.Key == "route" && c.Had && c.Has:
			return "changed"
		case c.Key == "route":
			return map[bool]string{true: "added", false: "removed"}[c.Has]
		case c.Key == MaxSessionsSetting: // which the record's Of names
			words = append(words, was+" → "+is)
		case slices.Contains([]string{"kind", "model", "effort", "--limit", "base"}, c.Key):
			words = append(words, c.Key+" "+was+" → "+is)
		default:
			words = append(words, c.Key)
		}
	}
	return or(strings.Join(words, ", "), "nothing")
}
