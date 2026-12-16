package reader

import (
	"image/color"

	"github.com/abiriadev/ggpdf"
	"github.com/ironpark/ggui"
)

var selectionFill = color.NRGBA{R: 40, G: 110, B: 255, A: 80}

// selection is text chosen on a page: the characters between the caret
// the drag started at and the one it is at, which come in either order.
type selection struct {
	// page is the page, -1 for no selection.
	page          int
	anchor, caret int
}

// noSelection is the selection of nothing.
var noSelection = selection{page: -1}

// run is the characters selected.
func (s selection) run() ggpdf.Match {
	return ggpdf.Match{First: min(s.anchor, s.caret), End: max(s.anchor, s.caret)}
}

// empty says whether nothing is selected.
func (s selection) empty() bool { return s.page < 0 || s.anchor == s.caret }

// selectionOn is the areas of what is selected on page.
func (s *session) selectionOn(page int, text ggui.Readable[*ggpdf.Text]) ggui.Source[[]ggpdf.Rect] {
	return ggui.Derived(func(r ggui.Read) []ggpdf.Rect {
		sel, t := r.Get(s.selected), r.Get(text)
		if sel.empty() || sel.page != page || t == nil {
			return nil
		}
		return t.Areas(sel.run())
	})
}

// selectedText is the text selected, empty for none or while the page's
// text has not been read.
func (s *session) selectedText(u ggui.UI) string {
	sel := u.Peek(s.selected)
	if sel.empty() {
		return ""
	}
	text, ok := s.texts.cached(sel.page)
	if !ok {
		return ""
	}
	return text.Slice(sel.run())
}

// copySelection puts the text selected on the clipboard.
func (s *session) copySelection(u ggui.UI) {
	if text := s.selectedText(u); text != "" {
		ggui.CurrentClipboard().Write(text)
	}
}

// selectPage selects all the text of the page being read.
func (s *session) selectPage(u ggui.UI) {
	page := u.Peek(s.view.Current())
	if text, ok := s.texts.cached(page); ok {
		u.Set(s.selected, selection{page: page, anchor: 0, caret: len(text.Chars)})
	}
}

// press is a press of the button on a page: where, whether it went onto a
// link, and whether it has moved far enough to be a drag.
type press struct {
	at    ggui.Point
	link  *ggpdf.Link
	moved bool
}

// dragSlop is how far the pointer moves before a press is a drag, in
// logical pixels.
const dragSlop = 3

// pointer handles the pointer over page: a tap on a link follows it, and
// a drag anywhere else selects text. text and links are the page's, nil
// and empty while they are read.
func (s *session) pointer(page int, text ggui.Readable[*ggpdf.Text], links ggui.Readable[[]ggpdf.Link]) func(ggui.UI, ggui.PointerEvent, ggpdf.Point) bool {
	var held press
	return func(u ggui.UI, ev ggui.PointerEvent, at ggpdf.Point) bool {
		switch ev.Kind {
		case ggui.PointerDown:
			if ev.Button != ggui.MouseButtonLeft {
				return false
			}
			held = press{at: ev.Pos}
			if link, ok := ggpdf.LinkAt(u.Peek(links), at); ok {
				held.link = &link
				return true
			}
			t := u.Peek(text)
			if t == nil {
				return false
			}
			caret := t.CaretAt(at)
			if sel := u.Peek(s.selected); ev.Mods.Shift && sel.page == page {
				u.Set(s.selected, selection{page: page, anchor: sel.anchor, caret: caret})
			} else {
				u.Set(s.selected, selection{page: page, anchor: caret, caret: caret})
			}
			return true
		case ggui.PointerDrag:
			if d := ev.Pos.Sub(held.at); d.X*d.X+d.Y*d.Y > dragSlop*dragSlop {
				held.moved = true
			}
			sel, t := u.Peek(s.selected), u.Peek(text)
			if held.link != nil || !held.moved || t == nil || sel.page != page {
				return true
			}
			u.Set(s.selected, selection{page: page, anchor: sel.anchor, caret: t.CaretAt(at)})
			return true
		case ggui.PointerTap:
			switch {
			case held.moved:
			case held.link != nil:
				s.follow(u, held.link.Target, held.link.URI)
			default:
				s.marks.choose(u, page, at)
			}
			return true
		case ggui.PointerUp:
			return true
		}
		return false
	}
}
