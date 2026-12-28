package store

import (
	"context"

	bolt "go.etcd.io/bbolt"
)

// A card given more options (askadd.go) reaches a linked yard that holds a
// copy of it as two messages, the new ask and then the settle of the old one.
// The new ask's message names the one it stands in for (peerAsk.Replaces), so
// that yard owes the new question what it still owed the old one, and the
// person's phone rings once for the card however often options are added.

// replacesKey is the context key of the ask that the one being filed stands
// in for.
type replacesKey struct{}

// replacing is ctx for filing an ask in the place of the ask seq of the same
// bead (AddAskOptions), so that each copy of it names the message it replaces.
// Only this process can set it, as with ofCardAgent.
func replacing(ctx context.Context, seq uint64) context.Context {
	return context.WithValue(ctx, replacesKey{}, seq)
}

// replacedCopy is the id of the message that carried to name, at the peer with
// key, the ask that the one being filed replaces, or "" where it replaces none
// or no copy of that one went there. A failed read is none: settleCopies reads
// the same record later in this write and returns the error.
func replacedCopy(ctx context.Context, tx *bolt.Tx, uuid, key, name string) string {
	seq, ok := ctx.Value(replacesKey{}).(uint64)
	if !ok {
		return ""
	}
	var copies []askCopy
	if _, err := get(tx, bAskCopies, join(uuid, seqKey(seq)), &copies); err != nil {
		return ""
	}
	for _, c := range copies {
		if c.Key == key && c.Name == name {
			return c.Message
		}
	}
	return ""
}

// deliverAsk keeps the ask m brought from p as a foreign ask, keyed by the
// peer's key, and logs its arrival as a noted event naming the foreign
// bead bead@peer, which clients receive as stored: footplate re-reads
// UserAsks on it with no change. The peer part is this yard's own name for
// the link, which the sender cannot choose. The yard that takes a question
// into a person's queue tells them of it outside the yard (queueAskPush),
// but one that takes the place of a question open there is owed only what
// that one still was (carryReplaced).
func (w *wtx) deliverAsk(p *Peer, m PeerMessage, ask *peerAsk) error {
	// As an ask written here: a run of spaces in a line would pad it to
	// the terminal's width on the card, so another yard's words fold too.
	ask.Ask.Question = foldQuestion(ask.Ask.Question)
	for i, line := range ask.Ask.Context {
		ask.Ask.Context[i] = foldSpaces(line)
	}
	// Before the new ask is kept, so that a message naming itself replaces
	// nothing.
	carry, err := w.carryReplaced(p, ask)
	if err != nil {
		return err
	}
	rec := foreignAsk{
		Message: m.ID, Key: p.Key, To: ask.To, From: ask.From,
		Bead: ask.Bead, Title: ask.Title, Topic: ask.Topic, Stage: ask.Stage,
		Labels: ask.Labels, Body: ask.Body, Seq: ask.Seq, Since: ask.Since,
		Ask: ask.Ask, About: ask.About, TakenAt: now(),
	}
	key := join(p.Key, m.ID)
	if err := put(w.Tx, bPeerAsks, key, rec); err != nil {
		return err
	}
	if err := w.event(ask.Bead+"@"+p.Name, "noted", ask.From+"@"+p.Name, map[string]any{"ask": ask.Seq}); err != nil {
		return err
	}
	if carry != nil {
		return carry(Push{AskKey: key})
	}
	if err := w.queueAskPush(ask.To, "", 0, key); err != nil {
		return err
	}
	return w.queueFootAsk(ask.To, "", 0, key)
}

// carryReplaced is carryTelling for the question that ask replaces. It is nil,
// and ask is told of as any other, where this yard took no such question from
// p, where that one is of another asker, bead or person, and where it is not
// open in the person's queue now: they answered, declined or put it aside, or
// it ended where it was asked.
func (w *wtx) carryReplaced(p *Peer, ask *peerAsk) (func(Push) error, error) {
	key := join(p.Key, ask.Replaces)
	var old foreignAsk
	if ok, err := get(w.Tx, bPeerAsks, key, &old); err != nil || !ok || old.To != ask.To || old.From != ask.From || old.Bead != ask.Bead {
		return nil, err
	}
	if open, err := (&Push{User: ask.To, AskKey: key}).openAsk(w.Tx, w.catalogue(), now()); err != nil || open == nil {
		return nil, err
	}
	return w.carryTelling(ask.To, Push{AskKey: key})
}
