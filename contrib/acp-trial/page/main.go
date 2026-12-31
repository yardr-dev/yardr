// Command page makes one HTML file that plays acp-trial's recordings at the
// speed they had:
//
//	page [-pending "label=why"] "label|remark=recording.jsonl" ... > page.html
//
// A recording is of the four mails of ../mails, in the order of shows. The
// "today" column is worked out from the last recording named.
package main

import (
	"bufio"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"html/template"
	"os"
	"regexp"
	"strings"
)

//go:embed page.html
var pageHTML string

var shows = []string{"A long answer", "Work in the background", "A question, answered yes", "A question, answered no"}

// step is one thing a reader sees change, MS after the mail was handed over.
type step struct {
	MS   int64    `json:"ms"`
	Kind string   `json:"kind"` // text, state, ask, answer, sent
	Text string   `json:"text"`
	List []string `json:"list,omitempty"`
}

type column struct {
	Label string   `json:"label"`
	Note  string   `json:"note"`
	Shows [][]step `json:"shows"`
}

// private is what a recording holds of the machine it was made on.
var private = regexp.MustCompile(`/Users/|/home/|/private/|/tmp/|[\w.]+@[\w-]+\.\w|_ID\b|sk-`)

func main() {
	pending := flag.String("pending", "", "label=why of a column with no recording yet")
	flag.Parse()
	if err := run(*pending, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "page:", err)
		os.Exit(1)
	}
}

func run(pending string, args []string) error {
	var columns []column
	for _, arg := range args {
		label, file, ok := strings.Cut(arg, "=")
		if !ok {
			return fmt.Errorf("%q is not label=recording", arg)
		}
		c, err := read(file)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		c.Label, c.Note, _ = strings.Cut(label, "|")
		columns = append(columns, c)
	}
	if len(columns) == 0 {
		return fmt.Errorf("a recording is needed")
	}
	columns = append(columns, today(columns[len(columns)-1]))
	if label, why, ok := strings.Cut(pending, "="); ok {
		columns = append(columns, column{Label: label, Note: why})
	}
	data, err := json.Marshal(map[string]any{"shows": shows, "columns": columns})
	if err != nil {
		return err
	}
	if found := private.Find(data); found != nil {
		return fmt.Errorf("the recordings hold %q: nothing of the machine goes on the page", found)
	}
	page, err := template.New("page").Parse(pageHTML)
	if err != nil {
		return err
	}
	return page.Execute(os.Stdout, template.JS(data)) // json.Marshal escapes <, > and &
}

// read takes a recording apart at the notes that say a mail was handed over.
func read(file string) (column, error) {
	f, err := os.Open(file)
	if err != nil {
		return column{}, err
	}
	defer f.Close()
	var c column
	var began int64
	in := bufio.NewScanner(f)
	in.Buffer(nil, 16<<20)
	for in.Scan() {
		var line struct {
			MS  int64           `json:"ms"`
			Dir string          `json:"dir"`
			Msg json.RawMessage `json:"msg"`
		}
		if err := json.Unmarshal(in.Bytes(), &line); err != nil {
			return column{}, err
		}
		var note string
		if line.Dir == "note" {
			if err := json.Unmarshal(line.Msg, &note); err != nil {
				return column{}, err
			}
			if strings.HasPrefix(note, "mail ") {
				began = line.MS
				c.Shows = append(c.Shows, nil)
				continue
			}
		}
		if len(c.Shows) == 0 {
			continue // the opening prompt
		}
		if s, ok := toStep(line.Dir, note, line.Msg); ok {
			s.MS = line.MS - began
			last := &c.Shows[len(c.Shows)-1]
			*last = append(*last, s)
		}
	}
	if in.Err() != nil {
		return column{}, in.Err()
	}
	if len(c.Shows) != len(shows) {
		return column{}, fmt.Errorf("%d mails recorded, want %d", len(c.Shows), len(shows))
	}
	return c, nil
}

func toStep(dir, note string, msg json.RawMessage) (step, bool) {
	if dir == "note" {
		word, rest, _ := strings.Cut(note, " ")
		switch word {
		case "state":
			return step{Kind: "state", Text: rest}, true
		case "answered":
			return step{Kind: "answer", Text: rest}, true
		case "replied", "mailed":
			return step{Kind: "sent"}, true
		}
		return step{}, false
	}
	if dir != "in" {
		return step{}, false
	}
	var m struct {
		Method string `json:"method"`
		Params struct {
			Update struct {
				SessionUpdate string          `json:"sessionUpdate"`
				Content       json.RawMessage `json:"content"`
			} `json:"update"`
			ToolCall struct {
				RawInput command `json:"rawInput"`
			} `json:"toolCall"`
			Options []struct {
				Name string `json:"name"`
			} `json:"options"`
		} `json:"params"`
		Event struct {
			Delta struct {
				Text string `json:"text"`
			} `json:"delta"`
		} `json:"event"`
		Request struct {
			Subtype string  `json:"subtype"`
			Input   command `json:"input"`
		} `json:"request"`
	}
	if json.Unmarshal(msg, &m) != nil {
		return step{}, false
	}
	switch {
	case m.Event.Delta.Text != "":
		return step{Kind: "text", Text: m.Event.Delta.Text}, true
	case m.Params.Update.SessionUpdate == "agent_message_chunk":
		var block struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(m.Params.Update.Content, &block)
		return step{Kind: "text", Text: block.Text}, block.Text != ""
	case m.Method == "session/request_permission":
		s := step{Kind: "ask", Text: m.Params.ToolCall.RawInput.Command}
		for _, o := range m.Params.Options {
			s.List = append(s.List, o.Name)
		}
		return s, true
	case m.Request.Subtype == "can_use_tool":
		return step{Kind: "ask", Text: m.Request.Input.Command, List: []string{"Allow once", "Deny"}}, true
	}
	return step{}, false
}

type command struct {
	Command string `json:"command"`
}

// today is c as a mail shows it: nothing until the answer is sent, then all.
func today(c column) column {
	t := column{Label: "Today", Note: "Not a recording: worked out from “" + c.Label + "”. The same answer, landing whole as a mail when the turn ends. The time herdr takes to read the state off the screen is not in it."}
	for _, show := range c.Shows {
		var out []step
		text := ""
		for _, s := range show {
			switch s.Kind {
			case "text":
				text += s.Text
			case "ask":
				text = ""
				out = append(out, step{MS: s.MS, Kind: "screen", Text: "The question stands on the crew member's screen. After a wait the yard reads the screen's last lines, makes a card of the numbered choices, and presses the digit picked."})
			case "sent":
				if text != "" {
					out = append(out, step{MS: s.MS, Kind: "text", Text: text + "\n"})
				}
				text = ""
			}
		}
		t.Shows = append(t.Shows, out)
	}
	return t
}
