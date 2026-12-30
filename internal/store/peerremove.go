package store

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
)

// DeletePeer removes the link: nothing more is taken from the yard or sent
// to it. What waited for it is dropped, and peer_removed says how many. A
// bead of this yard that was there ends its stage as undelivered: no
// return can come for it. The questions it asked are dropped too, and each
// person they were for gets one mail listing theirs as text. Unlinking is
// the operator's to say (operatorOnly), as linking is: not for a crew
// member's session to grant. A run ask may propose it, for the operator
// to approve (runask.go).
func (s *Store) DeletePeer(ctx context.Context, name, actor string) error {
	return s.write(func(w *wtx) error {
		return w.deletePeer(ctx, name, actor, nil)
	})
}

// deletePeer is DeletePeer inside the transaction, so that an approved run
// ask removes the peer in the write that records its approval: by is then
// the ask it was approved on, which the event carries.
func (w *wtx) deletePeer(ctx context.Context, name, actor string, by *approvedOn) error {
	// Askable: the card names the link and what goes with it, and an
	// approval that reaches the yard through that peer's own reach is
	// refused (approveAsk), so a peer cannot remove its own link.
	if err := w.may(ctx, actor, ActRemovePeer, Object{Kind: KindPeer, Name: name, Ask: Askable}); err != nil {
		return err
	}
	p, err := loadPeer(w.Tx, name)
	if err != nil {
		return err
	}
	before := clonePeer(p)
	if err := w.Bucket(bPeers).Delete([]byte(name)); err != nil {
		return err
	}
	data := map[string]any{"peer": name}
	// The identities go with the record. The event says which, because
	// those senders are heard as unmapped from now on, and a yard added
	// again under the name starts with none.
	if len(p.Identities) > 0 {
		data["identities"] = p.Identities
	}
	if out := keys(w.Tx, bPeerOut, join(name, "")); len(out) > 0 {
		data["messages_dropped"] = len(out)
		for _, k := range out {
			if err := w.Bucket(bPeerOut).Delete([]byte(k)); err != nil {
				return err
			}
		}
	}
	// A yard added again under the name starts as a new link.
	for _, k := range keys(w.Tx, bPeerSeen, join(name, "")) {
		if err := w.Bucket(bPeerSeen).Delete([]byte(k)); err != nil {
			return err
		}
	}
	// And no crew member may mail it: whoever is added under the name
	// next is another yard, which the operator has not allowed anyone.
	crewBefore, err := w.crewClones()
	if err != nil {
		return err
	}
	lost, err := dropPeerSettings(w.Tx, name)
	if err != nil {
		return err
	}
	if len(lost[MailPeers]) > 0 {
		data["crew"] = lost[MailPeers]
	}
	// The settings the removal rewrote name the peer in a member's config
	// whole, which grant holds read: each such member tells here, at the
	// removal that rewrote it (runask_stale.go).
	for _, member := range lost[MailPeers] {
		var after CrewMember
		if ok, err := get(w.Tx, bCrew, member, &after); err != nil {
			return err
		} else if !ok {
			continue
		}
		if err := w.tellCrewStale(member, crewBefore[member], &after, actor); err != nil {
			return err
		}
	}
	// The beads it sent stay, and say whose they were; nothing is
	// returned for them.
	if n, err := unlinkPeerBeads(w.Tx, p); err != nil {
		return err
	} else if n > 0 {
		data["beads"] = n
	}
	if n, err := w.unsendPeerBeads(p, fmt.Sprintf("the link with %s was removed while the bead was there", name), true); err != nil {
		return err
	} else if n > 0 {
		data["beads_away"] = n
	}
	dropped, err := w.dropPeerAsks(p, func(foreignAsk) bool { return true })
	if err != nil {
		return err
	}
	if err := w.tellDroppedAsks(name, dropped, data, fmt.Sprintf("The linked yard %s was removed.", name), "was dropped", "were dropped", ""); err != nil {
		return err
	}
	if by != nil {
		data["approved"] = by
	}
	if err := w.event("", "peer_removed", actor, data); err != nil {
		return err
	}
	// The removal tells beside its peer_removed, with nothing after it:
	// a hold of the link is stale however it read it (runask_stale.go).
	return w.tellPeerStale(name, before, nil, actor)
}

// dropStopped ends what peer allow leaves with no way home and counts it on
// data, the peer_allowed event's: the stays of the beads at p once bead goes
// out no more (sent says it did), and, when the command stops ask in, p's
// questions nobody here has dealt with, whose end would be refused from now on.
func (w *wtx) dropStopped(p *Peer, sent bool, ch PeerAllow, actor string, data map[string]any) error {
	if sent && !p.carries(PeerBead, false) {
		n, err := w.unsendPeerBeads(p, fmt.Sprintf("the link with %s stopped carrying %s out while the bead was there", p.Name, PeerBead), false)
		if err != nil {
			return err
		}
		if n > 0 {
			data["beads_away"] = n
		}
	}
	// The flag given, not a change from on to off: a yard that stopped the
	// kind and still holds p's questions drops them by running it again.
	if !slices.Contains(ch.NoReceive, PeerAsk) {
		return nil
	}
	at := now()
	dropped, err := w.dropPeerAsks(p, func(f foreignAsk) bool {
		st := f.resolved(f.Bead, f.From, at).State
		return f.Outcome == "" && (st == AskOpen || st == AskAside)
	})
	if err != nil {
		return err
	}
	return w.tellDroppedAsks(p.Name, dropped, data,
		fmt.Sprintf("This yard takes no more questions from the linked yard %s (by %s).", p.Name, actor),
		"left your list", "left your list", fmt.Sprintf("\nNothing was answered in %s's yard.", p.Name))
}

// dropPeerAsks drops those foreign asks of the peer with p's key that drop
// picks: a queue must stay answerable, and kept-but-dead questions are worse
// than mail, which is only history. It answers them by the user they were
// for, so each gets one mail listing theirs as text.
func (w *wtx) dropPeerAsks(p *Peer, drop func(foreignAsk) bool) (map[string][]foreignAsk, error) {
	var keys []string
	byUser := map[string][]foreignAsk{}
	err := each(w.Tx, bPeerAsks, "", func(k []byte, rec *foreignAsk) error {
		if rec.Key != p.Key || !drop(*rec) {
			return nil
		}
		keys = append(keys, string(k))
		byUser[rec.To] = append(byUser[rec.To], *rec)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		if err := w.Bucket(bPeerAsks).Delete([]byte(k)); err != nil {
			return nil, err
		}
	}
	for _, recs := range byUser {
		slices.SortFunc(recs, func(a, b foreignAsk) int {
			return cmp.Or(a.TakenAt.Compare(b.TakenAt), strings.Compare(a.Message, b.Message))
		})
	}
	return byUser, nil
}

// tellDroppedAsks tells of the questions from the peer name that were dropped:
// a noted event for each, since a client reads UserAsks again on that and only
// the peers on a peer_ event, one mail from yard to each person listing theirs
// as text, and how many there were on data. first is the mail's first
// sentence, one and more say what became of one question and of several, and
// last follows the list.
func (w *wtx) tellDroppedAsks(name string, dropped map[string][]foreignAsk, data map[string]any, first, one, more, last string) error {
	n := 0
	for user, recs := range dropped {
		n += len(recs)
		var lines []string
		for _, r := range recs {
			if err := w.event(r.Bead+"@"+name, "noted", "yard", map[string]any{"ask": r.Seq}); err != nil {
				return err
			}
			lines = append(lines, fmt.Sprintf("%q on %s@%s from %s@%s", r.Ask.Question, r.Bead, name, r.From, name))
		}
		if w.Bucket(bUsers).Get([]byte(user)) == nil {
			continue
		}
		text := fmt.Sprintf("%s 1 question from it %s: %s.", first, one, lines[0])
		if len(lines) > 1 {
			text = fmt.Sprintf("%s %d questions from it %s:\n- %s", first, len(lines), more, strings.Join(lines, "\n- "))
		}
		if err := w.event("", "mail", "yard", map[string]any{"to": user, "to_user": true, "text": text + last}); err != nil {
			return err
		}
	}
	if n > 0 {
		data["asks"] = n
	}
	return nil
}
