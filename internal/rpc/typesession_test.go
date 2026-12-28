package rpc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/internal/yardkey"
)

// typedInto is a Typist that keeps what it was given and answers err.
type typedInto struct {
	mu   sync.Mutex
	keys []store.TypedKey
	err  error
	// nothing has Program say that nothing may be typed into the pane.
	nothing atomic.Bool
}

func (f *typedInto) Program(context.Context, map[string]any) (string, error) {
	if f.nothing.Load() {
		return "", errors.New("nothing is typed into this pane")
	}
	return "71.72", nil
}

func (f *typedInto) Type(_ context.Context, _ map[string]any, t store.Typing, _ bool, _ func() error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, t.Keys...)
	return f.err
}

func (f *typedInto) typed() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := len(f.keys)
	f.keys = nil
	return n
}

const typeAda = `{"session":"yardmaster","typing":{"kind":"sentence","unlocked":true,"program":"71.72","keys":[{"text":"hunter2"}]}}`

// Typing is taken on the socket from the operator and in a sealed call: down
// the link, and at the listener from the yard's own machine. A call that is not
// sealed is refused wherever it comes from, a hosted yard's too, in words that
// name both ways and say that the token was sent. A member's device is told
// that there is no such call.
func TestTypeSessionIsTakenSealedAlone(t *testing.T) {
	y, _, _ := screenYard(t, time.Hour)
	ctx := context.Background()
	into := &typedInto{}
	y.st.SetTypist(into)
	if err := y.st.SetSetting(ctx, store.RouterAddrSetting, "192.0.2.15", "jo"); err != nil {
		t.Fatal(err)
	}
	tokens := map[string]string{}
	for _, user := range []string{"jo", "sam"} {
		dev, err := y.st.AddDevice(ctx, user, "desk", "jo")
		if err != nil {
			t.Fatal(err)
		}
		tokens[user] = dev.Token
	}
	https := http.Header{"X-Forwarded-Proto": {"https"}}
	const crossed, seen = "may have crossed a network in the clear", "The edge saw the device's token with it"
	for _, hosted := range []string{"", "true"} {
		if err := y.st.SetSetting(ctx, store.HostedSetting, hosted, "jo"); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			name, from, token string
			header            http.Header
		}{
			{"the yard's own machine", "127.0.0.1:40000", crossed, nil},
			{"a proxy there that says https", "127.0.0.1:40000", crossed, https},
			{"the router over https", "192.0.2.15:40000", crossed, https},
			{"another machine", "203.0.113.9:40000", crossed, nil},
			{"the link", linkRemoteAddr, seen, nil},
		} {
			yard := fromAddress(y.u.Handler(), c.from, c.header)
			got := ask(yard, http.MethodPost, "/user/call/TypeSession", tokens["jo"], strings.NewReader(typeAda)).Body.String()
			for _, want := range []string{"typing into a session's pane is taken in a sealed call alone", "pairing the device with the QR makes it one", "or type on the yard's machine.", c.token} {
				if !strings.Contains(got, want) {
					t.Errorf("hosted %q, plain from %s: answered %q, want %q in it", hosted, c.name, got, want)
				}
			}
			none, _ := json.Marshal(noSuchMethod("TypeSession"))
			if got := strings.TrimSpace(ask(yard, http.MethodPost, "/user/call/TypeSession", tokens["sam"], strings.NewReader(typeAda)).Body.String()); got != string(none) {
				t.Errorf("hosted %q, a member from %s: answered %q, want %s", hosted, c.name, got, none)
			}
		}
	}
	if n := into.typed(); n != 0 {
		t.Errorf("refused calls typed %d things", n)
	}

	d, plain := newE2EDevice(t, y, "jo", "laptop"), bindFor("", false)
	member := newE2EDevice(t, y, "sam", "phone")
	for name, yard := range map[string]http.Handler{
		"the link":                      y.u.Handler(),
		"the yard's own machine":        fromAddress(y.u.Handler(), "127.0.0.1:40000", nil),
		"the router over https":         fromAddress(y.u.Handler(), "192.0.2.15:40000", https),
		"a proxy there that says https": fromAddress(y.u.Handler(), "127.0.0.1:40000", https),
	} {
		at, his := *d, *member
		at.handler, his.handler = yard, yard
		if _, _, _, _, body := at.call(t, http.MethodPost, "/user/call/TypeSession", nil, []byte(typeAda), plain, plain); strings.TrimSpace(string(body)) != `{"result":{}}` || into.typed() != 1 {
			t.Errorf("sealed from %s: answered %s, want it typed", name, body)
		}
		if _, _, _, _, body := his.call(t, http.MethodPost, "/user/call/TypeSession", nil, []byte(typeAda), plain, plain); !strings.Contains(string(body), "no such method") || into.typed() != 0 {
			t.Errorf("a member's sealed call from %s: answered %s, want no such method", name, body)
		}
	}
	at := *d
	at.handler = fromAddress(y.u.Handler(), "203.0.113.9:40000", nil)
	if _, _, _, _, body := at.call(t, http.MethodPost, "/user/call/TypeSession", nil, []byte(typeAda), plain, plain); !strings.Contains(string(body), "over https only") || strings.Contains(string(body), "token") {
		t.Errorf("sealed from another machine in plain HTTP: answered %s, want the refusal of any call there", body)
	}

	// A sealed call that somebody plays back is no second key.
	head, _ := json.Marshal(e2eRequestHead{Method: http.MethodPost, Path: "/user/call/TypeSession"})
	id, err := yardkey.NewCallID()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := d.session.SealWhole(id, plain, joinE2EHead(head, []byte(typeAda)))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{http.StatusOK, http.StatusBadRequest} {
		if w := d.post(t, sealed, base64.RawURLEncoding.EncodeToString(id), nil); w.Code != want || into.typed() != 1-i {
			t.Errorf("the sealed call, time %d: answered %d, want %d and %d typed", i+1, w.Code, want, 1-i)
		}
	}

	sock := socket(t)
	serve(t, sock, Handler(y.st, nil).ServeHTTP)
	if got := string(post(t, overSocket(sock), "TypeSession", typeAda)); strings.TrimSpace(got) != `{"result":{}}` || into.typed() != 1 {
		t.Errorf("the operator on the socket: answered %s, want it typed", got)
	}
}

// What was typed is in no answer, event or line of the log, whatever becomes of
// the call: typed, stopped by a check, failed, or no call the yard can read.
func TestTypedWordsAreKeptNowhere(t *testing.T) {
	y, _, _ := screenYard(t, time.Hour)
	into := &typedInto{}
	y.st.SetTypist(into)
	var mu sync.Mutex
	var log bytes.Buffer
	lines := slog.New(slog.NewTextHandler(lockedWriter{&mu, &log}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	sock := socket(t)
	serve(t, sock, Handler(y.st, lines).ServeHTTP)
	y.u.log = lines
	d, plain := newE2EDevice(t, y, "jo", "laptop"), bindFor("", false)
	desk, err := y.st.AddDevice(context.Background(), "jo", "desk", "jo")
	if err != nil {
		t.Fatal(err)
	}
	const word = "hunter2"
	for _, err := range []error{nil, &store.SessionTyped{Refused: "not_reading", Says: "it reads nothing"}, errors.New("herdr did not take what was typed")} {
		into.err = err
		for _, body := range []string{
			typeAda,
			strings.Replace(typeAda, `"sentence"`, `"unknown"`, 1),
			strings.Replace(typeAda, `"yardmaster"`, `"nobody"`, 1),
			strings.Replace(typeAda, `[{"text":"hunter2"}]`, `"hunter2"`, 1),
			strings.Replace(typeAda, `"unlocked":true`, `"unlocked":"hunter2"`, 1),
			strings.Replace(typeAda, `"kind"`, `"hunter2":1,"kind"`, 1),
			strings.Replace(typeAda, `"typing"`, `"hunter2"`, 1),
			`{"session":"yardmaster","typing":"hunter2"}`,
			`["yardmaster",{"keys":"hunter2"}]`,
			`["yardmaster","hunter2","hunter2"]`,
			`{"session":"yardmaster","typing":{"keys":[{"text":hunter2}]}}`,
			`hunter2`,
		} {
			answers := map[string]string{
				"the socket":   string(post(t, overSocket(sock), "TypeSession", body)),
				"a plain call": ask(y.u.Handler(), http.MethodPost, "/user/call/TypeSession", desk.Token, strings.NewReader(body)).Body.String(),
			}
			_, _, _, _, sealed := d.call(t, http.MethodPost, "/user/call/TypeSession", nil, []byte(body), plain, plain)
			answers["a sealed call"] = string(sealed)
			for from, answer := range answers {
				if strings.Contains(answer, word) {
					t.Errorf("%s with %s is answered %s", from, body, answer)
				}
			}
		}
	}
	events, err := y.st.Events(context.Background(), "", 0)
	if err != nil {
		t.Fatal(err)
	}
	told, _ := json.Marshal(events)
	if !strings.Contains(string(told), `"pane_send"`) || !strings.Contains(string(told), `"pane_refused"`) || strings.Contains(string(told), word) {
		t.Errorf("the events are %s, want pane_send, pane_refused and nothing typed", told)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Contains(log.String(), word) {
		t.Errorf("the log says what was typed: %s", &log)
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	to *bytes.Buffer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.to.Write(p)
}
