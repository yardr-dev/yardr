package stream

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"yardr.dev/yardr/internal/mcp"
	"yardr.dev/yardr/internal/rpc"
	"yardr.dev/yardr/internal/storetest"
)

// Yardr runs yardr itself on its arguments. A test file outside the package sets
// it, since the commands import the package.
var Yardr func(args []string) int

// The test binary is also the two programs its tests start: yardr, the holder
// among its commands, and a stand-in for claude.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case Subcommand:
			if err := Hold(os.Args[2:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			os.Exit(0)
		case "yard":
			yardCall(os.Args[2], os.Args[3], os.Args[4])
			os.Exit(0)
		case "yard-mcp":
			server := &mcp.Server{Service: &mcp.Service{Yard: rpc.NewClient(os.Args[2]), User: "jo"}}
			_ = server.Run(context.Background())
			os.Exit(0)
		case "standin":
			standin(os.Args[2])
			os.Exit(0)
		case "starter":
			starter(os.Args[2], os.Args[3])
		case AskSubcommand:
			if os.Getenv("YARDR_CREW") == "" { // a holder that is no member's
				os.Exit(0)
			}
			code := Yardr(os.Args[1:])
			// The first put is cut off after it has written, where a test asks so.
			if dir := os.Getenv("STANDIN_CUT"); dir != "" && os.Args[2] == askPut && os.Mkdir(dir, 0o700) == nil {
				code = 1
			}
			os.Exit(code)
		case InboxSubcommand, "inbox", "reply", "react":
			os.Exit(Yardr(os.Args[1:]))
		}
	}
	storetest.RefuseRunAsYardr() // where a command starts a server
	// Under the race detector a process sleeps for a second as it ends, and the
	// tests start hundreds. This one has read its own options already.
	os.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	os.Exit(m.Run())
}

// starter starts a holder in home for a stand-in that works in dir, and stays
// until it is killed.
func starter(home, dir string) {
	if _, _, err := Start(launch(home, dir)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	select {}
}

const claudeSession = "11111111-2222-4333-8444-555555555555"

func launch(home, dir string) Launch {
	return Launch{Bin: self(), Home: home, Session: "s1", Claude: claudeSession,
		Argv: []string{self(), "standin", dir}, Dir: dir, Env: noYard(os.Environ())}
}

// noYard is environ without the yard it may name: what a holder runs must not
// reach the yard of whoever runs the tests.
func noYard(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(kv string) bool { return strings.HasPrefix(kv, "YARDR_CREW") })
}

func self() string {
	path, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return path
}

// handedMail is a mail as the inbox hands it over: a person's, or a member's in
// a turn that answers nobody.
var handedMail = regexp.MustCompile(`(?s)^(?:What you write last|Nobody is sent) .*?\n\n *(\d+) .*?mail from \w+: (.*)\n$`)

// standin answers as Claude Code does over its stream, by the first word of a
// message. dir is where it leaves what a test reads.
func standin(dir string) {
	// What it was started with, a word a line.
	if err := os.WriteFile(filepath.Join(dir, "args"), []byte(strings.Join(os.Args[3:], "\n")), 0o600); err != nil {
		panic(err)
	}
	say := func(lines ...string) {
		for _, l := range lines {
			fmt.Println(l)
		}
	}
	state := func(s string) {
		if os.Getenv("STANDIN_NO_STATES") == "" {
			say(`{"type":"system","subtype":"session_state_changed","state":"` + s + `"}`)
		}
	}
	// quoted is s as a text of JSON.
	quoted := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b)
	}
	// whole is a message there whole, which follows its pieces.
	whole := func(kind, content string) {
		say(`{"type":"` + kind + `","parent_tool_use_id":null,"message":{"role":"` + kind + `","content":[` + content + `]}}`)
	}
	// pieces is a message as it is written, and written is it there whole.
	pieces := func(s string) {
		say(`{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"message_start","message":{"id":"m1"}}}`,
			`{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"content_block_delta","delta":{"type":"text_delta","text":`+quoted(s)+`}}}`)
	}
	written := func(s string) { whole("assistant", `{"type":"text","text":`+quoted(s)+`}`) }
	text := func(s string) {
		pieces(s)
		written(s)
	}
	// stopped ends a turn as Claude Code does one it was told to stop: with words
	// of its own and a result that failed.
	stopped := func() {
		whole("user", `{"type":"text","text":"[Request interrupted by user]"}`)
		say(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["interrupted"]}`)
	}
	// ended ends a turn whose last text was result; of is the run that began it.
	ended := func(result, of string) {
		b, _ := json.Marshal(result)
		if of != "" {
			of = `,"origin":{"kind":"task-notification","producer":"session-task","runId":"` + of + `"}`
		}
		say(`{"type":"result","subtype":"success","is_error":false,"result":` + string(b) + of + `}`)
	}
	done := func() { ended("done", "") }
	noted := func(message string) {
		if f, err := os.OpenFile(filepath.Join(dir, "messages"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintln(f, message)
			f.Close()
		}
	}
	// own is the turn that the end of a command in the background begins, once
	// the file bg is there.
	var own func()
	var background func(rest string)
	// command runs a command as Claude Code does: with the shell it was given,
	// in a session of its own.
	command := func(line string) string {
		cmd := exec.Command(os.Getenv(shellVariable), "-c", line)
		cmd.Dir = dir
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		out, err := cmd.CombinedOutput()
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v: %s\n", line, err, out)
		}
		return string(out)
	}
	// call runs a command as a tool's, and says the call and what came of it.
	call := func(line string) {
		whole("assistant", `{"type":"tool_use","id":"t1","name":"Bash","input":{"command":`+quoted(line)+`}}`)
		out := command(line)
		whole("user", `{"type":"tool_result","tool_use_id":"t1","content":`+quoted(out)+`}`)
	}

	type in struct {
		Type    string `json:"type"`
		Request struct {
			Subtype string `json:"subtype"`
		} `json:"request"`
		Message struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
		Response struct {
			ID       string `json:"request_id"`
			Response struct {
				Behavior string          `json:"behavior"`
				Message  string          `json:"message"`
				Input    json.RawMessage `json:"updatedInput"`
			} `json:"response"`
		} `json:"response"`
	}
	lines := make(chan in, 100)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(nil, 1<<24)
		for sc.Scan() {
			var l in
			if json.Unmarshal(sc.Bytes(), &l) == nil {
				lines <- l
			}
		}
	}()
	ask := func(field string) {
		state("requires_action")
		say(`{"type":"control_request","request_id":"r1"` + field + `,"request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"rm x"},"description":"Remove x"}}`)
		r := (<-lines).Response.Response
		text(r.Behavior + ": " + r.Message)
	}
	// background starts the run its first word names, whose turn then does what
	// the rest says: writes it, or begins with "bg", another run; "unknown",
	// says it is of a run nobody heard of; "folds", takes the next message in.
	background = func(rest string) {
		run, then, _ := strings.Cut(rest, " ")
		say(`{"type":"system","subtype":"task_started","task_id":"t","run_id":"` + run + `"}`)
		own = func() {
			word, words, _ := strings.Cut(then, " ")
			if word == "folds" {
				for l := range lines {
					if l.Type == "user" {
						noted(l.Message.Content[0].Text)
						break
					}
				}
			}
			state("running")
			switch word {
			case "bg":
				background(words)
				words = ""
			case "unknown":
				run = "R0"
			case "folds":
				if nested, ok := strings.CutPrefix(words, "bg "); ok {
					background(nested)
					words = "nested started"
				} else {
					words = then
				}
			default:
				words = then
			}
			text(words)
			ended(words, run)
			state("idle")
		}
	}
	_, err := os.Stat(filepath.Join(dir, "noresume"))
	if err == nil && slices.Contains(os.Args, "--resume") {
		say(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["No conversation found"]}`)
		fmt.Fprintln(os.Stderr, "No conversation found")
		os.Exit(1)
	}
	first, _ := os.ReadFile(filepath.Join(dir, "first")) // in place of the first message
	for {
		var l in
		var ok bool
		select {
		case l, ok = <-lines:
			if !ok {
				if lines == nil { // never at its end: a signal ends it
					select {}
				}
				return
			}
		case <-time.After(10 * time.Millisecond):
			if own != nil && os.Remove(filepath.Join(dir, "bg")) == nil {
				turn := own
				own = nil
				turn()
			}
			// What a test has the stand-in say, a line at a time.
			if b, err := os.ReadFile(filepath.Join(dir, "say")); err == nil && os.Remove(filepath.Join(dir, "say")) == nil {
				say(strings.TrimSuffix(string(b), "\n"))
			}
			continue
		}
		if l.Type == "control_request" && l.Request.Subtype == "initialize" {
			say(`{"type":"control_response","response":{"subtype":"success","request_id":"initialize","response":{}}}`)
		}
		if l.Type != "user" {
			continue
		}
		state("running")
		message := l.Message.Content[0].Text
		noted(message)
		if _, err := os.Stat(filepath.Join(dir, "puppet")); err == nil {
			continue // the test says what comes of it
		}
		if len(first) > 0 {
			message, first = string(first), nil
		}
		// A mail from the inbox is dealt with as its words say, SEQ in them being
		// its number.
		if m := handedMail.FindStringSubmatch(message); m != nil {
			message = strings.ReplaceAll(m[2], "SEQ", m[1])
		}
		word, rest, _ := strings.Cut(message, " ")
		switch word {
		case "mcp":
			mcpCalls(dir, strings.Fields(rest))
			done()
		case "talk":
			text(rest)
			ended(rest, "")
		case "long":
			b, _ := os.ReadFile(filepath.Join(dir, "long"))
			ended(string(b), "")
		case "hush":
			ended("", "")
		case "bg":
			background(rest)
			ended("started", "")
		case "bgfail":
			background(rest)
			say(`{"type":"assistant","error":"authentication_failed","message":{}}`,
				`{"type":"result","subtype":"success","is_error":true,"result":"Not logged in"}`)
		case "tool":
			say(`{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"tool_use","name":"Bash"}}}`)
			call(rest)
			done()
		case "ask":
			ask("")
			done()
		case "permit":
			// The rest is a list of requests, asked side by side as p0, p1 and so
			// on. What comes of each goes into the file answers. The first is
			// withdrawn once the file withdraw is there.
			var requests []json.RawMessage
			if err := json.Unmarshal([]byte(rest), &requests); err != nil {
				panic(err)
			}
			state("requires_action")
			open := map[string]bool{}
			for i, r := range requests {
				id := fmt.Sprintf("p%d", i)
				open[id] = true
				say(`{"type":"control_request","request_id":"` + id + `","request":` + string(r) + `}`)
			}
			interrupted := false
			for len(open) > 0 && !interrupted {
				select {
				case l, ok := <-lines:
					if !ok {
						return
					}
					if a := l.Response; open[a.ID] {
						delete(open, a.ID)
						if f, err := os.OpenFile(filepath.Join(dir, "answers"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
							fmt.Fprintf(f, "%s %s %s%s\n", a.ID, a.Response.Behavior, string(a.Response.Input), a.Response.Message)
							f.Close()
						}
					}
					interrupted = l.Request.Subtype == "interrupt"
				case <-time.After(10 * time.Millisecond):
					if os.Remove(filepath.Join(dir, "withdraw")) == nil {
						delete(open, "p0")
						say(`{"type":"control_cancel_request","request_id":"p0"}`)
					}
				}
			}
			if interrupted {
				stopped()
			} else {
				done()
			}
		case "refuse": // by itself, as where nobody can be asked or a rule says no
			by := ""
			if rest == "rule" {
				by = `,"decision_reason_type":"rule"`
			}
			say(`{"type":"system","subtype":"permission_denied","tool_name":"Bash","tool_use_id":"t1"` + by + `,"message":"no"}`)
			done()
		case "helper":
			ask(`,"parent_tool_use_id":"t1"`)
			done()
		// A turn that goes on until the file go is there or it is stopped. A slow
		// one has said something by then, and one that finishes all the same ends
		// well when it is stopped. An untrusted one has said, as its error output,
		// that allow rules are left out.
		case "slow", "mute", "untrusted":
			lateUntrusted := word == "untrusted" && rest == "late"
			switch word {
			case "slow":
				pieces("begun")
			case "untrusted":
				if lateUntrusted {
					done()
				} else {
					fmt.Fprintln(os.Stderr, "Ignoring 1 permissions.allow entry from .claude/settings.json: this workspace has not been trusted. Run Claude Code interactively here once.")
				}
			}
			// What was written comes whole at the turn's end, and after a stop.
			wrote := func() {
				if word == "slow" {
					written("begun")
				}
			}
			command("sleep 300 >/dev/null 2>&1 & echo $! >left")
			for waiting := true; waiting; {
				select {
				case l, ok := <-lines:
					if !ok { // the end of the input ends no turn
						lines = nil
					}
					if l.Request.Subtype == "interrupt" {
						wrote()
						if rest == "finishes" {
							done()
						} else {
							stopped()
						}
						waiting = false
					}
				case <-time.After(10 * time.Millisecond):
					if _, err := os.Stat(filepath.Join(dir, "go")); err == nil {
						if lateUntrusted {
							fmt.Fprintln(os.Stderr, "Ignoring 1 permissions.allow entry from .claude/settings.json: this workspace has not been trusted. Run Claude Code interactively here once.")
						} else {
							wrote()
							done()
						}
						waiting = false
					}
				}
			}
		case "fail":
			say(`{"type":"assistant","error":"authentication_failed","message":{}}`,
				`{"type":"result","subtype":"success","is_error":true,"result":"Not logged in"}`)
		case "deaf": // neither the end of its input nor a request to end moves it
			signal.Ignore(syscall.SIGTERM)
			done()
			state("idle")
			<-time.After(time.Hour)
		case "die":
			fmt.Fprintln(os.Stderr, "out of luck")
			os.Exit(3)
		default:
			done()
		}
		state("idle")
	}
}
