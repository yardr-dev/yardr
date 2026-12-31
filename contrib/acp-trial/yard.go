package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// yard is the scratch yard, reached with its own yardr as the crew member.
type yard struct {
	yardr string
	crew  string
	env   []string
}

// Mail is one mail to the crew member.
type Mail struct {
	Seq  int
	From string
	Text string
}

// keptEnv is all that a child inherits: this program may be run from a session
// of a live yard, whose YARDR_*, HERDR_* and CLAUDE* lead back to it.
var keptEnv = []string{"USER", "LANG", "SHELL", "TMPDIR", "TERM", "__CF_USER_TEXT_ENCODING"}

// childEnv is the environment of the agent and of every yardr this runs.
// yardr's directory leads PATH, so the agent's own `yardr` is the scratch
// yard's too.
func childEnv(yardr, yardHome, crew, home string, extra []string) []string {
	env := []string{
		"HOME=" + home,
		"PATH=" + filepath.Dir(yardr) + ":/usr/bin:/bin:/usr/sbin:/sbin",
		"YARDR_HOME=" + yardHome, "YARDR_ACTOR=" + crew, "YARDR_CREW=" + crew,
	}
	for _, name := range keptEnv {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return append(env, extra...)
}

func (y yard) run(ctx context.Context, stdin string, args ...string) (string, error) {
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

// unread is the crew member's mail after seq, oldest first.
func (y yard) unread(ctx context.Context, seq int) ([]Mail, error) {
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
	var mails []Mail
	for _, e := range in.Events {
		if e.Kind == "mail" && e.Seq > seq {
			mails = append(mails, Mail{Seq: e.Seq, From: e.Actor, Text: e.Data.Text})
		}
	}
	return mails, nil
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
