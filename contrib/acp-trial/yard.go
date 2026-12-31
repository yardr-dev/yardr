package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// yard is the scratch yard, reached with its own yardr as the crew member.
type yard struct {
	yardr string
	crew  string
	env   []string
}

// Mail is one mail to the crew member, or in an exchange one from it.
type Mail struct {
	Seq  int    `json:"seq"`
	From string `json:"from"`
	Text string `json:"text"`
	Read bool   `json:"read"` // by whom it was sent to; an exchange alone says it
}

// keptEnv is all that a child inherits: this program may be run from a session
// of a live yard, whose YARDR_*, HERDR_* and CLAUDE* lead back to it.
var keptEnv = []string{"USER", "LANG", "SHELL", "TMPDIR", "TERM", "__CF_USER_TEXT_ENCODING"}

// childEnv is the environment of the agent and of every yardr this runs.
// yardr's directory leads PATH, so the agent's own `yardr` is the scratch
// yard's too.
func childEnv(yardr, yardHome, crew, home string, extra []string) []string {
	return append(personEnv(yardr, yardHome, crew, home), append([]string{"YARDR_CREW=" + crew}, extra...)...)
}

// personEnv is that environment for a command of actor's own, who is no crew
// member. No agent is ever started with a person's.
func personEnv(yardr, yardHome, actor, home string) []string {
	env := []string{
		"HOME=" + home,
		"PATH=" + filepath.Dir(yardr) + ":/usr/bin:/bin:/usr/sbin:/sbin",
		"YARDR_HOME=" + yardHome, "YARDR_ACTOR=" + actor,
	}
	for _, name := range keptEnv {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

// oneCommand is as long as a yardr command may take: one that hangs would
// hold up all that comes after it.
const oneCommand = 30 * time.Second

func (y yard) run(ctx context.Context, stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, oneCommand)
	defer cancel()
	cmd := exec.CommandContext(ctx, y.yardr, args...)
	cmd.Env, cmd.Stdin = y.env, strings.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("yardr %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// entry is one line of the crew member's inbox: mail, or an event of another
// kind.
type entry struct {
	Mail
	Kind string
}

// inbox is what the crew member has not marked handled, oldest first.
func (y yard) inbox(ctx context.Context) ([]entry, error) {
	out, err := y.run(ctx, "", "inbox", "--crew", y.crew, "--json")
	if err != nil {
		return nil, err
	}
	var in struct {
		Events []struct {
			Seq   int    `json:"seq"`
			Kind  string `json:"kind"`
			Actor string `json:"actor"`
			Data  struct {
				Text string `json:"text"`
			} `json:"data"`
		} `json:"events"`
	}
	if err := json.Unmarshal([]byte(out), &in); err != nil {
		return nil, fmt.Errorf("read the inbox: %w", err)
	}
	var entries []entry
	for _, e := range in.Events {
		entries = append(entries, entry{Mail{Seq: e.Seq, From: e.Actor, Text: e.Data.Text}, e.Kind})
	}
	return entries, nil
}

// unread is the crew member's mail after seq, oldest first.
func (y yard) unread(ctx context.Context, seq int) ([]Mail, error) {
	entries, err := y.inbox(ctx)
	if err != nil {
		return nil, err
	}
	var mails []Mail
	for _, e := range entries {
		if e.Kind == "mail" && e.Seq > seq {
			mails = append(mails, e.Mail)
		}
	}
	return mails, nil
}

// exchange is the mail after seq between whom y speaks as and other, oldest
// first.
func (y yard) exchange(ctx context.Context, other string, seq int) ([]Mail, error) {
	out, err := y.run(ctx, "", "mail", "--with", other, "--after", strconv.Itoa(seq), "--json")
	if err != nil {
		return nil, err
	}
	var mails []Mail
	if err := json.Unmarshal([]byte(out), &mails); err != nil {
		return nil, fmt.Errorf("read the mail with %s: %w", other, err)
	}
	return mails, nil
}

// ack marks the inbox handled through seq.
func (y yard) ack(ctx context.Context, seq int) error {
	_, err := y.run(ctx, "", "inbox", "--crew", y.crew, "--ack", strconv.Itoa(seq))
	return err
}

// answers says whether the yard's server runs. Every other command starts one
// when none does, and that server would keep this program's short PATH for
// all who use the yard, so this is asked first.
func (y yard) answers(ctx context.Context) bool {
	out, err := y.run(ctx, "", "server", "status", "--json")
	var status struct {
		Running bool `json:"running"`
	}
	return err == nil && json.Unmarshal([]byte(out), &status) == nil && status.Running
}

var errNoMember = errors.New("no such crew member")

// member is what the yard says of the crew member.
type member struct {
	Serves  string // the users it takes mail from, "" for all
	Stopped bool   // nothing starts it, and it does not run
	Unread  int
}

func (y yard) member(ctx context.Context) (member, error) {
	out, err := y.run(ctx, "", "crew", "show", y.crew, "--json")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 3 { // yardr's status for not found
		return member{}, errNoMember
	} else if err != nil {
		return member{}, err
	}
	var show struct {
		Crew struct {
			Config  map[string]any `json:"config"`
			Enabled bool           `json:"enabled"`
			State   string         `json:"state"`
		} `json:"crew"`
		Inbox int `json:"inbox"`
	}
	if err := json.Unmarshal([]byte(out), &show); err != nil {
		return member{}, fmt.Errorf("read the crew member: %w", err)
	}
	serves, _ := show.Crew.Config["for"].(string)
	return member{Serves: serves, Stopped: !show.Crew.Enabled && show.Crew.State == "stopped", Unread: show.Inbox}, nil
}

// reply answers m, which marks it handled.
func (y yard) reply(ctx context.Context, m Mail, text string) error {
	_, err := y.run(ctx, text, "reply", strconv.Itoa(m.Seq), "-")
	return err
}

// mail writes to a user without being asked.
func (y yard) mail(ctx context.Context, to, text string) error {
	_, err := y.run(ctx, text, "mail", to, "-")
	return err
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails (crypto/rand)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
