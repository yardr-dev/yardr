package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"yardr.dev/yardr/internal/runner/stream"
	"yardr.dev/yardr/internal/store"
)

// streamRun is the most entries handed over in one turn that answers nobody.
const streamRun = 20

// eyes is the reaction that says "I am on it", which is no answer.
const eyes = "👀"

const (
	streamAnswers = "What you write last in this turn is sent to %s as your answer. Do not send it yourself."
	streamNobody  = "Nobody is sent what you write in this turn. Answer mail with yardr reply <seq>."
	// streamWordless is the answer of a turn that ended without one: whoever
	// waits must not wait for nothing.
	streamWordless = "(The turn ended with nothing written.)"
	streamCut      = "\n\n(The answer was longer than mail takes. The rest is left out.)"
)

// What the prime says of the inbox and of answering, to a member in a pane and
// to one over the stream.
const (
	primeHandles = `- yardr inbox / yardr inbox --ack <seq>: your events and mail; ack through the last seq you have handled.
  A nudge while you are idle carries one short mail; answering the oldest unread marks it handled.
`
	primeAnswers = `  Answer a user's mail with yardr reply <seq>, its inbox line's number, which marks it handled when
  nothing older is unread;`

	streamPrimeInbox = "Each is handed to you in a turn of its own; do not read or mark them yourself.\n\n"

	streamPrimeHandles = `- Your events and mail are handed to you, each mail of a person in a turn of its own, and are marked handled
  when that turn has ended. Its first line says whether somebody is sent what you write.
- What you write last in a turn is the answer to the person whose mail you were handed. Do not send it
  yourself. What you write before a tool call is not sent.
`
	streamPrimeAnswers = `  Use yardr reply <seq> for everyone who is not a person of this yard: a crew member, another yard.
 `
	streamPrimeReacts = `  A reaction to the mail you were handed is your answer too, and then what you write is not sent;
  only 👀 is none.
`
)

// streamInboxCmd is the yard's side of a stream member's inbox, which the
// holder of its session runs as the member (stream.InboxSubcommand).
func (a *app) streamInboxCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:    stream.InboxSubcommand,
		Short:  "Hand a crew member over the stream its inbox, and send its answers",
		Hidden: true,
	}
	var through uint64
	next := &cobra.Command{
		Use:   "next --through <seq>",
		Short: "Print what the member is handed next, as JSON",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			st, name, err := a.streamMember(c.Context(), stream.InboxSubcommand)
			if err != nil {
				return err
			}
			h, err := a.streamNext(c.Context(), st, name, through)
			if err != nil {
				return err
			}
			if h == nil {
				_, err = fmt.Fprintln(c.OutOrStdout(), "{}")
				return err
			}
			return json.NewEncoder(c.OutOrStdout()).Encode(h)
		},
	}
	next.Flags().Uint64Var(&through, "through", 0, "the last entry to hand over")
	var since string
	answer := &cobra.Command{
		Use:   "answer <seq>",
		Short: "Send the text on stdin as the member's answer to a person's mail, unless it has answered",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			var after time.Time
			if since != "" {
				var err error
				if after, err = time.Parse(time.RFC3339Nano, since); err != nil {
					return fmt.Errorf("--since: %w", err)
				}
			}
			text, err := io.ReadAll(c.InOrStdin())
			if err != nil {
				return err
			}
			st, name, err := a.streamMember(c.Context(), stream.InboxSubcommand)
			if err != nil {
				return err
			}
			return a.streamAnswer(c, st, name, args[0], string(text), after)
		},
	}
	answer.Flags().StringVar(&since, "since", "", "count only an answer of the member's own after this time")
	cmd.AddCommand(next, answer)
	return cmd
}

// streamMember checks that this command may speak as the crew member whose
// environment named it; different hidden commands have different identities.
func (a *app) streamMember(ctx context.Context, what string) (store.API, string, error) {
	name, err := a.currentCrew("")
	if err != nil {
		return nil, "", err
	}
	st, err := a.store(ctx)
	if err != nil {
		return nil, "", err
	}
	return st, name, a.maySpeakAs(ctx, st, what, name)
}

// streamNext is what the member is handed next of its inbox up to through, nil
// for nothing: a person's mail alone, or the entries up to the next such mail.
// It is always the oldest part, since an inbox is marked handled from its
// oldest end.
func (a *app) streamNext(ctx context.Context, st store.API, name string, through uint64) (*stream.Handing, error) {
	user := a.crewSession("")
	m, err := st.GetCrew(ctx, name)
	if err != nil {
		return nil, err
	}
	if m.Session(user).RestartRequested != "" {
		return nil, nil // the next session gets it, with the handoff
	}
	users, err := st.Users(ctx)
	if err != nil {
		return nil, err
	}
	for {
		page, err := st.InboxFor(ctx, name, user, streamRun)
		if err != nil {
			return nil, err
		}
		evs := page.Events
		if i := slices.IndexFunc(evs, func(e store.Event) bool { return e.Seq > through }); i >= 0 {
			evs = evs[:i]
		}
		if len(evs) == 0 {
			return nil, nil
		}
		about, err := aboutPermission(ctx, st, m, evs)
		if err != nil {
			return nil, err
		}
		if about(evs[0]) {
			if err := st.AckInboxFor(ctx, name, user, evs[0].Seq); err != nil {
				return nil, err
			}
			continue
		}
		evs = slices.DeleteFunc(evs, about)
		h, said := &stream.Handing{}, streamNobody
		if first := evs[0]; mailOfPerson(first, users) {
			done, err := answeredByMember(ctx, st, name, first.Seq, time.Time{})
			if err != nil {
				return nil, err
			}
			if done {
				if err := st.AckInboxFor(ctx, name, user, first.Seq); err != nil {
					return nil, err
				}
				continue
			}
			evs, h.Answer, said = evs[:1], true, fmt.Sprintf(streamAnswers, store.Letters(first.Actor))
		} else if i := slices.IndexFunc(evs, func(e store.Event) bool { return mailOfPerson(e, users) }); i >= 0 {
			evs = evs[:i]
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s\n\n", said)
		for _, e := range evs {
			printInboxEvent(&b, e, name, a.mailHome(), deliveryFiles(ctx, st, e))
		}
		h.Seq, h.Text = evs[len(evs)-1].Seq, b.String()
		return h, nil
	}
}

// streamAnswer sends text as the member's answer to the mail arg, and marks the
// mail as handled. Where the member has answered it itself after since, or the
// sender is no person of the yard any more, it is only marked.
func (a *app) streamAnswer(c *cobra.Command, st store.API, name, arg, text string, since time.Time) error {
	ctx := c.Context()
	seq, e, err := replyEvent(ctx, st, arg)
	if err != nil {
		return err
	}
	if e.Kind != "mail" {
		return fmt.Errorf("event %d is a %s event, not mail", seq, e.Kind)
	}
	users, err := st.Users(ctx)
	if err != nil {
		return err
	}
	done := !mailOfPerson(e, users)
	if !done {
		if done, err = answeredByMember(ctx, st, name, seq, since); err != nil {
			return err
		}
	}
	if done {
		return a.ackAnsweredMail(ctx, st, name, seq)
	}
	return a.replyMail(c, st, seq, e, name, streamText(text), "")
}

// streamText is what is sent of a turn's last text: all of it where mail takes
// that much.
func streamText(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return streamWordless
	}
	parts := store.SplitMail(text)
	if len(parts) <= store.MaxMailParts {
		return text
	}
	last := parts[store.MaxMailParts-1]
	return strings.ToValidUTF8(text[:last.At+len(last.Text)-len(streamCut)], "") + streamCut
}

// mailOfPerson says whether e is mail that a person of this yard wrote here.
// Two members whose texts were sent to each other would never stop, and a
// linked yard's mail is answered by the agent's own decision.
func mailOfPerson(e store.Event, users []store.User) bool {
	bead, _ := e.Data["from_bead"].(string)
	return e.Kind == "mail" && !store.FromOutside(e) && bead == "" &&
		slices.ContainsFunc(users, func(u store.User) bool { return u.Name == e.Actor })
}

// answeredByMember says whether the member has answered the mail seq since then,
// by mail or by a reaction that stands.
func answeredByMember(ctx context.Context, st store.API, name string, seq uint64, since time.Time) (bool, error) {
	evs, err := st.EventsSince(ctx, seq, 0)
	if err != nil {
		return false, err
	}
	reaction := ""
	for _, e := range evs {
		if e.Actor != name || e.At.Before(since) {
			continue
		}
		if e.Kind == "mail" && store.AnsweredSeq(e) == seq {
			return true, nil
		}
		if e.Kind == "reaction" && seqIn(e, "seq") == seq {
			reaction, _ = e.Data["emoji"].(string)
		}
	}
	return reaction != "" && reaction != eyes, nil
}

// seqIn is the number e keeps under key: of the mail a reaction is on, say. A
// number of the log reads back as a float64.
func seqIn(e store.Event, key string) uint64 {
	switch n := e.Data[key].(type) {
	case float64:
		return uint64(n)
	case uint64:
		return n
	}
	return 0
}
