package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/internal/testload"
)

// putLive puts the live text of the crew member name in place as its program
// does, by a rename, last touched age ago.
func putLive(t *testing.T, y *pairYard, name, body string, age time.Duration) {
	t.Helper()
	path := livePath(t, y, name)
	at := time.Now().Add(-age)
	err := os.WriteFile(path+".new", []byte(body), 0o600)
	if err == nil {
		err = os.Chtimes(path+".new", at, at)
	}
	if err == nil {
		err = os.Rename(path+".new", path)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func livePath(t *testing.T, y *pairYard, name string) string {
	t.Helper()
	dir := filepath.Join(y.st.HomeDir(), "live")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, name+".json")
}

var (
	liveBeat = regexp.MustCompile(`^\{"at":\d+\}$`)
	liveAt   = regexp.MustCompile(`"at":[1-9]\d*`)
)

// nextLive is the next line that is no beat, its time but 0 written N, and ""
// at the end of the stream.
func nextLive(t *testing.T, lines screenLines) string {
	t.Helper()
	late := time.After(testload.Scale(10 * time.Second))
	for {
		select {
		case line := <-lines:
			if !liveBeat.MatchString(line) {
				return liveAt.ReplaceAllString(line, `"at":N`)
			}
		case <-late:
			t.Fatal("the stream neither sent the line nor ended")
		}
	}
}

var waysToFollow = map[string]func(*testing.T, *pairYard, string, string, string) screenLines{"plain": openPlainStream, "sealed": openSealedStream}

// A client has the whole text first, then what was added to it, and the whole
// again where it is another message; one that joins late has the whole of it
// first; and the file's end is the stream's.
func TestLiveTextGrows(t *testing.T) {
	t.Parallel()
	for way, open := range waysToFollow {
		t.Run(way, func(t *testing.T) {
			t.Parallel()
			y, _, _ := screenYard(t, time.Hour)
			steps := []struct{ file, line string }{
				{`{"state":"writing","answers":4711,"text":"The three beads"}`, `{"at":0,"state":"writing","answers":4711,"text":"The three beads"}`},
				{`{"state":"writing","answers":4711,"text":"The three beads that\n\twait"}`, `{"at":N,"more":" that\n\twait"}`},
				{`{"state":"working","tool":"Ba\u001bsh","answers":4711,"text":"The three beads that\n\twait"}`, `{"at":N,"state":"working","tool":"Bash"}`},
				{`{"state":"asking","answers":4711,"text":"The three beads that\n\twait"}`, `{"at":N,"state":"asking"}`},
				{`{"state":"asking","ask":52,"answers":4711,"text":"The three beads that\n\twait"}`, `{"at":N,"state":"asking","ask":52}`},
				{`{"state":"writing","answers":4711,"text":""}`, `{"at":N,"state":"writing","answers":4711,"text":""}`},
				{`{"state":"writing","answers":4711,"text":"One\u001b[2J is\u0007 left\u009b"}`, `{"at":N,"more":"One[2J is left"}`},
				{`{"state":"writing","answers":4712,"text":"One[2J is left"}`, `{"at":N,"answers":4712,"text":"One[2J is left"}`},
				{`{"state":"ready","text":"Hello"}`, `{"at":N,"state":"ready","text":"Hello"}`},
				{`{"state":"asking","ask":53,"text":"Hello"}`, `{"at":N,"state":"asking","ask":53}`},
			}
			var lines screenLines
			for i, step := range steps {
				putLive(t, y, "yardmaster", step.file, 0)
				if i == 0 {
					lines = open(t, y, "jo", "phone", "text=yardmaster")
				}
				if got := nextLive(t, lines); got != step.line {
					t.Fatalf("after %s came %s, want %s", step.file, got, step.line)
				}
			}
			late := open(t, y, "jo", "laptop", "text=yardmaster")
			if got := nextLive(t, late); got != `{"at":0,"state":"asking","ask":53,"text":"Hello"}` {
				t.Errorf("a late client's first line = %s, want the whole", got)
			}
			if err := os.Remove(livePath(t, y, "yardmaster")); err != nil {
				t.Fatal(err)
			}
			for _, l := range []screenLines{lines, late} {
				if got := nextLive(t, l); got != `{"ended":"the crew member's session ended"}` {
					t.Errorf("the last line = %s", got)
				}
				if line, open := <-l; open {
					t.Errorf("after the end came %q", line)
				}
			}
		})
	}
}

// A device removed while it follows has its stream closed without a word: by
// the next beat of a text that stands still, before the next line of one that
// grows.
func TestLiveTextEndsWithItsCaller(t *testing.T) {
	t.Parallel()
	for way, open := range waysToFollow {
		for text, beat := range map[string]time.Duration{"still": 20 * time.Millisecond, "growing": time.Hour} {
			t.Run(way+", "+text, func(t *testing.T) {
				t.Parallel()
				y, _, _ := screenYard(t, beat)
				putLive(t, y, "yardmaster", `{"state":"writing","text":"The"}`, 0)
				lines := open(t, y, "jo", "phone", "text=yardmaster")
				if got := nextLive(t, lines); got != `{"at":0,"state":"writing","text":"The"}` {
					t.Fatalf("the first line = %s", got)
				}
				if text == "still" {
					select {
					case got := <-lines:
						if !liveBeat.MatchString(got) {
							t.Fatalf("the beat = %s, want its time alone", got)
						}
					case <-time.After(testload.Scale(10 * time.Second)):
						t.Fatal("a text that stands still has no beat")
					}
				}
				if _, err := y.st.RemoveDevice(context.Background(), "jo", "phone", "jo"); err != nil {
					t.Fatal(err)
				}
				if text == "growing" {
					putLive(t, y, "yardmaster", `{"state":"writing","text":"The rest"}`, 0)
				}
				if got := nextLive(t, lines); got != "" {
					t.Errorf("after the removal came %s, want the stream closed without a word", got)
				}
			})
		}
	}
}

// A file that is no live text opens no stream, and one that takes the place of
// a good one is passed over until the good one is too old.
func TestLiveTextTakesAGoodFileAlone(t *testing.T) {
	t.Parallel()
	y, _, _ := screenYard(t, time.Hour)
	const good = `{"state":"writing","text":"The"}`
	path := livePath(t, y, "yardmaster")
	outside := filepath.Join(t.TempDir(), "yardmaster.json")
	if err := os.WriteFile(outside, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	put := func(body string) func() error {
		return func() error { putLive(t, y, "yardmaster", body, 0); return nil }
	}
	for name, spoil := range map[string]func() error{
		"half-written": put(good[:20]),
		"oversized":    put(good + strings.Repeat(" ", 64<<10)),
		"no state":     put(`{"text":"The"}`),
		"not a state":  put(`{"state":"sleeping","text":"The"}`),
		"linked":       func() error { return os.Symlink(outside, path) },
		"a pipe":       func() error { return syscall.Mkfifo(path, 0o600) },
		"a directory":  func() error { return os.Mkdir(path, 0o700) },
		"missing":      func() error { return nil },
		"stale":        func() error { putLive(t, y, "yardmaster", good, liveStale); return nil },
	} {
		clear := func() {
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
		}
		clear()
		if err := spoil(); err != nil {
			t.Fatal(err)
		}
		opening := liveFile{st: y.st, name: "yardmaster", line: func() bool { return true }}
		if opening.look(t.Context()) == "" {
			t.Errorf("%s: it is taken as a live text: %+v", name, opening.text)
		}
		if name == "stale" || name == "missing" { // the end for a follower too
			continue
		}
		clear()
		putLive(t, y, "yardmaster", good, 0)
		following := liveFile{st: y.st, name: "yardmaster", line: func() bool { return true }}
		if ended := following.look(t.Context()); ended != "" {
			t.Fatalf("a good file: %s", ended)
		}
		clear()
		if err := spoil(); err != nil {
			t.Fatal(err)
		}
		if ended := following.look(t.Context()); ended != "" || following.text.Text != "The" {
			t.Errorf("%s: a follower has %q and the end %q, want the last good text", name, following.text.Text, ended)
		}
		following.good = following.good.Add(-liveStale)
		if following.look(t.Context()) == "" {
			t.Errorf("%s: it goes on after the last good text is too old", name)
		}
		clear()
	}

	// The directory itself may be no link, and a name leads nowhere else.
	putLive(t, y, "nobody", good, 0)
	if err := os.WriteFile(filepath.Join(y.st.HomeDir(), "aside.json"), []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nobody", "../aside", ""} {
		f := liveFile{st: y.st, name: name, line: func() bool { return true }}
		if f.look(t.Context()) == "" {
			t.Errorf("the name %q, which is no crew member's, has a live text", name)
		}
	}
	if err := os.RemoveAll(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	f := liveFile{st: y.st, name: "yardmaster", line: func() bool { return true }}
	if f.look(t.Context()) == "" {
		t.Error("a linked directory is followed")
	}
}

// Three sessions of one member write at once, and each device follows the one
// that is its person's from the first line to the last.
func TestLiveTextIsTheReadersOwn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for way, open := range waysToFollow {
		t.Run(way, func(t *testing.T) {
			t.Parallel()
			y, _, _ := screenYard(t, time.Hour)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"Bo", "kim"} {
				_, err := y.st.AddUser(ctx, name, "jo")
				must(err)
			}
			keep := func(users ...string) {
				cfg := map[string]any{"kind": "claude"}
				for _, u := range users {
					cfg["env_for_"+u] = "/tmp/" + u + ".env"
				}
				_, err := y.st.PutCrew(ctx, store.CrewMember{Name: "yardmaster", Runner: "herdr", Config: cfg}, "jo")
				must(err)
			}
			keep("sam", "Bo")
			files := map[string]string{"jo": "yardmaster", "sam": "yardmaster@sam", "Bo": "yardmaster@%42o"}
			follow := map[string]screenLines{}
			for user, file := range files {
				putLive(t, y, file, `{"state":"writing","text":"To `+user+`"}`, 0)
			}
			for user := range files {
				follow[user] = open(t, y, user, "phone", "text=yardmaster&user=jo&for=sam")
				if got := nextLive(t, follow[user]); got != `{"at":0,"state":"writing","text":"To `+user+`"}` {
					t.Errorf("%s reads %s", user, got)
				}
			}
			for n := range 20 {
				for user, file := range files {
					putLive(t, y, file, fmt.Sprintf(`{"state":"writing","text":"To %s%s"}`, user, strings.Repeat(" and "+user, n+1)), 0)
				}
			}
			for user := range files {
				for text := ""; len(text) < 20*len(" and "+user); {
					var line liveLine
					must(json.Unmarshal([]byte(strings.Replace(nextLive(t, follow[user]), `"at":N`, `"at":1`, 1)), &line))
					if line.More == "" || strings.ReplaceAll(line.More, " and "+user, "") != "" {
						t.Fatalf("%s reads %+v", user, line)
					}
					text += line.More
				}
			}
			// The operator gets a session of their own in place of the line's, and
			// sam loses theirs: both streams end, and nobody's goes on as another's.
			keep("Bo", "jo")
			putLive(t, y, files["jo"], `{"state":"writing","text":"The line's alone"}`, 0)
			putLive(t, y, files["sam"], `{"state":"writing","text":"Too late for sam"}`, 0)
			for _, user := range []string{"jo", "sam"} {
				if got := nextLive(t, follow[user]); got != `{"ended":"the crew member's session ended"}` {
					t.Errorf("%s reads %s, want the end", user, got)
				}
			}
			putLive(t, y, "yardmaster@jo", `{"state":"writing","text":"Yours"}`, 0)
			if got := nextLive(t, open(t, y, "jo", "laptop", "text=yardmaster")); got != `{"at":0,"state":"writing","text":"Yours"}` {
				t.Errorf("the operator with a session of their own reads %s", got)
			}
			putLive(t, y, files["Bo"], `{"state":"ready","text":"Still Bo"}`, 0)
			if got := nextLive(t, follow["Bo"]); got != `{"at":N,"state":"ready","text":"Still Bo"}` {
				t.Errorf("Bo reads %s", got)
			}
			_, err := y.st.RemoveDevice(ctx, "Bo", "phone", "jo")
			must(err)
			putLive(t, y, files["Bo"], `{"state":"ready","text":"Too late for Bo"}`, 0)
			if got := nextLive(t, follow["Bo"]); got != "" {
				t.Errorf("Bo's removed device reads %s, want the stream closed without a word", got)
			}
			for _, query := range []string{"text=yardmaster", "text=yardmaster@Bo", "text=yardmaster%40%2542o", "text=yardmaster&user=Bo", "text=yardmaster&session=yardmaster"} {
				d, err := y.st.AddDevice(ctx, "kim", "phone"+strconv.Itoa(len(query)), "jo")
				must(err)
				req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, y.base+"/user/screen?"+query, nil)
				req.Header.Set("Authorization", "Bearer "+d.Token)
				resp, err := http.DefaultClient.Do(req)
				must(err)
				resp.Body.Close()
				if resp.StatusCode != http.StatusNotFound {
					t.Errorf("kim, who has no session, asks %s and gets %s", query, resp.Status)
				}
			}
			// An operator made a member keeps their device and not the line session.
			keep("Bo")
			putLive(t, y, "yardmaster", `{"state":"writing","text":"The line's"}`, 0)
			line := open(t, y, "jo", "tablet", "text=yardmaster")
			if got := nextLive(t, line); got != `{"at":0,"state":"writing","text":"The line's"}` {
				t.Errorf("the operator reads %s", got)
			}
			must(y.st.SetSetting(ctx, store.OperatorSetting, "sam", "jo"))
			_, err = y.st.SetUser(ctx, "jo", map[string]string{store.UserRole: store.RoleMember}, "sam")
			must(err)
			putLive(t, y, "yardmaster", `{"state":"writing","text":"The line's alone"}`, 0)
			if got := nextLive(t, line); got != `{"ended":"the crew member's session ended"}` {
				t.Errorf("an operator made a member reads %s, want the end", got)
			}
		})
	}
}

// toldToStop keeps the handle of the session that was last told to stop.
type toldToStop struct{ agent any }

func (s *toldToStop) InterruptAgent(_ context.Context, handle map[string]any) (bool, error) {
	s.agent = handle["agent"]
	return true, nil
}

// Stop under a live text, by the member's name, stops the turn that writes it.
func TestStopFromADeviceStopsWhatItReads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	y, _, _ := screenYard(t, time.Hour)
	told := &toldToStop{}
	y.st.SetInterrupter(told)
	phone, err := y.st.AddDevice(ctx, "jo", "phone", "jo")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		config map[string]any
		want   string
	}{
		{"ida", map[string]any{"kind": "claude", "env_for_jo": "/tmp/jo.env"}, "ida-jo"},
		{"bo", map[string]any{"kind": "claude"}, "bo"},
	} {
		_, err := y.st.PutCrew(ctx, store.CrewMember{Name: c.name, Runner: store.StreamRunner, Config: c.config}, "jo")
		if err == nil {
			err = y.st.CrewStartedFor(ctx, c.name, "", map[string]any{"runner": store.StreamRunner, "agent": c.name})
		}
		if err == nil && c.want != c.name {
			err = y.st.CrewStartedFor(ctx, c.name, "jo", map[string]any{"runner": store.StreamRunner, "agent": c.want})
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, got := y.post(t, "/user/call/InterruptSession", phone.Token, `{"session":"`+c.name+`"}`); !strings.Contains(got, `"sent":true`) || told.agent != c.want {
			t.Errorf("Stop by the name %s stopped %v and is answered %s, want %s stopped", c.name, told.agent, got, c.want)
		}
	}
}
