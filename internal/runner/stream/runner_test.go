package stream

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"

	"yardr.dev/yardr/internal/dispatch"
	"yardr.dev/yardr/internal/mcp"
	"yardr.dev/yardr/internal/rpc"
	"yardr.dev/yardr/internal/runner/herdr"
	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/internal/storetest"
)

// crewYard is a yard whose crew member ida runs over the stream, with a
// stand-in for Claude Code, which works in work.
type crewYard struct {
	*store.Store
	r          *Runner
	home, work string
	tools      string
	sock       string
	gone       func() // ends what serves the socket
	bead       string
}

func newCrewYard(t *testing.T, config map[string]any) *crewYard {
	t.Helper()
	home, err := os.MkdirTemp("", "ys") // a socket's path is bounded
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	y := &crewYard{home: home, work: t.TempDir(), sock: filepath.Join(home, "yard.sock")}
	y.Store = storetest.Open(t, filepath.Join(y.home, "yard.db"))
	t.Cleanup(storetest.HoldDaemon(t, y.home))
	y.serve(t)

	ctx := context.Background()
	_, err = y.AddUser(ctx, "jo", "jo")
	must(t, err)
	must(t, y.SetSetting(ctx, store.OperatorSetting, "jo", "jo"))
	b, err := y.CreateBead(ctx, store.NewBead{Title: "the shed"}, "jo")
	must(t, err)
	y.bead = b.ID

	tools := t.TempDir()
	y.tools = tools
	must(t, os.WriteFile(filepath.Join(tools, "claude"), []byte("#!/bin/sh\nexec '"+self()+"' standin '"+y.work+"' \"$@\"\n"), 0o700))
	must(t, os.WriteFile(filepath.Join(tools, "env"), []byte("PATH="+tools+":"+os.Getenv("PATH")+"\n"), 0o600))
	y.put(t, "ida", config)
	y.put(t, "bo", nil)
	y.r = &Runner{Home: y.home, Bin: self(), Store: y.Store,
		Herdr: &herdr.Herdr{Bin: "/nowhere/herdr", YardHome: y.home, YardBin: "yardr", WorktreeRoot: t.TempDir(), Store: y.Store}}
	t.Cleanup(func() {
		dirs, _ := filepath.Glob(filepath.Join(y.home, "stream", "*"))
		for _, dir := range dirs {
			left, err := holders(context.Background(), dir[:strings.LastIndexByte(dir, '.')+1])
			if err != nil {
				t.Error(err)
			}
			for d, p := range left {
				if err := stop(context.Background(), d, p); err != nil {
					t.Error(err)
				}
			}
		}
	})
	return y
}

// put adds the member name, who works where ida does.
func (y *crewYard) put(t *testing.T, name string, config map[string]any) {
	t.Helper()
	def := store.CrewMember{Name: name, Runner: store.StreamRunner, Dir: y.work,
		Config: map[string]any{"kind": "claude", "env_file": filepath.Join(y.tools, "env")}}
	for k, v := range config {
		def.Config[k] = v
	}
	_, err := y.PutCrew(context.Background(), def, "jo")
	must(t, err)
}

// serve answers the yard's commands, until y.gone.
func (y *crewYard) serve(t *testing.T) {
	t.Helper()
	ln, err := net.Listen("unix", y.sock)
	must(t, err)
	srv := &http.Server{Handler: rpc.Handler(y.Store, nil), ConnContext: rpc.ConnContext}
	go func() { _ = srv.Serve(ln) }()
	y.gone = func() { _ = srv.Close() }
	t.Cleanup(y.gone)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (y *crewYard) ida(t *testing.T) store.CrewMember { return y.member(t, "ida") }

func (y *crewYard) member(t *testing.T, name string) store.CrewMember {
	t.Helper()
	m, err := y.GetCrew(context.Background(), name)
	must(t, err)
	return *m
}

// start starts ida's session as the daemon does.
func (y *crewYard) start(t *testing.T) map[string]any {
	t.Helper()
	handle, err := y.r.StartCrew(context.Background(), y.ida(t), "")
	must(t, err)
	must(t, y.CrewStartedFor(context.Background(), "ida", "", handle))
	return handle
}

// daemon is a new daemon on the yard. until has it pass until ok.
func (y *crewYard) daemon(t *testing.T) (until func(what string, ok func(store.CrewMember) bool)) {
	d := &dispatch.Dispatcher{Store: y.Store, Runners: map[string]dispatch.Runner{store.StreamRunner: y.r}}
	return func(what string, ok func(store.CrewMember) bool) {
		t.Helper()
		eventually(t, what, func() bool {
			must(t, d.Reconcile(context.Background()))
			return ok(y.ida(t))
		})
	}
}

func (y *crewYard) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(y.work, name))
	return string(b)
}

// yardCall is a command of the agent's that names the operator as who runs it:
// it changes a setting and writes a note, and leaves in out what came of both.
func yardCall(sock, bead, out string) {
	ctx, c := context.Background(), rpc.NewClient(sock)
	said := "changed"
	if err := c.SetSetting(ctx, store.YardDescriptionSetting, "mine now", "jo"); err != nil {
		said = err.Error()
	}
	if err := c.AddNote(ctx, bead, "by "+filepath.Base(out), "jo"); err != nil {
		said += "\nnote: " + err.Error()
	}
	_ = writeWhole(out, said)
}

// mcpCalls has the yard's MCP server, which Claude Code starts for the person
// who configured it, approve a change of a setting and write a note. args are
// the socket, the bead and the ask.
func mcpCalls(dir string, args []string) {
	ctx, said := context.Background(), ""
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "standin", Version: "1"}, &sdkmcp.ClientOptions{
		ElicitationHandler: func(context.Context, *sdkmcp.ElicitRequest) (*sdkmcp.ElicitResult, error) {
			return &sdkmcp.ElicitResult{Action: "accept", Content: map[string]any{"number": args[2]}}, nil
		}})
	cs, err := client.Connect(ctx, &sdkmcp.CommandTransport{Command: exec.Command(self(), "yard-mcp", args[0])}, nil)
	if err != nil {
		_ = writeWhole(filepath.Join(dir, "mcp"), err.Error())
		return
	}
	defer cs.Close()
	seq, _ := strconv.Atoi(args[2])
	for tool, in := range map[string]map[string]any{
		mcp.ToolAnswer:  {"work": args[1], "question": seq, "approve": true},
		mcp.ToolAddNote: {"work": args[1], "note": "by mcp"},
	} {
		res, err := cs.CallTool(ctx, &sdkmcp.CallToolParams{Name: tool, Arguments: in})
		if err != nil {
			said += tool + ": " + err.Error() + "\n"
			continue
		}
		for _, c := range res.Content {
			if text, ok := c.(*sdkmcp.TextContent); ok {
				said += tool + ": " + text.Text + "\n"
			}
		}
	}
	_ = writeWhole(filepath.Join(dir, "mcp"), said)
}

// What the agent starts is held to what the member may do, whoever it says it
// is, from the first command of the first turn on.
func TestTheAgentsCommandsAreTheMembers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y := newCrewYard(t, nil)
	call := func(name string) string {
		return "'" + self() + "' yard '" + y.sock + "' " + y.bead + " '" + filepath.Join(y.work, name) + "'"
	}
	// The child says nothing of the member in its environment. The other has
	// lost its parent and the shell that started it when it asks.
	must(t, os.WriteFile(filepath.Join(y.work, "first"), []byte("tool env -u YARDR_CREW -u YARDR_ACTOR "+call("child")+
		"; (sleep 1; "+call("orphan")+") >/dev/null 2>&1 &"), 0o600))
	handle := y.start(t)
	for _, name := range []string{"child", "orphan"} {
		eventually(t, "the answer to "+name, func() bool { return y.read(name) != "" })
		if said := y.read(name); !strings.Contains(said, "only the operator (jo) may") || strings.Contains(said, "note:") {
			t.Errorf("%s: %s, want the setting refused and the note taken", name, said)
		}
	}

	seq, err := y.AddAsk(ctx, y.bead, store.Ask{Question: "Set it?", To: "jo", Context: []string{"for the yard's page"},
		Run: &store.AskRun{Argv: []string{"settings set yard_description mine"}}}, "ida")
	must(t, err)
	must(t, y.r.Nudge(ctx, handle, "mcp "+y.sock+" "+y.bead+" "+strconv.FormatUint(seq, 10)))
	eventually(t, "the MCP server's answers", func() bool { return y.read("mcp") != "" })
	if said := y.read("mcp"); !strings.Contains(said, "approving a command is the operator's (jo)") {
		t.Errorf("the MCP server: %s, want the approval refused", said)
	}

	settings, err := y.Settings(ctx)
	must(t, err)
	if got := settings[store.YardDescriptionSetting]; got != "" {
		t.Errorf("the setting was changed to %q", got)
	}
	notes, err := y.Notes(ctx, y.bead)
	must(t, err)
	by := map[string]string{}
	for _, n := range notes {
		by[n.Text] = n.Author
	}
	for _, name := range []string{"child", "orphan", "mcp"} {
		if by["by "+name] != "ida" {
			t.Errorf("the note of %s is by %q, want ida (%v)", name, by["by "+name], by)
		}
	}
}

// Nothing of yardr's own says what the member may do or which servers it has.
func TestClaudeCodesArguments(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		config map[string]any
		want   []string // beside the holder's own
	}{
		"bare":     {nil, nil},
		"args":     {map[string]any{"args": "--permission-mode auto --strict-mcp-config", "model": "opus"}, []string{"--permission-mode", "auto", "--strict-mcp-config", "--model", "opus"}},
		"no trust": {map[string]any{"trust": false}, []string{"--setting-sources", "user"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			y := newCrewYard(t, c.config)
			handle := y.start(t)
			eventually(t, "Claude Code's arguments", func() bool { return y.read("args") != "" })
			got := strings.Split(y.read("args"), "\n")
			want := slices.Concat(c.want, flags, []string{"--session-id", handle[store.HandleAgentSession].(string)})
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("arguments\n%q, want\n%q", got, want)
			}
		})
	}
}

type recorder func(map[string]any) error

func (r recorder) CrewStartingFor(_ context.Context, _, _ string, handle map[string]any) error {
	return r(handle)
}

// Claude Code runs only once the store has the holder.
func TestTheStoreHasTheHolderFirst(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y := newCrewYard(t, nil)
	var holder Process
	y.r.Store = recorder(func(handle map[string]any) error {
		d, p := holderOf(handle)
		holder = p
		s := waitStatus(t, d, "the holder", func(s Status) bool { return s.Holder == p })
		if s.State != StateStarting || s.Claude.PID != 0 {
			t.Errorf("status %+v before the holder is recorded, want it waiting", s)
		}
		commands, err := os.ReadDir(d.commands())
		if err != nil {
			t.Errorf("read commands before the holder is recorded: %v", err)
		} else if len(commands) != 0 {
			t.Errorf("commands before the holder is recorded: %v", commands)
		}
		return errors.New("disk full")
	})
	handle, err := y.r.StartCrew(ctx, y.ida(t), "")
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("a start the store does not take = %v", err)
	}
	if holder.PID == 0 || holder.Alive() || y.read("args") != "" {
		t.Errorf("the holder %+v runs, or Claude Code was started (%q)", holder, y.read("args"))
	}
	must(t, y.r.Stop(ctx, handle)) // as the daemon does with what a failed start returns
}

// A start ends a holder of the member's that no record names, and leaves the
// one of a member whose name begins alike.
func TestAStartEndsALostHolder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y := newCrewYard(t, nil)
	other := y.ida(t)
	other.Name = "ida.b"
	y.r.Store = recorder(func(map[string]any) error { return nil })
	beside, err := y.r.StartCrew(ctx, other, "")
	must(t, err)
	lost, err := y.r.StartCrew(ctx, y.ida(t), "")
	must(t, err)
	// The agent can write the status, and nothing is to go by it.
	d, _ := holderOf(lost)
	waitStatus(t, d, "the first turn", func(s Status) bool { return s.State == StateIdle })
	must(t, d.writeStatus(Status{Holder: Process{PID: os.Getpid()}, State: StateEnded}))
	now, err := y.r.StartCrew(ctx, y.ida(t), "")
	must(t, err)
	for what, c := range map[string]struct {
		handle map[string]any
		want   bool
	}{"the lost": {lost, false}, "the new": {now, true}, "the other member's": {beside, true}} {
		if alive, err := y.r.Alive(ctx, c.handle); err != nil || alive != c.want {
			t.Errorf("%s holder runs: %v, %v, want %v", what, alive, err, c.want)
		}
	}
	dirs, err := filepath.Glob(filepath.Join(y.home, "stream", "ida.*"))
	must(t, err)
	want := []string{beside[handleDir].(string), now[handleDir].(string)}
	slices.Sort(want)
	if !slices.Equal(dirs, want) {
		t.Errorf("directories %q, want %q", dirs, want)
	}
	must(t, y.r.Stop(ctx, now))
	must(t, y.r.Stop(ctx, beside))
	if status, err := y.r.Status(ctx, now); err != nil || status != "" {
		t.Errorf("status %q, %v after the stop, want none", status, err)
	}
}

// The daemon starts the member, has it take its mail, finds the session again
// where it was replaced in the middle of a mail's turn, and marks a failed
// login, which answers nobody.
func TestTheDaemonKeepsAMemberOverTheStream(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y := newCrewYard(t, nil)
	until := y.daemon(t)
	idle := func(m store.CrewMember) bool { return m.Live() && m.Status == "idle" }
	until("the first turn ended", idle)
	if got := y.read("messages"); !strings.Contains(got, "yardr prime") {
		t.Errorf("the first message was %q, want it to point at the prime", got)
	}
	was := y.ida(t).Handle
	if !Answered(was) {
		t.Error("a first turn that ended well is no answer")
	}
	seq := y.mail(t, "jo", "slow")
	until("the mail's turn", func(store.CrewMember) bool { return y.read("left") != "" })
	background := left(t, y.work)
	until("the turn seen", func(m store.CrewMember) bool { return m.Status == "working" })
	until = y.daemon(t) // a new one, which knows the store alone
	until("the turn seen again", func(m store.CrewMember) bool { return m.Status == "working" })
	must(t, os.WriteFile(filepath.Join(y.work, "go"), nil, 0o600))
	until("the turn ended", func(m store.CrewMember) bool { return idle(m) && len(y.answers(t)) > 0 })
	y.wantAnswers(t, reply(seq, "done"))
	if now := y.ida(t).Handle; now["shell_pid"] != was["shell_pid"] && now[handleDir] != was[handleDir] {
		t.Errorf("handle %v, want the session of %v", now, was)
	}

	failed := y.mail(t, "jo", "fail")
	until("the failed login marked", func(m store.CrewMember) bool { return m.LoginScreen })
	if tail, err := y.r.Tail(ctx, was, 20); err != nil || tail != "Not logged in" {
		t.Errorf("tail %q, %v", tail, err)
	}
	if Answered(was) {
		t.Error("a session whose last turn failed has answered")
	}
	y.wantAnswers(t, reply(seq, "done"))
	if left := y.unread(t, "ida"); left.Total != 1 || left.Last != failed {
		t.Errorf("%d unread through %d, want the mail %d whose turn failed", left.Total, left.Last, failed)
	}

	// As a handoff does. The next session is a new one, and nothing is left of this.
	must(t, y.RequestRestartFor(ctx, "ida", "", "handoff", "", "ida"))
	until("the next session", func(m store.CrewMember) bool {
		return m.Live() && m.Handle[handleDir] != was[handleDir] && m.Status == "idle"
	})
	_, holder := holderOf(was)
	gone(t, holder.PID, background)
}

// Each person with an env of their own with the member is answered in a session
// of their own, and a conversation that was cut off is taken up again by itself.
func TestTheDaemonKeepsAMembersConversations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y := newCrewYard(t, nil)
	_, err := y.AddUser(ctx, "sam", "jo")
	must(t, err)
	env := filepath.Join(y.tools, "env")
	y.put(t, "ida", map[string]any{"env_for_jo": env, "env_for_sam": env})
	until := y.daemon(t)
	idle := func(m store.CrewMember) bool {
		return !slices.ContainsFunc([]string{"", "jo", "sam"}, func(u string) bool { s := m.Session(u); return !s.Live() || s.Status != "idle" })
	}
	until("three sessions", idle)
	was := y.ida(t)
	_, holder := holderOf(was.Session("sam").Handle)
	must(t, syscall.Kill(holder.PID, syscall.SIGKILL))
	// A session gone this young is a failed start, and the daemon waits 30
	// seconds after one; with a restart asked for it starts the next at once.
	must(t, y.RequestRestartFor(ctx, "ida", "sam", "cut off", "", "jo"))
	until("sam's session again", func(m store.CrewMember) bool {
		d, p := holderOf(m.Session("sam").Handle)
		return idle(m) && d != "" && p != holder
	})
	now := y.ida(t)
	for _, u := range []string{"", "jo"} {
		if now.Session(u).Handle["shell_pid"] != was.Session(u).Handle["shell_pid"] {
			t.Errorf("%q: the session is another after sam's was cut off", u)
		}
	}
	if a, b := now.Session("sam").Handle[store.HandleAgentSession], was.Session("sam").Handle[store.HandleAgentSession]; a != b {
		t.Errorf("sam's session goes on as %v, want %v taken up", a, b)
	}
	sent := map[string]uint64{"jo": y.mail(t, "jo", "talk one"), "sam": y.mail(t, "sam", "talk two")}
	until("both answered", func(m store.CrewMember) bool {
		for user, seq := range sent {
			letters, _, err := y.Conversation(ctx, user, "ida", 0, 0, 0)
			must(t, err)
			if !slices.ContainsFunc(letters, func(l store.Letter) bool { return l.From == "ida" && l.Answered == seq }) {
				return false
			}
		}
		return idle(m)
	})
	for user, other := range map[string]string{"jo": "talk two", "sam": "talk one"} {
		d, _ := holderOf(y.ida(t).Session(user).Handle)
		log, err := os.ReadFile(d.logFile())
		must(t, err)
		if strings.Contains(string(log), other) || !strings.Contains(string(log), "talk ") {
			t.Errorf("the log of %s's session:\n%s", user, log)
		}
	}
}

// What the runner does not run is refused before anything is started, in words
// that hold until the definition is changed.
func TestStreamRunnerRefuses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y := newCrewYard(t, nil)
	codex := y.ida(t)
	codex.Config = map[string]any{"kind": "codex"}
	for want, start := range map[string]func() (map[string]any, error){
		"runs crew members only": func() (map[string]any, error) { return y.r.Start(ctx, dispatch.Job{}) },
		`the kind claude only`:   func() (map[string]any, error) { return y.r.StartCrew(ctx, codex, "") },
	} {
		if handle, err := start(); err == nil || !strings.Contains(err.Error(), want) || !dispatch.IsBlocked(err) || handle != nil {
			t.Errorf("%v, %v, want it blocked: %s", handle, err, want)
		}
	}
}

// The member's sessions run side by side: one that starts, or starts again, ends
// no other, and each has its own inbox, log and live text.
func TestAMembersSessionsAreApart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y := newCrewYard(t, nil)
	_, err := y.AddUser(ctx, "sam", "jo")
	must(t, err)
	env := filepath.Join(y.tools, "env")
	y.put(t, "ida", map[string]any{"env_for_jo": env, "env_for_sam": env})
	dirs := map[string]Dir{}
	holder := map[string]Process{}
	for _, user := range []string{"", "jo", "sam", "sam"} {
		handle, err := y.r.StartCrew(ctx, y.ida(t), user)
		must(t, err)
		must(t, y.CrewStartedFor(ctx, "ida", user, handle))
		if old, again := holder[user]; again && old.Alive() {
			t.Errorf("%q: the session before still runs", user)
		}
		dirs[user], holder[user] = holderOf(handle)
	}
	for user, p := range holder {
		if !p.Alive() {
			t.Errorf("%q: another session's start ended it", user)
		}
		name := map[string]string{"": "ida", "jo": "ida@jo", "sam": "ida@sam"}[user]
		if got, want := dirs[user].liveFile(), filepath.Join(y.home, "live", name+".json"); got != want {
			t.Errorf("%q: the live text is %s, want %s", user, got, want)
		}
	}
}

// Who started the daemon is not who the member is.
func TestBaseEnv(t *testing.T) {
	t.Parallel()
	got := baseEnv([]string{"USER=ada", "LOGNAME=ada", "PATH=/bin", "YARDR_SESSION=x", "YARDR_WEB_ADDR=y", "HERDR_PANE_ID=p", "CLAUDECODE=1",
		"CLAUDE_CODE_SHELL=/gone/zsh", "CLAUDE_CONFIG_DIR=/c", "HERDR_SOCKET_PATH=/s"})
	if want := []string{"USER=ada", "LOGNAME=ada", "PATH=/bin", "CLAUDE_CONFIG_DIR=/c", "HERDR_SOCKET_PATH=/s"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
