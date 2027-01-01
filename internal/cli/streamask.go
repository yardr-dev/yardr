package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"yardr.dev/yardr/internal/rpc"
	"yardr.dev/yardr/internal/runner/stream"
	"yardr.dev/yardr/internal/store"
)

// permissionQuestion ends the question of every permission card, after the
// member and the tool. The cards are known by it, those of an older yardr too.
const permissionQuestion = ", which needs a permission: may it?"

const (
	// permissionShort is the longest command that stands on the card itself.
	permissionShort = 200
	// permissionPurpose is how much of the agent's own words does.
	permissionPurpose = 200
	// permissionFile is the name of the file with what is to run.
	permissionFile = "permission.txt"
)

// What the agent is told with a No.
const (
	permissionNo       = "The operator said no."
	permissionNoWords  = "The operator said no, with these words: "
	permissionLeft     = "The card that asked the operator for this permission was taken back."
	permissionAway     = "The operator answered on another yard, whose copy of the card has no file of what is to run, so it counts as No."
	permissionTooLarge = "This call needs a permission, and it is too large to show to the operator: %d bytes, and the yard takes %d."
)

// streamAskCmd puts a stream member's questions for a permission to the
// operator. The holder of its session runs it as the member
// (stream.AskSubcommand), so the store holds it to what the member may do: it
// may ask and take back, and cannot answer.
func (a *app) streamAskCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:    stream.AskSubcommand,
		Short:  "Ask the operator for a permission that a crew member over the stream needs",
		Hidden: true,
	}
	var but []uint
	put := &cobra.Command{
		Use:   "put [--but <seq,seq>]",
		Short: "Put the question on stdin on a card, and print the card's number as JSON",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			var q stream.Asked
			if err := json.NewDecoder(c.InOrStdin()).Decode(&q); err != nil {
				return fmt.Errorf("the question on stdin: %w", err)
			}
			st, m, err := a.askingMember(c.Context())
			if err != nil {
				return err
			}
			// First: a put that was cut off can have left a card for this question.
			if err := takeBackPermissions(c.Context(), st, m, a.crewSession(""), but); err != nil {
				return err
			}
			p, err := putPermission(c.Context(), st, m, a.crewSession(""), q)
			if err != nil {
				return err
			}
			return json.NewEncoder(c.OutOrStdout()).Encode(p)
		},
	}
	back := &cobra.Command{
		Use:   "back [--but <seq,seq>]",
		Short: "Take back the session's permission cards",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			st, m, err := a.askingMember(c.Context())
			if err != nil {
				return err
			}
			return takeBackPermissions(c.Context(), st, m, a.crewSession(""), but)
		},
	}
	for _, sub := range []*cobra.Command{put, back} {
		sub.Flags().UintSliceVar(&but, "but", nil, "the cards that are still waited for")
	}
	wait := &cobra.Command{
		Use:   "wait <seq>",
		Short: "Wait until the card is settled, and print what came of it as JSON",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			seq, err := strconv.ParseUint(args[0], 10, 64)
			if err != nil {
				return err
			}
			st, m, err := a.askingMember(c.Context())
			if err != nil {
				return err
			}
			v, err := waitPermission(c.Context(), st, m, seq)
			if err != nil {
				return err
			}
			return json.NewEncoder(c.OutOrStdout()).Encode(v)
		},
	}
	cmd.AddCommand(put, back, wait)
	return cmd
}

// askingMember is the crew member this run acts as. Unlike other commands this
// one starts no server: the holder runs it again and again while none answers,
// and would undo a yardr down.
func (a *app) askingMember(ctx context.Context) (store.API, *store.CrewMember, error) {
	if a.st == nil {
		cfg, err := a.config()
		if err != nil {
			return nil, nil, err
		}
		a.st = rpc.NewClient(cfg.Socket())
	}
	st, name, err := a.streamMember(ctx, stream.AskSubcommand)
	if err != nil {
		return nil, nil, err
	}
	m, err := st.GetCrew(ctx, name)
	return st, m, err
}

// permissions are the permission cards member has put on its journal.
func permissions(ctx context.Context, st store.API, m *store.CrewMember) ([]store.ResolvedAsk, error) {
	notes, err := st.Notes(ctx, m.Journal)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(store.ResolveAsks(notes, time.Now()), func(r store.ResolvedAsk) bool {
		return r.Note.Author != m.Name || !strings.HasSuffix(r.Ask.Question, permissionQuestion)
	}), nil
}

// waits says whether nobody has settled the card yet. One that was put aside
// comes back to the operator.
func waits(r store.ResolvedAsk) bool { return r.State == store.AskOpen || r.State == store.AskAside }

// wantsTo begins the question of every permission card of one session: the line
// session's, or that for user. Another session's cards are not its to take back.
func wantsTo(member, user string) string {
	if user != "" {
		member += ", for " + user + ","
	}
	return member + " wants to use "
}

// takeBackPermissions takes back the permission cards of the member's session
// for user that wait, all but those in but.
func takeBackPermissions(ctx context.Context, st store.API, m *store.CrewMember, user string, but []uint) error {
	// left are the cards to take back, as the store has them now.
	left := func() ([]store.ResolvedAsk, error) {
		cards, err := permissions(ctx, st, m)
		return slices.DeleteFunc(cards, func(r store.ResolvedAsk) bool {
			return !waits(r) || slices.Contains(but, uint(r.Note.Seq)) || !strings.HasPrefix(r.Ask.Question, wantsTo(m.Name, user))
		}), err
	}
	cards, err := left()
	if err != nil {
		return err
	}
	var failed error
	for _, r := range cards {
		failed = errors.Join(failed, st.TakeBackAsk(ctx, m.Journal, r.Note.Seq, m.Name+" no longer waits for this", m.Name))
	}
	if failed == nil {
		return nil
	}
	// One that was settled in the meantime is as good as taken back.
	if cards, err = left(); err != nil || len(cards) == 0 {
		return err
	}
	return failed
}

// putPermission puts q on a card for the operator, or says why there can be none.
func putPermission(ctx context.Context, st store.API, m *store.CrewMember, user string, q stream.Asked) (stream.Put, error) {
	settings, err := st.Settings(ctx)
	if err != nil {
		return stream.Put{}, err
	}
	ask, file, err := permissionCard(wantsTo(m.Name, user), q)
	if err != nil {
		return stream.Put{Why: "This call needs a permission, and it cannot be shown to the operator: " + err.Error() + "." + stream.DoWithout}, nil
	}
	ask.To = or(settings[store.OperatorSetting], defaultOperator())
	if file != "" {
		most := int64(store.DefaultBlobMax)
		if n, err := strconv.ParseInt(settings[store.BlobMaxSetting], 10, 64); err == nil && n > 0 {
			most = n
		}
		if int64(len(file)) > most {
			return stream.Put{Why: fmt.Sprintf(permissionTooLarge, len(file), most) + stream.DoWithout}, nil
		}
		ref, err := st.PutBlob(ctx, []byte(file))
		if err != nil {
			return stream.Put{}, err
		}
		ref.Name = permissionFile
		ask.Files = []store.BlobRef{*ref}
	}
	seq, err := st.AddAsk(ctx, m.Journal, ask, m.Name)
	return stream.Put{Ask: seq}, err
}

// permissionCard is the card for q, and the text of its file where what is to
// run does not stand on the card itself. All of the input is shown, but for a
// switch that is off beside a command on the card: any other field beside the
// command can change what it may do.
func permissionCard(wants string, q stream.Asked) (store.Ask, string, error) {
	var input map[string]json.RawMessage
	if err := json.Unmarshal(q.Input, &input); err != nil || input == nil {
		return store.Ask{}, "", errors.New("what the tool is to be used with is no list of fields")
	}
	codes := 0
	see := func(s, keep string) string {
		s, n := visible(s, keep)
		codes += n
		return s
	}
	tool := see(q.Tool, "")
	purpose, cut := strings.Join(strings.FieldsFunc(q.Purpose, func(r rune) bool { return strings.ContainsRune(" \t\r\n", r) }), " "), ""
	if rs := []rune(purpose); len(rs) > permissionPurpose {
		purpose, cut = string(rs[:permissionPurpose]), "… (cut here)"
	}
	purpose = see(purpose, "")

	names := slices.Sorted(maps.Keys(input))
	values := map[string]string{}
	for name, raw := range input {
		var s string
		if json.Unmarshal(raw, &s) != nil || raw[0] != '"' {
			s = string(raw)
		}
		values[name] = s
	}
	// Only where the card shows every character of it.
	if d, ok := values["description"]; ok && d == purpose && cut == "" {
		names = slices.DeleteFunc(names, func(n string) bool { return n == "description" })
	}
	if i := slices.Index(names, "command"); i > 0 {
		names = slices.Insert(slices.Delete(names, i, i+1), 0, "command")
	}

	ask := store.Ask{
		Question: wants + tool + permissionQuestion,
		Options: []store.AskOption{
			{Label: "Allow once", Consequence: "runs it now, this one time"},
			{Label: "No", Consequence: "the agent is told no and goes on"},
		},
	}
	// Claude Code takes these two as off when they are absent, so one that is
	// false does not keep the command off the card. No other name: false under
	// one that yardr does not know can mean something.
	counted := slices.DeleteFunc(slices.Clone(names), func(n string) bool {
		return (n == "run_in_background" || n == "dangerouslyDisableSandbox") && string(input[n]) == "false"
	})
	file := ""
	if slices.Equal(counted, []string{"command"}) && q.Tool == "Bash" && input["command"][0] == '"' && plainCommand(values["command"]) {
		// As code: the apps draw a line of the card as Markdown, which would
		// take the stars out of a command.
		ask.Context = append(ask.Context, "It is to run: `"+values["command"]+"`")
	} else {
		// It begins with words of yardr's own, so that no input can have it
		// taken for a page or a picture. Each heading says how long its value
		// is: a value can hold a line that looks like the next heading.
		var b strings.Builder
		fmt.Fprintf(&b, "Tool: %s\n", tool)
		for _, name := range names {
			value := see(values[name], "\n\t")
			fmt.Fprintf(&b, "\n%s (%s):\n%s\n", see(name, ""), lineCount(value), value)
		}
		file = b.String()
		ask.Context = append(ask.Context, fmt.Sprintf("What is to run is whole in the file %s, %s.", permissionFile, lineCount(strings.TrimSuffix(file, "\n"))))
	}
	if purpose != "" {
		ask.Context = append(ask.Context, "The agent's own words for it: "+purpose+cut)
	}
	if codes > 0 {
		ask.Context = append(ask.Context, fmt.Sprintf("Characters in it that nobody can see: %d. Each is written as a code, like `\\u{202e}`.", codes))
	}
	ask.Context = append(ask.Context, `"`+store.YouDecide+`" counts as No.`)
	return ask, file, nil
}

// plainCommand says whether a line of the card shows the command as it is: the
// store folds runs of spacing in one, and a backtick would end the code.
func plainCommand(s string) bool {
	_, codes := visible(s, "")
	return s != "" && codes == 0 && !strings.Contains(s, "`") &&
		utf8.RuneCountInString(s) <= permissionShort && strings.Join(strings.Fields(s), " ") == s
}

// visible is s with a code in place of each character that nobody can see but
// those in keep, and how many there were. Some of them turn the direction of
// the text, so that a command reads as another.
func visible(s, keep string) (string, int) {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if unicode.IsPrint(r) || strings.ContainsRune(keep, r) {
			b.WriteRune(r)
			continue
		}
		fmt.Fprintf(&b, `\u{%x}`, r)
		n++
	}
	return b.String(), n
}

func lineCount(s string) string {
	if n := strings.Count(s, "\n") + 1; n > 1 {
		return fmt.Sprintf("%d lines", n)
	}
	return "1 line"
}

// waitPermission waits for as long as nobody settles the member's card seq. It
// ends with an error where the events do: the server is gone, or another now.
func waitPermission(ctx context.Context, st store.API, m *store.CrewMember, seq uint64) (stream.Verdict, error) {
	// The events from before the first look, so that no answer falls between.
	head, err := st.Head(ctx)
	if err != nil {
		return stream.Verdict{}, err
	}
	events, err := st.Subscribe(ctx, head)
	if err != nil {
		return stream.Verdict{}, err
	}
	for {
		cards, err := permissions(ctx, st, m)
		if err != nil {
			return stream.Verdict{}, err
		}
		if v, settled := permissionVerdict(cards, m.Name, seq); settled {
			return v, nil
		}
		for on := false; !on; {
			e, ok := <-events
			if !ok {
				return stream.Verdict{}, errors.New("the yard's events ended")
			}
			on = e.Bead != nil && *e.Bead == m.Journal
		}
	}
}

// permissionVerdict is what came of the card seq among the member's cards. Only
// a pick of the first option is a yes: whatever else settles a card is a no,
// "You decide" too, which would leave the decision to the one who asks.
func permissionVerdict(cards []store.ResolvedAsk, member string, seq uint64) (v stream.Verdict, settled bool) {
	i := slices.IndexFunc(cards, func(r store.ResolvedAsk) bool { return r.Note.Seq == seq })
	if i < 0 {
		return stream.Verdict{Why: permissionLeft + stream.DoWithout}, true
	}
	r := cards[i]
	if waits(r) {
		return v, false
	}
	if r.State == store.AskAnswered && r.Current.Answer.Option == 1 {
		// A copy over a link carries no file (withoutFiles), so a yes from
		// there, author name@yard, was to what the card did not show.
		if len(r.Ask.Files) > 0 && strings.Contains(r.Current.Note.Author, "@") {
			return stream.Verdict{Why: permissionAway + stream.DoWithout}, true
		}
		return stream.Verdict{Allow: true}, true
	}
	why := permissionNo
	if words := strings.TrimSpace(r.Current.Answer.Words); r.Current.Note.Author == member {
		why = permissionLeft
	} else if words != "" {
		why = permissionNoWords + words + "\n"
	}
	return stream.Verdict{Why: why + stream.DoWithout}, true
}

// aboutPermission finds the entries of an inbox that are about the member's own
// permission cards. An answer goes to whoever asked, and the agent has had
// this one as the answer to its call.
func aboutPermission(ctx context.Context, st store.API, m *store.CrewMember, evs []store.Event) (func(store.Event) bool, error) {
	onJournal := func(e store.Event) bool { return e.Kind != "mail" && e.Bead != nil && *e.Bead == m.Journal }
	if !slices.ContainsFunc(evs, onJournal) {
		return func(store.Event) bool { return false }, nil
	}
	cards, err := permissions(ctx, st, m)
	if err != nil {
		return nil, err
	}
	notes := map[uint64]bool{}
	for _, r := range cards {
		notes[r.Note.Seq] = true
		for _, answer := range r.Answers {
			notes[answer.Note.Seq] = true
		}
	}
	return func(e store.Event) bool {
		return onJournal(e) && (notes[seqIn(e, "note")] || notes[seqIn(e, "ask")])
	}, nil
}
