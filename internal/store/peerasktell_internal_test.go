package store

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// toldOutside has user of s told outside the yard: a source for the push, and
// two phones.
func toldOutside(t *testing.T, s *Store, user string) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.PutSource(ctx, "pushover.yaml", pushoverSource, "jo"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetUser(ctx, user, map[string]string{UserNotify: "pushover", UserEnvFile: "/home/" + user + "/user.env"}, user); err != nil {
		t.Fatal(err)
	}
	for _, phone := range []string{"phone", "tablet"} {
		if _, err := s.AddDevice(ctx, user, phone, "jo"); err != nil {
			t.Fatal(err)
		}
	}
}

// owed is what s holds to tell user outside the yard, mail aside: of each push,
// and of each phone intent that is news, the ask's number in the yard that
// asked it. A push that is of no open ask is 0, so one left behind for an ask
// that ended shows.
func owed(t *testing.T, s *Store, user string) (pushes, phones []uint64) {
	t.Helper()
	ps, err := s.Pushes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		switch {
		case p.User != user || p.Part == PushMail:
		case p.Ask != nil:
			pushes = append(pushes, p.Ask.Ask)
		default:
			pushes = append(pushes, 0)
		}
	}
	rows, err := s.FootDue(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range rows {
		if f.User == user && f.Kind == FootDecision {
			phones = append(phones, f.Ask.Ask)
		}
	}
	slices.Sort(pushes)
	slices.Sort(phones)
	return pushes, phones
}

// toldAll ends everything s still owes outside the yard, as the daemon and the
// relay do.
func toldAll(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	ps, err := s.Pushes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if err := s.DropPushes(ctx, p.User, []uint64{p.Seq}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.FootDue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range rows {
		if _, err := s.FootLanded(ctx, f.EventID); err != nil {
			t.Fatal(err)
		}
	}
}

// A card a linked yard holds by reach, and that is given more options at home,
// is told of there once: the new card is owed what the old one still was. The
// old copy ends as taken back, and a pick on the new one lands at home.
func TestAddAskOptionsTellsALinkedYardOnce(t *testing.T) {
	// Sequential: the package's fake clock (via pair).
	ctx := context.Background()
	a, b := pair(t)
	toldOutside(t, b.Store, "mckean")
	bead, err := a.CreateBead(ctx, NewBead{Title: "Fix the findings"}, "yardmaster")
	if err != nil {
		t.Fatal(err)
	}
	ask := func() uint64 {
		t.Helper()
		seq, err := a.AddAsk(ctx, bead.ID, severalAsk(), "yardmaster")
		if err != nil {
			t.Fatal(err)
		}
		return seq
	}
	add := func(seq uint64, label string) uint64 {
		t.Helper()
		fresh, err := a.AddAskOptions(ctx, bead.ID, seq, []AskOption{{Label: label, Consequence: "fixed here"}}, "yardmaster")
		if err != nil {
			t.Fatal(err)
		}
		return fresh
	}
	crossed := func(from, to *linked, want ...string) {
		t.Helper()
		if got := carry(t, from, to); !slices.Equal(got, want) {
			t.Fatalf("crossed from %s: %q, want %q", from.name, got, want)
		}
	}
	// check is what b owes mckean outside the yard: one push for the ask push,
	// and one intent for each phone for the ask phone, none where it is 0.
	check := func(when string, push, phone uint64) {
		t.Helper()
		var wantPushes, wantPhones []uint64
		if push != 0 {
			wantPushes = []uint64{push}
		}
		if phone != 0 {
			wantPhones = []uint64{phone, phone}
		}
		if pushes, phones := owed(t, b.Store, "mckean"); !slices.Equal(pushes, wantPushes) || !slices.Equal(phones, wantPhones) {
			t.Fatalf("%s: pushes of asks %v and phone intents of asks %v, want %v and %v", when, pushes, phones, wantPushes, wantPhones)
		}
	}

	first := ask()
	crossed(a, b, "ask")
	check("asked", first, first)
	second := add(first, "The typo")
	crossed(a, b, "ask", "settle")
	check("added to", second, second)
	q, err := b.UserAsks(ctx, "mckean", "mckean")
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Open) != 1 || q.Open[0].Ask != second || len(q.Decided) != 1 || q.Decided[0].Ask != first || q.Decided[0].State != "taken back" {
		t.Fatalf("b's queue: open %+v, decided %+v", q.Open, q.Decided)
	}
	// The fourth option is the one added.
	if err := b.AnswerAsk(ctx, bead.ID+"@a", second, 4, "", "mckean", false, nil, 0); err != nil {
		t.Fatal(err)
	}
	crossed(b, a, "answer")
	notes, err := a.Notes(ctx, bead.ID)
	if err != nil {
		t.Fatal(err)
	}
	asks := ResolveAsks(notes, now())
	if r := asks[len(asks)-1]; r.Note.Seq != second || r.State != AskAnswered || r.Current.Answer.Option != 4 || r.Current.Note.Author != "mckean@b" {
		t.Fatalf("at home: %+v", r)
	}

	// Sent before the options are added: nothing more is owed.
	third := ask()
	crossed(a, b, "ask")
	toldAll(t, b.Store)
	add(third, "The typo")
	crossed(a, b, "ask", "settle")
	check("added to after it was told", 0, 0)

	// Added to twice before anything is delivered: only the last card's copy
	// is left to send.
	last := add(add(ask(), "The typo"), "The log line")
	crossed(a, b, "ask")
	check("added to twice before it was delivered", last, last)
	toldAll(t, b.Store)

	// Put aside there and come back: the phones are still to be told of the
	// return, and are told of it by the new card, which waits for none.
	aside := ask()
	crossed(a, b, "ask")
	toldAll(t, b.Store)
	if err := b.DeferAsk(ctx, bead.ID+"@a", aside, "mckean"); err != nil {
		t.Fatal(err)
	}
	crossed(b, a, "answer")
	was := clock
	clock = func() time.Time { return was().Add(LaterFor) }
	check("returned", 0, aside)
	back := add(aside, "The typo")
	crossed(a, b, "ask", "settle")
	check("returned, then added to", 0, back)
}

// Each copy of a card given more options names the message that carried the
// old one to the same name at the same peer, and a copy to where the old one
// never went names none.
func TestAddAskOptionsNamesTheCopyItReplaces(t *testing.T) {
	t.Parallel()
	y := reachYard(t)
	y.allow(t, PeerAllow{Trust: map[string]string{"ada": "mckean"}, Reach: map[string]string{"mckean": "mckean", "ada": "mckean"}})
	bead, seq := y.asked(t, severalAsk())
	// sent reads the copies of asks waiting for the peers, each by its peer and
	// the name it is for: its message's id and the one it replaces. It marks
	// all that waits as delivered, so none is dropped as unsent.
	ids, replaced := map[string]string{}, map[string]string{}
	sent := func(peers ...string) {
		t.Helper()
		clear(ids)
		clear(replaced)
		for _, peer := range peers {
			out, err := y.PeerOutbox(y.ctx, peer, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range out {
				var a peerAsk
				if err := json.Unmarshal(m.Body, &a); err != nil {
					t.Fatal(err)
				}
				if m.Re == "" {
					ids[peer+" "+a.To], replaced[peer+" "+a.To] = m.ID, a.Replaces
				}
				if err := y.PeerDelivered(y.ctx, peer, m.Seq); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	sent("north")
	old := maps.Clone(ids)
	if len(old) != 2 || replaced["north mckean"]+replaced["north ada"] != "" {
		t.Fatalf("the first copies %+v replace %+v", old, replaced)
	}
	if _, err := y.AddPeer(y.ctx, Peer{Name: "south", Key: strings.Repeat("s", len(y.key))}, "jo"); err != nil {
		t.Fatal(err)
	}
	y.says(t, "south", RosterUser, RosterUser)
	if _, err := y.AllowPeer(y.ctx, "south", PeerAllow{Send: []string{PeerAsk}, Trust: map[string]string{"mckean": "mckean"}, Reach: map[string]string{"mckean": "mckean"}}, "jo"); err != nil {
		t.Fatal(err)
	}
	if _, err := y.AddAskOptions(y.ctx, bead, seq, []AskOption{{Label: "The typo", Consequence: "fixed here"}}, "yardmaster"); err != nil {
		t.Fatal(err)
	}
	sent("north", "south")
	want := map[string]string{"north mckean": old["north mckean"], "north ada": old["north ada"], "south mckean": ""}
	if !maps.Equal(replaced, want) {
		t.Fatalf("the new copies replace %+v, want %+v", replaced, want)
	}
}

// Only the open question of the same asker, about the same bead, to the same
// person, is replaced: a message that names any other, or none, is told of as
// a question of its own.
func TestForeignAskReplaces(t *testing.T) {
	t.Parallel()
	answer := func(y *homeYard) error {
		return y.AnswerAsk(y.ctx, "yd-links@north", 3, 1, "", "mckean", false, nil, 0)
	}
	settle := func(y *homeYard) error {
		_, err := y.PeerReceive(y.ctx, "north", y.key, []PeerMessage{y.settle("m3", "yd-links", 3, SettledAnswered)})
		return err
	}
	for _, c := range []struct {
		name string
		// first is what happens to ask 3 before ask 4 comes, and second what
		// ask 4, whose message names ask 3's, says of itself.
		first  func(*homeYard) error
		second func(*peerAsk)
		tells  bool
	}{
		{name: "the open question it replaces"},
		{name: "no field, as a build from before it sends", second: func(q *peerAsk) { q.Replaces = "" }, tells: true},
		{name: "a message this yard never had", second: func(q *peerAsk) { q.Replaces = "never" }, tells: true},
		{name: "a message naming itself", second: func(q *peerAsk) { q.Replaces = "m4" }, tells: true},
		{name: "another asker's", second: func(q *peerAsk) { q.From = "clerk" }, tells: true},
		{name: "another bead's", second: func(q *peerAsk) { q.Bead = "yd-other" }, tells: true},
		{name: "another person's", first: func(y *homeYard) error {
			if _, err := y.AddUser(y.ctx, "ada", "jo"); err != nil {
				return err
			}
			toldOutside(t, y.Store, "ada")
			_, err := y.AllowPeer(y.ctx, "north", PeerAllow{Expose: []string{"ada"}}, "jo")
			return err
		}, second: func(q *peerAsk) { q.To, q.Ask.To = "ada", "ada@south" }, tells: true},
		{name: "answered here", first: answer, tells: true},
		{name: "declined here", first: func(y *homeYard) error { return y.DeclineAsk(y.ctx, "yd-links@north", 3, "not mine", "mckean") }, tells: true},
		{name: "put aside here", first: func(y *homeYard) error { return y.DeferAsk(y.ctx, "yd-links@north", 3, "mckean") }, tells: true},
		{name: "ended where it was asked", first: settle, tells: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			y := newHomeYard(t)
			toldOutside(t, y.Store, "mckean")
			send := func(id string, seq uint64, edit func(*peerAsk)) string {
				t.Helper()
				q := peerAsk{V: PeerAskVersion, To: "mckean", From: "yardmaster", Bead: "yd-links", Title: "Move the links",
					Stage: "build", Seq: seq, Since: homeNow, Ask: linksAsk()}
				q.Ask.To = "mckean@south"
				q.Ask.Options = append(q.Ask.Options, AskOption{Label: YouDecide, Consequence: "leave it to yardmaster"})
				if seq == 4 {
					q.Replaces = "m3"
				}
				if edit != nil {
					edit(&q)
				}
				body, err := json.Marshal(q)
				if err != nil {
					t.Fatal(err)
				}
				if got := y.take(t, PeerMessage{ID: id, Kind: PeerAsk, Body: body}); got.Refused != "" {
					t.Fatalf("ask %d = %+v", seq, got)
				}
				return q.To
			}
			send("m3", 3, nil)
			// Told already, so what takes its place owes nothing of its own.
			toldAll(t, y.Store)
			if c.first != nil {
				if err := c.first(y); err != nil {
					t.Fatal(err)
				}
			}
			user := send("m4", 4, c.second)
			var wantPushes, wantPhones []uint64
			if c.tells {
				wantPushes, wantPhones = []uint64{4}, []uint64{4, 4}
			}
			if pushes, phones := owed(t, y.Store, user); !slices.Equal(pushes, wantPushes) || !slices.Equal(phones, wantPhones) {
				t.Fatalf("pushes of asks %v and phone intents of asks %v, want %v and %v", pushes, phones, wantPushes, wantPhones)
			}
		})
	}
}
