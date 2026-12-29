package herdr

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/peer"
	"yardr.dev/yardr/internal/runner"
	"yardr.dev/yardr/internal/store"
)

// Typing a person's keys into an agent's pane (store.Typist), as
// docs/design/2026-12-26-yardr-jyh7-type-into-a-pane.md has it.
//
// No check can keep a key from the shell behind the agent when the agent ends
// at that very moment, so the form of the key does: Enter, Tab, Esc and every
// key with Ctrl or Alt go as CSI u ("ESC [ 13 u"), which agents read and bash,
// zsh and dash do not. Nothing here sends one of them in its usual form. The
// checks before each thing typed only make such an ending rare.

const (
	maxTypedKeys = 100
	maxTypedText = 8 << 10
)

// The refusals of a check, each with the word a client goes by. None says what
// was typed.
var (
	errProgramGone = &store.SessionTyped{Refused: "program_ended", Says: "the program in the pane has ended or is another one than the screen named; some of the text may stand on the shell's line"}
	errUnread      = &store.SessionTyped{Refused: "not_reading", Says: "the program is not reading what is typed"}
	errLineMode    = &store.SessionTyped{Refused: "not_reading", Says: "the program is not reading keys: its terminal is in line mode, as when it starts or ends"}
	errAsksNew     = &store.SessionTyped{Refused: "question_changed", Says: "the pane asks something, and it is not what the window showed"}
	errLineBreak   = &store.SessionTyped{Refused: "line_break", Says: "text holds a line break or another control character: only one line of plain text is typed"}
	errNoTTY       = errors.New("the yard cannot look at the pane's terminal, so it types nothing there")
)

// typeShells are the shells that run nothing on a key as CSI u, tried with each
// key keyBytes makes (TestShellsRunNothing). fish reads CSI u itself.
var typeShells = map[string]bool{"bash": true, "zsh": true, "dash": true, "sh": true}

// Program names the program that has the pane of handle in front, for a call to
// name back (store.Typing.Program). It is an error for a pane that is not the
// session's any more or that nothing may be typed into: a harness that is not
// known to read CSI u or whose input yardr cannot tell from a question, another
// shell, or the shell alone.
func (h *Herdr) Program(ctx context.Context, handle map[string]any) (string, error) {
	kind, _ := handle[harnessKind].(string)
	if hn, _ := agents.Lookup(kind); !hn.CSIu || hn.Marks.Input == "" {
		return "", fmt.Errorf("nothing is typed into a pane of %s: its harness file does not say that it reads keys as CSI u, and by what mark its input is known", kind)
	}
	if err := h.followSetting(ctx); err != nil {
		return "", err
	}
	pane, _ := handle["pane"].(string)
	raw, err := h.call(ctx, "pane.process_info", map[string]any{"pane_id": pane})
	if err != nil {
		return "", err
	}
	var got struct {
		Info struct {
			Shell int `json:"shell_pid"`
			Front int `json:"foreground_process_group_id"`
		} `json:"process_info"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		return "", err
	}
	if err := h.recordedShell(handle, got.Info.Shell); err != nil || got.Info.Front <= 0 || got.Info.Front == got.Info.Shell {
		return "", errProgramGone
	}
	if shell, err := peer.Comm(got.Info.Shell); err != nil || !typeShells[shell] {
		return "", fmt.Errorf("nothing is typed into a pane whose shell is not bash, zsh, dash or sh: another may run a line on a key yardr sends")
	}
	return fmt.Sprintf("%d.%d", got.Info.Shell, got.Info.Front), nil
}

// Type types the keys of t into the pane of handle, one thing at a time, and
// checks before each: the program has read all that came before, it is the one
// the window named, and where the pane asks something it is what the window
// showed. The first check that fails drops the rest. hold keeps the yard's own
// typing off the session; it is called before the first thing typed at the
// harness's input.
func (h *Herdr) Type(ctx context.Context, handle map[string]any, t store.Typing, hold func() error) (err error) {
	sends, err := typedSends(t)
	if err != nil {
		return err
	}
	dev, _ := runner.UintOf(handle["shell_tty"])
	tty, err := openTTY(dev)
	if err != nil {
		return err
	}
	defer tty.close()
	pane, _ := handle["pane"].(string)
	kind, _ := handle[harnessKind].(string)
	defer dropPane(ctx, pane)
	// A shell takes the front before it leaves line mode for its prompt, so either
	// look at the terminal can find line mode where the program has already
	// ended. That is what Type says then, not that the program does not read.
	defer func() {
		if errors.Is(err, errLineMode) {
			now, perr := h.Program(ctx, handle)
			if errors.Is(perr, errProgramGone) || perr == nil && now != t.Program {
				err = errProgramGone
			}
		}
	}()
	for held := false; len(sends) > 0; {
		if err := tty.readUp(ctx); err != nil {
			return err
		}
		if now, err := h.Program(ctx, handle); err != nil {
			return err
		} else if now != t.Program {
			return errProgramGone
		}
		own, err := h.typePlace(ctx, pane, kind, t.Rows)
		if err != nil {
			return err
		}
		if own && !held {
			// The hold is a write to disk, so the checks are made again after it.
			if err := hold(); err != nil {
				return err
			}
			held = true
			continue
		}
		// What was typed before can be on its way still at the first look: herdr
		// writes it a moment after it answers, and Linux counts it some
		// microseconds after that. If it has come since, the screen was read too
		// early as well.
		if n, err := tty.unread(); err != nil {
			return err
		} else if n > 0 {
			continue
		}
		if err := h.sendTyped(ctx, pane, sends[0]); err != nil {
			return err
		}
		sends = sends[1:]
	}
	return nil
}

// typedSend is one thing on its way to herdr: bytes as they are, or a key herdr
// has a name for and sends in its usual form.
type typedSend struct{ bytes, key string }

func (h *Herdr) sendTyped(ctx context.Context, pane string, s typedSend) error {
	method, params := "pane.send_text", map[string]any{"pane_id": pane, "text": s.bytes}
	if s.key != "" {
		// herdr looks at the program in front as it queues the key.
		method, params = "agent.send_keys", map[string]any{"target": pane, "keys": []string{s.key}}
	}
	_, err := h.call(ctx, method, params)
	var said *herdrError
	switch {
	case errors.As(err, &said) && s.key != "":
		return errProgramGone
	case err != nil:
		// herdr's words may hold what it was sent.
		return errors.New("herdr did not take what was typed")
	}
	return nil
}

// typedSends is what t types, in the form it is sent in, or why none of it is.
func typedSends(t store.Typing) ([]typedSend, error) {
	switch {
	case !t.Unlocked:
		return nil, errors.New("typing into a pane asks for the system's unlock when it is turned on, and the call does not say that it was given")
	case len(t.Keys) == 0 || len(t.Keys) > maxTypedKeys:
		return nil, fmt.Errorf("one call types 1 to %d things", maxTypedKeys)
	}
	var sends []typedSend
	size := 0
	for _, k := range t.Keys {
		size += len(k.Text)
		switch {
		case (k.Text == "") == (k.Key == ""):
			return nil, errors.New("each thing typed is either text or one key")
		case size > maxTypedText:
			return nil, fmt.Errorf("one call types at most %d bytes of text", maxTypedText)
		case strings.ContainsFunc(k.Text, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }):
			return nil, errLineBreak
		}
		s := typedSend{bytes: k.Text}
		if k.Key != "" {
			var ok bool
			if s, ok = keySend(k.Key); !ok {
				return nil, errors.New("the yard knows no such key")
			}
		}
		sends = append(sends, s)
	}
	return sends, nil
}

var (
	// csiuKeys are the keys that always go as CSI u, by the code they have there.
	csiuKeys = map[string]rune{"enter": 13, "tab": 9, "esc": 27}
	// rawKeys are the keys herdr has no name for, as the bytes a terminal sends.
	rawKeys = map[string]string{"home": "\x1b[H", "end": "\x1b[F", "insert": "\x1b[2~", "delete": "\x1b[3~", "pageup": "\x1b[5~", "pagedown": "\x1b[6~"}
	// herdrKeys are the keys herdr sends by name, none with Ctrl or Alt.
	herdrKeys = regexp.MustCompile(`^(backspace|up|down|left|right|shift\+tab|f([1-9]|1[0-2]))$`)
)

// keySend is how the key name goes: a name of rawKeys or herdrKeys, one of
// csiuKeys with or without shift, alt and ctrl before it ("shift+enter"), or a
// letter, digit or sign of ASCII, "space" or "backspace" with ctrl or alt
// ("ctrl+c"). A letter is named in lower case.
func keySend(name string) (typedSend, bool) {
	if raw := rawKeys[name]; raw != "" {
		return typedSend{bytes: raw}, true
	}
	if herdrKeys.MatchString(name) {
		return typedSend{key: name}, true
	}
	mods, base := 0, name
	for _, m := range []struct {
		name string
		bit  int
	}{{"ctrl+", 4}, {"alt+", 2}, {"shift+", 1}} {
		if rest, ok := strings.CutPrefix(base, m.name); ok {
			mods, base = mods|m.bit, rest
		}
	}
	code, always := csiuKeys[base]
	switch {
	case always:
	case mods < 2:
		return typedSend{}, false // text, or no key
	case base == "space":
		code = ' '
	case base == "backspace":
		code = 127
	case len(base) == 1 && base[0] > ' ' && base[0] < 127 && !unicode.IsUpper(rune(base[0])):
		code = rune(base[0])
	default:
		return typedSend{}, false
	}
	if mods == 0 {
		return typedSend{bytes: fmt.Sprintf("\x1b[%du", code)}, true
	}
	return typedSend{bytes: fmt.Sprintf("\x1b[%d;%du", code, mods+1)}, true
}

// typePlace reads the screen of pane and says whether a key lands at the
// harness's own input. The rows of what the pane asks, there or anywhere else,
// must be those of shown (store.Typing.Rows).
func (h *Herdr) typePlace(ctx context.Context, pane, kind string, shown []string) (own bool, err error) {
	raw, err := h.call(ctx, "pane.read", map[string]any{"pane_id": pane, "source": "visible", "format": "ansi", "strip_ansi": false})
	if err != nil {
		return false, err
	}
	var got struct {
		Read struct {
			Text string `json:"text"`
		} `json:"read"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		return false, err
	}
	q := questionOf(got.Read.Text, kind)
	for i := q.from; i < q.to; i++ {
		if i != q.cursor && (i >= len(shown) || shown[i] != RowMark(q.rows[i])) {
			return false, errAsksNew
		}
	}
	return q.own, nil
}

// answerRow is a row of a list of answers, with the cursor on it or not.
var answerRow = regexp.MustCompile(`^\s*[❯›]?\s*\d+\.\s`)

// question is what a screen asks: the rows from the rule above the first answer
// to the last answer, those of the frame that ends the screen (questionFrame),
// the whole screen where it has neither, and the row the cursor is on, -1 for
// none. own says that the harness's own input is there, and from and to are then
// those of a question right above it, if there is one.
type question struct {
	rows             []string
	from, to, cursor int
	own              bool
}

func questionOf(screen, kind string) question {
	text := strings.ReplaceAll(ansi.Strip(screen), "\r", "")
	q := question{rows: strings.Split(text, "\n")}
	q.to = len(q.rows)
	q.cursor, _ = inputLine(q.rows, kind)
	_, found, clean := inputBody(text, kind)
	dialog, _ := inputDialog(text, kind)
	// An answer with the cursor on it and a rule under the list reads as an
	// input too. Copilot indents its cursor in a question, and a message it took:
	// its own input alone has the mark in the first column.
	indented := q.cursor >= 0 && !strings.HasPrefix(q.rows[q.cursor], strings.TrimSpace(q.rows[q.cursor]))
	if found && clean && !indented && dialog == "" && loginLine(text, kind) == "" && (q.cursor < 0 || !answerRow.MatchString(q.rows[q.cursor])) {
		q.own = true
		q.from, q.to = questionAbove(q.rows, q.cursor)
		return q
	}
	last := len(q.rows) - 1
	for last >= 0 && !answerRow.MatchString(q.rows[last]) {
		last--
	}
	// Numbered rows above or in the frame may be a list the agent wrote.
	if from, to, cursor, ok := questionFrame(q.rows); ok && last < to {
		q.from, q.to, q.cursor = from, to, cursor
		return q
	}
	// A list with a rule between it and the cursor is not what is asked.
	if last < 0 || q.cursor < 0 || q.cursor > last && slices.ContainsFunc(q.rows[last:q.cursor], questionRule) {
		return q
	}
	// What stands under the last answer is the harness's hint, which moves with
	// the cursor and is no part of what was asked.
	q.to = last + 1
	first := min(last, q.cursor)
	for i := first; i >= 0 && !questionRule(q.rows[i]); i-- {
		if strings.HasPrefix(strings.TrimLeft(q.rows[i], " \u00a0❯›"), "1.") {
			first = i
			break
		}
	}
	for q.from = first; q.from > 0 && !questionRule(q.rows[q.from]); q.from-- {
	}
	return q
}

// questionFrame is the rows of the frame that ends a screen, as Copilot draws its
// questions: from its top to above the hint in its last row, which changes with
// what is typed, and the row the cursor is on, -1 for none. The frame is two
// rules or a box, from the first column on: what an agent put into it stands
// indented. ok is false where anything stands under the last frame, which is
// then no question but a box further up, such as the one Copilot starts with.
func questionFrame(rows []string) (from, to, cursor int, ok bool) {
	bottom := len(rows) - 1
	for bottom > 0 && strings.TrimSpace(rows[bottom]) == "" {
		bottom--
	}
	var box paneMarks
	from = bottom - 1
	switch {
	case questionRule(rows[bottom]):
		for from >= 0 && !questionRule(rows[from]) {
			from--
		}
		ok = from >= 0
	case strings.HasPrefix(rows[bottom], "╰"):
		box.edge = "│"
		for from >= 0 && strings.HasPrefix(rows[from], box.edge) {
			from--
		}
		ok = from >= 0 && strings.HasPrefix(rows[from], "╭")
	}
	if !ok {
		return 0, 0, -1, false
	}
	to = bottom
	last := bottom - 1
	for last > from && box.unboxed(rows[last]) == "" {
		last--
	}
	// The last of the answers is no hint: a hint has a blank row above it.
	if last > from && box.unboxed(rows[last-1]) == "" {
		to = last
	}
	// The cursor's row is not compared, so a row with the mark further in, as a
	// command can have it, is not taken for it.
	cursor = -1
	for i := from + 1; i < to; i++ {
		if strings.IndexAny(box.unboxed(rows[i]), "❯›") == 0 {
			cursor = i
		}
	}
	return from, to, cursor, true
}

// questionAbove is the rows of a question that stands over the box of the input
// on row input, none where nothing does. Claude Code draws one so while a message
// waits in its queue: the box has the keys still, and the question takes them a
// moment later, so a key let in there could answer what the person has not seen.
// Its rows are all those from the first rule down to the box, whether its answers
// have numbers or not: a list can stand in what it asks about, and a rule between
// its answers. Copilot draws one so while an answer of the person's own words is
// typed, and where its input is a rail the rail's top is between the two.
func questionAbove(rows []string, input int) (from, to int) {
	to = input - 1
	rail := to > 0 && strings.HasPrefix(rows[to], "╻▄")
	if rail {
		to--
	}
	if to < 0 || !questionRule(rows[to]) {
		return 0, 0
	}
	for !questionRule(rows[from]) {
		from++
	}
	if from == to {
		// With only one rule visible, the question's top may have scrolled away.
		// The queued-question hint distinguishes that case from the input border,
		// and over a rail the rule is the question's own.
		if rail || strings.Contains(rows[input], "Press up to edit queued messages") {
			return 0, to
		}
		return 0, 0
	}
	return from, to
}

// questionRule reports whether row is the rule a harness draws over a question
// or a picker, from the first column on. A dashed rule around a diff is inside the question,
// and what an agent put into it stands indented there: above either are rows
// that say what is asked.
func questionRule(row string) bool {
	row = strings.TrimRight(row, " ")
	return len(row) > 10*len("─") && (strings.Trim(row, "─") == "" || strings.Trim(row, "▔") == "")
}

// RowMark is a row of a screen as the window and the yard compare it: the first
// 16 bytes, in hex, of the SHA-256 of the row without the cursor's mark and the
// white space around it, "" for one with nothing else. testdata/type/rows.json
// has rows with their marks, for a client to hold its own to.
func RowMark(row string) string {
	row = strings.TrimRightFunc(strings.TrimLeftFunc(row, func(r rune) bool { return unicode.IsSpace(r) || r == '❯' || r == '›' }), unicode.IsSpace)
	if row == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(row))
	return fmt.Sprintf("%x", sum[:16])
}

var _ store.Typist = (*Herdr)(nil)
