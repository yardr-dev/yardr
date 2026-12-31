package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestMain lets the test binary be the agent and the yardr it is tested
// against.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "yardr" {
		// Not a return: the race detector has a program wait a second as it
		// ends, and a chat runs yardr many times.
		syscall.Exit(standInYardr(os.Args[1:]))
	}
	switch os.Getenv("ACP_TRIAL_STANDIN") {
	case "":
	case "stream":
		standInStream()
		return
	default:
		standIn()
		return
	}
	os.Exit(m.Run())
}

// standIn is an ACP agent of either version. A prompt "remember <word>" keeps
// the word in the session's file; any other prompt streams a line in two
// parts, asks before a command, and ends with the answer it got and the word.
func standIn() {
	in := bufio.NewScanner(os.Stdin)
	version := 0
	send := func(m map[string]any) {
		m["jsonrpc"] = "2.0"
		line, _ := json.Marshal(m)
		fmt.Println(string(line))
	}
	update := func(session string, u map[string]any) {
		send(map[string]any{"method": "session/update", "params": map[string]any{"sessionId": session, "update": u}})
	}
	say := func(session, id, text string) {
		update(session, map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": id,
			"content": map[string]string{"type": "text", "text": text}})
	}
	state := func(session, s, stop string) {
		if version == 2 {
			update(session, map[string]any{"sessionUpdate": "state_update", "state": s, "stopReason": stop})
		}
	}
	for in.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				ProtocolVersion int    `json:"protocolVersion"`
				SessionID       string `json:"sessionId"`
				Prompt          []struct {
					Text string `json:"text"`
				} `json:"prompt"`
			} `json:"params"`
		}
		_ = json.Unmarshal(in.Bytes(), &m)
		answer := func(result any) { send(map[string]any{"id": m.ID, "result": result}) }
		session := m.Params.SessionID
		switch m.Method {
		case "initialize":
			version = m.Params.ProtocolVersion
			answer(map[string]any{"protocolVersion": version, "agentCapabilities": map[string]any{
				"sessionCapabilities": map[string]any{"resume": map[string]any{}}}})
		case "session/new":
			answer(map[string]string{"sessionId": "s1"})
			// As real agents do, before the client has said anything.
			update("s1", map[string]any{"sessionUpdate": "available_commands_update"})
		case "session/resume":
			answer(map[string]any{})
		case "session/prompt":
			if version == 2 {
				answer(map[string]string{"messageId": "u1"})
			}
			state(session, stateRunning, "")
			text := m.Params.Prompt[0].Text
			if word, ok := strings.CutPrefix(text, "remember "); ok {
				_ = os.WriteFile(session, []byte(word), 0o600)
				say(session, "m1", "kept")
			} else {
				say(session, "m1", "one ")
				say(session, "m1", "two")
				ask := map[string]any{"sessionId": session, "options": []map[string]string{
					{"optionId": "yes", "name": "Allow once", "kind": "allow_once"},
					{"optionId": "no", "name": "Reject", "kind": "reject_once"}}}
				if version == 2 {
					ask["title"], ask["description"] = "touch file", "in the yard"
				} else {
					ask["toolCall"] = map[string]any{"toolCallId": "c1", "title": "touch file", "rawInput": "in the yard"}
				}
				state(session, stateAsking, "")
				send(map[string]any{"id": 900, "method": "session/request_permission", "params": ask})
				in.Scan()
				var got struct {
					Result struct {
						Outcome struct {
							OptionID string `json:"optionId"`
						} `json:"outcome"`
					} `json:"result"`
				}
				_ = json.Unmarshal(in.Bytes(), &got)
				state(session, stateRunning, "")
				word, _ := os.ReadFile(session)
				say(session, "m2", got.Result.Outcome.OptionID+" "+string(word))
			}
			if version == 2 {
				state(session, stateIdle, "end_turn")
			} else {
				answer(map[string]string{"stopReason": "end_turn"})
			}
		}
	}
}

// turn sends text and tells the events up to idle, answering a question with
// its choice'th choice.
func turn(t *testing.T, a Agent, text string, choice int) string {
	t.Helper()
	if err := a.Prompt(text); err != nil {
		t.Fatal(err)
	}
	var got []string
	fuse := time.After(30 * time.Second)
	for {
		select {
		case <-fuse:
			t.Fatalf("no end of the turn; so far %q", got)
		case e, ok := <-a.Events():
			if !ok {
				t.Fatalf("the agent is gone; so far %q", got)
			}
			switch e.Kind {
			case EventText:
				got = append(got, e.Message+":"+e.Text)
			case EventState:
				got = append(got, e.State)
				if e.State == stateIdle {
					return strings.Join(got, "|")
				}
			case EventAsk:
				got = append(got, fmt.Sprintf("ask %s, %s, %d choices", e.Ask.Title, strings.Trim(e.Ask.Detail, `"`), len(e.Ask.Choices)))
				if err := a.Answer(e.Ask, e.Ask.Choices[choice]); err != nil {
					t.Fatal(err)
				}
			case EventEnd:
				got = append(got, "end "+e.Text)
			}
		}
	}
}

func TestACPClient(t *testing.T) {
	t.Parallel()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			var record bytes.Buffer
			start := func(resume string) (Agent, string) {
				a, err := startACP([]string{exe}, []string{"ACP_TRIAL_STANDIN=1"}, dir, version, nil, nil, newRecord(&record))
				if err != nil {
					t.Fatal(err)
				}
				session, err := a.Open(resume)
				if err != nil {
					a.Close()
					t.Fatal(err)
				}
				return a, session
			}

			a, session := start("")
			if got, want := turn(t, a, "remember siding", 0), "running|m1:kept|end end_turn|idle"; got != want {
				t.Errorf("first turn\n got %s\nwant %s", got, want)
			}
			a.Close()
			if _, ok := <-a.Events(); ok {
				t.Error("events go on after Close")
			}

			a, _ = start(session)
			defer a.Close()
			for choice, id := range []string{"yes", "no"} {
				want := "running|m1:one |m1:two|requires_action|ask touch file, in the yard, 2 choices|running|m2:" + id + " siding|end end_turn|idle"
				if got := turn(t, a, "go", choice); got != want {
					t.Errorf("resumed turn answered %s\n got %s\nwant %s", id, got, want)
				}
			}
			if n := strings.Count(record.String(), `"method":"session/request_permission"`); n != 2 {
				t.Errorf("%d questions on record, want 2", n)
			}
		})
	}
}

// The program is started from sessions of a live yard, whose variables lead
// back to it.
func TestChildEnvKeepsTheLiveYardOut(t *testing.T) {
	for _, name := range []string{"YARDR_SESSION", "HERDR_SOCKET_PATH", "CLAUDE_CODE_SESSION_ID"} {
		t.Setenv(name, "live")
	}
	t.Setenv("YARDR_HOME", "live")
	env := childEnv(filepath.Join("scratch", "bin", "yardr"), "scratch-home", "trial", "h", []string{"X=1"})
	all := strings.Join(env, "\n")
	if strings.Contains(all, "live") || !strings.Contains(all, "YARDR_HOME=scratch-home") || !strings.Contains(all, "PATH="+filepath.Join("scratch", "bin")+":") {
		t.Errorf("environment of a child:\n%s", all)
	}
}
