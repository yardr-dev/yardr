package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
)

// acpAgent speaks the Agent Client Protocol, v1 or v2, to a child process.
//
// The versions differ in how a turn ends. In v1 the answer to session/prompt
// is the end, so "busy" is only "not answered yet", and what an agent does on
// its own has no state at all. In v2 that answer says the prompt was taken,
// and state_update messages say the rest.
type acpAgent struct {
	*proc
	cwd    string
	want   int               // the version to ask for
	config map[string]string // session config options to set once open
	meta   json.RawMessage   // _meta of the session setup, for the options of one agent
	events chan Event

	mu      sync.Mutex
	version int // the version agreed on
	session string
	nextID  int
	waiting map[int]chan rpcMessage
	state   string

	tools map[string]bool // the calls already told of; the reader's alone
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("%s (%d)", e.Message, e.Code) }

var errAgentGone = errors.New("the agent is gone")

func startACP(argv, env []string, cwd string, version int, config map[string]string, meta json.RawMessage, rec *Record) (*acpAgent, error) {
	a := &acpAgent{cwd: cwd, want: version, config: config, meta: meta, events: make(chan Event, 4096),
		waiting: map[int]chan rpcMessage{}, state: stateIdle, tools: map[string]bool{}}
	ready := make(chan struct{})
	p, err := startProc(argv, env, cwd, rec, func(line json.RawMessage) { <-ready; a.handle(line) }, a.gone)
	if err != nil {
		return nil, err
	}
	a.proc = p
	close(ready)
	return a, nil
}

func (a *acpAgent) Events() <-chan Event { return a.events }
func (a *acpAgent) Close()               { a.close() }

// request sends a call and returns the channel its answer comes on, closed
// without one when the agent is gone.
func (a *acpAgent) request(method string, params any) (<-chan rpcMessage, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	answer := make(chan rpcMessage, 1)
	a.mu.Lock()
	id := a.nextID
	a.nextID++
	if a.waiting == nil {
		a.mu.Unlock()
		return nil, errAgentGone
	}
	a.waiting[id] = answer
	a.mu.Unlock()
	return answer, a.send(rpcMessage{JSONRPC: "2.0", ID: json.RawMessage(strconv.Itoa(id)), Method: method, Params: raw})
}

func (a *acpAgent) call(method string, params, result any) error {
	answer, err := a.request(method, params)
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	msg, ok := <-answer
	switch {
	case !ok:
		return fmt.Errorf("%s: %w", method, errAgentGone)
	case msg.Error != nil:
		return fmt.Errorf("%s: %w", method, msg.Error)
	case result == nil:
		return nil
	}
	if err := json.Unmarshal(msg.Result, result); err != nil {
		return fmt.Errorf("%s: read the answer: %w", method, err)
	}
	return nil
}

func (a *acpAgent) Open(resume string) (string, error) {
	me := map[string]string{"name": "acp-trial", "version": "0"}
	params := map[string]any{"protocolVersion": a.want, "clientInfo": me, "clientCapabilities": map[string]any{}}
	if a.want >= 2 {
		params = map[string]any{"protocolVersion": a.want, "info": me, "capabilities": map[string]any{}}
	}
	var hello struct {
		ProtocolVersion   int `json:"protocolVersion"`
		AgentCapabilities struct {
			SessionCapabilities struct {
				Resume *struct{} `json:"resume"`
			} `json:"sessionCapabilities"`
		} `json:"agentCapabilities"`
	}
	if err := a.call("initialize", params, &hello); err != nil {
		return "", err
	}
	// An agent answers with a version of its own when it lacks the one asked.
	if hello.ProtocolVersion < 1 || hello.ProtocolVersion > 2 {
		return "", fmt.Errorf("the agent speaks ACP v%d, this program v1 and v2", hello.ProtocolVersion)
	}
	version := hello.ProtocolVersion
	resumes := version == 2 || hello.AgentCapabilities.SessionCapabilities.Resume != nil

	setup := map[string]any{"cwd": a.cwd, "mcpServers": []any{}}
	if a.meta != nil {
		setup["_meta"] = a.meta
	}
	session := resume
	if resume != "" {
		if !resumes {
			return "", errors.New("the agent cannot resume a session")
		}
		setup["sessionId"] = resume
		if err := a.call("session/resume", setup, nil); err != nil {
			return "", err
		}
	} else {
		var made struct {
			SessionID string `json:"sessionId"`
		}
		if err := a.call("session/new", setup, &made); err != nil {
			return "", err
		}
		session = made.SessionID
	}
	// The reader runs already: an agent sends updates before the first prompt.
	a.mu.Lock()
	a.version, a.session = version, session
	a.mu.Unlock()
	for id, value := range a.config {
		option := map[string]any{"sessionId": session, "configId": id, "value": value}
		if version == 2 {
			option["type"] = "id"
		}
		if err := a.call("session/set_config_option", option, nil); err != nil {
			return "", err
		}
	}
	return session, nil
}

// opened is the version and session agreed on, zero before Open has them.
func (a *acpAgent) opened() (version int, session string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.version, a.session
}

func (a *acpAgent) Prompt(text string) error {
	version, session := a.opened()
	if version == 1 {
		a.setState(stateRunning)
	}
	answer, err := a.request("session/prompt", map[string]any{
		"sessionId": session,
		"prompt":    []any{map[string]string{"type": "text", "text": text}},
	})
	if err != nil {
		return err
	}
	go func() {
		msg, ok := <-answer
		if !ok || (version == 2 && msg.Error == nil) {
			return // gone, or taken: the state tells the end
		}
		stop := "no stop reason"
		if msg.Error != nil {
			stop = msg.Error.Error()
		} else {
			var end struct {
				StopReason string `json:"stopReason"`
			}
			if json.Unmarshal(msg.Result, &end) == nil && end.StopReason != "" {
				stop = end.StopReason
			}
		}
		a.end(stop)
	}()
	return nil
}

func (a *acpAgent) Answer(ask *Ask, choice Choice) error {
	result, err := json.Marshal(map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": choice.ID}})
	if err != nil {
		return err
	}
	if err := a.send(rpcMessage{JSONRPC: "2.0", ID: ask.id, Result: result}); err != nil {
		return err
	}
	if version, _ := a.opened(); version == 1 {
		a.setState(stateRunning)
	}
	return nil
}

func (a *acpAgent) setState(state string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.waiting != nil && a.state != state {
		a.state = state
		a.events <- Event{Kind: EventState, State: state}
	}
}

func (a *acpAgent) end(stop string) {
	a.emit(Event{Kind: EventEnd, Text: stop})
	a.setState(stateIdle)
}

// emit sends e unless the agent is gone and events is closed.
func (a *acpAgent) emit(e Event) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.waiting != nil {
		a.events <- e
	}
}

func (a *acpAgent) gone() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, answer := range a.waiting {
		close(answer)
	}
	a.waiting = nil
	close(a.events)
}

func (a *acpAgent) handle(line json.RawMessage) {
	var msg rpcMessage
	if json.Unmarshal(line, &msg) != nil {
		return
	}
	switch {
	case msg.Method == "session/update":
		a.update(msg.Params)
	case msg.Method == "session/request_permission":
		a.permission(msg)
	case msg.Method != "" && msg.ID != nil:
		// Nothing was advertised, so nothing else may be asked of a client.
		_ = a.send(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Error: &rpcError{Code: -32601, Message: "method not found"}})
	case msg.Method == "" && msg.ID != nil:
		id, err := strconv.Atoi(string(msg.ID))
		if err != nil {
			return
		}
		a.mu.Lock()
		answer := a.waiting[id]
		delete(a.waiting, id)
		a.mu.Unlock()
		if answer != nil {
			answer <- msg
		}
	}
}

func (a *acpAgent) update(params json.RawMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			SessionUpdate string          `json:"sessionUpdate"`
			MessageID     string          `json:"messageId"`
			Content       json.RawMessage `json:"content"` // a block, or a list of them on a tool call
			Title         string          `json:"title"`
			ToolCallID    string          `json:"toolCallId"`
			State         string          `json:"state"`
			StopReason    string          `json:"stopReason"`
		} `json:"update"`
	}
	_, session := a.opened()
	if json.Unmarshal(params, &p) != nil || (session != "" && p.SessionID != session) {
		return
	}
	switch u := p.Update; u.SessionUpdate {
	case "agent_message_chunk":
		var block struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(u.Content, &block) == nil && block.Text != "" {
			a.emit(Event{Kind: EventText, Text: block.Text, Message: u.MessageID})
		}
	case "tool_call", "tool_call_update": // v2 has the second alone, also for a new call
		if a.tools[u.ToolCallID] {
			return
		}
		a.tools[u.ToolCallID] = true
		a.emit(Event{Kind: EventTool, Text: u.Title})
	case "state_update":
		if u.State == stateIdle {
			a.mu.Lock()
			worked := a.state != stateIdle
			a.mu.Unlock()
			if worked { // a repeated idle ends nothing
				a.end(u.StopReason)
			}
			return
		}
		a.setState(u.State)
	}
}

func (a *acpAgent) permission(msg rpcMessage) {
	var p struct {
		Title       string `json:"title"` // v2
		Description string `json:"description"`
		ToolCall    struct {
			Title    string          `json:"title"`
			RawInput json.RawMessage `json:"rawInput"`
		} `json:"toolCall"` // v1
		Subject json.RawMessage `json:"subject"` // v2
		Options []struct {
			OptionID string `json:"optionId"`
			Name     string `json:"name"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if json.Unmarshal(msg.Params, &p) != nil {
		_ = a.send(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Error: &rpcError{Code: -32602, Message: "unreadable question"}})
		return
	}
	ask := &Ask{Title: p.Title, Detail: p.Description, id: msg.ID}
	if ask.Title == "" {
		ask.Title, ask.Detail = p.ToolCall.Title, string(p.ToolCall.RawInput)
	} else if ask.Detail == "" {
		ask.Detail = string(p.Subject)
	}
	for _, o := range p.Options {
		ask.Choices = append(ask.Choices, Choice{ID: o.OptionID, Name: o.Name, Kind: o.Kind})
	}
	if version, _ := a.opened(); version == 1 {
		a.setState(stateAsking)
	}
	a.emit(Event{Kind: EventAsk, Ask: ask})
}
