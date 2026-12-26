package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yardr.dev/yardr/internal/compute"
	"yardr.dev/yardr/internal/config"
	"yardr.dev/yardr/internal/rpc"
	"yardr.dev/yardr/internal/store"
)

// noHome puts the process's HOME apart from the yard homes.
func TestCompute(t *testing.T) {
	home := noHome(t)
	t.Run("order", func(t *testing.T) {
		yard := shortDir(t, "yc")
		st, own, ctx := reviewYardOwned(t, yard)
		if _, err := st.SetGroup(ctx, "builders", store.GroupEdit{Set: map[string]any{"compute": "review"}}, "me"); err != nil {
			t.Fatal(err)
		}
		b, err := st.CreateBead(ctx, store.NewBead{Title: "check", Depot: "yard", Stage: "new", Priority: 0}, "me")
		if err != nil {
			t.Fatal(err)
		}
		s, err := st.Claim(ctx, b.ID, "builders", "new", "yard")
		if err != nil {
			t.Fatal(err)
		}
		ln, err := net.Listen("unix", config.At(yard).Socket())
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: rpc.Handler(own, nil), ConnContext: rpc.ConnContext}
		go srv.Serve(ln)
		t.Cleanup(func() { srv.Close() })
		stub(t, &connect, func(context.Context, *config.Config) (store.API, error) {
			t.Fatal("compute tried to start the server")
			return nil, nil
		})
		check := func(class string, urgent bool, flags ...string) {
			t.Helper()
			a := &app{env: testEnv(t, yard, "YARDR_SESSION="+s.ID)}
			args := append([]string{"compute"}, flags...)
			if out, code := executeOut(a, append(args, "--", "true")...); code != 0 {
				t.Fatalf("exit %d: %s", code, out)
			}
			data, err := os.ReadFile(filepath.Join(home, ".yardr", "compute", "log"))
			if err != nil {
				t.Fatal(err)
			}
			lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
			var got compute.Request
			if err := json.Unmarshal(lines[len(lines)-1], &got); err != nil || got.Session != s.ID || got.Class != class || got.Urgent != urgent {
				t.Fatalf("want %s urgent=%t, got %+v (%v)", class, urgent, got, err)
			}
		}
		check("review", true)
		check("build", true, "--class", "build")
		priority := 1
		if _, err := st.UpdateBead(ctx, b.ID, store.BeadPatch{Priority: &priority}, store.Expect{}, "me"); err != nil {
			t.Fatal(err)
		}
		check("review", false)
		if err := srv.Close(); err != nil {
			t.Fatal(err)
		}
		check("build", false)
		check("landing", false, "--class", "landing")
	})
	yardA, yardB := t.TempDir(), t.TempDir()
	caller := func(yard string) *app {
		return &app{env: testEnv(t, yard, "YARDR_ACTOR=ada", "YARDR_SESSION=one")}
	}
	run := func(yard string, want int, args ...string) (string, string) {
		t.Helper()
		a := caller(yard)
		var err bytes.Buffer
		a.stderr = &err
		out, code := executeOut(a, append([]string{"compute"}, args...)...)
		if code != want {
			t.Fatalf("compute %v: exit %d, want %d: %s %s", args, code, want, out, err.String())
		}
		return out, err.String()
	}
	t.Run("standby", func(t *testing.T) {
		for _, sub := range []string{"standby", "drain"} {
			out, diag := run(yardA, 1, sub, "--reason", "private-canary")
			if strings.Contains(out+diag, "canary") || computePool().Standby() {
				t.Fatal("invalid standby reason exposed or accepted")
			}
		}
		run(yardA, 1, "drain", "--timeout=-1s")
		run(yardA, 1, "resume", "--if-reason=")
		for _, jsonOutput := range []bool{false, true} {
			resume := func(want string, flags ...string) {
				t.Helper()
				args := append([]string{"resume"}, flags...)
				if jsonOutput {
					args = append(args, "--json")
					want = `"` + want + `"`
				}
				if got, _ := run(yardA, 0, args...); strings.TrimSpace(got) != want {
					t.Fatalf("compute %v: got %q, want %q", args, got, want)
				}
			}
			run(yardB, 0, "standby", "--reason", "busy")
			resume("unchanged", "--if-reason", "maintenance")
			if s, err := computePool().Status(t.Context()); err != nil || s.Standby == nil || s.Standby.Reason != "busy" {
				t.Fatal(s, err)
			}
			resume("resumed")
			resume("unchanged")
			run(yardB, 0, "standby", "--reason", "maintenance")
			resume("resumed", "--if-reason", "maintenance")
			if computePool().Standby() {
				t.Fatal("maintenance not cleared")
			}
			resume("unchanged", "--if-reason", "maintenance")
		}

		out, _ := run(yardA, 0, "standby")
		if !strings.Contains(out, "standby (manual, since ") {
			t.Fatal(out)
		}
		run(yardA, 0, "standby", "--reason", "battery")
		out, _ = run(yardB, 0, "list")
		if !strings.Contains(out, "standby (battery, since ") {
			t.Fatal(out)
		}
		out, _ = run(yardB, 0, "status", "--json")
		var l compute.List
		if err := json.Unmarshal([]byte(out), &l); err != nil || l.Standby == nil || l.Standby.Reason != "battery" || l.Effective < 1 {
			t.Fatal(out, err)
		}
		run(yardB, 0, "--", "true")
		p := computePool().ForYard(yardB)
		_, release, err := p.TakeAll(t.Context(), "gate")
		if err != nil {
			t.Fatal(err)
		}
		_, diag := run(yardA, 1, "drain", "--timeout=100ms")
		if !strings.Contains(diag, "timed out") || !p.Standby() {
			t.Fatal(diag)
		}
		if s, err := p.Status(t.Context()); err != nil || s.Held != 1 {
			t.Fatal("drain dropped a live holder", s, err)
		}
		if err := release(); err != nil {
			t.Fatal(err)
		}
		run(yardA, 0, "drain", "--timeout=10s")
		run(yardB, 0, "resume")
		run(yardA, 0, "resume")
		if p.Standby() {
			t.Fatal("standby after resume")
		}
	})
	t.Run("drain", func(t *testing.T) {
		yard := shortDir(t, "yd")
		st, own, ctx := reviewYardOwned(t, yard)
		claim := func(stage, group string) string {
			t.Helper()
			b, err := st.CreateBead(ctx, store.NewBead{Title: stage, Depot: "yard", Stage: stage}, "me")
			if err != nil {
				t.Fatal(err)
			}
			s, err := st.Claim(ctx, b.ID, group, stage, "yard")
			if err != nil {
				t.Fatal(err)
			}
			return s.ID
		}
		claim("approved", "approved") // A manual claim is no work on this host.
		id := claim("new", "builders")
		ln, err := net.Listen("unix", config.At(yard).Socket())
		if err != nil {
			t.Fatal(err)
		}
		seen := make(chan struct{}, 1)
		handler := rpc.Handler(own, nil)
		srv := &http.Server{ConnContext: rpc.ConnContext, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handler.ServeHTTP(w, r)
			select {
			case seen <- struct{}{}:
			default:
			}
		})}
		go srv.Serve(ln)
		defer srv.Close()
		release, err := computePool().ForYard(yard).BeginIntake()
		if err != nil || release == nil {
			t.Fatalf("quiet intake: %v", err)
		}
		if _, diag := run(yard, 1, "drain", "--timeout=100ms"); !strings.Contains(diag, "timed out") {
			t.Fatal("drain missed quiet work before its ticket", diag)
		}
		select {
		case <-seen:
			t.Fatal("read sessions before pending intake settled")
		default:
		}
		release()
		if _, diag := run(yard, 1, "drain", "--timeout=100ms"); !strings.Contains(diag, "timed out") {
			t.Fatal("drain ignored a starting session", diag)
		}
		if err := st.MarkRunning(ctx, id, map[string]any{"agent": "a"}); err != nil {
			t.Fatal(err)
		}
		if _, diag := run(yard, 1, "drain", "--timeout=100ms"); !strings.Contains(diag, "timed out") {
			t.Fatal("drain ignored a running session", diag)
		}
		select {
		case <-seen:
		default:
		}
		a := caller(yard)
		done := make(chan int, 1)
		go func() {
			_, code := executeOut(a, "compute", "drain", "--timeout=15s")
			done <- code
		}()
		select {
		case <-seen:
		case code := <-done:
			t.Fatalf("drain ended before reading sessions: %d", code)
		case <-time.After(10 * time.Second):
			t.Fatal("drain never checked the socket")
		}
		if err := st.EndSession(ctx, id, "died", "finished"); err != nil {
			t.Fatal(err)
		}
		if code := <-done; code != 0 || !computePool().Standby() {
			t.Fatalf("drain after last session exited %d", code)
		}
		run(yard, 0, "resume")
	})
	for _, args := range [][]string{{"tickets", "0"}, {"tickets", "no"}, {"--weight", "0", "--", "true"}, {"--class", "fast", "--", "true"}, {"--"}} {
		run(yardA, 1, args...)
	}
	run(yardA, 0, "tickets", "4")
	if out, _ := run(yardB, 0, "tickets"); !strings.Contains(out, "tickets: 4 (set)") {
		t.Fatal(out)
	}
	run(yardB, 0, "tickets", "1")
	if out, err := run(yardA, 37, "--", "sh", "-c", `test -n "$YARDR_COMPUTE_HELD" || exit 1
printf '%s' "$1"
exit 37`, "sh", "--json"); out != "--json" || err != "" {
		t.Fatal(out, err)
	}
	t.Run("queue", func(t *testing.T) {
		// Hold a real ticket until the list has seen both callers. A pipe
		// gives each child a way to announce its state without polling.
		start := func(yard string, args ...string) *bufio.Reader {
			t.Helper()
			a := caller(yard)
			in, send, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			out, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			a.stdin, a.stdout, a.stderr = in, w, w
			done := make(chan int, 1)
			go func() {
				done <- execute(a, append([]string{"compute"}, args...))
				w.Close()
			}()
			t.Cleanup(func() {
				send.Close()
				if code := <-done; code != 0 {
					t.Errorf("exit %d", code)
				}
				in.Close()
				out.Close()
			})
			if err := out.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
			return bufio.NewReader(out)
		}
		first := start(yardA, "--weight", "2", "--class", "landing", "--why", "the gate", "--", "sh", "-c", "echo ready; read answer || :")
		if got, err := first.ReadString('\n'); err != nil || got != "ready\n" {
			t.Fatal(got, err)
		}
		second := start(yardB, "--class", "review", "--", "echo", "ran")
		// Release a waiter even if a check below fails.
		t.Cleanup(func() { run(yardA, 0, "tickets", "off") })
		if got, err := second.ReadString('\n'); err != nil || !strings.Contains(got, "wait started") {
			t.Fatal(got, err)
		}
		text, _ := run(yardB, 0, "list")
		for _, want := range []string{"tickets: 1", "held", "landing", "weight 1", "the gate", "1st", "review", "echo ran"} {
			if !strings.Contains(text, want) {
				t.Fatalf("missing %s: %s", want, text)
			}
		}
		out, _ := run(yardA, 0, "list", "--json")
		var l compute.List
		if err := json.Unmarshal([]byte(out), &l); err != nil || l.Tickets != 1 || l.Effective != 1 || len(l.Held) != 1 || len(l.Waiting) != 1 {
			t.Fatal(out, err)
		}
		h, q := l.Held[0], l.Waiting[0]
		if h.Class != "landing" || h.Urgent || h.Weight != 1 || h.Command != "the gate" || h.Granted == 0 || h.Granted > l.At || h.Session != "one" || q.Class != "review" || q.Command != "echo ran" || q.Granted != 0 || q.Asked == 0 {
			t.Fatal(out)
		}
	})
	run(yardB, 0, "tickets", "off")
	if out, err := run(yardA, 37, "--", "sh", "-c", `printf '%s' "$1"; exit 37`, "sh", "--json"); out != "--json" || !strings.Contains(err, "tickets off") {
		t.Fatal(out, err)
	}
	run(yardA, 0, "tickets", "auto")
	if err := os.WriteFile(filepath.Join(home, ".yardr", "compute", "tickets"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := run(yardA, 0, "tickets"); !strings.Contains(out, "default") || err != compute.InvalidCount+"\n" {
		t.Fatal(out, err)
	}
}
