package stream

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// InboxSubcommand is yardr's hidden subcommand that the holder has the yard's
// side of the member's inbox from. The holder knows nothing of mail: it is told
// what to hand over, and whether the text a turn ends with is an answer.
const InboxSubcommand = "stream-inbox"

// Handing is a message for Claude Code. One from the inbox has the Seq of the
// last entry in it, and Answer where somebody is sent the text its turn ends
// with. It is what the subcommand's next prints.
type Handing struct {
	Seq    uint64 `json:"seq"`
	Answer bool   `json:"answer"`
	Text   string `json:"text"`
}

const (
	// tryEvery is how long after a failed errand the next try is. The server
	// may be replacing itself.
	tryEvery = 5 * time.Second
	// tryFor is how long it is tried.
	tryFor = 5 * time.Minute
	// tryWait bounds one try.
	tryWait = time.Minute
)

// inbox is what the holder has left to hand over and to send, and whose turn
// runs.
type inbox struct {
	queue   []Handing // to be handed over, in this order
	through uint64    // then the inbox up to here; 0 for none of it
	turn    *Handing  // handed over, and its turn has not ended
	folded  bool      // a turn of Claude Code's own ended since

	began   time.Time         // when the turn that runs began
	started []string          // the runs that began in it
	runs    map[string]uint64 // the mail whose turn a run began in

	errands []errand // to be run once out is back
	out     *errand
	back    chan returned
	sent    time.Time // when the last answer was
	ctx     context.Context
}

// errand is one run of yardr for the member. One is out at a time.
type errand struct {
	do    string
	seq   uint64
	text  string
	since time.Time // for an answer after the first
}

const (
	errandNext   = "next"
	errandAnswer = "answer"
	errandAck    = "ack"
)

type returned struct {
	out []byte
	err error
}

func (h *holder) busy() bool {
	return h.turn != nil || len(h.queue) > 0 || h.through > 0 || h.out != nil || len(h.errands) > 0
}

// answering says whether what a turn came to is not in the store yet, or a card
// stands there whose question is over.
func (h *holder) answering() bool {
	return h.carding || h.stale || h.out != nil && h.out.do != errandNext || len(h.errands) > 0
}

// beginNothing leaves only the errands of turns that have ended.
func (h *holder) beginNothing() {
	h.ending, h.unsent, h.queue, h.through = true, nil, nil, 0
	h.over(every)
}

// pump begins what is due next. Claude Code gets one message at a time, since
// it takes one that comes in the middle of a turn into that turn, and one
// answer would stand for two mails.
func (h *holder) pump() {
	switch {
	case h.out != nil:
	case len(h.errands) > 0:
		e := h.errands[0]
		h.errands = h.errands[1:]
		h.goOn(e)
	case h.ending || h.turn != nil || h.told != StateIdle:
	case len(h.queue) > 0:
		m := h.queue[0]
		h.queue = h.queue[1:]
		// A stop that came between two turns was for the one that had ended.
		h.turn, h.folded, h.told, h.stopping = &m, false, StateRunning, false
		h.log.message(m.Text)
		h.send(Message(m.Text))
	case h.through > 0:
		h.goOn(errand{do: errandNext, seq: h.through})
	}
	h.show()
}

// turnEnded has what the turn came to sent or marked as handled. In doubt
// whose turn it was, nobody is sent anything.
func (h *holder) turnEnded(t *Turn) {
	began, started := h.began, h.started
	h.began, h.started = time.Time{}, nil
	var mail uint64 // whose turn it was
	var e errand
	if t.Origin != "" {
		mail, h.folded = h.runs[t.Run], h.turn != nil
		delete(h.runs, t.Run)
		if mail != 0 && h.turn == nil && !t.Failed && strings.TrimSpace(t.Text) != "" {
			e = errand{do: errandAnswer, seq: mail, text: t.Text, since: began}
		}
	} else {
		m := h.turn
		h.turn = nil
		// A turn that failed by being stopped says nothing of the next one: what
		// waits is handed over, and what was stopped is not begun anew.
		stopped := t.Stopped && t.Failed
		failed := t.Failed && !stopped
		if failed { // the next would fail too, as without a login
			h.through = 0
			h.queue = slices.DeleteFunc(h.queue, func(q Handing) bool { return q.Seq != 0 })
		}
		if m != nil && m.Answer {
			mail = m.Seq
		}
		switch {
		case failed || m == nil || m.Seq == 0:
		case m.Answer && stopped:
			e = errand{do: errandAnswer, seq: m.Seq, text: h.stoppedLetter(m.Seq)}
		case m.Answer:
			e = errand{do: errandAnswer, seq: m.Seq, text: t.Text}
		default:
			e = errand{do: errandAck, seq: m.Seq}
		}
	}
	if mail != 0 && !t.Failed && !h.folded {
		if h.runs == nil {
			h.runs = map[string]uint64{}
		}
		for _, run := range started {
			h.runs[run] = mail
		}
	}
	// The live text ends as the letter reads. What is sent to nobody answers
	// nothing: no letter with that number will come.
	h.answers = 0
	if e.do == "" || h.ending {
		return
	}
	h.errands = append(h.errands, e)
	if e.do == errandAnswer {
		h.text.Reset()
		h.text.WriteString(e.text)
		h.answers = e.seq
	}
}

// stoppedLetter is what a person is sent of a turn that was stopped: what there
// is of the message being written, and that it was stopped. Until a message of
// this turn has begun, which is what says whom it answers, the text at hand is
// the turn's before.
func (h *holder) stoppedLetter(mail uint64) string {
	if written := strings.TrimSpace(h.text.String()); h.answers == mail && written != "" {
		return written + "\n\n" + stoppedLine
	}
	return stoppedLine
}

// unfold is for a message that was handed over just as Claude Code began a turn
// of its own, and that it took into that turn: no turn of the message's own
// will end. Claude Code is idle only once it has no message left, so that is
// known then. What was written answers two things at once and is sent to nobody.
// An entry of the inbox is still unread and is handed over again.
func (h *holder) unfold() {
	if h.folded {
		h.turn, h.folded = nil, false
	}
}

// goOn goes on the errand e, whose end comes on back.
func (h *holder) goOn(e errand) {
	seq := strconv.FormatUint(e.seq, 10)
	args := []string{InboxSubcommand, errandNext, "--through", seq}
	switch e.do {
	case errandAck:
		args = []string{"inbox", "--ack", seq}
	case errandAnswer:
		args = []string{InboxSubcommand, errandAnswer, seq}
		if !e.since.IsZero() {
			// The answer before this one may have been sent only after the turn
			// began, and is not the agent's own.
			if h.sent.After(e.since) {
				e.since = h.sent
			}
			args = append(args, "--since", e.since.UTC().Format(time.RFC3339Nano))
		}
	}
	h.out = &e
	go func() {
		out, err := h.try(args, e.text)
		h.back <- returned{out, err}
	}()
}

// try runs yardr as the member until it succeeds.
func (h *holder) try(args []string, in string) ([]byte, error) {
	for until := time.Now().Add(h.tryFor); ; {
		ctx, cancel := context.WithTimeout(h.ctx, tryWait)
		out, err := h.yardr(ctx, args, in)
		cancel()
		if err == nil || h.ctx.Err() != nil || !time.Now().Before(until) {
			return out, err
		}
		select {
		case <-h.ctx.Done():
		case <-time.After(h.tryEvery):
		}
	}
}

// yardr runs yardr as the member, once.
func (h *holder) yardr(ctx context.Context, args []string, in string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, h.yard, args...)
	said := &tail{}
	cmd.Env, cmd.Stdin, cmd.Stderr, cmd.WaitDelay = h.env, strings.NewReader(in), said, time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("yardr %s: %w: %s", strings.Join(args, " "), err, said)
	}
	return out, nil
}

// returned deals with the end of the errand that was out.
func (h *holder) returned(r returned) {
	e, next := h.out, Handing{}
	h.out = nil
	if r.err == nil && e.do == errandNext {
		r.err = json.Unmarshal(r.out, &next)
	}
	switch {
	case r.err != nil: // what is unread stays so, and the daemon tells of it again
		h.complain("the member's inbox:", r.err)
		h.through = 0
	case e.do == errandAnswer:
		h.sent = time.Now()
	case e.do != errandNext || h.through == 0:
	case next.Seq != 0:
		h.queue = append(h.queue, next)
	case h.through == e.seq: // else more was told of meanwhile
		h.through = 0
	}
	h.pump()
}
