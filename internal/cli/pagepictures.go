package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"yardr.dev/yardr/internal/pack"
	"yardr.dev/yardr/internal/store"
)

// maxPicturesNamed is how many pictures and films that will not show the
// warning names one by one; the rest are said as a count.
const maxPicturesNamed = 5

// pagePictures are the files a command was given, by a flag or as its
// argument, read once: what the yard is given, and the pictures its pages
// name. A page loads nothing from outside itself, so a picture beside it shows
// only once it is written into it (pack.InlinePictures).
type pagePictures struct {
	given []givenFile
	// missing are the addresses in the command's pages that no file answered,
	// and films those of the films and sounds among them (checkFilms).
	missing, films []string
}

type givenFile struct {
	path     string
	data     []byte // as the yard is given it: a page with its pictures in it
	page     bool   // it is a page, as its bytes say
	pictured bool   // pictures were written into it
}

// readPictures reads the files at paths and writes into each that is a page
// the pictures it names among them. A file that cannot be read, and a page that
// cannot say which picture it means, are refused here, before anything is put.
func readPictures(paths []string) (*pagePictures, error) {
	p := &pagePictures{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		// A page is told by its bytes, as the yard tells one.
		page := store.BlobRef{Type: http.DetectContentType(data)}.IsPage()
		p.given = append(p.given, givenFile{path: path, data: data, page: page})
	}
	for i, f := range p.given {
		if !f.page {
			continue
		}
		data, pictured, err := p.into(f.data)
		if err != nil {
			return nil, err
		}
		p.given[i].data, p.given[i].pictured = data, pictured
	}
	return p, nil
}

// into is page with the pictures it names among the files written into it, and
// whether any was. A page that asks for a name two of the files are called is
// refused, since it cannot say which it means. What no file answers is kept for
// warn.
func (p *pagePictures) into(page []byte) ([]byte, bool, error) {
	files, paths := map[string][]byte{}, map[string][]string{}
	for _, f := range p.given {
		name := filepath.Base(f.path)
		files[name] = f.data
		paths[name] = append(paths[name], f.path)
	}
	// What the page names is what is missing with no picture given.
	_, named := pack.InlinePictures(page, nil)
	for _, address := range named {
		name := pack.PictureName(address)
		if same := paths[name]; len(same) > 1 {
			return nil, false, namesTwo(address, name, same)
		}
	}
	out, missing := pack.InlinePictures(page, files)
	for _, address := range missing {
		if !slices.Contains(p.missing, address) {
			p.missing = append(p.missing, address)
		}
	}
	return out, !bytes.Equal(out, page), nil
}

// namesTwo refuses a page whose address asks for a name several of the files
// given, at paths, are called.
func namesTwo(address, name string, paths []string) error {
	return fmt.Errorf("the page names %s, and %d of the files given are called %s (%s): it cannot say which it means, so give one of them", escapeControls(address), len(paths), name, strings.Join(paths, ", "))
}

// checkFilms looks for the films and sounds that the pages given, and the
// fragments beside them, name among the files. The pages stay as they are: a
// published page plays a file beside it at its own address (pack.LinkFilms),
// and nowhere else, so only a publish asks. What no file answers, or a file of
// no type that plays, is kept for warn. A page that plays or links a name two
// of the files are called, one of them a film, is refused.
func (p *pagePictures) checkFilms(fragments ...[]byte) error {
	paths, films := map[string][]string{}, map[string]bool{}
	for _, f := range p.given {
		name := filepath.Base(f.path)
		paths[name] = append(paths[name], f.path)
		films[name] = films[name] || pack.Playable(http.DetectContentType(f.data))
		if f.page {
			fragments = append(fragments, f.data)
		}
	}
	var twice error
	for _, page := range fragments {
		_, _, missing := pack.LinkFilms(page, func(name string) string {
			if !films[name] {
				return ""
			}
			if same := paths[name]; len(same) > 1 && twice == nil {
				twice = namesTwo(name, name, same)
			}
			return name
		})
		for _, address := range missing {
			if !slices.Contains(p.films, address) {
				p.films = append(p.films, address)
			}
		}
	}
	return twice
}

// put puts each file in the yard, in order and under its base name, as
// putFiles does with files that go byte for byte; the first the yard refuses
// ends it, named.
func (p *pagePictures) put(ctx context.Context, st store.API) ([]store.BlobRef, error) {
	var out []store.BlobRef
	for _, f := range p.given {
		ref, err := st.PutBlob(ctx, f.data)
		if err != nil {
			return nil, fmt.Errorf("%s%s: %w", f.path, picturesCounted(f.pictured), err)
		}
		ref.Name = filepath.Base(f.path)
		out = append(out, *ref)
	}
	return out, nil
}

// warn says on w, once for the command, which pictures, films and sounds its
// pages name that will not show. It refuses nothing: the pages go as they stand.
func (p *pagePictures) warn(w io.Writer) {
	missing := slices.Concat(p.missing, p.films)
	n := len(missing)
	if n == 0 {
		return
	}
	what, fails, as := "picture", "show", ""
	if len(p.films) > 0 {
		what, fails, as = "film or sound file", "play", "; a film or sound plays as MP4, WebM, MP3 or WAV"
		if len(p.missing) > 0 {
			what, fails = "picture, "+what, "show or play"
		}
	}
	var named []string
	for _, address := range missing[:min(n, maxPicturesNamed)] {
		named = append(named, escapeControls(address))
	}
	more, them := "", "each"
	if n > maxPicturesNamed {
		more = fmt.Sprintf(", and %d more", n-maxPicturesNamed)
	}
	if n == 1 {
		them = "it"
	}
	fmt.Fprintf(w, "%s will not %s, since a page loads nothing from outside itself: %s%s. Give %s with --file%s.\n", plural(n, what), fails, strings.Join(named, ", "), more, them, as)
}

// picturesCounted is what the yard's refusal of a page with pictures written
// into it adds: its size is not that of the file it was made from.
func picturesCounted(pictured bool) string {
	if pictured {
		return ", its pictures counting in its size"
	}
	return ""
}
