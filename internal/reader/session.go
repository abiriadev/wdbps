package reader

import (
	"context"
	"fmt"
	"image/color"
	"path/filepath"

	"github.com/abiriadev/ggpdf"
	"github.com/abiriadev/ggpdf/pdfview"
	"github.com/abiriadev/wdbps/internal/recent"
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	"github.com/ironpark/ggui/widget"
)

// session is a document being read.
type session struct {
	r    *Reader
	path string
	doc  ggpdf.Document
	view *pdfview.View
	// left is where the document was left the last time it was read.
	left recent.Entry
	// placed says that the document has been put where it was left, which
	// waits for its pages to be laid out.
	placed bool
	// outline is the document's table of contents, nil while it is read
	// and for a document with none.
	outline *ggui.StateValue[[]node]
	// back is the pages a jump was made from, the latest last.
	back *ggui.StateValue[[]int]
	// texts is the text of the pages read so far, for find and selected.
	texts *texts
	find  *finder
	// selected is the text selected.
	selected *ggui.StateValue[selection]
	// marks are the annotations.
	marks *marks
}

// Zooms the toolbar and the keyboard step by.
const zoomStep = 1.25

var (
	deskFill = color.Gray{Y: 0x52}
	linkFill = color.NRGBA{R: 40, G: 110, B: 255, A: 28}
)

func newSession(r *Reader, left recent.Entry, doc ggpdf.Document) *session {
	s := &session{
		r:        r,
		path:     left.Path,
		doc:      doc,
		view:     pdfview.New(doc),
		left:     left,
		outline:  ggui.State([]node(nil)),
		back:     ggui.State([]int(nil)),
		texts:    newTexts(doc),
		selected: ggui.State(noSelection),
	}
	s.find = newFinder(s)
	s.marks = newMarks(s)
	s.view.SetOverlay(s.overlay)
	return s
}

func (s *session) build() ggui.Widget {
	return ggui.Component(func(b ggui.Build) ggui.Widget {
		port := b.Port()
		ctx, cancel := context.WithCancel(context.Background())
		b.OnCleanup(cancel)
		b.OnCleanup(s.find.stop)
		go func() {
			if items, err := s.doc.Outline(ctx); err == nil && len(items) > 0 {
				port.Post(func(u ggui.UI) { u.Set(s.outline, nodes(items, "")) })
			}
		}()

		view := s.view
		// Where it was left, once there is a window to fit a zoom to.
		b.Watch(view.Window(), func(u ggui.UI, window ggui.Size) ggui.Cleanup {
			if s.placed || window.W <= 0 || window.H <= 0 {
				return nil
			}
			s.placed = true
			if s.left.Zoom > 0 {
				view.SetZoom(u, s.left.Zoom)
			} else {
				view.ZoomToWidth(u)
			}
			view.GoToPage(u, min(max(s.left.Page, 0), view.NumPages()-1))
			return nil
		})
		// And kept where it is, for the next time.
		type place struct {
			page int
			zoom float64
		}
		at := ggui.Combine(view.Current(), view.Zoom(), func(page int, zoom float64) place { return place{page, zoom} })
		b.Watch(at, func(u ggui.UI, at place) ggui.Cleanup {
			if s.placed {
				s.r.recent.Left(s.path, at.page, at.zoom)
			}
			return nil
		})

		// The title says when there are changes to save.
		b.Watch(s.marks.dirty, func(u ggui.UI, dirty bool) ggui.Cleanup {
			if w := ggui.CurrentWindow(); w != nil {
				w.SetTitle(s.title(dirty) + " - wdbps")
			}
			return nil
		})

		body := ggui.View(s.r.outline, func(shown bool) ggui.Widget {
			pages := widget.Box(view.Pages()).Fill(deskFill)
			if !shown {
				return pages
			}
			return ui.Resizable(s.r.split, s.sidebar(), pages).MinSizes(160, 320).Name("Outline width")
		})
		content := widget.Column(
			s.toolbar(),
			ggui.If(s.find.shown, func() ggui.Widget {
				return widget.Column(ui.Divider(), s.find.bar()).Stretch()
			}),
			ggui.If(ggui.Map(s.marks.chosen, func(c pick) bool { return c.page >= 0 }), func() ggui.Widget {
				return widget.Column(ui.Divider(), s.marks.panel()).Stretch()
			}),
			ui.Divider(),
			widget.Expanded(body),
		).Stretch()
		return s.shortcuts(content)
	})
}

// toolbar is the row above the pages.
func (s *session) toolbar() ggui.Widget {
	view := s.view
	current := view.Current()
	page := ggui.Bind(
		func(r ggui.Read) float64 { return float64(r.Get(current) + 1) },
		func(u ggui.UI, page float64) { s.jump(u, ggpdf.Target{Page: int(page) - 1}) },
	)
	zoom := ggui.Map(view.Zoom(), func(zoom float64) string { return fmt.Sprintf("%.0f%%", zoom*100) })
	hasBack := ggui.Map(s.back, func(back []int) bool { return len(back) > 0 })
	return widget.Box(widget.Row(
		icon(icons.PanelLeft, "Outline", func(u ggui.UI) { u.Set(s.r.outline, !u.Peek(s.r.outline)) }),
		ui.Button("Open...", s.r.choose).Ghost(),
		widget.Box(ui.Divider().Vertical()).Height(20),
		icon(icons.ChevronLeft, "Previous page", func(u ggui.UI) { s.turn(u, -1) }),
		widget.Box(ui.NumberInput(page).Range(1, float64(view.NumPages())).Name("Page")).Width(120),
		widget.Text(fmt.Sprintf("/ %d", view.NumPages())),
		icon(icons.ChevronRight, "Next page", func(u ggui.UI) { s.turn(u, 1) }),
		ggui.If(hasBack, func() ggui.Widget {
			return ui.Button("Back", s.goBack).Ghost().Icon(icons.RoleSpec(icons.Undo))
		}),
		widget.Spacer(),
		widget.TextOf(ggui.Map(s.marks.dirty, s.title)).NoWrap(),
		widget.Spacer(),
		icon(icons.Minus, "Zoom out", func(u ggui.UI) { view.ZoomBy(u, 1/zoomStep) }),
		widget.Box(widget.TextOf(zoom)).Width(48),
		icon(icons.Plus, "Zoom in", func(u ggui.UI) { view.ZoomBy(u, zoomStep) }),
		ui.Button("Fit width", view.ZoomToWidth).Ghost(),
		ui.Button("Fit page", view.ZoomToPage).Ghost(),
		widget.Box(ui.Divider().Vertical()).Height(20),
		icon(icons.Search, "Find", s.find.open),
		s.marks.tools(),
	).Space(0.5).Align(widget.AlignCenter)).Pad(4, 8)
}

// icon is a toolbar button that shows an icon, named for what it does.
func icon(role icons.Role, name string, act ggui.Action) ggui.Widget {
	return ui.Tooltip(ui.ButtonWith(ui.Icon(role), act).Ghost().Size(ui.ButtonIconSmall).Name(name), name)
}

// sidebar is the outline beside the pages.
func (s *session) sidebar() ggui.Widget {
	content := ggui.View(s.outline, func(roots []node) ggui.Widget {
		if len(roots) == 0 {
			return widget.Box(ui.Caption("This document has no outline.")).Pad(12)
		}
		return ui.Tree(s.outline,
			func(n node) string { return n.key },
			func(n node) []node { return n.kids },
			func(n ggui.Readable[node]) ggui.Widget {
				return widget.TextOf(ggui.Map(n, func(n node) string { return n.title })).NoWrap()
			},
		).RowName(func(n node) string { return n.title }).
			OnSelect(func(n node) { ggui.RunAction(func(u ggui.UI) { s.follow(u, n.target, n.uri) }) })
	})
	return content
}

// shortcuts are the keys that read the document.
func (s *session) shortcuts(content ggui.Widget) ggui.Widget {
	view := s.view
	do := func(act ggui.Action) func() { return func() { ggui.RunAction(act) } }
	return widget.Shortcut(content, ggui.MustChord("cmd+="), do(func(u ggui.UI) { view.ZoomBy(u, zoomStep) })).
		Add(ggui.MustChord("cmd+minus"), do(func(u ggui.UI) { view.ZoomBy(u, 1/zoomStep) })).
		Add(ggui.MustChord("cmd+0"), do(view.ZoomToWidth)).
		Add(ggui.MustChord("pageup"), do(func(u ggui.UI) { s.turn(u, -1) })).
		Add(ggui.MustChord("pagedown"), do(func(u ggui.UI) { s.turn(u, 1) })).
		Add(ggui.MustChord("home"), do(func(u ggui.UI) { s.jump(u, ggpdf.Target{Page: 0}) })).
		Add(ggui.MustChord("end"), do(func(u ggui.UI) { s.jump(u, ggpdf.Target{Page: view.NumPages() - 1}) })).
		Add(ggui.MustChord("alt+left"), do(s.goBack)).
		Add(ggui.MustChord("f9"), do(func(u ggui.UI) { u.Set(s.r.outline, !u.Peek(s.r.outline)) })).
		Add(ggui.MustChord("cmd+f"), do(s.find.open)).
		Add(ggui.MustChord("f3"), do(func(u ggui.UI) { s.find.step(u, 1) })).
		Add(ggui.MustChord("shift+f3"), do(func(u ggui.UI) { s.find.step(u, -1) })).
		Add(ggui.MustChord("cmd+g"), do(func(u ggui.UI) { s.find.step(u, 1) })).
		Add(ggui.MustChord("cmd+shift+g"), do(func(u ggui.UI) { s.find.step(u, -1) })).
		Add(ggui.MustChord("cmd+c"), do(s.copySelection)).
		Add(ggui.MustChord("cmd+a"), do(s.selectPage)).
		Add(ggui.MustChord("escape"), do(func(u ggui.UI) {
			u.Set(s.selected, noSelection)
			s.marks.unchoose(u)
		})).
		Add(ggui.MustChord("delete"), do(s.marks.remove)).
		Add(ggui.MustChord("backspace"), do(s.marks.remove)).
		Add(ggui.MustChord("cmd+s"), do(func(u ggui.UI) { s.marks.save(u, nil) })).
		Add(ggui.MustChord("cmd+w"), do(s.r.Close))
}

// title is the name of the document, marked while it has changes to
// save.
func (s *session) title(dirty bool) string {
	name := filepath.Base(s.path)
	if dirty {
		return "*" + name
	}
	return name
}

// turn goes by pages from the current one.
func (s *session) turn(u ggui.UI, by int) {
	page := min(max(u.Peek(s.view.Current())+by, 0), s.view.NumPages()-1)
	s.view.GoToPage(u, page)
}

// jump goes to a place in the document and keeps the page it went from,
// for goBack.
func (s *session) jump(u ggui.UI, t ggpdf.Target) {
	if t.Page < 0 || t.Page >= s.view.NumPages() {
		return
	}
	from := u.Peek(s.view.Current())
	back := u.Peek(s.back)
	if len(back) == 0 || back[len(back)-1] != from {
		u.Set(s.back, append(back[:len(back):len(back)], from))
	}
	s.view.GoTo(u, t)
}

// goBack goes back to the page the last jump was made from.
func (s *session) goBack(u ggui.UI) {
	back := u.Peek(s.back)
	if len(back) == 0 {
		return
	}
	u.Set(s.back, back[:len(back)-1])
	s.view.GoToPage(u, back[len(back)-1])
}

// follow goes where a link or an outline entry leads: a place in the
// document, or a page outside it.
func (s *session) follow(u ggui.UI, t ggpdf.Target, uri string) {
	switch {
	case t.Page >= 0:
		s.jump(u, t)
	case uri != "" && s.r.browse != nil:
		go s.r.browse(uri)
	}
}

// overlay is what lies over a page near the window: what a search found
// on it, the text selected, the annotation chosen, and its links; a tap
// on a link follows it, a tap on an annotation chooses it, and a drag
// selects text.
func (s *session) overlay(page int) ggui.Widget {
	return ggui.Component(func(b ggui.Build) ggui.Widget {
		links := ggui.State([]ggpdf.Link(nil))
		text := ggui.State[*ggpdf.Text](nil)
		ctx, cancel := context.WithCancel(context.Background())
		b.OnCleanup(cancel)
		port := b.Port()
		port.Post(func(u ggui.UI) { s.marks.load(u, page) })
		go func() {
			if loaded, err := s.doc.Links(ctx, page); err == nil {
				port.Post(func(u ggui.UI) { u.Set(links, loaded) })
			}
			if loaded, err := s.texts.page(ctx, page); err == nil {
				port.Post(func(u ggui.UI) { u.Set(text, loaded) })
			}
		}()
		areas := ggui.Map(links, func(links []ggpdf.Link) []ggpdf.Rect {
			areas := make([]ggpdf.Rect, len(links))
			for i, link := range links {
				areas[i] = link.Area
			}
			return areas
		})
		hits, current := s.find.on(page)
		return widget.Stack().Expand().
			Over(pdfview.Highlights(s.view, hits, hitFill)).
			Over(pdfview.Highlights(s.view, current, currentFill)).
			Over(pdfview.Highlights(s.view, s.selectionOn(page, text), selectionFill)).
			Over(pdfview.Highlights(s.view, s.marks.chosenOn(page), chosenFill)).
			Over(pdfview.Highlights(s.view, areas, linkFill)).
			Over(pdfview.Pointer(s.view, s.pointer(page, text, links)))
	})
}

// close closes the document once what was asked of it is done. It runs
// on the UI goroutine, once the session is gone from the window.
func (s *session) close() {
	done := s.marks.stop()
	go func() {
		<-done
		s.doc.Close()
	}()
}
