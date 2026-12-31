package rpc

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/peer"
	"yardr.dev/yardr/internal/store"
)

// strayEnv has this test binary run as the caller a stray test asks the store
// about: "stay" keeps the terminal it was started in, "setsid" leaves it.
// strayOwnerEnv is the pid of the test, which it does not outlive.
const (
	strayEnv      = "RPC_TEST_STRAY"
	strayOwnerEnv = "RPC_TEST_STRAY_OWNER"
)

// stray is that caller. It is the test binary and not a sleep, since macOS
// shows nobody the environment of its own programs.
func stray(mode string) {
	if mode == "setsid" {
		if _, err := syscall.Setsid(); err != nil {
			fmt.Println("setsid:", err)
			os.Exit(1)
		}
	}
	fmt.Printf("caller=%d.\n", os.Getpid())
	// The test kills it; one killed before its cleanup leaves none behind.
	owner, err := strconv.Atoi(os.Getenv(strayOwnerEnv))
	for err == nil && syscall.Kill(owner, 0) == nil {
		time.Sleep(200 * time.Millisecond)
	}
	os.Exit(0)
}

// terminal starts a shell in a terminal of its own, under a leader as macOS's
// login is above a pane's shell, and has it start a stray caller with env
// from a subshell that ends at once, so the caller is init's child. It
// answers the pids of the shell and of the caller.
func terminal(t *testing.T, mode string, env ...string) (shell, caller int) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pane := `echo "shell=$$."; ( "$STRAY_BIN" & ); read _`
	lead := "sh -c " + shellQuote(pane) + "; :"
	args := []string{"-q", "/dev/null", "sh", "-c", lead}
	if runtime.GOOS == "linux" {
		args = []string{"-qec", lead, "/dev/null"}
	}
	cmd := exec.Command("script", args...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "SHELL=/bin/sh", "STRAY_BIN=" + self, strayEnv + "=" + mode, strayOwnerEnv + "=" + strconv.Itoa(os.Getpid())}, env...)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if caller > 0 {
			_ = syscall.Kill(caller, syscall.SIGKILL)
		}
		if shell > 0 {
			_ = syscall.Kill(shell, syscall.SIGKILL)
		}
		in.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	said := regexp.MustCompile(`(shell|caller)=(\d+)\.`)
	for r := bufio.NewScanner(out); (shell == 0 || caller == 0) && r.Scan(); {
		for _, m := range said.FindAllStringSubmatch(r.Text(), -1) {
			pid, _ := strconv.Atoi(m[2])
			if m[1] == "shell" {
				shell = pid
			} else {
				caller = pid
			}
		}
	}
	if shell == 0 || caller == 0 {
		t.Fatalf("the terminal ended before it named its shell (%d) and caller (%d)", shell, caller)
	}
	if slices.Contains(peer.Lineage(caller), shell) {
		t.Fatalf("the caller %d still leads to its shell %d: it is no stray", caller, shell)
	}
	return shell, caller
}

// A process whose parents lead to no pane is still the pane's by its
// terminal, or by what its environment names: it is refused the operator's
// calls, and what it writes in the operator's name is that member's or that
// agent's and held to its limits. One that neither ties to the yard is a
// person's, and its writes stand in the name it gives.
func testStrayCallers(t *testing.T) {
	if !peer.HaveStat() {
		t.Skip("this OS does not describe a process")
	}
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "yard.db"), agents.Catalogue())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close(ctx) })
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	handleOf := func(shell int, pane string) map[string]any {
		t.Helper()
		ps, err := peer.Describe(shell)
		must(err)
		if ps.TTY == 0 {
			t.Fatalf("the pane's shell %d has no terminal", shell)
		}
		return map[string]any{"pane": pane, "shell_pid": shell, "shell_start": ps.Start, "shell_tty": ps.TTY, store.HandleHerdrSession: "yard"}
	}
	session := func(group, runner string, handle map[string]any) string {
		t.Helper()
		g := store.Group{Name: group, Runner: runner, Limit: 1}
		if runner == "exec" {
			g.Config = map[string]any{"cmd": "true"}
		}
		must(st.PutGroup(ctx, g, "jo"))
		b, err := st.CreateBead(ctx, store.NewBead{Title: group}, "jo")
		must(err)
		sess, err := st.Claim(ctx, b.ID, group, "new", "yard")
		must(err)
		must(st.MarkRunning(ctx, sess.ID, handle))
		return sess.ID
	}

	crewShell, inCrewPane := terminal(t, "stay")
	beadShell, inBeadPane := terminal(t, "stay")
	unscopedShell, _ := terminal(t, "stay")
	_, elsewhere := terminal(t, "stay")
	_, err = st.PutCrew(ctx, store.CrewMember{Name: "ada", Runner: "herdr", Config: map[string]any{"kind": "claude"}}, "jo")
	must(err)
	must(st.CrewStartedFor(ctx, "ada", "", handleOf(crewShell, "w1:p1")))
	unscopedHandle := handleOf(unscopedShell, "w3:p1")
	delete(unscopedHandle, store.HandleHerdrSession)
	if _, err = st.PutCrew(ctx, store.CrewMember{Name: "grace", Runner: "herdr", Config: map[string]any{"kind": "claude"}}, "jo"); err != nil {
		t.Fatal(err)
	}
	must(st.CrewStartedFor(ctx, "grace", "", unscopedHandle))
	beadHandle := handleOf(beadShell, "w2:p1")
	beadHandle["agent"] = "builder-new"
	bead := session("builders", "herdr", beadHandle)
	script := session("scripts", "exec", map[string]any{"pid": 1 << 30, "start": 1})
	byHand := session("people", "manual", map[string]any{"manual": true})

	must(st.SetSetting(ctx, store.OperatorSetting, "jo", "jo"))
	asked, err := st.CreateBead(ctx, store.NewBead{Title: "asked"}, "jo")
	must(err)
	st.SetCrewReader(func(store.CrewMember, []store.Source, string) (string, []store.CrewLogin) { return "", nil })
	lastActor := func(kind string) string {
		t.Helper()
		evs, err := st.EventsOfKind(ctx, kind, 1)
		must(err)
		if len(evs) != 1 {
			t.Fatalf("%d %s events, want the latest", len(evs), kind)
		}
		return evs[0].Actor
	}
	efforts := []string{"low", "high"}
	// writes are what only the operator may do, each made as jo, and the
	// author the yard has on record for the one that went through.
	writes := []struct {
		name string
		make func(c context.Context) (author string, err error)
	}{
		{"SetSetting", func(c context.Context) (string, error) {
			if err := st.SetSetting(c, store.NameSetting, "yard", "jo"); err != nil {
				return "", err
			}
			return lastActor("setting_changed"), nil
		}},
		{"PutCrewSettings", func(c context.Context) (string, error) {
			slices.Reverse(efforts)
			set := map[string]any{"effort": efforts[0]}
			plan, err := st.PutCrewSettings(ctx, "ada", set, nil, "", nil, "jo", true)
			must(err)
			if _, err := st.PutCrewSettings(c, "ada", set, nil, "", plan, "jo", true); err != nil {
				return "", err
			}
			return lastActor("crew_defined"), nil
		}},
		{"AnswerAsk", func(c context.Context) (string, error) {
			seq, err := st.AddAsk(ctx, asked.ID, store.Ask{Question: "Go on?", To: "jo", Context: []string{"It waits."}}, "jo")
			must(err)
			if err := st.AnswerAsk(c, asked.ID, seq, 0, "yes", "jo", true, nil, 0); err != nil {
				return "", err
			}
			notes, err := st.Notes(ctx, asked.ID)
			must(err)
			return notes[len(notes)-1].Author, nil
		}},
	}

	left := func(env ...string) int {
		_, caller := terminal(t, "setsid", env...)
		return caller
	}
	for _, tc := range []struct {
		name string
		pid  int
		want store.CallerKind
		// author is who a write made as jo is recorded under.
		author string
	}{
		{"in a crew pane's terminal", inCrewPane, store.CallerCrew, "ada"},
		{"in a bead pane's terminal", inBeadPane, store.CallerBead, "builder-new"},
		{"in a terminal that is no pane's", elsewhere, store.CallerPerson, "jo"},
		{"with no terminal and no name of the yard's", left(), store.CallerPerson, "jo"},
		{"left a crew pane", left("HERDR_PANE_ID=w1:p1", "HERDR_SESSION=yard"), store.CallerCrew, "ada"},
		{"left a bead's pane", left("HERDR_PANE_ID=w2:p1", "HERDR_SESSION=yard"), store.CallerBead, "builder-new"},
		{"left a pane of that id in another herdr session", left("HERDR_PANE_ID=w1:p1", "HERDR_SESSION=mine"), store.CallerPerson, "jo"},
		{"left a pane of that id in the default herdr session", left("HERDR_PANE_ID=w1:p1"), store.CallerPerson, "jo"},
		{"left a pane whose herdr session is unknown", left("HERDR_PANE_ID=w3:p1", "HERDR_SESSION=yard"), store.CallerPerson, "jo"},
		{"left a crew pane that is gone", left("HERDR_PANE_ID=w9:p9", "HERDR_SESSION=yard", "YARDR_CREW=ada"), store.CallerCrew, "ada"},
		{"names a crew member the yard has not", left("YARDR_CREW=hal"), store.CallerPerson, "jo"},
		{"left a bead's pane that is gone", left("YARDR_SESSION=" + bead), store.CallerBead, "builder-new"},
		{"left an exec session's command", left("YARDR_SESSION=" + script), store.CallerScript, "jo"},
		{"names a person's own session", left("YARDR_SESSION=" + byHand), store.CallerPerson, "jo"},
		// What carryGeneral leaves an approved card's command.
		{"an approved card's run", left("YARDR_GENERAL_CARD=1"), store.CallerPerson, "jo"},
		// What daemonEnv leaves a daemon started from a crew member's pane.
		{"a daemon started from a crew pane", left("HERDR_SESSION=yard", "HERDR_SOCKET_PATH=/s"), store.CallerPerson, "jo"},
	} {
		c := store.WithCaller(ctx, tc.pid)
		if kind, err := st.CallerOf(c); err != nil || kind != tc.want {
			t.Errorf("%s: the caller is %v, %v; want %v", tc.name, kind, err, tc.want)
		}
		served := tc.want == store.CallerPerson || tc.want == store.CallerScript
		if err := allowed(c, st, "InterruptSession"); (err == nil) != served {
			t.Errorf("%s: an operator's call answers %v, want it served: %v", tc.name, err, served)
		}
		if author, err := st.PaneAuthor(c, "jo"); err != nil || author != tc.author {
			t.Errorf("%s: writes as %q, %v; want %q", tc.name, author, err, tc.author)
		}
		for _, w := range writes {
			author, err := w.make(c)
			if served && (err != nil || author != "jo") {
				t.Errorf("%s: %s as jo is recorded under %q, %v; want jo", tc.name, w.name, author, err)
			}
			if !served && (err == nil || !strings.Contains(err.Error(), "this is "+tc.author)) {
				t.Errorf("%s: %s as jo answers %v; want it refused to %s", tc.name, w.name, err, tc.author)
			}
		}
	}
}
