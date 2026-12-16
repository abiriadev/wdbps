package reader

import (
	"testing"

	"github.com/abiriadev/ggpdf"
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/platform"
)

func TestADragSelectsTextAndCopiesIt(t *testing.T) {
	doc := &fake{pages: 3, text: map[int]string{0: "hello world\nsecond line"}}
	f := newFixture(t, library{"/books/a.pdf": doc})
	clip := &platform.MemoryClipboard{}
	f.p.SetClipboard(clip)
	s := f.open(t, "/books/a.pdf")
	f.until(t, "the text of the first page", func() bool { _, ok := s.texts.cached(0); return ok })

	// From the left of the h to the right of the o of hello.
	from, to := f.on(t, s, 0, ggpdf.Point{X: 21, Y: 46}), f.on(t, s, 0, ggpdf.Point{X: 69, Y: 46})
	f.p.Press(from)
	f.p.Move(to)
	f.p.Release(to)
	if got := f.p.Read(s.selected); got.page != 0 || got.run() != (ggpdf.Match{First: 0, End: 5}) {
		t.Fatalf("selected %+v, want the first five characters of page 1", got)
	}
	f.p.Key("cmd+c")
	if got := clip.Read(); got != "hello" {
		t.Errorf("copied %q", got)
	}

	// On into the next line, from the anchor, with Shift.
	ext := f.on(t, s, 0, ggpdf.Point{X: 66, Y: 66})
	f.p.ClickWith(ext, ggui.Mods{Shift: true})
	f.p.Key("cmd+c")
	if got := clip.Read(); got != "hello world\nsecon" {
		t.Errorf("after a Shift+click copied %q", got)
	}

	// A click elsewhere selects nothing; Escape too.
	f.p.Click(from)
	if got := f.p.Read(s.selected); !got.empty() {
		t.Errorf("after a click the selection is %+v", got)
	}
	f.p.Key("cmd+a")
	if got := f.p.Read(s.selected); got.run() != (ggpdf.Match{First: 0, End: 23}) {
		t.Errorf("Cmd+A selected %+v, want the whole page", got)
	}
	f.p.Key("escape")
	if got := f.p.Read(s.selected); !got.empty() {
		t.Errorf("after Escape the selection is %+v", got)
	}
}

func TestATapOnALinkFollowsIt(t *testing.T) {
	doc := &fake{pages: 10, text: map[int]string{0: "see page nine"},
		links: map[int][]ggpdf.Link{0: {{Area: ggpdf.R(20, 40, 150, 52), Target: ggpdf.Target{Page: 8}}}}}
	f := newFixture(t, library{"/books/a.pdf": doc})
	s := f.open(t, "/books/a.pdf")
	f.until(t, "the links of the first page", func() bool { _, ok := s.texts.cached(0); return ok })
	f.p.Frame()

	at := f.on(t, s, 0, ggpdf.Point{X: 50, Y: 46})
	// A drag from a link selects nothing and goes nowhere.
	f.p.Press(at)
	f.p.Move(at.Add(ggui.Pt(40, 0)))
	f.p.Release(at.Add(ggui.Pt(40, 0)))
	if got, page := f.p.Read(s.selected), f.p.Read(s.view.Current()); !got.empty() || page != 0 {
		t.Fatalf("a drag from the link selected %+v and went to page %d", got, page+1)
	}
	f.p.Click(at)
	f.p.Frame()
	if page := f.p.Read(s.view.Current()); page != 8 {
		t.Errorf("a tap on the link went to page %d, want page 9", page+1)
	}
}
