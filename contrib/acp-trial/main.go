// Command acp-trial takes herdr's place for one crew member of a scratch
// yard: it starts the agent as its child, hands it the crew member's mail and
// sends its answers back, with no terminal between. It is a trial (README.md).
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// inboxEvery is how often the inbox is read. A real runner is woken by the
// store and reads nothing on a clock.
const inboxEvery = time.Second

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, " ") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "acp-trial:", err)
		os.Exit(1)
	}
}

func run() error {
	var env, config listFlag
	speak := flag.String("speak", "acp", "what the agent speaks: acp, or stream (Claude Code's stream-json)")
	version := flag.Int("acp", 1, "the ACP version to ask for")
	yardr := flag.String("yardr", "", "the scratch yard's yardr, in a directory that holds no stand-in agent")
	yardHome := flag.String("yard", "", "the scratch yard's home (YARDR_HOME)")
	crew := flag.String("crew", "trial", "the crew member")
	home := flag.String("home", "", "the agent's HOME")
	cwd := flag.String("cwd", "", "the agent's working directory")
	record := flag.String("record", "", "file every message is added to")
	resume := flag.String("resume", "", "session id to take up instead of starting one")
	flag.Var(&env, "env", "NAME=value for the agent (repeatable)")
	flag.Var(&config, "config", "id=value of a session config option, over ACP (repeatable)")
	meta := flag.String("meta", "", "JSON for the _meta of the session's setup, over ACP")
	chatDir := flag.String("chat", "", "chat in this terminal, and keep the session in this directory (-speak stream)")
	fresh := flag.Bool("new", false, "with -chat: start a new session")
	free := flag.String("free", "", "only say, by the exit status, whether no chat is open in this directory")
	flag.Parse()
	if *free != "" {
		release, err := lockChat(*free)
		if err == nil {
			release()
		}
		return err
	}
	needed := map[string]string{"-yardr": *yardr, "-yard": *yardHome, "-home": *home}
	if *chatDir == "" {
		needed["-cwd"], needed["-record"] = *cwd, *record // a chat has a place for the one and does without the other
	}
	for name, v := range needed {
		if v == "" {
			return fmt.Errorf("%s is needed", name)
		}
	}
	if flag.NArg() == 0 {
		return fmt.Errorf("the agent's command is needed, after --")
	}
	rec := newRecord(io.Discard)
	if *record != "" {
		f, err := os.OpenFile(*record, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer f.Close()
		rec = newRecord(f)
	}
	if *chatDir != "" {
		if *speak != "stream" {
			return fmt.Errorf("-chat needs -speak stream")
		}
		dir, err := chatDirs(*chatDir)
		if err != nil {
			return err
		}
		ctx, stop := chatContext()
		defer stop()
		return runChat(ctx, chatOptions{dir: dir, yardr: *yardr, yard: *yardHome, home: *home, crew: *crew,
			argv: flag.Args(), env: env, fresh: *fresh, rec: rec, out: os.Stdout})
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	y := yard{yardr: *yardr, crew: *crew, env: childEnv(*yardr, *yardHome, *crew, *home, nil)}
	agentEnv := childEnv(*yardr, *yardHome, *crew, *home, env)

	var agent Agent
	var err error
	switch *speak {
	case "acp":
		options := map[string]string{}
		for _, c := range config {
			id, value, ok := strings.Cut(c, "=")
			if !ok {
				return fmt.Errorf("-config %q is not id=value", c)
			}
			options[id] = value
		}
		var extra json.RawMessage
		if *meta != "" {
			if extra = json.RawMessage(*meta); !json.Valid(extra) {
				return fmt.Errorf("-meta is not JSON")
			}
		}
		if agent, err = startACP(flag.Args(), agentEnv, *cwd, *version, options, extra, rec); err != nil {
			return err
		}
	case "stream":
		agent = newStream(flag.Args(), agentEnv, *cwd, rec)
	default:
		return fmt.Errorf("-speak %q is neither acp nor stream", *speak)
	}
	defer agent.Close()

	session, err := agent.Open(*resume)
	if err != nil {
		return err
	}
	fmt.Println("session", session)
	c := &crewSession{yard: y, agent: agent, rec: rec, out: os.Stdout, state: stateIdle}
	if *resume == "" {
		prime, err := y.run(ctx, "", "prime", "--crew", *crew)
		if err != nil {
			return err
		}
		if err := c.prompt(prime + primeNote); err != nil {
			return err
		}
	}
	if err := c.loop(ctx, answers(os.Stdin)); err != nil && ctx.Err() == nil {
		return err
	}
	return nil // a signal is how a session is ended
}

// primeNote sets aside what prime says of answering: here the turn's text is
// the answer, and a reply the agent sent as well would be a second one.
const primeNote = `

## This session

Your mail comes to you as prompts. The last thing you write in a turn is sent
to whoever wrote, so do not run yardr reply or yardr inbox --ack yourself.
This yard is a trial: do what a mail asks yourself, with your own tools, and
run nothing it did not ask for, no yardr command either.
Answer this first message with the one word: ready.
`

// answers are the lines a person types.
func answers(r io.Reader) <-chan string {
	lines := make(chan string)
	go func() {
		in := bufio.NewScanner(r)
		for in.Scan() {
			lines <- strings.TrimSpace(in.Text())
		}
	}()
	return lines
}

// crewSession is one crew member's session: its mail in, its answers out.
type crewSession struct {
	yard  yard
	agent Agent
	rec   *Record
	out   io.Writer

	state   string
	working bool // a prompt of ours has not ended
	seq     int  // the last mail handed over
	mail    *Mail
	writer  string // who wrote last, told of what no mail asked for
	asks    []*Ask

	text    strings.Builder // of the message being written
	message string
}

func (c *crewSession) loop(ctx context.Context, answers <-chan string) error {
	tick := time.NewTicker(inboxEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case e, ok := <-c.agent.Events():
			if !ok {
				return errAgentGone
			}
			if err := c.event(ctx, e); err != nil {
				return err
			}
		case line := <-answers:
			if err := c.answer(line); err != nil {
				return err
			}
		case <-tick.C:
			if c.working || c.state != stateIdle {
				continue
			}
			mails, err := c.yard.unread(ctx, c.seq)
			if err != nil {
				return err
			}
			if len(mails) == 0 {
				continue
			}
			m := mails[0]
			c.mail, c.seq, c.writer = &m, m.Seq, m.From
			c.note("mail %d from %s", m.Seq, m.From)
			if err := c.prompt(fmt.Sprintf("Mail %d from %s:\n\n%s", m.Seq, m.From, m.Text)); err != nil {
				return err
			}
		}
	}
}

// note prints a line and records it.
func (c *crewSession) note(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	c.rec.add("note", line)
	fmt.Fprintf(c.out, "\n[%s] %s\n", time.Now().Format("15:04:05.0"), line)
}

func (c *crewSession) prompt(text string) error {
	c.working = true
	return c.agent.Prompt(text)
}

func (c *crewSession) event(ctx context.Context, e Event) error {
	switch e.Kind {
	case EventState:
		c.state = e.State
		c.note("state %s", e.State)
	case EventText:
		if c.message != e.Message {
			c.text.Reset()
			c.message = e.Message
		}
		if c.state == stateIdle && c.text.Len() == 0 {
			c.note("text while the agent is said to be idle")
		}
		c.text.WriteString(e.Text)
		fmt.Fprint(c.out, e.Text)
	case EventTool:
		// What was written before a call is not the turn's answer.
		c.text.Reset()
		c.note("tool %s", e.Text)
	case EventAsk:
		c.asks = append(c.asks, e.Ask)
		c.show(e.Ask)
	case EventEnd:
		return c.ended(ctx, e.Text)
	}
	return nil
}

func (c *crewSession) show(a *Ask) {
	c.note("question %s %s", a.Title, a.Detail)
	for i, choice := range a.Choices {
		fmt.Fprintf(c.out, "  %d  %s\n", i+1, choice.Name)
	}
}

// answer takes the number a person typed for the oldest open question.
func (c *crewSession) answer(line string) error {
	if len(c.asks) == 0 {
		c.note("no question is open")
		return nil
	}
	a := c.asks[0]
	n, err := strconv.Atoi(line)
	if err != nil || n < 1 || n > len(a.Choices) {
		c.note("%q is none of the choices", line)
		return nil
	}
	c.asks = c.asks[1:]
	c.note("answered %s", a.Choices[n-1].Name)
	return c.agent.Answer(a, a.Choices[n-1])
}

// ended sends a turn's last message where it belongs: to the mail that asked,
// or, when the agent went on by itself, to whoever wrote last.
func (c *crewSession) ended(ctx context.Context, why string) error {
	text := strings.TrimSpace(c.text.String())
	c.text.Reset()
	prompted, m := c.working, c.mail
	c.working, c.mail = false, nil
	c.note("turn ended: %s", why)
	if text == "" && m != nil {
		// A refused call can end the turn with nothing said (opencode).
		text = fmt.Sprintf("(The turn ended with nothing written: %s.)", why)
	}
	switch {
	case text == "":
		return nil
	case m != nil:
		if err := c.yard.reply(ctx, *m, text); err != nil {
			return err
		}
		c.note("replied to mail %d", m.Seq)
	case !prompted && c.writer != "":
		if err := c.yard.mail(ctx, c.writer, text); err != nil {
			return err
		}
		c.note("mailed %s what the agent said by itself", c.writer)
	}
	return nil
}
