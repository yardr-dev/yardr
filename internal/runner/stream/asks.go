package stream

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AskSubcommand is yardr's hidden subcommand that puts a question for a
// permission to the operator and says what they answered. The holder knows
// nothing of cards but their numbers. An answer comes from the store alone,
// through this command, for the one card whose number the holder has in memory.
const AskSubcommand = "stream-ask"

// Asked is the question as the subcommand's put reads it.
type Asked struct {
	Tool    string          `json:"tool"`
	Purpose string          `json:"purpose,omitempty"`
	Input   json.RawMessage `json:"input"`
}

// Put is what put prints: the number of the card, or why there can be none.
type Put struct {
	Ask uint64 `json:"ask,omitempty"`
	Why string `json:"why,omitempty"`
}

// Verdict is what wait prints once the card is settled. Why is for the agent.
type Verdict struct {
	Allow bool   `json:"allow"`
	Why   string `json:"why,omitempty"`
}

const (
	askPut  = "put"
	askBack = "back"
	askWait = "wait"
)

// choicesTool is Claude Code's own tool for asking a person to choose. It asks
// for a permission so that its host can show the choices.
const choicesTool = "AskUserQuestion"

// What the agent is told where nobody is asked. DoWithout ends every No.
const (
	DoWithout       = " Do without it, or say in your answer what you would have done and why."
	cannotAsk       = "This call needs a permission, and the yard could not be asked for one." + DoWithout
	helperCannotAsk = "This call needs a permission, and a helper agent cannot ask for one here. Leave it, and tell the agent that started you."
	noChoices       = "Nobody sees these choices. Ask the person in your answer, or put the question to them with yardr bead ask."
)

// asking is a question that waits for the operator.
type asking struct {
	q    *Question
	put  bool               // its put has begun
	card uint64             // once that has ended
	stop context.CancelFunc // ends the wait for the answer
}

// asks are the open questions, several where the agent calls tools side by
// side. Puts and backs go one at a time: each takes back every card but those
// it is told of, and would take one that another was just putting.
type asks struct {
	open    []*asking
	carding bool // a put or a back is out
	stale   bool // a card may stand that no open question has
	carded  chan carded
	judged  chan judged
	waits   sync.WaitGroup
}

// carded is the end of a put, or of a back where of is nil.
type carded struct {
	of  *asking
	out []byte
	err error
}

type judged struct {
	of *asking
	Verdict
}

// ask deals with a question of Claude Code's.
func (h *holder) ask(q *Question) {
	switch {
	case h.ending: // nobody is left to wait for the answer
	case q.Helper:
		h.send(Deny(q, helperCannotAsk))
	case q.Tool == choicesTool:
		h.send(Deny(q, noChoices))
	default:
		h.open = append(h.open, &asking{q: q})
		h.card()
	}
}

// over ends the questions that which names: nothing is sent to Claude Code for
// them any more, and their cards are taken back.
func (h *holder) over(which func(*asking) bool) {
	for _, a := range slices.Clone(h.open) {
		if which(a) {
			h.drop(a)
			h.stale = h.stale || a.put
		}
	}
	h.card()
}

func every(*asking) bool { return true }

func (h *holder) withdrawn(request []byte) {
	h.over(func(a *asking) bool { return bytes.Equal(a.q.Request, request) })
}

func (h *holder) drop(a *asking) {
	h.open = slices.DeleteFunc(h.open, func(o *asking) bool { return o == a })
	if a.stop != nil {
		a.stop()
	}
}

// answer sends Claude Code the answer to the open question a.
func (h *holder) answer(a *asking, v Verdict) {
	h.drop(a)
	if v.Allow {
		h.send(Allow(a.q))
	} else {
		h.send(Deny(a.q, cmp.Or(v.Why, cannotAsk)))
	}
}

// cards are the numbers of the cards that open questions wait for.
func (h *holder) cards() (seqs []uint64) {
	for _, a := range h.open {
		if a.card != 0 {
			seqs = append(seqs, a.card)
		}
	}
	return seqs
}

// card begins the put or the back that is due next, and shows the state.
func (h *holder) card() {
	defer h.show()
	i := slices.IndexFunc(h.open, func(a *asking) bool { return !a.put })
	if h.carding || i < 0 && !h.stale {
		return
	}
	do, in, of := askBack, "", (*asking)(nil)
	if i >= 0 {
		do, of = askPut, h.open[i]
		of.put = true
		in = string(line(Asked{Tool: of.q.Tool, Purpose: of.q.Purpose, Input: of.q.Input}))
	}
	args := []string{AskSubcommand, do}
	if seqs := h.cards(); len(seqs) > 0 {
		but := make([]string, len(seqs))
		for i, seq := range seqs {
			but[i] = strconv.FormatUint(seq, 10)
		}
		args = append(args, "--but", strings.Join(but, ","))
	}
	h.carding, h.stale = true, false
	h.waits.Go(func() {
		out, err := h.try(args, in)
		select {
		case h.carded <- carded{of, out, err}:
		case <-h.ctx.Done():
		}
	})
}

// wasCarded deals with the end of a put or a back.
func (h *holder) wasCarded(c carded) {
	h.carding = false
	var p Put
	if c.of != nil && c.err == nil {
		c.err = json.Unmarshal(c.out, &p)
	}
	if c.err != nil {
		h.complain("a card for a permission:", c.err)
		h.stale = true // it can have been written before it failed
	}
	switch {
	case c.of == nil:
	case !slices.Contains(h.open, c.of):
		h.stale = true
	case p.Ask == 0:
		h.answer(c.of, Verdict{Why: p.Why})
	default:
		c.of.card = p.Ask
		h.follow(c.of)
	}
	h.card()
}

// follow waits for the answer on a's card, for as long as the question is open.
// The wait ends with the server, and the next is of the yardr that is there then.
func (h *holder) follow(a *asking) {
	ctx, stop := context.WithCancel(h.ctx)
	a.stop = stop
	seq := strconv.FormatUint(a.card, 10)
	h.waits.Go(func() {
		defer stop()
		for {
			var v Verdict
			out, err := h.yardr(ctx, []string{AskSubcommand, askWait, seq}, "")
			if err == nil && json.Unmarshal(out, &v) == nil {
				select {
				case h.judged <- judged{a, v}:
				case <-ctx.Done():
				}
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(h.tryEvery):
			}
		}
	})
}

// wasJudged answers the question whose card is settled, if it is still open.
func (h *holder) wasJudged(j judged) {
	if slices.Contains(h.open, j.of) {
		h.answer(j.of, j.Verdict)
	}
	h.show()
}
