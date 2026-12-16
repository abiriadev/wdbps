package reader

import (
	"context"
	"fmt"
	"image/color"
	"slices"
	"strings"

	"github.com/abiriadev/ggpdf"
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	"github.com/ironpark/ggui/widget"
)

var (
	hitFill     = color.NRGBA{R: 255, G: 210, B: 0, A: 90}
	currentFill = color.NRGBA{R: 255, G: 120, B: 0, A: 130}
)

// finder is the search of a document: the bar that asks for it and what
// it found. Its methods that take a ggui.UI run on the UI goroutine.
type finder struct {
	s *session
	// shown says whether the bar is shown, and with it what was found.
	shown *ggui.StateValue[bool]
	query *ggui.StateValue[string]
	found *ggui.StateValue[found]
	// current is the hit of found the bar is at, -1 for none.
	current *ggui.StateValue[int]
	focus   ggui.FocusRef

	// runs counts the searches started, so that what an older one finds
	// is dropped, and cancel stops the one running.
	runs   int
	cancel context.CancelFunc
	// before is how many hits found has above the page the search
	// started from, which come in last and move current down.
	before int
}

// found is what a search has found so far.
type found struct {
	query string
	// hits are in the order of the document.
	hits []hit
	// searched is how many pages have been searched, of pages.
	searched, pages int
}

// hit is one place the query was found: the areas of a page it covers,
// one for each line.
type hit struct {
	page  int
	areas []ggpdf.Rect
}

func newFinder(s *session) *finder {
	return &finder{
		s:       s,
		shown:   ggui.State(false),
		query:   ggui.State(""),
		found:   ggui.State(found{}),
		current: ggui.State(-1),
	}
}

// open shows the bar and puts the keyboard in it.
func (f *finder) open(u ggui.UI) {
	u.Set(f.shown, true)
	f.focus.Focus()
}

// close hides the bar and what was found, which open shows again.
func (f *finder) close(u ggui.UI) { u.Set(f.shown, false) }

// stop stops the search running, as the document is closed.
func (f *finder) stop() {
	f.runs++
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
}

// search looks for query through the document, in place of what was
// looked for before. It searches from the page being read to the end and
// then from the start, and goes to the first hit at or after that page.
func (f *finder) search(u ggui.UI, query string) {
	f.stop()
	run := f.runs
	f.before = 0
	u.Set(f.current, -1)
	pages := f.s.view.NumPages()
	if strings.TrimSpace(query) == "" {
		u.Set(f.found, found{})
		return
	}
	u.Set(f.found, found{query: query, pages: pages})
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	from := u.Peek(f.s.view.Current())
	port, texts := f.s.r.port, f.s.texts
	go func() {
		defer cancel()
		// Those from the page being read on, and those above it.
		var after, before []hit
		for i := range pages {
			page := (from + i) % pages
			text, err := texts.page(ctx, page)
			if ctx.Err() != nil {
				return
			}
			var here []hit
			if err == nil {
				for _, m := range text.Find(query) {
					if areas := text.Areas(m); len(areas) > 0 {
						here = append(here, hit{page: page, areas: areas})
					}
				}
			}
			if page >= from {
				after = append(after, here...)
			} else {
				before = append(before, here...)
			}
			if len(here) == 0 && (i+1)%16 != 0 && i != pages-1 {
				continue
			}
			hits := slices.Concat(before, after)
			searched, above := i+1, len(before)
			port.Post(func(u ggui.UI) {
				if f.runs != run {
					return
				}
				f.post(u, found{query: query, hits: hits, searched: searched, pages: pages}, above)
			})
		}
	}()
}

// post takes in what a search has found so far, above of its hits from
// above the page it started from.
func (f *finder) post(u ggui.UI, got found, above int) {
	u.Set(f.found, got)
	current := u.Peek(f.current)
	if current >= 0 {
		// Hits from above the page it started from came in ahead of it.
		u.Set(f.current, current+above-f.before)
	}
	f.before = above
	if current < 0 && len(got.hits) > above {
		// The first hit from the page being read on.
		f.goTo(u, above)
	} else if current < 0 && got.searched == got.pages && len(got.hits) > 0 {
		f.goTo(u, 0)
	}
}

// step goes by hits from the current one, round the document.
func (f *finder) step(u ggui.UI, by int) {
	n := len(u.Peek(f.found).hits)
	if n == 0 {
		return
	}
	current := u.Peek(f.current)
	if current < 0 && by > 0 {
		current = -1
	} else if current < 0 {
		current = 0
	}
	f.goTo(u, ((current+by)%n+n)%n)
}

// goTo makes hit i the current one and shows it.
func (f *finder) goTo(u ggui.UI, i int) {
	h := u.Peek(f.found).hits[i]
	u.Set(f.current, i)
	area := h.areas[0]
	for _, a := range h.areas[1:] {
		area = area.Union(a)
	}
	f.s.view.Reveal(u, h.page, area)
}

// count is what the bar says of what was found.
func (f *finder) count(r ggui.Read) string {
	got, current := r.Get(f.found), r.Get(f.current)
	switch {
	case got.query == "":
		return ""
	case len(got.hits) == 0 && got.searched < got.pages:
		return fmt.Sprintf("Searching... %d/%d", got.searched, got.pages)
	case len(got.hits) == 0:
		return "No matches"
	case current < 0:
		return fmt.Sprintf("%d matches", len(got.hits))
	}
	more := ""
	if got.searched < got.pages {
		more = "+"
	}
	return fmt.Sprintf("%d of %d%s", current+1, len(got.hits), more)
}

// bar is the row the query is typed in, below the toolbar.
func (f *finder) bar() ggui.Widget {
	query := ggui.Bind(
		func(r ggui.Read) string { return r.Get(f.query) },
		func(u ggui.UI, q string) {
			u.Set(f.query, q)
			f.search(u, q)
		},
	)
	field := ui.TextField(query).Placeholder("Find in document").Name("Find").
		OnSubmit(func(string) { ggui.RunAction(func(u ggui.UI) { f.step(u, 1) }) }).
		OnKey(func(ev ggui.KeyEvent) bool {
			if ev.Kind != ggui.KeyPress {
				return false
			}
			// The field keeps keys without a modifier from the shortcuts,
			// F3 among them.
			switch {
			case (ev.Key == ggui.KeyEnter || ev.Key == ggui.KeyF3) && ev.Mods.Shift:
				ggui.RunAction(func(u ggui.UI) { f.step(u, -1) })
				return true
			case ev.Key == ggui.KeyF3 && ev.Mods == (ggui.Mods{}):
				ggui.RunAction(func(u ggui.UI) { f.step(u, 1) })
				return true
			case ev.Key == ggui.KeyEscape && ev.Mods == (ggui.Mods{}):
				ggui.RunAction(f.close)
				return true
			}
			return false
		})
	return widget.Box(widget.Row(
		ui.Icon(icons.Search),
		// A field takes the width it is offered; the count and buttons follow it.
		widget.Box(f.focus.Attach(field)).Width(280),
		widget.TextOf(ggui.Derived(f.count)).NoWrap(),
		icon(icons.ChevronUp, "Previous match", func(u ggui.UI) { f.step(u, -1) }),
		icon(icons.ChevronDown, "Next match", func(u ggui.UI) { f.step(u, 1) }),
		widget.Spacer(),
		icon(icons.Close, "Close find bar", f.close),
	).Space(0.5).Align(widget.AlignCenter)).Pad(4, 8)
}

// on is what was found on a page, while the bar is shown: every hit, and
// the current one if it is there.
func (f *finder) on(page int) (all, current ggui.Source[[]ggpdf.Rect]) {
	all = ggui.Derived(func(r ggui.Read) []ggpdf.Rect {
		if !r.Get(f.shown) {
			return nil
		}
		var out []ggpdf.Rect
		for _, h := range r.Get(f.found).hits {
			if h.page == page {
				out = append(out, h.areas...)
			}
		}
		return out
	})
	current = ggui.Derived(func(r ggui.Read) []ggpdf.Rect {
		hits, i := r.Get(f.found).hits, r.Get(f.current)
		if !r.Get(f.shown) || i < 0 || i >= len(hits) || hits[i].page != page {
			return nil
		}
		return hits[i].areas
	})
	return all, current
}
