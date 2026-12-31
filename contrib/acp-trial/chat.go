package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

// chatFlags hold Claude Code to what a crew member may do. No settings are
// read, so that no rule, hook or plugin of the person's own lets something
// through unasked. The tools are named one by one: others reach the person's
// other sessions, their phone or the cloud, and ask nobody.
var chatFlags = []string{"--setting-sources", "", "--tools", "Bash,Read,Edit,Write,WebFetch,WebSearch,Task,TaskStop"}

// chatNote goes under the crew member's prime. A person reads along here,
// so the way prime has of answering, by a command, does not hold.
const chatNote = `

## This session

This is a chat. The person you serve sits at a terminal and reads your words
as you write them. Their mail comes to you as messages. Write your answer as
plain text, with no markup: the last thing you write in a turn is also sent to
them as your reply, so run neither yardr reply nor yardr inbox --ack.
Do what they ask yourself, with your own tools. Every command is shown to
them first and runs when they say yes. When they say no, go on without it.
Name no actor and no home in a yardr command: you are known already.
You have no handoff and no journal here.

`

// refusal is what an agent is told of a command the chat does not ask about.
const refusal = "Refused by the chat, and the person was not asked: the call names an actor or the yard's own variables " +
	"(--actor, --home, YARDR_ACTOR, YARDR_CREW, YARDR_HOME), or goes round them (env -i, env -u, unset, --unix-socket). " +
	"A crew member acts as itself. Run yardr without them, and write them into no file."

type chatOptions struct {
	dir, yardr, yard, home, crew string
	argv, env                    []string
	fresh                        bool
	rec                          *Record
	in                           io.Reader // the terminal, when nil
	out                          io.Writer
	every, quiet                 time.Duration // a test's, for postEvery and quiet
}

// runChat holds a chat with the crew member until the person ends it.
func runChat(ctx context.Context, o chatOptions) error {
	release, err := lockChat(o.dir)
	if err != nil {
		return err
	}
	defer release()
	k, err := openKeep(o.dir)
	if err != nil {
		return err
	}
	crew := yard{yardr: o.yardr, crew: o.crew, env: childEnv(o.yardr, o.yard, o.crew, o.home, nil)}
	if !crew.answers(ctx) {
		return errors.New("the yard does not answer: see yardr status, and start it with yardr up")
	}
	m, err := crew.member(ctx)
	switch {
	case errors.Is(err, errNoMember):
		return fmt.Errorf("the yard has no crew member %s: add it first, as the README of contrib/acp-trial says", o.crew)
	case err != nil:
		return err
	case !m.Stopped:
		return fmt.Errorf("%s runs in the yard, or is being started or stopped there, and must not run twice. Stop it, and start the chat again:\n  yardr crew stop %s", o.crew, o.crew)
	case m.Serves == "" || strings.Contains(m.Serves, ","):
		return fmt.Errorf("%s has to serve one person, who is then the one who types here:\n  yardr crew set %s for=<user>", o.crew, o.crew)
	}
	person := yard{yardr: o.yardr, crew: m.Serves, env: personEnv(o.yardr, o.yard, m.Serves, o.home)}

	session := k.now().Session
	if o.fresh {
		session = ""
	}
	c := newChat(o.crew, k)
	c.yard = o.yard
	c.quiet = cmp.Or(o.quiet, quiet)
	if width, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
		c.resize(width) // what is printed before the first message about it
	}
	if session == "" {
		if err := k.change(func(k *kept) { k.Session, k.Handed = "", 0 }); err != nil {
			return err
		}
		prime, err := crew.run(ctx, "", "prime", "--crew", o.crew)
		if err != nil {
			return err
		}
		c.prime = strings.ReplaceAll(prime, "mail from "+m.Serves+":", "mail from the person you serve:") + chatNote
	}

	family, err := newFamily(os.Getenv("SHELL"))
	if err != nil {
		return err
	}
	defer family.close() // after the agent's own end, for what that left behind
	env := childEnv(o.yardr, o.yard, o.crew, o.home, append([]string{"SHELL=" + family.shell}, o.env...))
	agent := newStream(append(o.argv[:len(o.argv):len(o.argv)], chatFlags...), env, filepath.Join(o.dir, "work"), o.rec)
	defer agent.Close()
	if c.session, err = agent.Open(session); err != nil {
		return err
	}
	c.agent, c.resumed = agent, session != ""
	family.watch(agent.cmd.Process.Pid)

	options := []tea.ProgramOption{tea.WithOutput(o.out)}
	if o.in != nil {
		options = append(options, tea.WithInput(o.in))
	}
	program := tea.NewProgram(c, options...)
	p := newPost(crew, person, m.Serves, k, func(msg any) { program.Send(msg) })
	p.every = cmp.Or(o.every, postEvery)
	c.post = p
	l := newLive(o.yard, o.crew, func(msg any) { program.Send(msg) })
	c.live = l.set
	texts, err := p.history(ctx, 6)
	if err != nil {
		return err
	}
	if c.resumed {
		c.showHistory(texts, m.Serves)
	}

	posting, stopPosting := context.WithCancel(ctx)
	posted := make(chan struct{})
	go func() { p.run(posting); close(posted) }()
	living, stopLiving := context.WithCancel(context.WithoutCancel(ctx))
	lived := make(chan struct{})
	go func() { l.run(living); close(lived) }()
	go func() {
		for e := range agent.Events() {
			program.Send(e)
		}
		program.Send(agentGone{})
	}()
	go func() {
		<-posting.Done()
		program.Quit()
	}()
	_, err = program.Run()
	if c.busy() {
		_ = agent.Interrupt() // else it would finish its turn before it ends
	}
	family.end()
	agent.Close()
	stopPosting()
	<-posted
	stopLiving() // after the last letter, which takes the text's place
	<-lived
	return err
}

// chatContext ends when the terminal goes away, or the program is told to.
func chatContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGTERM)
}

// chatAgent is what a chat needs of an agent, which Claude Code's stream has.
type chatAgent interface {
	Prompt(text string) error
	Answer(ask *Ask, choice Choice) error
	Refuse(ask *Ask, why string) error
	Interrupt() error
}

type (
	agentGone struct{}
	printed   struct{}
)

// said is one text to the crew member: typed here, or mail from elsewhere.
type said struct {
	id   int64 // of the letter it went out as, when typed here
	seqs []int // the mails it is in the yard, once known
	text string
}

// chat is the screen and the turns of one conversation. What was said is
// printed and stays in the terminal's scrollback; the view under it is only
// the row being written, what waits, the state and the input line.
type chat struct {
	crew  string
	yard  string // its home
	agent chatAgent
	post  *post
	keep  *keep
	now   func() time.Time
	quiet time.Duration

	prime   string // goes in front of the first message of a new session
	session string
	resumed bool
	ready   bool // the agent has started

	input textinput.Model
	width int

	out      []string // rows to print
	printing bool
	line     string // what is written of the row being written

	state    string // the agent's own word
	tool     string // running, "" while it writes
	turn     *said  // what the agent works on
	waiting  []*said
	asks     []*Ask
	askedAt  time.Time // when the first of asks was shown
	answer   string    // what is typed of an answer to it
	keyAt    time.Time // the last key's
	stopping bool

	text    strings.Builder // the message being written, which may be the reply
	message string

	live    func(liveText) // has the yard pass on what is written, nil in a test without it
	shown   string         // the last message as the live text has it, which a call leaves standing
	shownTo *said          // what it answers

	quitting bool
	gone     bool // the agent
}

// quiet is how long a question stands, and no key is pressed, before a key
// begins an answer: a word that was being typed when it came must not.
const quiet = time.Second

func newChat(crew string, k *keep) *chat {
	in := textinput.New()
	in.Prompt = "> "
	in.Focus()
	c := &chat{crew: crew, keep: k, now: time.Now, quiet: quiet, input: in, state: stateIdle}
	c.resize(80)
	return c
}

func (c *chat) resize(width int) {
	c.width = max(width, 20)
	c.input.Width = c.width - 4
}

func (c *chat) busy() bool { return !c.gone && (c.turn != nil || c.state != stateIdle) }

func (c *chat) Init() tea.Cmd { return tea.Batch(textinput.Blink, c.flush()) }

func (c *chat) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		c.resize(msg.Width)
		if len(c.asks) > 0 {
			c.showAsk() // whole again, at this width
		}
	case tea.KeyMsg:
		cmd = c.key(msg)
	case Event:
		c.event(msg)
	case agentGone:
		c.agentEnded()
	case mailCame:
		c.mail(msg.Mails)
	case mailSent:
		c.sent(msg)
	case postSays:
		c.notice(msg.Text)
	case chatIsOver:
		if !c.quitting {
			c.notice(msg.Why)
			c.quitting = true
		}
	case printed:
		c.printing = false
	default:
		c.input, cmd = c.input.Update(msg)
	}
	c.next()
	if c.ready && c.live != nil {
		c.live(c.liveText())
	}
	return c, tea.Batch(cmd, c.flush())
}

// flush prints what waits, one batch at a time: two commands of bubbletea's
// may overtake each other. The program ends when all is printed.
func (c *chat) flush() tea.Cmd {
	if c.printing {
		return nil
	}
	if len(c.out) > 0 {
		text := strings.Join(c.out, "\n")
		c.out, c.printing = nil, true
		return tea.Sequence(tea.Println(text), func() tea.Msg { return printed{} })
	}
	if c.quitting {
		return tea.Quit
	}
	return nil
}

func (c *chat) key(k tea.KeyMsg) tea.Cmd {
	before := c.keyAt
	c.keyAt = c.now()
	switch {
	case k.Type == tea.KeyCtrlD, k.Type == tea.KeyCtrlC && !c.busy():
		c.endLine()
		c.quitting = true
	case k.Type == tea.KeyCtrlC:
		c.stopping = true
		c.try(c.agent.Interrupt())
	case len(c.asks) > 0:
		c.answerKey(k, before)
	case k.Type == tea.KeyEnter:
		c.typed()
	default:
		var cmd tea.Cmd
		c.input, cmd = c.input.Update(k)
		return cmd
	}
	return nil
}

// answerKey takes a key for the answer's own line, which leaves the message
// in the input line as it is. Only Enter answers.
func (c *chat) answerKey(k tea.KeyMsg, before time.Time) {
	if c.answer == "" && (c.keyAt.Sub(c.askedAt) < c.quiet || c.keyAt.Sub(before) < c.quiet) {
		return
	}
	switch {
	case k.Paste || k.Alt:
	case k.Type == tea.KeyRunes || k.Type == tea.KeySpace:
		c.answer += string(k.Runes)
	case k.Type == tea.KeyBackspace && c.answer != "":
		typed := []rune(c.answer)
		c.answer = string(typed[:len(typed)-1])
	case k.Type == tea.KeyEnter:
		c.answered()
	}
}

func (c *chat) answered() {
	a, typed := c.asks[0], c.answer
	c.answer = ""
	var choice Choice
	switch typed {
	case "y", "yes":
		choice = a.Choices[0]
		c.print(quietStyle, "Yes, this once.")
	case "n", "no":
		choice = a.Choices[1]
		c.print(quietStyle, "No.")
	default:
		c.notice("That is no answer. Type y or n, and then Enter.")
		return
	}
	c.gap()
	c.try(c.agent.Answer(a, choice))
	c.nextAsk()
}

func (c *chat) nextAsk() {
	c.asks = c.asks[1:]
	if len(c.asks) > 0 {
		c.showAsk()
	}
}

func (c *chat) showAsk() {
	c.askedAt, c.answer = c.now(), "" // what was typed was for another question
	a := c.asks[0]
	command, purpose, others := callOf(a.Input)
	c.gap()
	c.print(questionStyle, fmt.Sprintf("%s asks: may it use %s?", c.crew, toolName(a.Tool)))
	if purpose != "" {
		c.print(plainStyle, "What for, in its words:")
		c.out = append(c.out, bar(oneLine(purpose), c.width)...)
		c.print(plainStyle, "What it would run or use:")
	}
	for _, part := range []string{command, others} {
		if part != "" {
			c.out = append(c.out, bar(part, c.width)...)
		}
	}
}

// typed sends the input line off: to the yard as mail, and to the agent.
func (c *chat) typed() {
	text := strings.TrimSpace(c.input.Value())
	if text == "" {
		return
	}
	if len(text) > maxMail {
		c.notice(fmt.Sprintf("That is %d bytes, and one message takes %d. It is still in the line.", len(text), maxMail))
		return
	}
	s := &said{id: newID(), text: text}
	c.input.Reset()
	c.waiting = append(c.waiting, s)
	c.try(c.post.send(letter{Kind: letterTyped, ID: s.id, Text: text}))
}

func (c *chat) mail(mails []Mail) {
	s := &said{text: wholeText(mails)}
	for _, m := range mails {
		s.seqs = append(s.seqs, m.Seq)
	}
	c.waiting = append(c.waiting, s)
}

func (c *chat) sent(m mailSent) {
	for _, s := range append(c.waiting[:len(c.waiting):len(c.waiting)], c.turn, c.shownTo) {
		if s != nil && s.id == m.ID {
			s.seqs = []int{m.Seq}
		}
	}
	c.handed()
}

// handed keeps which mail the agent has, for a chat that ends before the
// answer: the mail comes again then, and the agent should know why.
func (c *chat) handed() {
	if c.turn != nil && len(c.turn.seqs) > 0 {
		seq := c.turn.seqs[0]
		c.try(c.keep.change(func(k *kept) { k.Handed = seq }))
	}
}

// next hands the agent what waits, when it is free.
func (c *chat) next() {
	if !c.ready || c.busy() || c.gone || c.quitting || len(c.waiting) == 0 {
		return
	}
	s := c.waiting[0]
	c.waiting = c.waiting[1:]
	c.gap()
	from := ""
	if s.id == 0 {
		from = " (from an app)"
	}
	c.print(personStyle, "> "+spoken(s.text)+from)
	c.gap()
	prompt := "Mail from the person you serve:\n\n" + s.text
	if len(s.seqs) > 0 && s.seqs[0] == c.keep.now().Handed {
		prompt = "The chat was closed before you had answered this mail. Answer it now.\n\n" + prompt
	}
	c.turn, c.tool = s, ""
	c.handed()
	c.try(c.agent.Prompt(c.prime + prompt))
}

func (c *chat) event(e Event) {
	switch e.Kind {
	case EventReady:
		c.ready = true
	case EventState:
		c.state = e.State
	case EventMessage:
		c.tool = ""
		c.shown, c.shownTo = "", c.turn
	case EventText:
		if c.message != e.Message {
			c.text.Reset()
			c.message = e.Message
			c.endLine()
		}
		c.tool = ""
		c.text.WriteString(e.Text)
		c.shown += spoken(e.Text)
		c.write(spoken(e.Text))
	case EventTool:
		c.text.Reset() // what was written before a call is not the answer
		c.endLine()
		c.tool = e.Text
		c.print(quietStyle, "· "+toolName(e.Text))
	case EventAsk:
		c.asked(e.Ask)
	case EventRefused:
		command, _, others := callOf(e.Ask.Input)
		c.refused("a helper of the agent's asked to use "+toolName(e.Ask.Tool)+".", strings.TrimSpace(command+"\n"+others))
	case EventCancel:
		for i, a := range c.asks {
			if string(a.id) != string(e.Ask.id) {
				continue
			}
			c.print(quietStyle, "The question is withdrawn. Nothing ran.")
			if i == 0 {
				c.nextAsk()
			} else {
				c.asks = append(c.asks[:i], c.asks[i+1:]...)
			}
			break
		}
	case EventEnd:
		c.ended(e)
	}
}

func (c *chat) asked(a *Ask) {
	if part := forbidden(a.Input, c.yard); part != "" {
		c.refused("it names an actor or the yard's own variables, or goes round them.", part)
		c.try(c.agent.Refuse(a, refusal))
		return
	}
	c.asks = append(c.asks, a)
	if len(c.asks) == 1 {
		c.endLine()
		c.showAsk()
	}
}

func (c *chat) refused(why, part string) {
	c.print(noticeStyle, "Refused without asking you: "+why)
	c.out = append(c.out, bar(part, c.width)...)
}

// ended sends the turn's last message to the yard as the answer.
func (c *chat) ended(e Event) {
	if !c.ready {
		return // it did not start: agentEnded says so
	}
	c.endLine()
	for _, a := range c.asks {
		c.print(quietStyle, "The turn ended before you answered. The question is refused.")
		c.try(c.agent.Refuse(a, "The turn ended before the person had answered."))
	}
	text := strings.TrimSpace(spoken(c.text.String()))
	s, stopped := c.turn, c.stopping
	c.text.Reset()
	c.turn, c.tool, c.asks, c.stopping = nil, "", nil, false
	why := ""
	switch {
	case stopped:
		why = "Stopped by you before it was finished."
	case e.Err != "":
		why = "No answer. " + e.Err
	case text == "" && s != nil:
		why = "The turn ended with nothing written."
	}
	if why != "" {
		c.notice(why)
		text = strings.TrimSpace(text + "\n\n(" + why + ")")
	}
	if e.Err == "" || stopped {
		c.prime = ""
	}
	c.try(c.keep.change(func(k *kept) {
		if c.prime == "" {
			k.Session = c.session
		}
		k.Handed = 0
	}))
	c.shown, c.shownTo = text, s
	switch {
	case s != nil:
		c.try(c.post.send(letter{Kind: letterReply, To: s.seqs, ID: s.id, Text: text}))
	case text != "": // it went on by itself, when something it had started ended
		c.try(c.post.send(letter{Kind: letterMail, Text: text}))
	}
}

func (c *chat) agentEnded() {
	c.gone = true
	if c.quitting {
		return
	}
	c.endLine()
	why := "Claude Code has ended, so the chat ends too. Open it again to go on."
	if c.resumed && !c.ready {
		why = "Claude Code could not take up the last session. Start a new one with -new."
	}
	c.notice(why)
	c.quitting = true
}

// try says what went wrong and goes on. An agent that cannot be written to
// is gone, which it says itself.
func (c *chat) try(err error) {
	if err != nil && !c.gone {
		c.notice("Something went wrong: " + err.Error())
	}
}

func (c *chat) showHistory(texts [][]Mail, person string) {
	for _, parts := range texts {
		c.gap()
		if parts[0].From == person {
			c.print(personStyle, "> "+spoken(wholeText(parts)))
		} else {
			c.print(plainStyle, spoken(wholeText(parts)))
		}
	}
	c.gap()
	c.print(quietStyle, "The same session goes on.")
}

// write prints the rows that are full and keeps the one that is not.
func (c *chat) write(text string) {
	c.line += text
	for {
		line, rest, whole := strings.Cut(c.line, "\n")
		row, left, full := firstRow(line, c.width-1, true)
		switch {
		case full && whole:
			c.line = left + "\n" + rest
		case full:
			c.line = left
		case whole:
			c.line = rest
		default:
			return
		}
		c.out = append(c.out, row)
	}
}

func (c *chat) endLine() {
	if c.line != "" {
		c.write("\n")
	}
}

func (c *chat) print(style interface{ Render(...string) string }, text string) {
	c.endLine()
	for _, row := range rows(text, c.width-1, true) {
		c.out = append(c.out, style.Render(row))
	}
}

func (c *chat) notice(text string) { c.print(noticeStyle, "! "+visible(text)) }

func (c *chat) gap() {
	c.endLine()
	c.out = append(c.out, "")
}

func (c *chat) View() string {
	if c.quitting && len(c.out) == 0 {
		return ""
	}
	var view []string
	if c.line != "" {
		view = append(view, c.line)
	}
	for _, s := range c.waiting {
		row, _, _ := firstRow(strings.ReplaceAll("waiting: "+spoken(s.text), "\n", " "), c.width-1, false)
		view = append(view, quietStyle.Render(row))
	}
	row, _, _ := firstRow(c.crew+": "+c.status(), c.width-1, false)
	line := c.input.View()
	if len(c.asks) > 0 {
		line, _, _ = firstRow("y or n: "+visible(c.answer), c.width-2, false)
		line += cursorStyle.Render(" ")
	}
	return strings.Join(append(view, quietStyle.Render(row), line), "\n")
}

func (c *chat) status() string {
	switch {
	case c.gone:
		return "stopped"
	case len(c.asks) > 0:
		return "asking you · y and Enter runs it once · n and Enter refuses it"
	case c.stopping:
		return "stopping"
	case c.tool != "":
		return "running " + toolName(c.tool)
	case !c.ready:
		return "starting"
	case c.busy():
		return "writing · Ctrl-C stops it"
	}
	return "ready · Ctrl-D ends the chat"
}

// chatDirs are the files a chat needs in its directory.
func chatDirs(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	return dir, os.MkdirAll(filepath.Join(dir, "work"), 0o700)
}
