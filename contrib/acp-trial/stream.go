package main

import (
	"encoding/json"
	"fmt"
)

// streamAgent speaks Claude Code's own stream-json to `claude -p`.
type streamAgent struct {
	*proc
	argv, env []string
	cwd       string
	rec       *Record
	events    chan Event
	message   string // the message being written
}

// streamFlags keep one `claude -p` open for many turns, print the text as it
// is written and send permission questions out as control requests ("stdio").
// The person's own MCP servers stay out: one of them could lead to their yard.
var streamFlags = []string{"-p", "--verbose",
	"--input-format", "stream-json", "--output-format", "stream-json", "--include-partial-messages",
	"--permission-mode", "manual", "--permission-prompt-tool", "stdio", "--strict-mcp-config"}

func newStream(argv, env []string, cwd string, rec *Record) *streamAgent {
	return &streamAgent{argv: append(argv[:len(argv):len(argv)], streamFlags...), env: append(env[:len(env):len(env)],
		// Has the state told in messages of its own (session_state_changed).
		"CLAUDE_CODE_EMIT_SESSION_STATE_EVENTS=1"),
		cwd: cwd, rec: rec, events: make(chan Event, 4096)}
}

func (s *streamAgent) Events() <-chan Event { return s.events }

func (s *streamAgent) Close() {
	if s.proc != nil {
		s.close()
	}
}

// Open starts the program. It names its session only with the first turn, so
// a new session is given its id here.
func (s *streamAgent) Open(resume string) (string, error) {
	session, flag := resume, "--resume"
	if resume == "" {
		session, flag = newUUID(), "--session-id"
	}
	p, err := startProc(append(s.argv, flag, session), s.env, s.cwd, s.rec, s.handle, func() { close(s.events) })
	if err != nil {
		return "", err
	}
	s.proc = p
	return session, s.send(map[string]any{"type": "control_request", "request_id": "initialize",
		"request": map[string]string{"subtype": "initialize"}})
}

func (s *streamAgent) Prompt(text string) error {
	return s.send(map[string]any{"type": "user", "message": map[string]any{
		"role": "user", "content": []any{map[string]string{"type": "text", "text": text}}}})
}

func (s *streamAgent) Answer(ask *Ask, choice Choice) error {
	decision := map[string]any{"behavior": "allow", "updatedInput": ask.raw}
	if choice.ID != "allow" {
		decision = map[string]any{"behavior": "deny", "message": "The person said no to this call."}
	}
	return s.send(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": ask.id, "response": decision}})
}

func (s *streamAgent) handle(line json.RawMessage) {
	var m struct {
		Type      string          `json:"type"`
		Subtype   string          `json:"subtype"`
		State     string          `json:"state"`
		Parent    *string         `json:"parent_tool_use_id"`
		RequestID json.RawMessage `json:"request_id"`
		Event     struct {
			Type    string `json:"type"`
			Message struct {
				ID string `json:"id"`
			} `json:"message"`
			ContentBlock struct {
				Type string `json:"type"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		} `json:"event"`
		Request struct {
			Subtype     string          `json:"subtype"`
			ToolName    string          `json:"tool_name"`
			Input       json.RawMessage `json:"input"`
			Description string          `json:"description"`
		} `json:"request"`
	}
	if json.Unmarshal(line, &m) != nil || m.Parent != nil { // a subagent's own talk is not the answer
		return
	}
	switch m.Type {
	case "stream_event":
		switch e := m.Event; {
		case e.Type == "message_start":
			s.message = e.Message.ID
		case e.Type == "content_block_start" && e.ContentBlock.Type == "tool_use":
			s.events <- Event{Kind: EventTool, Text: e.ContentBlock.Name}
		case e.Type == "content_block_delta" && e.Delta.Type == "text_delta":
			s.events <- Event{Kind: EventText, Text: e.Delta.Text, Message: s.message}
		}
	case "system":
		if m.Subtype == "session_state_changed" {
			s.events <- Event{Kind: EventState, State: m.State}
		}
	case "result":
		s.events <- Event{Kind: EventEnd, Text: m.Subtype}
	case "control_request":
		if m.Request.Subtype != "can_use_tool" {
			_ = s.send(map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "error", "request_id": m.RequestID, "error": "not supported"}})
			return
		}
		// The stream sends the call and leaves the choices to its host.
		s.events <- Event{Kind: EventAsk, Ask: &Ask{
			Title: fmt.Sprintf("%s: %s", m.Request.ToolName, m.Request.Description), Detail: string(m.Request.Input),
			Choices: []Choice{{ID: "allow", Name: "Allow once", Kind: "allow_once"}, {ID: "deny", Name: "Deny", Kind: "reject_once"}},
			id:      m.RequestID, raw: m.Request.Input}}
	}
}
