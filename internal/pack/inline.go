package pack

import (
	"encoding/base64"
	"html"
	"iter"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// pageTag is one whole tag of a page: its bytes, where they start in the page,
// its name, with a / before it for an end tag, and where in the tag a start
// tag's name ends.
type pageTag struct {
	text    []byte
	at      int
	name    string
	nameEnd int
}

// pageTags are the tags of page in page order, found as scanFragment reads
// them, so that one in a comment or a script is none. A doctype and a tag the
// file ends in are none either.
func pageTags(page []byte) iter.Seq[pageTag] {
	s := scanFragment(page)
	// The scan reads past a byte order mark, which the page keeps.
	mark := len(page) - len(s.src)
	return func(yield func(pageTag) bool) {
		for _, sp := range s.spans {
			tag := s.src[sp.start:sp.end]
			if sp.kind != spanTag || len(tag) < 3 || tag[len(tag)-1] != '>' {
				continue
			}
			t := pageTag{text: tag, at: mark + sp.start}
			switch {
			case htmlAlpha(tag[1]):
				t.name, t.nameEnd = tagName(tag, 1)
			case tag[1] == '/':
				t.name, t.nameEnd = tagName(tag, 2)
				t.name = "/" + t.name
			default:
				continue
			}
			if !yield(t) {
				return
			}
		}
	}
}

// pictureAttributes is the attribute of an element that names a picture.
var pictureAttributes = map[string]string{"img": "src", "video": "poster"}

// InlinePictures writes into page the pictures, by file name, that an <img> or
// the poster of a <video> names, each as a data: address: a page loads no
// picture from outside itself (docs/web.md, "Published pages"), so a picture
// beside it is seen only once it is in it. out is page with those values
// replaced and no other byte changed, or page itself where none was. missing is
// each address the page names that none of the pictures answers, once each, in
// page order.
func InlinePictures(page []byte, pictures map[string][]byte) (out []byte, missing []string) {
	done, seen := 0, map[string]bool{}
	for t := range pageTags(page) {
		attribute := pictureAttributes[t.name]
		if attribute == "" {
			continue
		}
		value, from, to, _ := attributeSpan(t.text, attribute)
		address := urlText(value)
		if address == "" || hasPrefixFold(address, "data:") {
			continue
		}
		name := PictureName(address)
		data, given := pictures[name]
		kind := ""
		if given {
			kind = pictureType(name, data)
		}
		if kind == "" {
			if !seen[address] {
				seen[address] = true
				missing = append(missing, address)
			}
			continue
		}
		out = append(out, page[done:t.at+from]...)
		out = append(out, `"data:`+kind+";base64,"...)
		out = base64.StdEncoding.AppendEncode(out, data)
		out = append(out, '"')
		done = t.at + to
	}
	if out == nil {
		return page, missing
	}
	return append(out, page[done:]...), missing
}

// Playable reports whether a file of type kind, as its bytes say, is a film or
// a sound that a published page plays from beside it (LinkFilms).
func Playable(kind string) bool {
	return slices.Contains([]string{"video/mp4", "video/webm", "audio/mpeg", "audio/wave"}, kind)
}

// LinkFilms points page at the films and sounds beside it. address is the
// address that plays the file of a name, "" for a name that is no playable
// file's. The src of a <video>, <audio> or <source> that names one becomes
// that address, and the href of an <a> that does becomes the address with
// /save after it, where the file is downloaded. Each <video> and <audio> with
// such a src, its own or its <source>'s, asks for nothing until it is played:
// preload="none" goes in right after its name, where it wins over the page's
// own, since the first of two equal attributes counts. out is page with that
// changed and no other byte, or page itself; plays says a src was changed.
// missing is each src that address has none for, once each, in page order; a
// link may name what it likes.
func LinkFilms(page []byte, address func(name string) string) (out []byte, plays bool, missing []string) {
	type edit struct {
		from, to int
		text     string
	}
	var edits []edit
	seen := map[string]bool{}
	// quiet is where the <video> or <audio> open now takes its preload, 0 with
	// none open or once it has it. One place and no stack of them keeps the
	// work in step with the page's size, whatever the page leaves open.
	quiet := 0
	for t := range pageTags(page) {
		attribute := "src"
		switch t.name {
		case "video", "audio":
			quiet = t.at + t.nameEnd
		case "/video", "/audio":
			quiet = 0
			continue
		case "source":
		case "a":
			attribute = "href"
		default:
			continue
		}
		value, from, to, _ := attributeSpan(t.text, attribute)
		said := urlText(value)
		if said == "" || hasPrefixFold(said, "data:") {
			continue
		}
		file := ""
		if name := PictureName(said); name != "" {
			file = address(name)
		}
		switch {
		case file == "":
			if t.name != "a" && !seen[said] {
				seen[said] = true
				missing = append(missing, said)
			}
			continue
		case t.name == "a":
			file += "/save"
		default:
			plays = true
			if quiet > 0 {
				edits = append(edits, edit{quiet, quiet, ` preload="none"`})
				quiet = 0
			}
		}
		edits = append(edits, edit{t.at + from, t.at + to, `"` + file + `"`})
	}
	if edits == nil {
		return page, false, missing
	}
	// A <video> gets its preload when its <source> is met, which can be after
	// a link inside it was changed.
	slices.SortFunc(edits, func(a, b edit) int { return a.from - b.from })
	done := 0
	for _, e := range edits {
		out = append(append(out, page[done:e.from]...), e.text...)
		done = e.to
	}
	return append(out, page[done:]...), plays, missing
}

// PictureName is the file name the address of a picture asks for, which is how
// InlinePictures matches it to a file, and LinkFilms a film's: the last element
// of its path, percent-decoded, without what stands from a ? or a # on. "" for
// an address on a host (http:, https: or //), which names no file of the page's
// author.
func PictureName(address string) string {
	if strings.HasPrefix(address, "//") || hasPrefixFold(address, "http:") || hasPrefixFold(address, "https:") {
		return ""
	}
	if i := strings.IndexAny(address, "?#"); i >= 0 {
		address = address[:i]
	}
	name := address[strings.LastIndexByte(address, '/')+1:]
	if plain, err := url.PathUnescape(name); err == nil {
		return plain
	}
	return name
}

// urlBreaks takes out the tabs and line breaks a browser takes out of an
// address.
var urlBreaks = strings.NewReplacer("\t", "", "\n", "", "\r", "")

// urlText is the value of an address attribute as a browser reads it: its
// character references resolved, the spaces and control characters at its ends
// taken off, and every tab and line break taken out.
func urlText(value string) string {
	return urlBreaks.Replace(strings.TrimFunc(html.UnescapeString(value), func(r rune) bool { return r <= ' ' }))
}

// hasPrefixFold reports whether s begins with prefix, in any case, as the
// scheme of an address is read.
func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// pictureType is what a data: address says the file name, holding data, is: an
// image type as the bytes say, or SVG's, which they do not tell, for a name
// ending in .svg. "" for a file that is no picture.
func pictureType(name string, data []byte) string {
	if kind := http.DetectContentType(data); strings.HasPrefix(kind, "image/") {
		return kind
	}
	if strings.HasSuffix(strings.ToLower(name), ".svg") {
		return "image/svg+xml"
	}
	return ""
}
