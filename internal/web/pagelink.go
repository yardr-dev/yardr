package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"yardr.dev/yardr/internal/preview"
	"yardr.dev/yardr/internal/store"
)

// /pages/<id> lists a page's links (store.PageLink) for whoever may link it,
// its originator and the operators, who take one back there and, behind a
// gateway, make one and are shown a kept address again.

// linkDay is how the day a link ends is written.
const linkDay = "2 Jan 2006"

// mayLink reports whether the request's user is shown the links of the page b
// and changes them: whoever the yard's policy lets link it (ActLinkPage).
// LinkPage holds its own write to that rule, and UnlinkPage asks nobody, so
// for a link taken back here this is the only judge.
func (s *Server) mayLink(ctx context.Context, b *store.Bead) bool {
	as := s.acting(ctx)
	return as != "" && s.st.May(ctx, as, store.ActLinkPage, store.Object{Kind: store.KindBead, Name: b.ID, Whose: b.Originator}) == nil
}

// LinkShows is what a link opens, as its row says it.
func (p PageViewer) LinkShows(l store.PageLink) string {
	if l.Version == 0 {
		return "the current version"
	}
	return fmt.Sprintf("version %d alone", l.Version)
}

// LinkEnds is the day a link ends.
func (p PageViewer) LinkEnds(l store.PageLink) string { return l.Expires.Local().Format(linkDay) }

// LinkVersionID and LinkDaysID are the ids of the form's choices, by which a
// page that reads itself again keeps them (hx-preserve). The first counts the
// versions, whose list the choice holds.
func (p PageViewer) LinkVersionID() string {
	return elementID("page-link-version", p.ID, strconv.Itoa(p.Version))
}
func (p PageViewer) LinkDaysID() string { return elementID("page-link-days", p.ID) }

// LinkDays and MaxLinkDays are the days a link stands unless its maker says,
// and the most it may.
func (p PageViewer) LinkDays() int    { return store.PageLinkDays }
func (p PageViewer) MaxLinkDays() int { return store.MaxPageLinkDays }

// addressed are the ids of the links of the page id whose address the view can
// show again. A view the socket refuses them, as one an agent started from its
// pane is, lists the links without the button.
func (s *Server) addressed(ctx context.Context, id string) map[string]bool {
	addresses, err := preview.LinkAddresses(ctx, s.st, id)
	if err != nil {
		s.log.Warn("web: link addresses", "page", id, "err", err)
	}
	out := map[string]bool{}
	for link := range addresses {
		out[link] = true
	}
	return out
}

// PageLinkMade is the answer to Make a link and to Show address: the link and
// its address. Again says the link was made before.
type PageLinkMade struct {
	Page    string         `json:"page"`
	Title   string         `json:"title"`
	Link    store.PageLink `json:"link"`
	Address string         `json:"address"`
	Again   bool           `json:"again,omitempty"`
}

func (p PageLinkMade) Self() string { return "/pages/" + url.PathEscape(p.Page) }
func (p PageLinkMade) Ends() string { return p.Link.Expires.Local().Format(linkDay) }

// handlePageLinkPost takes the link posts of /pages/<id> to the page b:
// unlink, which takes one link back and lands on the page, and link and
// address, which answer with the address of a link they make or name. A
// refusal redraws the page.
func (s *Server) handlePageLinkPost(w http.ResponseWriter, r *http.Request, b *store.Bead, action string) {
	ctx := r.Context()
	switch {
	case !s.mayLink(ctx, b):
		s.pageAgain(w, r, b.ID, "only the page's originator or an operator makes, reads and takes back its links")
	case action == "unlink":
		s.unlinkPage(w, r, b)
	case action == "address":
		s.showPageLink(w, r, b)
	default:
		s.linkPage(w, r, b)
	}
}

func (s *Server) unlinkPage(w http.ResponseWriter, r *http.Request, b *store.Bead) {
	ctx := r.Context()
	// The store reads an empty id as every link of the page.
	link := r.PostFormValue("link")
	if link == "" {
		s.pageAgain(w, r, b.ID, "no link is named to take back")
		return
	}
	if _, err := s.st.UnlinkPage(ctx, b.ID, link, s.acting(ctx)); err != nil {
		s.pageAgain(w, r, b.ID, err.Error())
		return
	}
	redirect(w, r, "/pages/"+url.PathEscape(b.ID))
}

// showPageLink answers with the address of a link that stands, which only a
// view behind a gateway does, as it makes one (linkPage). No address is put in
// the page's list, which reads itself again and which htmx keeps in the
// browser's history.
func (s *Server) showPageLink(w http.ResponseWriter, r *http.Request, b *store.Bead) {
	ctx := r.Context()
	if s.jwt == nil {
		s.pageAgain(w, r, b.ID, "this view shows no address: a paired device or a view behind a gateway does")
		return
	}
	links, err := s.st.PageLinks(ctx, b.ID)
	if err != nil {
		s.pageAgain(w, r, b.ID, err.Error())
		return
	}
	addresses, err := preview.LinkAddresses(ctx, s.st, b.ID)
	if err != nil {
		s.pageAgain(w, r, b.ID, err.Error())
		return
	}
	id := r.PostFormValue("link")
	i := slices.IndexFunc(links, func(l store.PageLink) bool { return l.ID == id })
	if i < 0 || addresses[id] == "" {
		s.pageAgain(w, r, b.ID, fmt.Sprintf("no address can be shown for link %q", id))
		return
	}
	s.answerLink(w, r, b, PageLinkMade{Link: links[i], Address: addresses[id], Again: true})
}

// answerLink draws a link's address. The answer has no live leaf: reading
// /pages/<id> again at the next event would wipe it.
func (s *Server) answerLink(w http.ResponseWriter, r *http.Request, b *store.Bead, made PageLinkMade) {
	made.Page, made.Title = b.ID, b.Title
	s.respond(w, r, Page{Template: "pagelink", Kind: "bead", Title: b.Title, stream: "seq", Data: made})
}

// linkPage makes a link, which only a view behind a gateway does: its signed
// token says who the person is. On a view with --as, whoever reads the view's
// token file acts as its user, and an agent on the machine runs as the same
// system user, so a link made there would pass round the rule that no agent
// makes one.
//
// The address is in this answer alone: it is written to no log, redirect,
// event or note.
func (s *Server) linkPage(w http.ResponseWriter, r *http.Request, b *store.Bead) {
	ctx := r.Context()
	if s.jwt == nil {
		s.pageAgain(w, r, b.ID, "this view makes no link: make one with yardr page link, or on a card")
		return
	}
	version, err := strconv.Atoi(r.PostFormValue("version"))
	if err != nil {
		s.pageAgain(w, r, b.ID, fmt.Sprintf("%q is no version of the page", r.PostFormValue("version")))
		return
	}
	days, err := strconv.Atoi(r.PostFormValue("days"))
	if err != nil {
		s.pageAgain(w, r, b.ID, fmt.Sprintf("a link to a page stands for 1 to %d days, not %q", store.MaxPageLinkDays, r.PostFormValue("days")))
		return
	}
	link, address, err := preview.MakePageLink(ctx, s.st, b.ID, version, days, s.acting(ctx))
	if err != nil {
		s.pageAgain(w, r, b.ID, err.Error())
		return
	}
	s.answerLink(w, r, b, PageLinkMade{Link: *link, Address: address})
}
