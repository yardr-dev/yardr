package preview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/rpc"
	"yardr.dev/yardr/internal/store"
)

// devices is newMembers' yard behind the listener's handler, with the page
// link calls handed in as the server hands them in: ada the operator, cy the
// originator of the page and bob a member, each with a device. The listener,
// the store and the supervisor all log to members.log.
type devices struct {
	*members
	h      http.Handler
	tokens map[string]string
}

func newDevices(t *testing.T) *devices {
	t.Helper()
	m := newMembers(t)
	d := &devices{members: m, tokens: map[string]string{}}
	d.serve()
	for _, name := range []string{"ada", "bob", "cy"} {
		dev, err := m.st.AddDevice(context.Background(), name, name+"-phone", "ada")
		must(t, err)
		d.tokens[name] = dev.Token
	}
	return d
}

// serve stands the listener's handler on the yard's store, with the page link
// calls handed in as the server hands them in.
func (d *devices) serve() {
	log := slog.New(slog.NewTextHandler(d.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	users := rpc.NewUserServer(d.st, func(context.Context) string { return "south" }, log)
	users.SetPageLinks(DeviceLinks{Store: d.st, Seen: users.CheckBeadPage}.Methods())
	d.h = users.Handler()
}

// restart closes the yard's store, lets change at its file and opens it again,
// as a server that starts again does.
func (d *devices) restart(t *testing.T, change func(path string)) {
	t.Helper()
	must(t, d.st.Close(context.Background()))
	path := filepath.Join(d.home, "y.db")
	change(path)
	st, err := store.Open(path, agents.Catalogue())
	must(t, err)
	t.Cleanup(func() { st.Close(context.Background()) })
	d.st = st
	d.serve()
}

// forgetToken rewrites the record of the link id in the closed store at path as
// the yard wrote it before it kept tokens.
func forgetToken(t *testing.T, path, id string) {
	t.Helper()
	db, err := bolt.Open(path, 0o600, nil)
	must(t, err)
	changed := map[string][]byte{}
	must(t, db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("page_links"))
		err := b.ForEach(func(k, v []byte) error {
			var record map[string]any
			if err := json.Unmarshal(v, &record); err != nil || record["id"] != id || record["token"] == nil {
				return err
			}
			delete(record, "token")
			raw, err := json.Marshal(record)
			changed[string(k)] = raw
			return err
		})
		for k, raw := range changed {
			err = errors.Join(err, b.Put([]byte(k), raw))
		}
		return err
	}))
	must(t, db.Close())
	if len(changed) != 1 {
		t.Fatalf("%d records kept a token for link %s, want one", len(changed), id)
	}
}

// answered is what the listener answers the call of user's device: its result,
// or the code and the words of its refusal.
func (d *devices) answered(t *testing.T, user, method, body string) (result []byte, refusal string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/user/call/"+method, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+d.tokens[user])
	w := httptest.NewRecorder()
	d.h.ServeHTTP(w, r)
	var reply struct {
		Result json.RawMessage
		Error  *struct{ Code, Message string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%s's %s %s = %d %s", user, method, body, w.Code, w.Body)
	}
	if reply.Error != nil {
		return nil, reply.Error.Code + ": " + reply.Error.Message
	}
	return reply.Result, ""
}

// ok is a call that is answered, read into into, and its answer as it was sent.
func (d *devices) ok(t *testing.T, user, method, body string, into any) string {
	t.Helper()
	result, refusal := d.answered(t, user, method, body)
	if refusal != "" {
		t.Fatalf("%s's %s %s is refused: %s", user, method, body, refusal)
	}
	must(t, json.Unmarshal(result, into))
	return string(result)
}

// keepsNo fails t where an event, a note of the page or a log line holds one of
// the tokens.
func (d *devices) keepsNo(t *testing.T, tokens ...string) {
	t.Helper()
	ctx := context.Background()
	events, err := d.st.EventsSince(ctx, 0, 1000)
	must(t, err)
	notes, err := d.st.Notes(ctx, d.page)
	must(t, err)
	kept, err := json.Marshal([]any{events, notes})
	must(t, err)
	for _, token := range tokens {
		if strings.Contains(string(kept), token) || strings.Contains(d.log.String(), token) {
			t.Errorf("a token is kept:\n%s\n%s", kept, d.log.String())
		}
	}
}

// The operator's device and that of the page's originator each make a link,
// whose address opens the page, and both are listed the same addresses, first
// made first, again after the yard started again. A page whose row has no host
// for its links, and a link kept before the yard kept tokens, are listed with
// no address, and an ended link is not listed and its address opens nothing.
func TestDeviceMakesListsAndEndsPageLinks(t *testing.T) {
	t.Parallel()
	d := newDevices(t)
	d.connect(t)
	stop := d.supervise(t)
	ctx := context.Background()
	page := `"page":"` + d.page + `"`

	var none []store.PageLink
	if raw := d.ok(t, "cy", "LinksOfPage", "{"+page+"}", &none); raw != "[]" {
		t.Errorf("LinksOfPage of a page with no link = %s, want []", raw)
	}
	var ids, tokens, addresses []string
	for _, c := range []struct {
		user, args    string
		version, days int
	}{
		{"ada", "", 0, store.PageLinkDays},
		{"cy", `,"version":1,"days":30`, 1, 30},
	} {
		var made DeviceLink
		d.ok(t, c.user, "MakePageLink", "{"+page+c.args+"}", &made)
		u, err := url.Parse(made.Address)
		must(t, err)
		token := strings.TrimPrefix(u.Path, "/")
		if got, err := d.st.OpenPageLink(ctx, d.page, token); err != nil || got.ID != made.ID || u.Scheme != "https" {
			t.Errorf("%s's address %s opens %+v, %v", c.user, made.Address, got, err)
		}
		if made.Page != d.page || made.By != c.user || made.Version != c.version || !made.Expires.Equal(made.At.AddDate(0, 0, c.days)) {
			t.Errorf("%s made %+v, want version %d for %d days", c.user, made.PageLink, c.version, c.days)
		}
		if printed := fmt.Sprintf("%v %+v %#v", made, &made, made); strings.Contains(printed, token) {
			t.Errorf("a link prints its token: %s", printed)
		}
		ids, tokens, addresses = append(ids, made.ID), append(tokens, token), append(addresses, made.Address)
	}

	// lists asks LinksOfPage as user for the links ids, each with the address
	// in want, "" for a link that has none, and none of the field.
	lists := func(user string, ids, want []string) {
		t.Helper()
		var listed []DeviceLink
		raw := d.ok(t, user, "LinksOfPage", "{"+page+"}", &listed)
		var gotIDs, got []string
		for _, l := range listed {
			gotIDs, got = append(gotIDs, l.ID), append(got, l.Address)
		}
		if !slices.Equal(gotIDs, ids) || !slices.Equal(got, want) || strings.Contains(raw, `"address":""`) {
			t.Errorf("%s's LinksOfPage = %s, want %v at %v", user, raw, ids, want)
		}
	}
	lists("ada", ids, addresses)
	lists("cy", ids, addresses)

	// Stopped, so that no pass puts the host back on the page's row.
	stop()
	row, err := d.st.GetPreview(ctx, d.app)
	must(t, err)
	for _, c := range []struct {
		host string
		want []string
	}{{"", []string{"", ""}}, {row.LinkHost, addresses}} {
		_, err := d.st.UpdatePreview(ctx, d.app, store.PreviewUpdate{LinkHost: &c.host})
		must(t, err)
		lists("cy", ids, c.want)
	}
	d.restart(t, func(path string) { forgetToken(t, path, ids[0]) })
	lists("ada", ids, []string{"", addresses[1]})
	lists("cy", ids, []string{"", addresses[1]})
	if _, err := d.st.OpenPageLink(ctx, d.page, tokens[0]); err != nil {
		t.Errorf("a link kept with no token does not open: %v", err)
	}

	var ended store.PageLink
	d.ok(t, "cy", "EndPageLink", "{"+page+`,"link":"`+ids[0]+`"}`, &ended)
	if ended.ID != ids[0] || ended.By != "ada" {
		t.Errorf("EndPageLink = %+v, want %s", ended, ids[0])
	}
	if _, err := d.st.OpenPageLink(ctx, d.page, tokens[0]); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the ended link opens: %v", err)
	}
	if _, err := d.st.OpenPageLink(ctx, d.page, tokens[1]); err != nil {
		t.Errorf("the other link does not open: %v", err)
	}
	lists("ada", ids[1:], addresses[1:])
	d.ok(t, "cy", "EndPageLink", "{"+page+`,"link":"`+ids[1]+`"}`, &ended)
	lists("cy", nil, nil)
	if _, err := d.st.OpenPageLink(ctx, d.page, tokens[1]); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the ended link opens: %v", err)
	}
	d.keepsNo(t, tokens...)
}

// Every call holds the rule of a link's making before it reads, makes or ends
// one, and a refusal changes nothing.
func TestDevicePageLinksAreRefused(t *testing.T) {
	t.Parallel()
	d := newDevices(t)
	// Connected, so that a refusal is for what is wrong and not for want of an
	// edge; no supervisor runs, so a link that is let through waits and fails.
	d.connect(t)
	ctx := context.Background()
	standing := d.linkTo(t, d.page, 0)
	task, err := d.st.CreateBead(ctx, store.NewBead{Title: "work"}, "ada")
	must(t, err)
	d.share(t, true)

	// each is the three calls on the page id, by one user, each refused in
	// words that hold want.
	each := func(user, id, extra, want string) {
		t.Helper()
		for method, args := range map[string]string{
			"LinksOfPage":  "",
			"MakePageLink": "",
			"EndPageLink":  `,"link":"` + standing.ID + `"`,
		} {
			body := `{"page":"` + id + `"` + args + extra + `}`
			if _, refusal := d.answered(t, user, method, body); !strings.Contains(refusal, want) {
				t.Errorf("%s's %s %s = %q, want %q", user, method, body, refusal, want)
			}
		}
	}
	each("bob", d.page, "", "linking page "+d.page+" is cy's or")
	d.share(t, false)
	each("bob", d.page, "", "not-found: bead "+d.page+": not found")
	each("cy", "", "", "not-found: ")
	each("cy", task.ID, "", "bead "+task.ID+" is a task, not a page")
	each("cy", d.page, `,"actor":"ada"`, `this device calls as cy: "actor" is cy or left out`)

	for _, c := range []struct{ method, args, want string }{
		{"EndPageLink", "", "no link is named"},
		{"EndPageLink", `,"link":""`, "no link is named"},
		{"EndPageLink", `,"link":"nosuch"`, "not-found: page " + d.page + " has no link nosuch that stands"},
		{"MakePageLink", `,"days":31`, "stands for 1 to 30 days, not 31"},
		{"MakePageLink", `,"days":-1`, "stands for 1 to 30 days, not -1"},
		{"MakePageLink", `,"version":9`, "has no version 9"},
	} {
		body := `{"page":"` + d.page + `"` + c.args + `}`
		if _, refusal := d.answered(t, "cy", c.method, body); !strings.Contains(refusal, c.want) {
			t.Errorf("cy's %s %s = %q, want %q", c.method, body, refusal, c.want)
		}
	}

	if links, err := d.st.PageLinks(ctx, ""); err != nil || len(links) != 1 || links[0].ID != standing.ID {
		t.Errorf("links = %+v, %v, want the one that stood", links, err)
	}
}

// With no edge there is no host for an address, so the call says so and no link
// stands.
func TestDevicePageLinkNeedsAnEdge(t *testing.T) {
	t.Parallel()
	d := newDevices(t)
	body := `{"page":"` + d.page + `"}`
	if _, refusal := d.answered(t, "cy", "MakePageLink", body); !strings.Contains(refusal, "this yard is connected to no edge") {
		t.Errorf("MakePageLink with no edge = %q", refusal)
	}
	if links, err := d.st.PageLinks(context.Background(), ""); err != nil || len(links) != 0 {
		t.Errorf("links = %+v, %v, want none", links, err)
	}
}
