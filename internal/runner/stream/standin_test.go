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
	"strings"
	"syscall"
	"testing"
	"time"

	"yardr.dev/yardr/internal/mcp"
	"yardr.dev/yardr/internal/rpc"
)

// The test binary is also the two programs its tests start: the holder, as
// yardr is under the hidden subcommand, and a stand-in for claude.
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
		}
	}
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
		Argv: []string{self(), "standin", dir}, Dir: dir, Env: os.Environ()}
}

func self() string {
	path, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return path
}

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
	text := func(s string) {
		b, _ := json.Marshal(s)
		say(`{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"message_start","message":{"id":"m1"}}}`,
			`{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"content_block_delta","delta":{"type":"text_delta","text":`+string(b)+`}}}`)
	}
	done := func() { say(`{"type":"result","subtype":"success","is_error":false,"result":"done"}`) }
	// command runs a command as Claude Code does: with the shell it was given,
	// in a session of its own.
	command := func(line string) {
		cmd := exec.Command(os.Getenv(shellVariable), "-c", line)
		cmd.Dir = dir
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if out, err := cmd.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v: %s\n", line, err, out)
		}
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
			Response struct {
				Behavior string `json:"behavior"`
				Message  string `json:"message"`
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
	first, _ := os.ReadFile(filepath.Join(dir, "first")) // in place of the first message
	for l := range lines {                               // a nil one is never at its end: a signal ends it
		if l.Type == "control_request" && l.Request.Subtype == "initialize" {
			say(`{"type":"control_response","response":{"subtype":"success","request_id":"initialize","response":{}}}`)
		}
		if l.Type != "user" {
			continue
		}
		state("running")
		message := l.Message.Content[0].Text
		if f, err := os.OpenFile(filepath.Join(dir, "messages"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintln(f, message)
			f.Close()
		}
		if len(first) > 0 {
			message, first = string(first), nil
		}
		word, rest, _ := strings.Cut(message, " ")
		switch word {
		case "mcp":
			mcpCalls(dir, strings.Fields(rest))
			done()
		case "talk":
			text(rest)
			done()
		case "tool":
			say(`{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"tool_use","name":"Bash"}}}`)
			command(rest)
			done()
		case "ask":
			ask("")
			done()
		case "helper":
			ask(`,"parent_tool_use_id":"t1"`)
			done()
		case "slow":
			text("begun")
			command("sleep 300 >/dev/null 2>&1 & echo $! >left")
			for waiting := true; waiting; {
				select {
				case l, ok := <-lines:
					if !ok { // the end of the input ends no turn
						lines = nil
					}
					if l.Request.Subtype == "interrupt" {
						say(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["interrupted"]}`)
						waiting = false
					}
				case <-time.After(10 * time.Millisecond):
					if _, err := os.Stat(filepath.Join(dir, "go")); err == nil {
						done()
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
		}
		state("idle")
	}
}
