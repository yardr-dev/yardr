package web

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"yardr.dev/yardr/internal/pack"
	"yardr.dev/yardr/internal/store"
)

// A film or sound beside a published page plays at the page's own address, and
// is downloaded there. The page's sandbox gives it an opaque origin, so the
// browser sends no cookie with the film's request and the edge cannot say who
// asks. The film's address therefore carries the permission itself: a ticket,
// made as the page is served, for one file of one page and for filmLife. The
// page names it /film/<ticket>, and /film/<ticket>/save to download it, a page
// of the edge's own that leads on to /film/<ticket>/file, since a sandboxed
// page may start no download (docs/web.md, "Published pages").

const (
	filmLife = time.Hour
	// filmLabel sets a ticket's sum apart from any other the key could make.
	filmLabel = "yardr page film\x00"
	// A ticket is its end in Unix seconds, the file's hash and the sum over
	// both: filmSaid bytes and the sum's, ticketLen letters of base64url.
	filmSaid  = 8 + sha256.Size
	ticketLen = (filmSaid + sha256.Size) / 3 * 4
)

// filmPolicy makes the policy of a page that plays a film of its own from the
// one it is served under: pagePolicy or scriptedPolicy with this one directive
// changed.
var filmPolicy = strings.NewReplacer("media-src 'none'", "media-src 'self'")

// filmKey signs the tickets. It is kept in memory alone, so a restart of the
// server ends every ticket.
type filmKey [sha256.Size]byte

func newFilmKey() (k filmKey) {
	_, _ = rand.Read(k[:]) // it never fails: crypto/rand ends the program instead
	return k
}

// sum is the ticket's own over what it says, for page. What it says has one
// length, so no two pages and sayings run into the same bytes.
func (k filmKey) sum(page string, said []byte) []byte {
	m := hmac.New(sha256.New, k[:])
	_, _ = io.WriteString(m, filmLabel+page)
	_, _ = m.Write(said)
	return m.Sum(nil)
}

// ticket lets whoever has it fetch the file hash of page until end.
func (k filmKey) ticket(page, hash string, end time.Time) string {
	said := binary.BigEndian.AppendUint64(nil, uint64(end.Unix()))
	file, _ := hex.DecodeString(hash)
	said = append(said, file...)
	return base64.RawURLEncoding.EncodeToString(append(said, k.sum(page, said)...))
}

// open is the hash of the file a ticket for page lets its holder fetch now.
func (k filmKey) open(page, ticket string, now time.Time) (hash string, ok bool) {
	// Bound decoding first: a bad request must not allocate in proportion to
	// an arbitrarily long path. The decoder passes over line breaks, so the
	// letters are counted too.
	if len(ticket) != ticketLen {
		return "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(ticket)
	if err != nil || len(b) != filmSaid+sha256.Size {
		return "", false
	}
	said, sum := b[:filmSaid], b[filmSaid:]
	if !hmac.Equal(sum, k.sum(page, said)) || now.Unix() >= int64(binary.BigEndian.Uint64(said)) {
		return "", false
	}
	return hex.EncodeToString(said[8:]), true
}

// linkFilms is body, a version of page, with the films it names at the
// addresses that play and download them, and whether it plays any
// (pack.LinkFilms). Of two films of one name the first is meant.
func (k filmKey) linkFilms(body []byte, page string, films []store.BlobRef) ([]byte, bool) {
	end, made := time.Now().Add(filmLife), map[string]string{}
	out, plays, _ := pack.LinkFilms(body, func(name string) string {
		if _, ok := made[name]; !ok {
			made[name] = ""
			if i := slices.IndexFunc(films, func(f store.BlobRef) bool { return f.Name == name }); i >= 0 {
				made[name] = "/film/" + k.ticket(page, films[i].Hash, end)
			}
		}
		return made[name]
	})
	return out, plays
}

// serveFilm answers film/<ticket> on page's address, and film/<ticket>/file,
// the same bytes as a download, with rest what follows film/. The ticket is
// all that is asked, whoever reads: its sum first, then its end, then that a
// version of the page still holds the file as a film or sound. Anything else is
// the error of a page that is not there, and no error holds the ticket.
func (k filmKey) serveFilm(w http.ResponseWriter, r *http.Request, st store.API, home, page, rest string) error {
	ticket, saved := strings.CutSuffix(rest, "/file")
	hash, ok := k.open(page, ticket, time.Now())
	if !ok {
		return fmt.Errorf("a film of page %s: %w", page, store.ErrNotFound)
	}
	film, err := keptFilm(r.Context(), st, page, hash)
	if err != nil {
		return err
	}
	f, err := os.Open(store.BlobPath(home, hash))
	if err != nil {
		return err
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	// The page's opaque origin counts as another site's, and a browser gives
	// it no film that says same-origin.
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	h.Set("Content-Type", film.Type)
	h.Set("ETag", `"`+hash+`"`) // what a browser's If-Range holds a range to
	if saved {
		h.Set("Content-Disposition", blobDisposition(film.Name))
	}
	http.ServeContent(w, r, "", time.Time{}, f)
	return nil
}

// keptFilm is the film or sound hash as the newest version of page that holds
// it names it.
func keptFilm(ctx context.Context, st store.API, page, hash string) (store.BlobRef, error) {
	versions, err := keptPageVersions(ctx, st, page)
	if err != nil {
		return store.BlobRef{}, err
	}
	for _, v := range slices.Backward(versions) {
		if i := slices.IndexFunc(v.Files, func(f store.BlobRef) bool { return f.Hash == hash && pack.Playable(f.Type) }); i >= 0 {
			return v.Files[i], nil
		}
	}
	return store.BlobRef{}, fmt.Errorf("a film of page %s: %w", page, store.ErrNotFound)
}

// versionFilms are the films and sounds of version n of versions, 0 being the
// newest, which has a page (versionPage).
func versionFilms(versions []store.Note, n int) []store.BlobRef {
	var films []store.BlobRef
	for _, f := range versions[cmp.Or(n, len(versions))-1].Files {
		if pack.Playable(f.Type) {
			films = append(films, f)
		}
	}
	return films
}
