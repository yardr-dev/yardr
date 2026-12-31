package pack

import (
	"bytes"
	"encoding/base64"
	"slices"
	"testing"
)

// A picture an <img> names among those given is written in as a data: address
// in place of the value, and nothing else of the page changes; what no picture
// answers is listed, and what a browser reads as no <img> names nothing.
func TestInlinePictures(t *testing.T) {
	t.Parallel()
	png := []byte("\x89PNG\r\n\x1a\n home")
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)
	pictures := map[string][]byte{"home.png": png, "a b.png": png, "chart.svg": svg, "notes.txt": []byte("plain words")}
	uri := func(kind string, data []byte) string {
		return `"data:` + kind + ";base64," + base64.StdEncoding.EncodeToString(data) + `"`
	}
	home, chart := uri("image/png", png), uri("image/svg+xml", svg)
	for _, c := range []struct {
		name, page string
		want       string // "" for the page as it was
		missing    []string
	}{
		{name: "quoted", page: `<p><img alt="h" src="home.png" width=3></p>`, want: `<p><img alt="h" src=` + home + ` width=3></p>`},
		{name: "single quoted", page: `<img src='home.png'>`, want: `<img src=` + home + `>`},
		{name: "unquoted", page: `<img src=home.png />`, want: `<img src=` + home + ` />`},
		{name: "upper case", page: `<IMG SRC="home.png">`, want: `<IMG SRC=` + home + `>`},
		{name: "beside it, in a folder, a file address", page: `<img src="./home.png"><img src="img/home.png"><img src="file:///x/home.png">`, want: `<img src=` + home + `><img src=` + home + `><img src=` + home + `>`},
		{name: "percent-encoded, a query and a fragment dropped", page: `<img src="a%20b.png?v=2#top">`, want: `<img src=` + home + `>`},
		{name: "references and breaks in the address", page: "<img src=\" home&#46;png\n\">", want: `<img src=` + home + `>`},
		{name: "SVG", page: `<img src="chart.svg">`, want: `<img src=` + chart + `>`},
		{name: "one picture named twice", page: `<img src="home.png"><svg><img src="home.png"></svg>`, want: `<img src=` + home + `><svg><img src=` + home + `></svg>`},
		{name: "a video's poster, and not its film", page: `<video src="home.png" poster="home.png"></video><video poster=gone.png></video>`, want: `<video src="home.png" poster=` + home + `></video><video poster=gone.png></video>`, missing: []string{"gone.png"}},
		{name: "a byte order mark is kept", page: "\xef\xbb\xbf<!DOCTYPE html><body><p>café</p><img src=home.png>", want: "\xef\xbb\xbf<!DOCTYPE html><body><p>café</p><img src=" + home + ">"},
		{name: "data is left alone", page: `<img src="data:image/gif;base64,R0lGOD"><img src=" DATA:,x">`},
		{name: "a host's address finds none", page: `<img src="https://example.com/home.png"><img src="HTTP://example.com/home.png"><img src="//example.com/home.png">`, missing: []string{"https://example.com/home.png", "HTTP://example.com/home.png", "//example.com/home.png"}},
		{name: "no file, and a file that is no picture, once each", page: `<img src="gone.png"><img src="notes.txt"><img src="gone.png">`, missing: []string{"gone.png", "notes.txt"}},
		{name: "a comment, a script and a textarea name nothing", page: `<!-- <img src="home.png"> --><script>s='<img src="home.png">'</script><textarea><img src="home.png"></textarea>`},
		{name: "no address", page: `<img><img src><img src=""><img src=" "><a href="home.png">home</a></img src="home.png">`},
	} {
		page := []byte(c.page)
		got, missing := InlinePictures(page, pictures)
		want := c.want
		if want == "" {
			// The page's own bytes come back, not a copy of them.
			want = c.page
			if &got[0] != &page[0] {
				t.Errorf("%s: a page with nothing to write in came back as another copy", c.name)
			}
		}
		if string(got) != want || !slices.Equal(missing, c.missing) {
			t.Errorf("%s: InlinePictures(%q)\n  = %q, missing %q\n  want %q, missing %q", c.name, c.page, got, missing, want, c.missing)
		}
		if !bytes.Equal(page, []byte(c.page)) {
			t.Errorf("%s: the page given was changed to %q", c.name, page)
		}
	}
}

// A film or sound the page plays gets the address of the file it names, its
// element is told to ask for nothing before it is played, and a link to one
// leads to its download. Nothing else of the page changes, and what no file
// answers is listed where it was to play.
func TestLinkFilms(t *testing.T) {
	t.Parallel()
	address := func(name string) string {
		return map[string]string{"a.mp4": "/film/A", "b c.mp3": "/film/B"}[name]
	}
	const quiet = ` preload="none"`
	for _, c := range []struct {
		name, page string
		want       string // "" for the page as it was
		links      bool   // it is changed and plays nothing
		missing    []string
	}{
		{name: "a video, its own preload after ours", page: `<p><video controls preload="auto" src="a.mp4" width=3></video></p>`, want: `<p><video` + quiet + ` controls preload="auto" src="/film/A" width=3></video></p>`},
		{name: "an audio, percent-encoded, unquoted, upper case", page: `<AUDIO SRC=x/b%20c.mp3?v=1></AUDIO>`, want: `<AUDIO` + quiet + ` SRC="/film/B"></AUDIO>`},
		{name: "a name a slash ends", page: `<video/src='a.mp4'/>`, want: `<video` + quiet + `/src="/film/A"/>`},
		{name: "sources, one preload for their video", page: `<video><a href="a.mp4">save</a><source src="a.mp4"><source src="./a.mp4"></video><source src="a.mp4">`,
			want: `<video` + quiet + `><a href="/film/A/save">save</a><source src="/film/A"><source src="/film/A"></video><source src="/film/A">`},
		{name: "a video that names none keeps its preload", page: `<video src="gone.mp4"></video><video src="a.mp4"></video>`, want: `<video src="gone.mp4"></video><video` + quiet + ` src="/film/A"></video>`, missing: []string{"gone.mp4"}},
		{name: "a byte order mark is kept", page: "\xef\xbb\xbfcaf\u00e9<video src=a.mp4></video>", want: "\xef\xbb\xbfcaf\u00e9<video" + quiet + ` src="/film/A"></video>`},
		{name: "a link alone plays nothing", page: `<a class=x href="a.mp4">save</a>`, want: `<a class=x href="/film/A/save">save</a>`, links: true},
		{name: "a link to anything else", page: `<a href="report.pdf">r</a><a href="#a.mp4">s</a><a href="https://example.com/a.mp4">t</a><a>u</a>`},
		{name: "a host's address and what no file answers, once each", page: `<video src="https://example.com/a.mp4"></video><audio src="//example.com/a.mp4"></audio><source src="no.mp3"><source src="no.mp3">`,
			missing: []string{"https://example.com/a.mp4", "//example.com/a.mp4", "no.mp3"}},
		{name: "no address, data, a picture", page: `<video></video><video src=""></video><video src="data:video/mp4;base64,AA/a.mp4"></video><img src="a.mp4"><picture><source srcset="a.mp4"></picture>`},
		{name: "a comment, a script and a textarea name nothing", page: `<!-- <video src="a.mp4"> --><script>s='<video src="a.mp4">'</script><textarea><a href="a.mp4"></textarea>`},
	} {
		page := []byte(c.page)
		got, plays, missing := LinkFilms(page, address)
		want := c.want
		if want == "" {
			want = c.page
			if &got[0] != &page[0] {
				t.Errorf("%s: a page with nothing to change came back as another copy", c.name)
			}
		}
		if string(got) != want || plays != (c.want != "" && !c.links) || !slices.Equal(missing, c.missing) {
			t.Errorf("%s: LinkFilms(%q)\n  = %q, plays %v, missing %q\n  want %q, missing %q", c.name, c.page, got, plays, missing, want, c.missing)
		}
		if string(page) != c.page {
			t.Errorf("%s: the page given was changed to %q", c.name, page)
		}
	}
}
