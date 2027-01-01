package stream

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestDecode(t *testing.T) {
	t.Parallel()
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	for _, c := range []struct {
		name  string
		lines []string // the event of the last one counts
		want  Event
	}{
		{"started", []string{`{"type":"control_response","response":{"subtype":"success","request_id":"initialize"}}`}, Event{Kind: EventReady}},
		{"answer to an interrupt", []string{`{"type":"control_response","response":{"subtype":"success","request_id":"interrupt-1"}}`}, Event{}},
		{"message", []string{`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1"}}}`}, Event{Kind: EventMessage, Message: "m1"}},
		{"text", []string{`{"type":"stream_event","event":{"type":"message_start","message":{"id":"m1"}}}`,
			`{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"a\nb"}}}`},
			Event{Kind: EventText, Text: "a\nb", Message: "m1"}},
		{"thinking", []string{`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"hm"}}}`}, Event{}},
		{"tool", []string{`{"type":"stream_event","event":{"type":"content_block_start","content_block":{"type":"tool_use","name":"Bash"}}}`}, Event{Kind: EventTool, Text: "Bash"}},
		{"a helper's text", []string{`{"type":"stream_event","parent_tool_use_id":"t1","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"a"}}}`}, Event{}},
		{"a helper's error", []string{`{"type":"assistant","parent_tool_use_id":"t1","error":"rate_limit"}`}, Event{}},
		{"a message there whole", []string{`{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"hm"},{"type":"text","text":"a"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}`},
			Event{Kind: EventWhole, Blocks: []Block{{Kind: BlockText, Text: "a"}, {Kind: BlockCall, Tool: "Bash", Input: raw(`{"command":"ls"}`)}}}},
		{"an error that says something", []string{`{"type":"assistant","error":"rate_limit","message":{"content":[{"type":"text","text":"limit reached"}]}}`},
			Event{Kind: EventError, Text: "rate_limit", Blocks: []Block{{Kind: BlockText, Text: "limit reached"}}}},
		{"results", []string{`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"a\nb"},{"type":"tool_result","tool_use_id":"t2","is_error":true,"content":[{"type":"text","text":"c"},{"type":"image","source":{}},{"type":"text","text":"d"}]}]}}`},
			Event{Kind: EventWhole, Blocks: []Block{{Kind: BlockResult, Text: "a\nb"}, {Kind: BlockResult, Text: "c\nd"}}}},
		{"a user's words", []string{`{"type":"user","message":{"content":[{"type":"text","text":"[Request interrupted by user]"}]}}`}, Event{}},
		{"a user's words in one text", []string{`{"type":"user","message":{"content":"hello"}}`}, Event{}},
		{"a helper's result", []string{`{"type":"user","parent_tool_use_id":"t1","message":{"content":[{"type":"tool_result","content":"a"}]}}`}, Event{}},
		{"question", []string{`{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"a  b"},"description":"why"}}`},
			Event{Kind: EventQuestion, Question: &Question{Request: raw(`"r1"`), Tool: "Bash", Purpose: "why", Input: raw(`{"command":"a  b"}`)}}},
		{"a helper's question", []string{`{"type":"control_request","request_id":"r1","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{},"agent_id":"a1"}}`},
			Event{Kind: EventQuestion, Question: &Question{Request: raw(`"r1"`), Tool: "Bash", Input: raw(`{}`), Helper: true}}},
		{"withdrawn", []string{`{"type":"control_cancel_request","request_id":"r1"}`}, Event{Kind: EventWithdrawn, Request: raw(`"r1"`)}},
		{"another request", []string{`{"type":"control_request","request_id":"r1","request":{"subtype":"hook_callback"}}`}, Event{Kind: EventAsked, Text: "hook_callback", Request: raw(`"r1"`)}},
		{"state", []string{`{"type":"system","subtype":"session_state_changed","state":"requires_action"}`}, Event{Kind: EventState, Text: StateAsking}},
		{"end", []string{`{"type":"result","subtype":"success","is_error":false,"result":"the answer"}`},
			Event{Kind: EventTurnEnd, Turn: &Turn{Result: "success", Text: "the answer"}}},
		{"a command in the background", []string{`{"type":"system","subtype":"task_started","task_id":"b1","run_id":"R","is_backgrounded":true}`}, Event{Kind: EventRun, Text: "R"}},
		{"end of a turn it began", []string{`{"type":"result","subtype":"success","is_error":false,"result":"a","origin":{"kind":"task-notification","producer":"session-task","runId":"R"}}`},
			Event{Kind: EventTurnEnd, Turn: &Turn{Result: "success", Origin: "task-notification", Run: "R", Text: "a"}}},
		{"end in an error", []string{`{"type":"assistant","error":"rate_limit"}`, `{"type":"result","subtype":"success","is_error":true,"result":"limit reached"}`},
			Event{Kind: EventTurnEnd, Turn: &Turn{Result: "success", Failed: true, Kind: "rate_limit", Reason: "limit reached"}}},
		{"an error got over", []string{`{"type":"assistant","error":"overloaded"}`, `{"type":"assistant"}`, `{"type":"result","subtype":"error_max_turns","is_error":true,"errors":["a","b"]}`},
			Event{Kind: EventTurnEnd, Turn: &Turn{Result: "error_max_turns", Failed: true, Reason: "a; b"}}},
		{"end with a field of another type", []string{`{"type":"result","subtype":"success","is_error":true,"result":{"a":1},"errors":["b"]}`},
			Event{Kind: EventTurnEnd, Turn: &Turn{Result: "success", Failed: true, Reason: "b"}}},
		{"error", []string{`{"type":"assistant","error":"authentication_failed"}`}, Event{Kind: EventError, Text: "authentication_failed"}},
		{"limit", []string{`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","rateLimitType":"five_hour","resetsAt":1798700000,"utilization":1}}`},
			Event{Kind: EventLimit, Limit: &Limit{Status: "rejected", Type: "five_hour", Resets: 1798700000}}},
		{"refused, and nobody asked", []string{`{"type":"system","subtype":"permission_denied","tool_name":"Write","tool_use_id":"t1","message":"Claude requested permissions to write to /a, but you haven't granted it yet."}`}, Event{Kind: EventUnasked}},
		{"refused by a mode", []string{`{"type":"system","subtype":"permission_denied","tool_name":"Bash","tool_use_id":"t1","decision_reason_type":"mode","message":"denied"}`}, Event{}},
		{"refused, in parts", []string{`{"type":"system","subtype":"permission_denied","tool_name":"Bash","tool_use_id":"t1","decision_reason_type":"subcommandResults","message":"The following parts require approval: a, b"}`}, Event{}},
		{"unknown", []string{`{"type":"new_in_the_next_version","text":"a"}`}, Event{}},
		{"no JSON", []string{`Warning: something`}, Event{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var d Decoder
			var got Event
			for _, l := range c.lines {
				got = d.Decode([]byte(l))
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestLinesOut(t *testing.T) {
	t.Parallel()
	q := &Question{Request: json.RawMessage(`"r1"`), Input: json.RawMessage(`{"command":"a  <b> && c"}`)}
	for want, got := range map[string][]byte{
		`{"request":{"subtype":"initialize"},"request_id":"initialize","type":"control_request"}`:                                                                 Initialize(),
		`{"message":{"content":[{"text":"a\nb <c>","type":"text"}],"role":"user"},"type":"user"}`:                                                                 Message("a\nb <c>"),
		`{"response":{"request_id":"r1","response":{"behavior":"allow","updatedInput":{"command":"a  <b> && c"}},"subtype":"success"},"type":"control_response"}`: Allow(q),
		`{"response":{"request_id":"r1","response":{"behavior":"deny","message":"no"},"subtype":"success"},"type":"control_response"}`:                            Deny(q, "no"),
		`{"response":{"error":"not supported","request_id":"r1","subtype":"error"},"type":"control_response"}`:                                                    NotSupported(q.Request),
	} {
		if string(got) != want+"\n" {
			t.Errorf("got  %swant %s", got, want)
		}
	}
	var one, two struct {
		ID      string `json:"request_id"`
		Request struct{ Subtype string }
	}
	if err := json.Unmarshal(Interrupt(), &one); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(Interrupt(), &two); err != nil {
		t.Fatal(err)
	}
	if one.Request.Subtype != "interrupt" || one.ID == two.ID {
		t.Errorf("two interrupts: %+v and %+v, want an id for each", one, two)
	}
}
