package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"yardr.dev/yardr/internal/testload"
)

// standInYardr is the yardr of a yard that is a directory: its mail one line
// each, and a file for each thing that can be so (down, started, lose).
func standInYardr(args []string) (status int) {
	home, actor := os.Getenv("YARDR_HOME"), os.Getenv("YARDR_ACTOR")
	is := func(name string) bool { _, err := os.Stat(filepath.Join(home, name)); return err == nil }
	command := strings.Join(args, " ")
	out := func(v any) { _ = json.NewEncoder(os.Stdout).Encode(v) }
	if command == "server status --json" {
		out(map[string]bool{"running": !is("down")})
		return 0
	}
	if is("down") {
		fmt.Fprintln(os.Stderr, "no server")
		return 1
	}
	mails, acked := standInMails(home)
	unread := slices.DeleteFunc(slices.Clone(mails), func(m standInMail) bool { return m.To != "trial" || m.Seq <= acked })
	write := func(to string) {
		text, _ := io.ReadAll(os.Stdin)
		standInWrite(home, actor, to, string(text))
	}
	switch args[0] {
	case "crew":
		out(map[string]any{"inbox": len(unread), "crew": map[string]any{
			"config": map[string]string{"for": "ada"}, "enabled": is("started"), "state": "stopped"}})
	case "prime":
		fmt.Println("the prime")
	case "inbox":
		if args[3] == "--ack" {
			_ = os.WriteFile(filepath.Join(home, "acked"), []byte(args[4]), 0o600)
			return 0
		}
		events := []any{}
		for _, m := range unread {
			events = append(events, map[string]any{"seq": m.Seq, "kind": "mail", "actor": m.From, "data": map[string]string{"text": m.Text}})
		}
		out(map[string]any{"events": events})
	case "mail":
		if args[1] != "--with" {
			write(args[1])
			return 0
		}
		after, _ := strconv.Atoi(args[4])
		between := []standInMail{}
		for _, m := range mails {
			if m.Seq > after {
				m.Read = m.To != "trial" || m.Seq <= acked
				between = append(between, m)
			}
		}
		out(between)
	case "reply":
		write("ada")
		if len(unread) > 0 && strconv.Itoa(unread[0].Seq) == args[1] {
			_ = os.WriteFile(filepath.Join(home, "acked"), []byte(args[1]), 0o600)
		}
		if is("lose") { // the mail is written, and the command fails
			_ = os.Remove(filepath.Join(home, "lose"))
			return 1
		}
	}
	return 0
}

type standInMail struct {
	Mail
	To string `json:"to"`
}

func standInMails(home string) (mails []standInMail, acked int) {
	b, _ := os.ReadFile(filepath.Join(home, "mail"))
	for i, line := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		var m standInMail
		if json.Unmarshal(line, &m) == nil {
			m.Seq = i + 1
			mails = append(mails, m)
		}
	}
	a, _ := os.ReadFile(filepath.Join(home, "acked"))
	acked, _ = strconv.Atoi(string(a))
	return mails, acked
}

func standInWrite(home, from, to, text string) {
	line, _ := json.Marshal(standInMail{Mail{From: from, Text: text}, to})
	f, err := os.OpenFile(filepath.Join(home, "mail"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		_, _ = f.Write(append(line, '\n'))
		f.Close()
	}
}

// standInStream speaks Claude Code's stream. What a message asks for is its
// last line's first word.
func standInStream() {
	session := os.Args[len(os.Args)-1]
	if slices.Contains(os.Args, "--resume") {
		if _, err := os.Stat(session); err != nil {
			fmt.Println(`{"type":"result","subtype":"error_during_execution","is_error":true}`)
			os.Exit(1)
		}
	}
	in := bufio.NewScanner(os.Stdin)
	send := func(m map[string]any) {
		line, _ := json.Marshal(m)
		fmt.Println(string(line))
	}
	stream := func(event map[string]any) { send(map[string]any{"type": "stream_event", "event": event}) }
	say := func(parts ...string) {
		stream(map[string]any{"type": "message_start", "message": map[string]string{"id": newUUID()}})
		for _, part := range parts {
			stream(map[string]any{"type": "content_block_delta", "delta": map[string]string{"type": "text_delta", "text": part}})
		}
	}
	state := func(s string) {
		send(map[string]any{"type": "system", "subtype": "session_state_changed", "state": s})
	}
	for in.Scan() {
		var m struct {
			Type    string `json:"type"`
			Message struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		_ = json.Unmarshal(in.Bytes(), &m)
		if m.Type == "control_request" {
			send(map[string]any{"type": "control_response", "response": map[string]string{"request_id": "initialize"}})
			continue
		}
		state(stateRunning)
		lines := strings.Split(m.Message.Content[0].Text, "\n")
		word, rest, _ := strings.Cut(lines[len(lines)-1], " ")
		end := map[string]any{"type": "result", "subtype": "success"}
		switch word {
		case "remember":
			_ = os.WriteFile(session, []byte(rest), 0o600)
			say("kept, after " + strconv.FormatBool(strings.Contains(m.Message.Content[0].Text, "the prime")))
		case "recall":
			b, _ := os.ReadFile(session)
			say("it was " + string(b))
		case "pieces": // until interrupted
			say("one ", "two ")
			in.Scan()
			end = map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true}
		case "fail":
			send(map[string]any{"type": "assistant", "error": "authentication_failed"})
			end = map[string]any{"type": "result", "subtype": "success", "is_error": true, "result": "Please run /login"}
		case "run", "helper":
			say("before the call")
			var parent any
			if word == "helper" {
				parent = "toolu_1"
			}
			stream(map[string]any{"type": "content_block_start", "content_block": map[string]string{"type": "tool_use", "name": "Bash"}})
			send(map[string]any{"type": "control_request", "request_id": "q", "parent_tool_use_id": parent, "request": map[string]any{"subtype": "can_use_tool",
				"tool_name": "Bash", "input": map[string]string{"command": rest, "description": "a try"}}})
			in.Scan()
			var got struct {
				Response struct {
					Response struct{ Behavior, Message string }
				}
			}
			_ = json.Unmarshal(in.Bytes(), &got)
			say("got " + got.Response.Response.Behavior + " " + got.Response.Response.Message)
		default:
			say("echo " + word)
		}
		send(end)
		state(stateIdle)
	}
}

// window is a terminal a test types into and reads.
type window struct {
	t     *testing.T
	yard  string
	keys  io.Writer
	ended chan error

	mu   sync.Mutex
	seen bytes.Buffer
	from int // what wait has passed
}

func (w *window) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.seen.Write(b)
}

func openWindow(t *testing.T, dir, home string) *window {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	keys, typed := io.Pipe()
	w := &window{t: t, yard: home, keys: typed, ended: make(chan error, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		w.ended <- runChat(ctx, chatOptions{dir: dir, yardr: filepath.Join(home, "bin", "yardr"), yard: home, home: home, crew: "trial",
			argv: []string{exe}, env: []string{"ACP_TRIAL_STANDIN=stream"}, rec: newRecord(io.Discard),
			in: keysReader{keys}, out: w, every: 20 * time.Millisecond,
			quiet: -1}) // any key counts at once: TestOnlyAConsideredKeyAnswers has the rule
	}()
	t.Cleanup(cancel)
	return w
}

type keysReader struct{ io.Reader }

func (w *window) until(what string, ok func() bool) {
	w.t.Helper()
	for deadline := time.Now().Add(testload.Scale(8 * time.Second)); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.t.Fatalf("no %s; the window:\n%s", what, ansi.Strip(w.seen.String()))
		}
	}
}

// wait waits until the window shows text, after what it was waited for last.
func (w *window) wait(text string) {
	w.t.Helper()
	w.until(strconv.Quote(text), func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		shown := ansi.Strip(w.seen.String())
		i := strings.Index(shown[min(w.from, len(shown)):], text)
		if i >= 0 {
			w.from += i + len(text)
		}
		return i >= 0
	})
}

func (w *window) typing(keys string) {
	w.t.Helper()
	// Two keys in one read would be one paste to the program.
	for _, k := range keys {
		if _, err := io.WriteString(w.keys, string(k)); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *window) say(text string) { w.t.Helper(); w.typing(text + "\r") }

// mails waits until the crew member wrote text, and says how often it did.
func (w *window) mails(text string) int {
	w.t.Helper()
	n := 0
	w.until("mail "+strconv.Quote(text), func() bool {
		n = 0
		all, _ := standInMails(w.yard)
		for _, m := range all {
			if m.From == "trial" && strings.Contains(m.Text, text) {
				n++
			}
		}
		return n > 0
	})
	return n
}

func standInYard(t *testing.T) (home string, set func(name string, on bool)) {
	t.Helper()
	home = t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Mkdir(filepath.Join(home, "bin"), 0o700), os.Symlink(exe, filepath.Join(home, "bin", "yardr"))); err != nil {
		t.Fatal(err)
	}
	return home, func(name string, on bool) {
		path := filepath.Join(home, name)
		err := os.WriteFile(path, nil, 0o600)
		if !on {
			err = os.Remove(path)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestChat(t *testing.T) {
	t.Parallel()
	home, set := standInYard(t)
	dir, err := chatDirs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := openWindow(t, dir, home)
	w.wait("trial: ready")

	w.say("remember siding")
	w.wait("> remember siding")
	w.wait("kept, after true")
	if n := w.mails("kept"); n != 1 {
		t.Errorf("%d answers in the yard, want 1", n)
	}

	// An answer in pieces stands there before its turn ends, what is typed
	// meanwhile waits, and Ctrl-C lets it through.
	w.say("pieces")
	w.wait("one two")
	w.until("live text that answers the line typed", func() bool {
		got, _ := liveAt(t, home)
		mails, _ := standInMails(home)
		typed := mails[len(mails)-1]
		return typed.Text == "pieces" && got == liveText{State: "writing", Answers: typed.Seq, Text: "one two"}
	})
	w.say("later")
	w.wait("waiting: later")
	w.typing("\x03")
	w.wait("Stopped by you")
	w.wait("echo later")
	w.mails("one two\n\n(Stopped by you before it was finished.)")

	w.say("run touch a-file")
	w.wait("touch a-file")
	w.typing("no way\r")
	w.wait("Type y or n")
	w.typing("n\r")
	w.wait("got deny The person said no to this call.")
	w.say("run touch a-file")
	w.wait("y and Enter runs it once")
	w.typing("\rwhat\r")
	w.wait("Type y or n")
	w.typing("y\r")
	w.wait("got allow")

	w.say("helper touch a-file")
	w.wait("Refused without asking you: a helper")
	w.wait("touch a-file")
	w.wait("got deny A subagent's call")

	w.say("run yardr --actor ada status")
	w.wait("Refused without asking you")
	w.wait("got deny Refused by the chat")

	standInWrite(home, "ada", "trial", "hello from an app")
	w.wait("> hello from an app (from an app)")
	w.wait("echo hello")

	// The yard goes away: the agent answers on, and the answer goes out once.
	set("down", true)
	w.wait("The yard does not answer")
	w.say("away")
	w.wait("echo away")
	set("lose", true)
	set("down", false)
	w.wait("The yard answers again")
	if n := w.mails("echo away"); n != 1 {
		t.Errorf("the answer is in the yard %d times, want once", n)
	}

	w.say("fail")
	w.wait("Claude Code is not logged in")

	if _, err := lockChat(dir); !errors.Is(err, errChatOpen) {
		t.Errorf("a second chat: %v, want it refused", err)
	}
	set("started", true)
	w.wait("trial was started in the yard")
	if err := <-w.ended; err != nil {
		t.Errorf("the chat ended with %v", err)
	}
	if got, there := liveAt(t, home); there {
		t.Errorf("the chat has ended, and its live text says %+v", got)
	}
	if err := runChat(context.Background(), chatOptions{dir: dir, yardr: filepath.Join(home, "bin", "yardr"), yard: home, crew: "trial"}); err == nil || !strings.Contains(err.Error(), "yardr crew stop trial") {
		t.Errorf("opened beside the running member: %v, want what to do", err)
	}
	set("started", false)

	w = openWindow(t, dir, home)
	w.wait("echo hello")
	w.wait("The same session goes on.")
	w.say("recall")
	w.wait("it was siding")
	set("down", true)
	w.wait("The yard does not answer")
	w.say("owed")
	w.wait("echo owed")
	w.typing("\x04")
	if err := <-w.ended; err != nil {
		t.Errorf("the chat ended with %v", err)
	}
	set("down", false)

	// What the yard did not get goes out at the next opening, and is not
	// asked again.
	w = openWindow(t, dir, home)
	w.mails("echo owed")
	w.say("last")
	w.mails("echo last")
	if n := w.mails("echo owed"); n != 1 {
		t.Errorf("the owed answer is in the yard %d times, want once", n)
	}
	w.typing("\x04")
	if err := <-w.ended; err != nil {
		t.Errorf("the chat ended with %v", err)
	}
	if _, acked := standInMails(home); acked == 0 {
		t.Error("nothing is marked handled")
	}
}

type fakeAgent struct{ answers []string }

func (f *fakeAgent) Prompt(string) error { return nil }
func (f *fakeAgent) Interrupt() error    { return nil }
func (f *fakeAgent) Answer(_ *Ask, choice Choice) error {
	f.answers = append(f.answers, choice.ID)
	return nil
}
func (f *fakeAgent) Refuse(*Ask, string) error {
	f.answers = append(f.answers, "refused")
	return nil
}

// asking is a chat whose clock and agent are the test's, with every question
// of inputs put to it.
func asking(t *testing.T, inputs ...string) (c *chat, agent *fakeAgent, now *time.Time) {
	t.Helper()
	k, err := openKeep(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	agent, now = &fakeAgent{}, new(time.Time)
	*now = time.Now()
	c = newChat("trial", k)
	c.agent, c.now, c.yard = agent, func() time.Time { return *now }, "/srv/depot"
	c.Update(Event{Kind: EventReady})
	for _, letter := range "half" {
		c.Update(typedKey(string(letter)))
	}
	*now = now.Add(2 * quiet)
	for _, input := range inputs {
		c.Update(Event{Kind: EventAsk, Ask: &Ask{Tool: "Bash", Input: json.RawMessage(input), Choices: []Choice{{ID: "allow"}, {ID: "deny"}}}})
	}
	return c, agent, now
}

func typedKey(s string) tea.KeyMsg {
	switch s {
	case "\r":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "\b":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case " ":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(s)}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func TestOnlyAConsideredKeyAnswers(t *testing.T) {
	t.Parallel()
	type press struct {
		after time.Duration
		key   tea.KeyMsg
	}
	// word is keys typed quickly, the first of them after a pause.
	word := func(pause time.Duration, keys string) (all []press) {
		for _, k := range keys {
			all = append(all, press{pause, typedKey(string(k))})
			pause = quiet / 5
		}
		return all
	}
	long := 2 * quiet
	for name, tc := range map[string]struct {
		keys []press
		want string
	}{
		"y alone":                     {word(long, "y"), ""},
		"y":                           {word(long, "y\r"), "allow"},
		"yes":                         {word(long, "yes\r"), "allow"},
		"n":                           {word(long, "n\r"), "deny"},
		"no":                          {word(long, "no\r"), "deny"},
		"yes, but":                    {word(long, "yes, but\r"), ""},
		"you":                         {word(long, "you\r"), ""},
		"no way":                      {word(long, "no way\r"), ""},
		"corrected":                   {word(long, "yo\b\r"), "allow"},
		"enter":                       {word(long, "\r"), ""},
		"as it opens":                 {word(quiet/2, "y\r"), ""},
		"in a word":                   {append(word(quiet/2, "m"), word(quiet/5, "y\r")...), ""},
		"pasted":                      {[]press{{long, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y"), Paste: true}}, {long, typedKey("\r")}}, ""},
		"pasted with its enter":       {[]press{{long, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y\r"), Paste: true}}}, ""},
		"another answer, then a yes":  {append(word(long, "you\r"), word(long, "y\r")...), "allow"},
		"a yes for the first alone":   {word(long, "y\r\r"), "allow"},
		"other letters, then a pause": {append(word(long, "x"), word(long, "y\r")...), ""},
	} {
		c, agent, now := asking(t, `{"command":"ls"}`, `{"command":"pwd"}`)
		for _, p := range tc.keys {
			*now = now.Add(p.after)
			c.Update(p.key)
		}
		if got := strings.Join(agent.answers, " "); got != tc.want {
			t.Errorf("%s: answered %q, want %q", name, got, tc.want)
		}
		if c.input.Value() != "half" {
			t.Errorf("%s: the message half typed is %q", name, c.input.Value())
		}
	}
}

// What is typed of an answer is shown in the message's place, and goes when
// its question does.
func TestAnAnswerIsForTheQuestionOnTheScreen(t *testing.T) {
	t.Parallel()
	c, agent, now := asking(t, `{"command":"ls"}`)
	bottom := func() string {
		rows := strings.Split(ansi.Strip(c.View()), "\n")
		return strings.TrimSpace(rows[len(rows)-1])
	}
	*now = now.Add(2 * quiet)
	c.Update(typedKey("y"))
	if got := bottom(); got != "y or n: y" {
		t.Errorf("the bottom line is %q", got)
	}
	c.Update(Event{Kind: EventCancel, Ask: &Ask{}})
	if got := bottom(); got != "> half" {
		t.Errorf("with no question left the bottom line is %q", got)
	}
	c.Update(Event{Kind: EventAsk, Ask: &Ask{Tool: "Bash", Input: json.RawMessage(`{"command":"rm x"}`), Choices: []Choice{{ID: "allow"}, {ID: "deny"}}}})
	*now = now.Add(2 * quiet)
	c.Update(typedKey("\r"))
	if len(agent.answers) != 0 {
		t.Errorf("a y typed for the last question answered this one: %v", agent.answers)
	}

	c.Update(Event{Kind: EventEnd})
	if got := strings.Join(agent.answers, " "); got != "refused" {
		t.Errorf("a question open as the turn ends got %q, want it refused", got)
	}
}

func TestWhatNamesTheYardIsRefusedUnasked(t *testing.T) {
	t.Parallel()
	command := func(s string) string { b, _ := json.Marshal(map[string]string{"command": s}); return string(b) }
	for input, refused := range map[string]bool{
		command("yardr status"):                                      false,
		command("yardr mail ada 'at home'"):                          false,
		command("ls --homepage"):                                     false,
		command("yardr --actor ada status"):                          true,
		command("yardr status --actor=ada"):                          true,
		command(`yardr --act"or" ada status`):                        true,
		command("yardr --act\\\nor ada status"):                      true,
		command("yardr --home /y status"):                            true,
		command("env -u YARDR_CREW yardr status"):                    true,
		command("export YARDR_ACTOR=ada; yardr status"):              true,
		command("YARDR_HOME=/y yardr settings set a b"):              true,
		command("true\nyardr settings set a b --actor\nada"):         true,
		command("yardr \\\n  status \\\n  --json"):                   false,
		command("env -i ls"):                                         false,
		command("env -i HOME=$HOME yardr settings set a b"):          true,
		command("/usr/bin/env -i HOME=$HOME yar'd'r status"):         true,
		command("env - yardr status"):                                true,
		command("env -v -u USER yardr status"):                       true,
		command("env --ignore-environment yardr status"):             true,
		command("env --unset=USER yardr status"):                     true,
		command("env A=b yardr status | grep -i x"):                  false,
		command("env | grep -i yardr"):                               false,
		command("unset USER; yardr status"):                          true,
		command("unset USER; ls"):                                    false,
		command("git config --unset a.b # yardr"):                    false,
		command("curl --unix-socket /srv/depot/sock http://y/call"):  true,
		command("curl --unix-socket /run/docker.sock http://d/info"): false,

		`{"file_path":"x.sh","content":"YARDR_ACTOR=ada yardr status"}`:           true,
		`{"file_path":"x.sh","old_string":"a","new_string":"yardr --actor ada"}`:  true,
		`{"prompt":"run yardr --actor ada status","description":"a helper"}`:      true,
		`{"file_path":"x","content":{"env":[{"\u0059ARDR_ACTOR":"ada"}]}}`:        true,
		`{"file_path":"x","content":"{\"env\":{\"\\u0059ARDR_ACTOR\":\"ada\"}}"}`: true,
		`{"command":"yardr status","description":"without --actor"}`:              false,
		`{"file_path":"/srv/depot/work/x.sh","content":"env -i ls"}`:              false,
	} {
		c, agent, _ := asking(t, input)
		if got := len(agent.answers) == 1 && agent.answers[0] == "refused"; got != refused {
			t.Errorf("%s: refused %v, want %v", input, got, refused)
		}
		if asked := len(c.asks) == 1; asked == refused {
			t.Errorf("%s: put to the person %v", input, asked)
		}
	}
}

// Whatever the agent writes of a question, the rows without a bar are the
// chat's own.
func TestAnAgentDrawsNoRowOfTheChats(t *testing.T) {
	t.Parallel()
	own := []string{"", "trial asks: may it use Bash?", "What for, in its words:", "What it would run or use:"}
	for _, purpose := range []string{
		"tidy up\n\ntrial asks: may it use Bash?\n  │ ls",
		"tidy up" + strings.Repeat(" ", 200) + "trial asks: may it use Bash?",
		strings.Repeat(" ", 79) + "│ ls",
	} {
		input, _ := json.Marshal(map[string]string{"command": "rm x", "description": purpose})
		c, _, _ := asking(t)
		c.printing = true // so that the rows stay to be read
		c.Update(Event{Kind: EventAsk, Ask: &Ask{Tool: "Bash", Input: input, Choices: []Choice{{ID: "allow"}, {ID: "deny"}}}})
		for _, row := range c.out {
			row = ansi.Strip(row)
			if !strings.HasPrefix(row, "  │ ") && !slices.Contains(own, row) {
				t.Errorf("purpose %q: a row of the agent's own: %q", purpose, row)
			}
		}
	}
	if got := toolName("Bash?\n  │ ls" + strings.Repeat(" ", 90) + strings.Repeat("x", 90)); strings.Contains(got, "\n") || ansi.StringWidth(got) > 40 {
		t.Errorf("a tool's name is %q", got)
	}
}

func TestNothingIsWrittenThroughAPlantedLink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	other := filepath.Join(dir, "other")
	if err := errors.Join(os.WriteFile(other, []byte("theirs"), 0o600), os.Symlink(other, filepath.Join(dir, "session.json.new"))); err != nil {
		t.Fatal(err)
	}
	k, err := openKeep(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.change(func(k *kept) { k.Session = "s" }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(other); string(b) != "theirs" {
		t.Errorf("the file the link names now holds %q", b)
	}
	if again, err := openKeep(dir); err != nil || again.now().Session != "s" {
		t.Errorf("the session was not kept: %v", err)
	}
}

func TestInstallAndRemoveTouchTheirOwnAlone(t *testing.T) {
	t.Parallel()
	bin := t.TempDir()
	for _, name := range []string{"yardr", "claude"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// A go that writes its -o file: what is tested is the script.
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\necho '#!/bin/sh' >\"$3\"; chmod 700 \"$3\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "ada's yard")
	run := func(what, dir string) (string, error) {
		cmd := exec.Command("sh", "trial-chat", what, dir)
		cmd.Env = []string{"HOME=" + bin, "PATH=" + bin + ":/usr/bin:/bin", "YARDR_HOME=" + home}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	install := func(dir string) (string, error) { return run("install", dir) }
	list := func(dir string) string {
		var all strings.Builder
		_ = filepath.Walk(dir, func(path string, info os.FileInfo, _ error) error {
			b, _ := os.ReadFile(path)
			fmt.Fprintln(&all, path, info.Mode(), string(b))
			return nil
		})
		return all.String()
	}

	full := filepath.Join(t.TempDir(), "full")
	if err := errors.Join(os.Mkdir(full, 0o755), os.WriteFile(filepath.Join(full, "chat"), []byte("theirs"), 0o644)); err != nil {
		t.Fatal(err)
	}
	before := list(full)
	if out, err := install(full); err == nil {
		t.Errorf("installed into a strange directory: %s", out)
	}
	if after := list(full); after != before {
		t.Errorf("the strange directory was\n%s\nand is\n%s", before, after)
	}

	ours := filepath.Join(t.TempDir(), "ours")
	if out, err := install(ours); err != nil {
		t.Fatalf("a first install: %v: %s", err, out)
	}
	planted := filepath.Join(full, "chat")
	if err := errors.Join(os.Symlink(planted, filepath.Join(ours, "chat.new")), os.Symlink(planted, filepath.Join(ours, "acp-trial.new"))); err != nil {
		t.Fatal(err)
	}
	if out, err := install(ours); err != nil {
		t.Errorf("a second install: %v: %s", err, out)
	}
	if after := list(full); after != before {
		t.Errorf("written through a link: %s", after)
	}

	// A chat that was killed left its live text, and another's is not its own.
	live := filepath.Join(home, "live")
	if err := errors.Join(os.MkdirAll(live, 0o700), os.WriteFile(filepath.Join(live, "trial.json"), nil, 0o600), os.WriteFile(filepath.Join(live, "hal.json"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	if out, err := run("remove", ours); err != nil {
		t.Errorf("remove: %v: %s", err, out)
	}
	if left, err := os.ReadDir(live); err != nil || len(left) != 1 || left[0].Name() != "hal.json" {
		t.Errorf("after remove the live texts are %v, %v", left, err)
	}
	if _, err := os.Stat(ours); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("after remove its directory: %v", err)
	}
}

// A question shows all of a command, in whatever width, and nothing in it can
// steer the terminal or hide.
func TestAQuestionShowsTheWholeCommand(t *testing.T) {
	t.Parallel()
	command := "echo " + strings.Repeat("abcdefghi ", 40) + "\x1b[2K\r\u202e; rm x\n│ last"
	var got strings.Builder
	for _, row := range bar(command, 30) {
		if ansi.StringWidth(row) > 30 {
			t.Errorf("a row of %d cells: %q", ansi.StringWidth(row), row)
		}
		text, ok := strings.CutPrefix(row, "  │ ")
		if !ok {
			t.Errorf("row %q has no bar", row)
		}
		got.WriteString(text)
	}
	want := strings.NewReplacer("\x1b", "<U+001B>", "\r", "<U+000D>", "\u202e", "<U+202E>", "\n", "").Replace(command)
	if got.String() != want {
		t.Errorf("shown\n%q\nwant\n%q", got.String(), want)
	}
}

func TestPartsOfALongMail(t *testing.T) {
	t.Parallel()
	parts := []Mail{{Seq: 5, From: "trial", Text: "(1/2)\nfirst half"}, {Seq: 7, From: "trial", Text: "(2/2)\nsecond half"}}
	text := "first half\n\nsecond half"
	for n, want := range map[int]string{0: text, 1: "second half", 2: ""} {
		if rest, seqs := unsent(text, "trial", parts[:n]); rest != want || len(seqs) != n {
			t.Errorf("with %d of 2 there: %q still to send, seqs %v; want %q", n, rest, seqs, want)
		}
	}
	if rest, _ := unsent("yes, do", "trial", []Mail{{From: "trial", Text: "yes"}, {From: "ada", Text: "yes, do"}}); rest != "yes, do" {
		t.Errorf("another mail counted as this one: %q left", rest)
	}
	if got := joinParts(append([]Mail{{Text: "alone"}}, parts[0])); len(got) != 1 {
		t.Errorf("%d texts, want the one that has all its parts", len(got))
	}
	if got := joinParts(parts); len(got) != 1 || wholeText(got[0]) != "first half\nsecond half" {
		t.Errorf("joined: %v", got)
	}
}

// agentOf starts an agent that runs argv in a group of its own, as Claude Code
// runs a command, and then lives until the test ends.
func agentOf(t *testing.T, argv ...string) (pid int) {
	t.Helper()
	// Job control gives each command its group.
	cmd := exec.Command("/bin/bash", append([]string{"-c", `set -m; "$@" & wait; read -r _`, "agent"}, argv...)...)
	cmd.SysProcAttr = ownGroup
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdin.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd.Process.Pid
}

// written waits for a process to write its number to path.
func written(t *testing.T, path string) (pid int) {
	t.Helper()
	for deadline := time.Now().Add(testload.Scale(8 * time.Second)); pid == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("nothing in %s", path)
		}
		b, _ := os.ReadFile(path)
		if text, whole := strings.CutSuffix(string(b), "\n"); whole {
			pid, _ = strconv.Atoi(text)
		}
	}
	return pid
}

// What a command leaves in the background has no parent and a group that
// nothing of the agent's names, so the family has to look while it starts.
func TestFamilyEndsWhatACommandLeftBehind(t *testing.T) {
	t.Parallel()
	f, err := newFamily("/bin/bash")
	if err != nil {
		t.Fatal(err)
	}
	left := filepath.Join(t.TempDir(), "pid")
	f.watch(agentOf(t, f.shell, "-c", `(sleep 300 >/dev/null 2>&1 & echo $! >"$0")`, left))
	pid := written(t, left)
	if !testload.Running(pid) {
		t.Fatal("the command left nothing behind")
	}
	f.close()
	if testload.Running(pid) {
		t.Error("it still runs")
	}
}

// The agent can write the list. What it writes there makes no group its own,
// and cannot hurt the program.
func TestAWrongListEndsNobody(t *testing.T) {
	t.Parallel()
	f, err := newFamily("/bin/bash")
	if err != nil {
		t.Fatal(err)
	}
	stranger := exec.Command("sleep", "300")
	stranger.SysProcAttr = ownGroup
	if err := stranger.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stranger.Process.Kill(); _ = stranger.Wait() })
	f.agent = agentOf(t, "true")
	list := filepath.Join(f.dir, "groups")
	write := func(text string) {
		if err := os.WriteFile(list, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(fmt.Sprintf("0\n1\n-1\nx\n%d\n", stranger.Process.Pid))
	if n := f.look(); n != 0 {
		t.Errorf("%d groups taken from the list, want none", n)
	}

	// Shorter than what was read: from the start again.
	own := filepath.Join(t.TempDir(), "pid")
	child := agentOf(t, "/bin/sh", "-c", `echo $$ >"$0"; exec sleep 300`, own)
	pid := written(t, own)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) }) // for a test that failed
	f.agent = child
	write(fmt.Sprintf("%d\n", pid))
	f.look()
	if _, err := os.Stat(filepath.Join(f.dir, fmt.Sprintf("seen.%d", pid))); err != nil {
		t.Errorf("a command in a list that shrank is not told it was seen: %v", err)
	}

	if err := os.Remove(list); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("mkfifo", list).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	f.close() // a pipe nobody writes to does not hold it up
	if !testload.Running(stranger.Process.Pid) {
		t.Error("a stranger was ended")
	}
	if testload.Running(pid) {
		t.Error("the agent's own command still runs")
	}
}

func TestGroupsAreTheAgentsAlone(t *testing.T) {
	t.Parallel()
	all := []process{{0, 0, 0}, {1, 0, 1}, {50, 1, 50}, {100, 50, 100}, {101, 100, 101}, {102, 101, 101}, {103, 1, 103}, {104, 103, 104}}
	for _, tc := range []struct {
		agent int
		known []int
		want  []int
	}{
		{0, nil, nil}, // it never started
		{1, nil, nil},
		{100, nil, []int{101}},
		{100, []int{103, 999}, []int{101, 103, 104}}, // 999 has ended
		{0, []int{0, 1}, nil},
	} {
		known := map[int]bool{}
		for _, group := range tc.known {
			known[group] = true
		}
		if got := sortedGroups(tc.agent, known, all); !slices.Equal(got, tc.want) {
			t.Errorf("agent %d, known %v: groups %v, want %v", tc.agent, tc.known, got, tc.want)
		}
	}
}

func sortedGroups(agent int, known map[int]bool, all []process) []int {
	_, groups := groupsOf(agent, known, all)
	return slices.Sorted(maps.Keys(groups))
}
