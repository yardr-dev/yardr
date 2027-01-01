package cli

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"yardr.dev/yardr/internal/runner/stream"
	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/internal/storetest"
)

// The card shows all of what is to run: on a line of its own where the line
// leaves it as it is, else in a file, with a code for what nobody can see.
func TestPermissionCard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// The owning store says where a card's file is, which its client over the
	// socket cannot.
	st, own := storetest.NewOwned(t)
	userYardOn(t, st)
	if _, err := st.PutCrew(ctx, store.CrewMember{Name: "ida", Runner: store.StreamRunner, Config: map[string]any{"kind": "claude"}}, "jo"); err != nil {
		t.Fatal(err)
	}
	a := testApp(t, st, newHomeDir(t), "YARDR_CREW=ida", "YARDR_ACTOR=ida")
	m, err := st.GetCrew(ctx, "ida")
	if err != nil {
		t.Fatal(err)
	}
	put := func(q stream.Asked) (p stream.Put) {
		t.Helper()
		b, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		root := a.rootCmd()
		root.SetIn(strings.NewReader(string(b)))
		out, err := run(t, root, stream.AskSubcommand, "put")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if err := json.Unmarshal([]byte(out), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	long := strings.TrimSuffix(strings.Repeat("echo a line of it\n", 20<<10/18), "\n")
	for name, c := range map[string]struct {
		tool  string         // Bash where it is empty
		input map[string]any // a string is the command
		say   string         // the purpose
		lines []string       // lines of the card
		file  string         // "" for none
	}{
		"short": {input: map[string]any{"command": "rm x", "description": "Remove x"}, say: "Remove x",
			lines: []string{"It is to run: `rm x`", "The agent's own words for it: Remove x", `"You decide" counts as No.`}},
		"stars and underscores": {input: map[string]any{"command": "rm *.log *.tmp __a__"},
			lines: []string{"It is to run: `rm *.log *.tmp __a__`", `"You decide" counts as No.`}},
		"two spaces": {input: map[string]any{"command": "grep 'a  b' x"},
			file: "Tool: Bash\n\ncommand (1 line):\ngrep 'a  b' x\n"},
		"line breaks": {input: map[string]any{"command": "ls\n\ntimeout (1 line):\n\t5\n"},
			file: "Tool: Bash\n\ncommand (5 lines):\nls\n\ntimeout (1 line):\n\t5\n\n"},
		"20 KB": {input: map[string]any{"command": long},
			file: "Tool: Bash\n\ncommand (" + lineCount(long) + "):\n" + long + "\n"},
		"a backtick": {input: map[string]any{"command": "echo `id`"},
			file: "Tool: Bash\n\ncommand (1 line):\necho `id`\n"},
		"text that turns": {input: map[string]any{"command": "echo \u202egol\u200b"}, say: "a\u200bb",
			lines: []string{"What is to run is whole in the file permission.txt, 4 lines.", `The agent's own words for it: a\u{200b}b`,
				"Characters in it that nobody can see: 3. Each is written as a code, like `\\u{202e}`.", `"You decide" counts as No.`},
			file: "Tool: Bash\n\ncommand (1 line):\necho \\u{202e}gol\\u{200b}\n"},
		"outside the sandbox": {input: map[string]any{"command": "rm x", "dangerouslyDisableSandbox": true, "timeout": 5000, "description": "Remove x"}, say: "Remove x",
			file: "Tool: Bash\n\ncommand (1 line):\nrm x\n\ndangerouslyDisableSandbox (1 line):\ntrue\n\ntimeout (1 line):\n5000\n"},
		"other words than the purpose": {input: map[string]any{"command": "rm x", "description": "Remove y"}, say: "Remove x",
			file: "Tool: Bash\n\ncommand (1 line):\nrm x\n\ndescription (1 line):\nRemove y\n"},
		"a page for another tool": {tool: "Write", input: map[string]any{"file_path": "/x", "content": "<!DOCTYPE html>", "edits": []any{map[string]any{"a": "b"}}},
			file: "Tool: Write\n\ncontent (1 line):\n<!DOCTYPE html>\n\nedits (1 line):\n[{\"a\":\"b\"}]\n\nfile_path (1 line):\n/x\n"},
		"a long purpose": {input: map[string]any{"command": "rm x"}, say: strings.Repeat("é", 201),
			lines: []string{"It is to run: `rm x`", "The agent's own words for it: " + strings.Repeat("é", 200) + "… (cut here)", `"You decide" counts as No.`}},
		"a switch off": {input: map[string]any{"command": "rm x", "description": "Remove x", "run_in_background": false}, say: "Remove x",
			lines: []string{"It is to run: `rm x`", "The agent's own words for it: Remove x", `"You decide" counts as No.`}},
		"both switches off": {input: map[string]any{"command": "rm x", "run_in_background": false, "dangerouslyDisableSandbox": false},
			lines: []string{"It is to run: `rm x`", `"You decide" counts as No.`}},
		"in the background": {input: map[string]any{"command": "rm x", "run_in_background": true},
			file: "Tool: Bash\n\ncommand (1 line):\nrm x\n\nrun_in_background (1 line):\ntrue\n"},
		"background in words": {input: map[string]any{"command": "rm x", "run_in_background": "false"},
			file: "Tool: Bash\n\ncommand (1 line):\nrm x\n\nrun_in_background (1 line):\nfalse\n"},
		"background null": {input: map[string]any{"command": "rm x", "run_in_background": nil},
			file: "Tool: Bash\n\ncommand (1 line):\nrm x\n\nrun_in_background (1 line):\nnull\n"},
		"no sandbox": {input: map[string]any{"command": "rm x", "dangerouslyDisableSandbox": true},
			file: "Tool: Bash\n\ncommand (1 line):\nrm x\n\ndangerouslyDisableSandbox (1 line):\ntrue\n"},
		"sandbox in words": {input: map[string]any{"command": "rm x", "dangerouslyDisableSandbox": "false"},
			file: "Tool: Bash\n\ncommand (1 line):\nrm x\n\ndangerouslyDisableSandbox (1 line):\nfalse\n"},
		"sandbox null": {input: map[string]any{"command": "rm x", "dangerouslyDisableSandbox": nil},
			file: "Tool: Bash\n\ncommand (1 line):\nrm x\n\ndangerouslyDisableSandbox (1 line):\nnull\n"},
		"false under another name": {input: map[string]any{"command": "rm x", "sandboxed": false},
			file: "Tool: Bash\n\ncommand (1 line):\nrm x\n\nsandboxed (1 line):\nfalse\n"},
		"a switch off for another tool": {tool: "Monitor", input: map[string]any{"command": "rm x", "run_in_background": false},
			file: "Tool: Monitor\n\ncommand (1 line):\nrm x\n\nrun_in_background (1 line):\nfalse\n"},
		"20 KB with a switch off": {input: map[string]any{"command": long, "run_in_background": false},
			file: "Tool: Bash\n\ncommand (" + lineCount(long) + "):\n" + long + "\n\nrun_in_background (1 line):\nfalse\n"},
	} {
		input, err := json.Marshal(c.input)
		if err != nil {
			t.Fatal(err)
		}
		tool := or(c.tool, "Bash")
		seq := put(stream.Asked{Tool: tool, Purpose: c.say, Input: input}).Ask
		cards, err := permissions(ctx, st, m)
		if err != nil {
			t.Fatal(err)
		}
		card := cards[len(cards)-1]
		if card.Note.Seq != seq || card.Ask.To != "jo" || card.Ask.Question != "ida wants to use "+tool+permissionQuestion ||
			len(card.Ask.Options) != 3 || card.Ask.Options[0].Label != "Allow once" || card.Ask.Options[1].Label != "No" || card.Ask.Options[2].Label != store.YouDecide {
			t.Errorf("%s: card %d is %+v, want %d", name, card.Note.Seq, card.Ask, seq)
		}
		if c.lines != nil && strings.Join(card.Ask.Context, "\n") != strings.Join(c.lines, "\n") {
			t.Errorf("%s: lines %q, want %q", name, card.Ask.Context, c.lines)
		}
		if (c.file != "") != (len(card.Ask.Files) == 1) {
			t.Errorf("%s: files %+v", name, card.Ask.Files)
		} else if c.file != "" {
			f := card.Ask.Files[0]
			b, err := os.ReadFile(own.BlobPath(f.Hash))
			if err != nil || string(b) != c.file || !strings.HasPrefix(f.Type, "text/plain") || f.Name != permissionFile {
				t.Errorf("%s: file %+v %v\n%.300q, want\n%.300q", name, f, err, b, c.file)
			}
		}
		if waiting := cards[:len(cards)-1]; len(waiting) > 0 && waits(waiting[len(waiting)-1]) {
			t.Errorf("%s: the card before it still waits", name)
		}
	}

	if err := st.SetSetting(ctx, store.BlobMaxSetting, "100", "jo"); err != nil {
		t.Fatal(err)
	}
	if p := put(stream.Asked{Tool: "Write", Input: json.RawMessage(`{"content":"` + strings.Repeat("x", 100) + `"}`)}); p.Ask != 0 || !strings.Contains(p.Why, "too large") {
		t.Errorf("a file the yard does not take: %+v", p)
	}
	if p := put(stream.Asked{Tool: "Write", Input: json.RawMessage(`[1]`)}); p.Ask != 0 || !strings.Contains(p.Why, "cannot be shown") {
		t.Errorf("an input that is no fields: %+v", p)
	}
	if p := put(stream.Asked{Tool: "Write", Input: json.RawMessage(`null`)}); p.Ask != 0 || !strings.Contains(p.Why, "cannot be shown") {
		t.Errorf("a null input that cannot be shown: %+v", p)
	}
}

// A session takes back its own cards: a question in one person's conversation
// does not end the one another session waits for.
func TestPermissionCardsAreTheSessions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := storetest.NewOwned(t)
	userYardOn(t, st)
	if _, err := st.PutCrew(ctx, store.CrewMember{Name: "ida", Runner: store.StreamRunner, Config: map[string]any{"kind": "claude", "env_for_jo": "/tmp/jo.env"}}, "jo"); err != nil {
		t.Fatal(err)
	}
	home := newHomeDir(t)
	do := func(user string, args ...string) {
		t.Helper()
		root := testApp(t, st, home, "YARDR_CREW=ida", "YARDR_ACTOR=ida", "YARDR_CREW_FOR="+user).rootCmd()
		root.SetIn(strings.NewReader(`{"tool":"Bash","input":{"command":"ls"}}`))
		if out, err := run(t, root, append([]string{stream.AskSubcommand}, args...)...); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	waiting := func() (questions []string) {
		t.Helper()
		m, err := st.GetCrew(ctx, "ida")
		if err != nil {
			t.Fatal(err)
		}
		cards, err := permissions(ctx, st, m)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range cards {
			if waits(c) {
				questions = append(questions, c.Ask.Question)
			}
		}
		slices.Sort(questions)
		return questions
	}
	line, jos := "ida wants to use Bash, which needs a permission: may it?", "ida, for jo, wants to use Bash, which needs a permission: may it?"
	for _, step := range []struct {
		user, do string
		want     []string
	}{{"", "put", []string{line}}, {"jo", "put", []string{line, jos}}, {"", "put", []string{line, jos}}, {"", "back", []string{jos}}, {"jo", "back", nil}} {
		do(step.user, step.do)
		want := slices.Sorted(slices.Values(step.want))
		if got := waiting(); !slices.Equal(got, want) {
			t.Fatalf("after %s for %q wait %q, want %q", step.do, step.user, got, want)
		}
	}
}

// A yes counts from a yard that showed what is to run: a linked yard's copy of
// a card goes without its file, so Allow once from there is a No, but where
// the card shows the command itself.
func TestPermissionVerdictFromAnotherYard(t *testing.T) {
	t.Parallel()
	verdict := func(files []store.BlobRef, by string) stream.Verdict {
		t.Helper()
		answer := store.ResolvedAnswer{Note: store.Note{Seq: 8, Author: by}, Answer: store.Answer{Ask: 7, Option: 1}}
		card := store.ResolvedAsk{
			Note:    store.Note{Seq: 7, Author: "ida"},
			Ask:     store.Ask{Question: "ida wants to use Bash" + permissionQuestion, Files: files},
			Answers: []store.ResolvedAnswer{answer},
			State:   store.AskAnswered,
		}
		card.Current = &card.Answers[0]
		v, settled := permissionVerdict([]store.ResolvedAsk{card}, "ida", 7)
		if !settled {
			t.Fatalf("an answered card by %s waits", by)
		}
		return v
	}
	file := []store.BlobRef{{Name: permissionFile}}
	if v := verdict(file, "jo"); !v.Allow {
		t.Errorf("jo's Allow once here: %+v", v)
	}
	if v := verdict(file, "jo@home"); v.Allow || !strings.Contains(v.Why, "another yard") {
		t.Errorf("jo@home's Allow once to a card with a file: %+v", v)
	}
	if v := verdict(nil, "jo@home"); !v.Allow {
		t.Errorf("jo@home's Allow once to a card that shows the command: %+v", v)
	}
}
