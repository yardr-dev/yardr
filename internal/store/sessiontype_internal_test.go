package store

import (
	"context"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"
)

type typesNothing struct{ t *testing.T }

func (typesNothing) Program(context.Context, map[string]any) (string, error) { return "", nil }

func (f typesNothing) Type(context.Context, map[string]any, Typing, bool, func() error) error {
	f.t.Error("a call whose event was not written was typed")
	return nil
}

// Nothing is typed when the event that says a call was made cannot be written.
func TestTypeSessionWithNoEventTypesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := searchYard(t)
	s.SetTypist(typesNothing{t})
	if _, err := s.PutCrew(ctx, CrewMember{Name: "yardmaster", Runner: "herdr"}, "me"); err != nil {
		t.Fatal(err)
	}
	if err := s.CrewStartedFor(ctx, "yardmaster", "", map[string]any{"pane": "p1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bSettings).Put([]byte(OperatorSetting), []byte("{")) }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TypeSession(ctx, "yardmaster", Typing{Kind: "key"}); err == nil || !strings.Contains(err.Error(), "nothing was typed, since the call could not be recorded") {
		t.Errorf("TypeSession = %v, want it to say that nothing was typed", err)
	}
}
