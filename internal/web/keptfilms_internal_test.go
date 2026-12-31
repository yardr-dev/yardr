package web

import (
	"strings"
	"testing"
	"time"
)

func TestFilmTicketRejectsLongInputBeforeDecoding(t *testing.T) {
	key := filmKey{}
	ticket := strings.Repeat("A", 1<<20)
	now := time.Unix(1, 0)
	var hash string
	var ok bool
	allocs := testing.AllocsPerRun(10, func() {
		hash, ok = key.open("page", ticket, now)
	})
	if ok || hash != "" {
		t.Fatalf("a long ticket opened as %q", hash)
	}
	if allocs != 0 {
		t.Fatalf("checking a long ticket allocated %.1f times", allocs)
	}
}
