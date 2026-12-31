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
		case "run":
			say("before the call")
			stream(map[string]any{"type": "content_block_start", "content_block": map[string]string{"type": "tool_use", "name": "Bash"}})
			send(map[string]any{"type": "control_request", "request_id": "q", "request": map[string]any{"subtype": "can_use_tool",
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
	w.say("later")
	w.wait("waiting: later")
	w.typing("\x03")
	w.wait("Stopped by you")
	w.wait("echo later")
	w.mails("one two\n\n(Stopped by you before it was finished.)")

	w.say("run touch a-file")
	w.wait("touch a-file")
	w.typing("no way\r") // the n alone counts, and what follows is a new line
	w.wait("got deny The person said no to this call.")
	w.typing("\r")
	w.wait("echo o")
	w.say("run touch a-file")
	w.wait("y runs it once")
	w.typing("\rwhat")
	w.typing("y")
	w.wait("got allow")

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

func TestOnlyAConsideredKeyAnswers(t *testing.T) {
	t.Parallel()
	letter := func(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }
	type press struct {
		after time.Duration
		key   tea.KeyMsg
	}
	long := 2 * quiet
	for name, tc := range map[string]struct {
		keys []press
		want string
	}{
		"yes":                         {[]press{{long, letter("y")}}, "allow"},
		"no":                          {[]press{{long, letter("n")}}, "deny"},
		"enter":                       {[]press{{long, tea.KeyMsg{Type: tea.KeyEnter}}}, ""},
		"as it opens":                 {[]press{{quiet / 2, letter("y")}}, ""},
		"in a word":                   {[]press{{long, letter("m")}, {quiet / 5, letter("y")}}, ""},
		"pasted":                      {[]press{{long, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y"), Paste: true}}}, ""},
		"other letters, then a pause": {[]press{{long, letter("x")}, {long, letter("y")}}, "allow"},
	} {
		k, err := openKeep(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		agent, now := &fakeAgent{}, time.Now()
		c := newChat("trial", k)
		c.agent, c.now = agent, func() time.Time { return now }
		c.Update(Event{Kind: EventAsk, Ask: &Ask{Tool: "Bash", Input: json.RawMessage(`{"command":"ls"}`), Choices: []Choice{{ID: "allow"}, {ID: "deny"}}}})
		for _, p := range tc.keys {
			now = now.Add(p.after)
			c.Update(p.key)
		}
		if got := strings.Join(agent.answers, " "); got != tc.want {
			t.Errorf("%s: answered %q, want %q", name, got, tc.want)
		}
		if c.input.Value() != "" {
			t.Errorf("%s: the input line took %q", name, c.input.Value())
		}
	}
}

func TestNamesTheYard(t *testing.T) {
	t.Parallel()
	for command, want := range map[string]bool{
		"yardr status":                              false,
		"yardr mail ada 'at home'":                  false,
		"ls --homepage":                             false,
		"yardr --actor ada status":                  true,
		"yardr status --actor=ada":                  true,
		`yardr --act"or" ada status`:                true,
		"yardr --home /y status":                    true,
		"env -u YARDR_CREW yardr status":            true,
		"export YARDR_ACTOR=ada; yardr status":      true,
		"YARDR_HOME=/y yardr settings set a b":      true,
		"true\nyardr settings set a b --actor\nada": true,
	} {
		if got := namesTheYard(command); got != want {
			t.Errorf("%q: refused %v, want %v", command, got, want)
		}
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

// What a command leaves in the background has no parent and a group that
// nothing of the agent's names.
func TestFamilyEndsWhatACommandLeftBehind(t *testing.T) {
	t.Parallel()
	f, err := newFamily("/bin/bash")
	if err != nil {
		t.Fatal(err)
	}
	f.agent = -1 // no process: what was noted has to be enough
	left := filepath.Join(t.TempDir(), "pid")
	cmd := exec.Command(f.shell, "-c", `(sleep 300 >/dev/null 2>&1 & echo $! >"$0")`, left)
	cmd.SysProcAttr = ownGroup
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	b, err := os.ReadFile(left)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if !testload.Running(pid) {
		t.Fatal("the command left nothing behind")
	}
	f.close()
	if testload.Running(pid) {
		t.Error("it still runs")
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
		if got := slices.Sorted(maps.Keys(groupsOf(tc.agent, known, all))); !slices.Equal(got, tc.want) {
			t.Errorf("agent %d, known %v: groups %v, want %v", tc.agent, tc.known, got, tc.want)
		}
	}
}
