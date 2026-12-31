package web_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"yardr.dev/yardr/internal/preview"
	"yardr.dev/yardr/internal/store"
	"yardr.dev/yardr/internal/web"
)

// A film beside a published page plays at the page's own address for each of
// its three readers, by a ticket in the film's address, and is downloaded by
// the same ticket. The ticket is all that is asked, and lets its holder fetch
// that one file of that one page, for its hour, while the page stands. A page
// that plays none is answered as ever.
func testKeptPageFilms(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	pf := newPagesFixture(t)
	st := pf.st
	for _, u := range []string{"op", "bob"} {
		_, err := st.AddUser(ctx, u, "op")
		must(t, err)
	}
	must(t, st.SetSetting(ctx, store.OperatorSetting, "op", "op"))
	must(t, st.SetSetting(ctx, store.WebJWTUsersSetting, "bob@example.com=bob", "op"))
	hashes := map[string]string{}
	file := func(name, body string) store.BlobFile {
		t.Helper()
		ref, err := st.PutBlob(ctx, []byte(body))
		must(t, err)
		hashes[name] = ref.Hash
		return store.BlobFile{Hash: ref.Hash, Name: name}
	}
	publish := func(id string, files ...store.BlobFile) string {
		t.Helper()
		p, err := st.PublishPage(ctx, store.NewPage{ID: id, Title: "Films", Files: files}, "op")
		must(t, err)
		return p.Bead.ID
	}
	const mp4 = "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom the film"
	const plain = `<!doctype html><p>no film</p><a href="r.pdf">r</a><video src="r.pdf"></video><video src="https://example.com/a%20film.mp4"></video>`
	const saves = `<!doctype html><a href="a%20film.mp4">save</a>`
	beside := []store.BlobFile{file("a film.mp4", mp4), file("s.wav", "RIFF\x10\x00\x00\x00WAVE"), file("s.mp3", "ID3\x04"), file("f.webm", "\x1aE\xdf\xa3"),
		file("r.pdf", "%PDF-1.7"), file("i.svg", "<svg/>"), file("other.html", "<!doctype html><p>other"), file("", mp4+" with no name")}
	version := func(name, body string) []store.BlobFile {
		return append([]store.BlobFile{file(name, body)}, beside...)
	}
	// Versions 1 to 3: one that plays, one that plays none, one that only links.
	id := publish("", version("films.html", `<!doctype html><video src="a%20film.mp4" preload="auto"></video><audio src="s.mp3"></audio><a href="./a%20film.mp4">save</a><a href="r.pdf">r</a>`)...)
	publish(id, version("plain.html", plain)...)
	publish(id, version("saves.html", saves)...)
	other := publish("", version("other.html", plain)...)
	_, err := st.SharePage(ctx, id, true, "op")
	must(t, err)
	link, err := st.LinkPage(ctx, id, 1, 7, "op")
	must(t, err)

	pages, ticket := web.KeptPageFilms(st, pf.home)
	endpoint := httptest.NewServer(preview.New(pf.st.(*store.Store), pf.home, nil).WithPages(pages).Handler())
	defer shut(endpoint)
	app := store.WatchApp(id)
	ask := func(method, path string, header ...string) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequest(method, endpoint.URL+path, nil)
		must(t, err)
		for i := 0; i < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		res, err := pf.client.Do(req)
		must(t, err)
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		must(t, err)
		return res, string(body)
	}

	// What each reader is shown, and what its film's address answers.
	const letters = `([A-Za-z0-9_-]{96})`
	shown := regexp.MustCompile(`^<!doctype html><video preload="none" src="/film/` + letters + `" preload="auto"></video><audio preload="none" src="/film/` + letters + `"></audio><a href="/film/` + letters + `/save">save</a><a href="r.pdf">r</a>$`)
	var film string
	for _, reader := range []struct {
		who, path string
		header    []string
		policy    func(*testing.T, string)
	}{
		{"the owner", "/preview/" + app + "/v/1/", nil, assertScriptedPolicy},
		{"a member", "/member/" + app + "/v/1/", []string{"X-Edge-Presenter", "bob@example.com"}, assertPagePolicy},
		{"a link's holder", "/shared/" + app + "/" + link.Token, nil, assertPagePolicy},
	} {
		res, body := ask(http.MethodGet, reader.path, reader.header...)
		got := shown.FindStringSubmatch(body)
		if res.StatusCode != http.StatusOK || got == nil {
			t.Fatalf("%s is shown %d %q", reader.who, res.StatusCode, body)
		}
		head, _ := ask(http.MethodHead, reader.path, reader.header...)
		for _, r := range []*http.Response{res, head} {
			csp := r.Header.Get("Content-Security-Policy")
			if directives(csp)["media-src"] != "'self'" {
				t.Errorf("%s: media-src %q, want 'self'", reader.who, directives(csp)["media-src"])
			}
			reader.policy(t, strings.Replace(csp, "media-src 'self'", "media-src 'none'", 1))
		}
		film = "/film/" + app + "/" + got[1]
		if res, body := ask(http.MethodGet, film); res.StatusCode != http.StatusOK || body != mp4 || got[3] != got[1] {
			t.Errorf("%s: the film = %d %q", reader.who, res.StatusCode, body)
		}
	}
	for rest, want := range map[string]string{"v/2/": plain, "": `<!doctype html><a href="/film/`} {
		res, body := ask(http.MethodGet, "/preview/"+app+"/"+rest)
		if !strings.HasPrefix(body, want) || rest != "" && body != want || rest == "" && !strings.HasSuffix(body, `/save">save</a>`) {
			t.Errorf("a page that plays no film, at %q, is shown as %q", rest, body)
		}
		assertScriptedPolicy(t, res.Header.Get("Content-Security-Policy"))
	}

	// The film's own answer: whole, a range of it, its head, and as a download.
	for _, c := range []struct {
		method, path, ask string
		status            int
		body, saved       string
	}{
		{http.MethodGet, film, "", 200, mp4, ""},
		{http.MethodGet, film, "bytes=0-1", 206, mp4[:2], ""},
		{http.MethodGet, film, "bytes=4-", 206, mp4[4:], ""},
		{http.MethodHead, film, "", 200, "", ""},
		{http.MethodGet, film + "/file", "", 200, mp4, "attachment; filename*=UTF-8''a%20film.mp4"},
	} {
		res, body := ask(c.method, c.path, "Range", c.ask)
		if res.StatusCode != c.status || body != c.body {
			t.Errorf("%s %q of the film = %d %q, want %d %q", c.method, c.ask, res.StatusCode, body, c.status, c.body)
		}
		for name, want := range map[string]string{
			"Content-Type": "video/mp4", "Cross-Origin-Resource-Policy": "cross-origin", "X-Content-Type-Options": "nosniff",
			"Referrer-Policy": "no-referrer", "X-Robots-Tag": "noindex", "Cache-Control": "no-store",
			"Content-Security-Policy": "sandbox; default-src 'none'", "Content-Disposition": c.saved,
		} {
			if got := res.Header.Get(name); got != want {
				t.Errorf("%s of the film: %s = %q, want %q", c.method, name, got, want)
			}
		}
	}
	res, body := ask(http.MethodGet, film, "Range", "bytes=0-1", "If-Range", `"another"`)
	if res.StatusCode != http.StatusOK || body != mp4 {
		t.Errorf("a range of a film that changed = %d %q, want the whole", res.StatusCode, body)
	}

	// What a ticket does not open is the 404 of a page that is not there.
	refused := func(what, method, path string) {
		t.Helper()
		if res, body := ask(method, path); res.StatusCode != http.StatusNotFound || method == http.MethodGet && body != "404 page not found\n" || res.Header.Get("Cross-Origin-Resource-Policy") == "cross-origin" {
			t.Errorf("%s = %d %q, want the 404 of no page", what, res.StatusCode, body)
		}
	}
	soon, at := time.Now().Add(time.Minute), "/film/"+app+"/"
	for name, typ := range map[string]string{"a film.mp4": "video/mp4", "s.wav": "audio/wave", "s.mp3": "audio/mpeg", "f.webm": "video/webm"} {
		if res, _ := ask(http.MethodGet, at+ticket(id, hashes[name], soon)); res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != typ {
			t.Errorf("a ticket for %s = %d %q, want %s", name, res.StatusCode, res.Header.Get("Content-Type"), typ)
		}
	}
	for _, name := range []string{"r.pdf", "i.svg", "other.html", "films.html"} {
		refused("a ticket for "+name, http.MethodGet, at+ticket(id, hashes[name], soon))
	}
	good := strings.TrimPrefix(film, at)
	flip := func(i int) string {
		c := "A"
		if good[i] == 'A' {
			c = "B"
		}
		return good[:i] + c + good[i+1:]
	}
	for _, i := range []int{0, 9, 40, 60, 95} {
		refused("a ticket with a letter changed", http.MethodGet, at+flip(i))
	}
	_, stranger := web.KeptPageFilms(st, pf.home)
	for what, path := range map[string]string{
		"a ticket past its hour":        at + ticket(id, hashes["a film.mp4"], time.Now().Add(-time.Second)),
		"another page's ticket":         at + ticket(other, hashes["a film.mp4"], soon),
		"a ticket on another page":      "/film/" + store.WatchApp(other) + "/" + good,
		"a ticket of another server":    at + stranger(id, hashes["a film.mp4"], soon),
		"a file the page never had":     at + ticket(id, strings.Repeat("ab", 32), soon),
		"no ticket":                     at,
		"no slash":                      "/film/" + app,
		"no app":                        "/film/nope/" + good,
		"a ticket cut short":            film[:len(film)-1],
		"a ticket with a break in it":   film[:len(film)-4] + "%0A" + film[len(film)-4:],
		"a slash after it":              film + "/",
		"the edge's own page":           film + "/save",
		"more after the download":       film + "/file/file",
		"a film on a link's address":    "/shared/" + app + "/film/" + good,
		"a film of a member not signed": "/member/" + app + "/film/" + good,
	} {
		refused(what, http.MethodGet, path)
	}
	refused("a POST of the film", http.MethodPost, film)
	must(t, st.ErasePage(ctx, id, "op"))
	refused("a film of an erased page", http.MethodGet, film)
	// The page's row went with it, so the handler itself is asked too.
	rec := httptest.NewRecorder()
	pages(rec, httptest.NewRequest(http.MethodGet, "/", nil), id, "film/"+good, true)
	if rec.Code != http.StatusNotFound {
		t.Errorf("the handler answers a film of an erased page with %d", rec.Code)
	}
}
