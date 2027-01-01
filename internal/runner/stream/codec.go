package stream

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
)

// EventKind says what Claude Code told in a line, and so which fields of an
// Event count.
type EventKind int

const (
	EventNone      EventKind = iota // nothing the yard needs, or a line it does not know
	EventReady                      // it has started and takes messages
	EventMessage                    // the agent began the message Message
	EventText                       // Text was added to Message
	EventTool                       // the agent calls the tool Text
	EventQuestion                   // Question waits for an answer
	EventWithdrawn                  // the question Request no longer waits
	EventState                      // the session is in the state Text
	EventTurnEnd                    // a turn ended, as Turn says
	EventLimit                      // Limit is what it said of a usage limit
	EventError                      // a call to the model failed; Text is the error's kind
	EventAsked                      // it asked Request, which is no permission, of its host
	EventRun                        // a command began that may outlast its turn; Text is the run's id
	EventUnasked                    // a call was refused that needed a yes, as nobody could be asked
	EventWhole                      // a message, or what a tool gave back, is there whole, in Blocks
)

// The states of a session, in Claude Code's own words.
const (
	StateIdle    = "idle"
	StateRunning = "running"
	StateAsking  = "requires_action"
)

// The kinds of a Block, in Claude Code's own words.
const (
	BlockText   = "text"
	BlockCall   = "tool_use"
	BlockResult = "tool_result"
)

// Block is a part of a message that is there whole: what the agent wrote, a
// tool it calls, or what a tool gave back.
type Block struct {
	Kind  string
	Text  string          // what was written, or given back
	Tool  string          // the tool that is called
	Input json.RawMessage // and what it is used with
}

// Event is one thing Claude Code said.
type Event struct {
	Kind     EventKind
	Text     string
	Message  string
	Request  json.RawMessage
	Question *Question
	Turn     *Turn
	Limit    *Limit
	Blocks   []Block // of an EventWhole, and of an EventError that said something
}

// Question is a call that needs a permission.
type Question struct {
	Request json.RawMessage // the request's id, which the answer names
	Tool    string
	Purpose string          // the agent's own words for it
	Input   json.RawMessage // what the tool is to be used with
	Helper  bool            // a helper agent asks, not the session's own
}

// Turn is how a turn ended.
type Turn struct {
	// Result is Claude Code's word for the end. It is "success" also where the
	// turn failed for want of a login, so Failed alone says whether it did.
	Result string `json:"result"`
	Failed bool   `json:"failed,omitempty"`
	// Kind is the kind of the error the turn ended in (authentication_failed,
	// rate_limit), and Reason what was said of it.
	Kind   string `json:"kind,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Origin is what began a turn that no message began: task-notification
	// where a background command ended.
	Origin string `json:"origin,omitempty"`
	// Run is the id of the command that ended, as EventRun had it when the
	// command began.
	Run string `json:"run,omitempty"`
	// Text is what the agent wrote last in a turn that went well. It is the
	// session's and goes into no file.
	Text string `json:"-"`
	// Stopped says that the turn was asked to stop before it ended.
	Stopped bool `json:"stopped,omitempty"`
}

// Limit is what Claude Code says of a usage limit of the login it runs on.
type Limit struct {
	Status string `json:"status"`        // allowed, allowed_warning or rejected
	Type   string `json:"rateLimitType"` // which limit: five_hour, seven_day, ...
	Resets int64  `json:"resetsAt"`      // in seconds since 1970; 0 where it is not said
}

// Decoder reads Claude Code's lines in the order they came: what a line of
// text is part of, and what a turn failed of, stand in lines before it.
type Decoder struct {
	message string // the message being written
	failure string // the kind of the error the last message ended in
}

// initializeID names the one request whose answer says that Claude Code has
// started.
const initializeID = "initialize"

// Decode is what line says. A line it does not know, or that is no JSON, is
// passed over: Claude Code adds kinds of lines from one version to the next.
func (d *Decoder) Decode(line []byte) Event {
	var m struct {
		Type      string          `json:"type"`
		Subtype   string          `json:"subtype"`
		State     string          `json:"state"`
		RunID     string          `json:"run_id"`
		Parent    *string         `json:"parent_tool_use_id"`
		RequestID json.RawMessage `json:"request_id"`
		Error     json.RawMessage `json:"error"`
		IsError   bool            `json:"is_error"`
		Result    string          `json:"result"`
		Errors    []string        `json:"errors"`
		Limit     *Limit          `json:"rate_limit_info"`
		Decided   string          `json:"decision_reason_type"`
		Origin    struct {
			Kind  string `json:"kind"`
			RunID string `json:"runId"`
		} `json:"origin"`
		Message struct {
			Content []part `json:"content"` // a plain text where nothing is in parts
		} `json:"message"`
		Response struct {
			RequestID string `json:"request_id"`
		} `json:"response"`
		Event struct {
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
			AgentID     string          `json:"agent_id"`
		} `json:"request"`
	}
	// A field of another type than it had leaves the rest of the line as good as
	// it was: the end of a turn is not to be missed over one.
	var changed *json.UnmarshalTypeError
	if err := json.Unmarshal(line, &m); err != nil && !errors.As(err, &changed) {
		return Event{}
	}
	helper := m.Parent != nil || m.Request.AgentID != ""
	if helper && m.Type != "control_request" {
		return Event{} // a helper agent's own talk is not the session's answer
	}
	switch m.Type {
	case "stream_event":
		switch e := m.Event; {
		case e.Type == "message_start":
			d.message = e.Message.ID
			return Event{Kind: EventMessage, Message: d.message}
		case e.Type == "content_block_start" && e.ContentBlock.Type == "tool_use":
			return Event{Kind: EventTool, Text: e.ContentBlock.Name, Message: d.message}
		case e.Type == "content_block_delta" && e.Delta.Type == "text_delta":
			return Event{Kind: EventText, Text: e.Delta.Text, Message: d.message}
		}
	case "system":
		switch m.Subtype {
		case "session_state_changed":
			return Event{Kind: EventState, Text: m.State}
		case "task_started":
			return Event{Kind: EventRun, Text: m.RunID}
		case "permission_denied":
			// Refused without a question. One that a rule or a mode refused says
			// what decided. So does a command of several parts whoever refused it,
			// and it is passed over: a false alarm is worse than a late one.
			if m.Decided == "" {
				return Event{Kind: EventUnasked}
			}
		}
	case "assistant":
		// A message without an error ends what the one before it failed of.
		d.failure = ""
		said := blocksOf(m.Message.Content, BlockText, BlockCall)
		if json.Unmarshal(m.Error, &d.failure) == nil && d.failure != "" {
			return Event{Kind: EventError, Text: d.failure, Blocks: said}
		}
		if said != nil {
			return Event{Kind: EventWhole, Blocks: said}
		}
	case "user":
		// Its texts are not the agent's: only what its tools gave back is taken.
		if said := blocksOf(m.Message.Content, BlockResult); said != nil {
			return Event{Kind: EventWhole, Blocks: said}
		}
	case "rate_limit_event":
		if m.Limit != nil {
			return Event{Kind: EventLimit, Limit: m.Limit}
		}
	case "result":
		turn := &Turn{Result: m.Subtype, Failed: m.IsError, Origin: m.Origin.Kind, Run: m.Origin.RunID}
		if !m.IsError {
			turn.Text = m.Result
		} else {
			turn.Kind, turn.Reason = d.failure, m.Result
			if turn.Reason == "" {
				turn.Reason = strings.Join(m.Errors, "; ")
			}
		}
		d.failure = ""
		return Event{Kind: EventTurnEnd, Turn: turn}
	case "control_response":
		if m.Response.RequestID == initializeID {
			return Event{Kind: EventReady}
		}
	case "control_cancel_request":
		return Event{Kind: EventWithdrawn, Request: m.RequestID}
	case "control_request":
		if m.Request.Subtype != "can_use_tool" {
			return Event{Kind: EventAsked, Text: m.Request.Subtype, Request: m.RequestID}
		}
		return Event{Kind: EventQuestion, Question: &Question{
			Request: m.RequestID, Tool: m.Request.ToolName, Purpose: m.Request.Description,
			Input: m.Request.Input, Helper: helper}}
	}
	return Event{}
}

// part is a part of a message as Claude Code writes it.
type part struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Name    string          `json:"name"`
	Input   json.RawMessage `json:"input"`
	Content json.RawMessage `json:"content"` // of a result: a text, or parts
}

// blocksOf are the blocks of the kinds wanted that parts hold.
func blocksOf(parts []part, kinds ...string) (blocks []Block) {
	for _, p := range parts {
		if !slices.Contains(kinds, p.Type) {
			continue
		}
		b := Block{Kind: p.Type, Text: p.Text, Tool: p.Name, Input: p.Input}
		if p.Type == BlockResult {
			b.Text = textOf(p.Content)
		}
		blocks = append(blocks, b)
	}
	return blocks
}

// textOf is the text of what a tool gave back. A picture in it is left out.
func textOf(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var parts []part
	_ = json.Unmarshal(content, &parts)
	var texts []string
	for _, b := range blocksOf(parts, BlockText) {
		texts = append(texts, b.Text)
	}
	return strings.Join(texts, "\n")
}

// The lines to Claude Code. Each ends in its line break.

// Initialize is the first line of a session. Claude Code answers it, which is
// EventReady.
func Initialize() []byte {
	return request(initializeID, "initialize")
}

// Interrupt stops the turn, which then ends as any other does.
func Interrupt() []byte {
	return request(fmt.Sprintf("interrupt-%d", interrupts.Add(1)), "interrupt")
}

// interrupts gives each its own id, as a request has to have.
var interrupts atomic.Uint64

func request(id, subtype string) []byte {
	return line(map[string]any{"type": "control_request", "request_id": id,
		"request": map[string]string{"subtype": subtype}})
}

// Message is a message of the user's, which begins a turn.
func Message(text string) []byte {
	return line(map[string]any{"type": "user", "message": map[string]any{
		"role": "user", "content": []any{map[string]string{"type": "text", "text": text}}}})
}

// Allow answers q with yes, for this one call as it was asked.
func Allow(q *Question) []byte {
	return answer(q, map[string]any{"behavior": "allow", "updatedInput": q.Input})
}

// Deny answers q with no and tells the agent why. The turn goes on.
func Deny(q *Question, why string) []byte {
	return answer(q, map[string]any{"behavior": "deny", "message": why})
}

func answer(q *Question, decision map[string]any) []byte {
	return line(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": q.Request, "response": decision}})
}

// NotSupported answers a request that is no permission question (EventAsked).
// One left without an answer could hold the session up for good.
func NotSupported(id json.RawMessage) []byte {
	return line(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "error", "request_id": id, "error": "not supported"}})
}

// line is msg as one line of JSON. The characters that json.Marshal would
// write as codes for a page of HTML stay as they are: it is the agent that
// reads them.
func line(msg any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(msg); err != nil {
		// Only a RawMessage can fail here, and each came out of a line that
		// was read as JSON.
		panic("stream: " + err.Error())
	}
	return b.Bytes()
}
