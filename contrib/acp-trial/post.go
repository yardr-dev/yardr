package main

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

// post carries a chat's words to the yard and the crew member's mail from it.
// One goroutine runs every yardr command, so they reach the yard in the order
// they were said, and a mail of the chat's own is known before the inbox is
// read.
type post struct {
	crew   yard // speaks as the crew member
	person yard // speaks as the person, whom the agent's environment never names
	name   string
	keep   *keep
	tell   func(any)
	every  time.Duration
	wake   chan struct{}

	born     int64        // no letter of this chat has a smaller id
	last     int          // the newest mail seen of the exchange
	known    map[int]bool // mails the chat has
	answered map[int]bool
	seqs     map[int64]int // of the letters typed in this chat, by their id
	silent   time.Time     // since when the yard has not answered
	long     bool          // and the chat was told that it lasts
	refused  time.Time     // since when the yard, which answers, has refused the first letter
}

const (
	postEvery  = 2 * time.Second
	postSlowly = 10 * time.Second
	patience   = 2 * time.Minute
	maxMail    = 4096 // bytes the yard takes as one mail
)

// letter is something said that the yard does not have yet.
type letter struct {
	Kind  string `json:"kind"`
	ID    int64  `json:"id,omitempty"` // of what was typed, until the yard has given it a seq
	To    []int  `json:"to,omitempty"` // a reply's: the mails it answers, their last the one replied to
	Text  string `json:"text"`
	Tried bool   `json:"tried,omitempty"` // it may have arrived: look before sending it again
	After int    `json:"after,omitempty"` // where to look from
}

const (
	letterTyped = "typed" // by the person to the crew member
	letterReply = "reply" // to a mail; ID in place of To while that mail is itself on the way
	letterMail  = "mail"  // to the person, unasked
)

// What a post tells the chat.
type (
	mailCame   struct{ Mails []Mail } // one text, in the parts it was sent in
	postSays   struct{ Text string }  // a line for the person
	chatIsOver struct{ Why string }   // the crew member is not free any more
	mailSent   struct {               // a typed letter is in the yard
		ID  int64
		Seq int
	}
)

func newPost(crew, person yard, name string, k *keep, tell func(any)) *post {
	return &post{crew: crew, person: person, name: name, keep: k, tell: tell, every: postEvery, born: newID(),
		wake: make(chan struct{}, 1), known: map[int]bool{}, answered: map[int]bool{}, seqs: map[int64]int{}}
}

// newID is larger than every id before it, those of an earlier chat too.
func newID() int64 { return time.Now().UnixNano() }

// send keeps l until the yard has it.
func (p *post) send(l letter) error {
	err := p.keep.change(func(k *kept) { k.Outbox = append(k.Outbox, l) })
	select {
	case p.wake <- struct{}{}:
	default:
	}
	return err
}

// run works until ctx ends, and then once more for what was said last.
func (p *post) run(ctx context.Context) {
	for {
		p.round(ctx, true)
		wait := p.every
		if p.long {
			wait = max(wait, postSlowly)
		}
		select {
		case <-ctx.Done():
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			p.round(last, false)
			return
		case <-p.wake:
		case <-time.After(wait):
		}
	}
}

// round delivers what waits and, when the chat goes on, reads what is new.
func (p *post) round(ctx context.Context, goOn bool) {
	err := errSilent
	if p.crew.answers(ctx) {
		if err = p.deliver(ctx); err == nil {
			err = p.look(ctx, goOn)
		}
		if err != nil && p.crew.answers(ctx) {
			return // it answers, and refused one thing: the next round tries again
		}
	}
	if ctx.Err() != nil {
		return
	}
	switch {
	case err == nil && !p.silent.IsZero():
		p.silent, p.long = time.Time{}, false
		p.tell(postSays{"The yard answers again, and has what was said meanwhile."})
	case err == nil:
	case p.silent.IsZero():
		p.silent = time.Now()
		p.tell(postSays{"The yard does not answer. I keep trying, and keep what is said here for it."})
	case !p.long && time.Since(p.silent) > patience:
		p.long = true
		p.tell(postSays{"The yard has not answered for two minutes. I look less often now. What it does not have stays here and goes out when it is back, also after this chat was closed and opened again."})
	}
}

var errSilent = errors.New("the yard does not answer")

func (p *post) deliver(ctx context.Context) error {
	for {
		out := p.keep.now().Outbox
		if len(out) == 0 {
			return nil
		}
		err := p.deliverOne(ctx, out[0])
		if err != nil {
			if !p.crew.answers(ctx) || ctx.Err() != nil {
				p.refused = time.Time{}
				return err
			}
			if p.refused.IsZero() {
				p.refused = time.Now()
			}
			if time.Since(p.refused) < patience {
				return err
			}
			p.tell(postSays{"The yard refuses this, so it stays out of it: " + out[0].Text + "\n" + err.Error()})
		}
		p.refused = time.Time{}
		if err := p.keep.change(func(k *kept) { k.Outbox = k.Outbox[1:] }); err != nil {
			return err
		}
	}
}

// deliverOne puts l in the yard, or what of it is not there yet: a command
// can fail after its mail was written.
func (p *post) deliverOne(ctx context.Context, l letter) error {
	from, to := p.crew, p.name
	if l.Kind == letterTyped {
		from, to = p.person, p.crew.crew
	}
	if l.Kind == letterReply && len(l.To) == 0 {
		seq, ok := p.seqs[l.ID]
		if !ok {
			return errors.New("the mail this answers was never sent")
		}
		l.To = []int{seq}
	}
	rest := l.Text
	if l.Tried {
		there, err := from.exchange(ctx, to, l.After)
		if err != nil {
			return err
		}
		rest, _ = unsent(l.Text, from.crew, there)
	} else {
		l.Tried, l.After = true, p.last
		if err := p.keep.change(func(k *kept) { k.Outbox[0] = l }); err != nil {
			return err
		}
	}
	switch {
	case rest == "":
	case l.Kind == letterReply && rest == l.Text:
		if err := from.reply(ctx, Mail{Seq: l.To[len(l.To)-1]}, rest); err != nil {
			return err
		}
	default:
		if err := from.mail(ctx, to, rest); err != nil {
			return err
		}
	}
	switch l.Kind {
	case letterReply:
		for _, seq := range l.To {
			p.answered[seq] = true
		}
	case letterTyped:
		there, err := from.exchange(ctx, to, l.After)
		if err != nil {
			return err
		}
		_, seqs := unsent(l.Text, from.crew, there)
		if len(seqs) == 0 {
			return errors.New("the mail was sent and is not there")
		}
		seq := seqs[len(seqs)-1]
		p.seqs[l.ID] = seq
		// One typed before this chat was opened is mail like any other to it.
		p.known[seq] = l.ID >= p.born
		p.saw(there)
		p.tell(mailSent{l.ID, seq})
		return p.keep.change(func(k *kept) {
			for i := range k.Outbox {
				if k.Outbox[i].Kind == letterReply && k.Outbox[i].ID == l.ID {
					k.Outbox[i].To = []int{seq}
				}
			}
		})
	}
	return nil
}

func (p *post) saw(mails []Mail) {
	for _, m := range mails {
		p.last = max(p.last, m.Seq)
	}
}

// look tells the chat of new mail, and of a crew member that is free no more.
func (p *post) look(ctx context.Context, goOn bool) error {
	m, err := p.crew.member(ctx)
	switch {
	case errors.Is(err, errNoMember):
		p.tell(chatIsOver{p.crew.crew + " was removed from the crew, so this chat ends."})
		return nil
	case err != nil:
		return err
	case !m.Stopped:
		p.tell(chatIsOver{p.crew.crew + " was started in the yard, so this chat ends: it never runs twice. To chat again: yardr crew stop " + p.crew.crew})
		return nil
	case m.Unread == 0:
		return nil
	}
	entries, err := p.crew.inbox(ctx)
	if err != nil {
		return err
	}
	var mails []Mail
	handled, all := 0, true
	for _, e := range entries {
		switch {
		case e.Kind != "mail":
		case e.From != p.name:
			// It serves one person. What the yard itself writes is shown.
			if !p.answered[e.Seq] && goOn {
				p.tell(postSays{"Mail from " + e.From + ": " + e.Text})
				p.answered[e.Seq] = true
			}
		default:
			mails = append(mails, e.Mail)
		}
		if all = all && (e.Kind != "mail" || p.answered[e.Seq]); all {
			handled = e.Seq
		}
	}
	p.saw(mails)
	if goOn {
		for _, parts := range joinParts(mails) {
			if last := parts[len(parts)-1].Seq; !p.known[last] && !p.answered[last] {
				p.known[last] = true
				p.tell(mailCame{parts})
			}
		}
	}
	if handled > 0 {
		return p.crew.ack(ctx, handled)
	}
	return nil
}

// partMark is the first line of a text's part i of n, when the yard had to
// send it as several mails.
var partMark = regexp.MustCompile(`^\((\d+)/(\d+)\)\n`)

// joinParts puts the mails of one text together. The last text may still be
// arriving, and is then left for the next look.
func joinParts(mails []Mail) [][]Mail {
	var texts [][]Mail
	var open []Mail
	for _, m := range mails {
		mark := partMark.FindStringSubmatch(m.Text)
		if mark == nil || mark[1] == "1" {
			if open != nil { // the sender gave up in the middle
				texts, open = append(texts, open), nil
			}
		}
		open = append(open, m)
		if mark == nil || mark[1] == mark[2] {
			texts, open = append(texts, open), nil
		}
	}
	return texts
}

// wholeText is the text that parts were sent as.
func wholeText(parts []Mail) string {
	var texts []string
	for _, m := range parts {
		texts = append(texts, partMark.ReplaceAllString(m.Text, ""))
	}
	return strings.Join(texts, "\n")
}

// unsent is what of text is not among mails from the sender, and the seqs of
// what is.
func unsent(text, from string, mails []Mail) (rest string, seqs []int) {
	rest = text
	for _, m := range mails {
		part := partMark.ReplaceAllString(m.Text, "")
		if m.From != from || part == "" || (part != rest && part == m.Text) {
			continue
		}
		if after, ok := strings.CutPrefix(rest, part); ok {
			rest, seqs = strings.TrimSpace(after), append(seqs, m.Seq)
		}
	}
	return rest, seqs
}

// history is the last n texts the two wrote and read, and has the post start
// from there.
func (p *post) history(ctx context.Context, n int) ([][]Mail, error) {
	mails, err := p.crew.exchange(ctx, p.name, 0)
	if err != nil {
		return nil, err
	}
	p.saw(mails)
	mails = slices.DeleteFunc(mails, func(m Mail) bool { return m.From == p.name && !m.Read })
	texts := joinParts(mails)
	return texts[max(0, len(texts)-n):], nil
}
