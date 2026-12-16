package reader

import (
	"testing"

	"github.com/abiriadev/ggpdf"
	"github.com/ironpark/ggui"
)

// setText lays s out from (20, 40) of a page, each character 10 wide and
// 12 high and each line 20 below the one before, white space taking room
// but having no Box.
func setText(s string) *ggpdf.Text {
	text := &ggpdf.Text{}
	x, y := 20.0, 40.0
	for _, r := range s {
		c := ggpdf.Char{S: string(r)}
		switch r {
		case '\n':
			text.Chars = append(text.Chars, c)
			x, y = 20, y+20
			continue
		case ' ':
		default:
			c.Box = ggpdf.R(x, y, x+10, y+12)
		}
		text.Chars = append(text.Chars, c)
		x += 10
	}
	return text
}

// on is where a point of a page is in the window.
func (f *fixture) on(t *testing.T, s *session, page int, at ggpdf.Point) ggui.Point {
	t.Helper()
	node, ok := f.p.Semantics().Find(ggui.RoleImage, "Page "+itoa(page+1))
	if !ok {
		t.Fatalf("page %d is not mounted", page+1)
	}
	zoom := f.p.Read(s.view.Zoom())
	return ggui.Pt(node.Full.Origin.X+at.X*zoom, node.Full.Origin.Y+at.Y*zoom)
}

func itoa(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}

// searched runs frames until the search has been through every page.
func (f *fixture) searched(t *testing.T, s *session) found {
	t.Helper()
	f.until(t, "the search to finish", func() bool {
		got := f.p.Read(s.find.found)
		return got.query != "" && got.searched == got.pages
	})
	return f.p.Read(s.find.found)
}

func needles() *fake {
	return &fake{pages: 20, text: map[int]string{
		2:  "a Needle in a haystack",
		9:  "needle\nand NEEDLE",
		15: "one more needle",
	}}
}

func TestFindGoesToTheFirstMatchFromThePageBeingRead(t *testing.T) {
	f := newFixture(t, library{"/books/a.pdf": needles()})
	s := f.open(t, "/books/a.pdf")
	f.p.Do(func(u ggui.UI) { s.view.GoToPage(u, 10) })
	f.p.Frame()

	f.p.Key("cmd+f")
	f.p.Frame()
	f.p.Text("needle")
	got := f.searched(t, s)
	if q := f.p.Read(s.find.query); q != "needle" {
		t.Fatalf("typed into the find bar, the query is %q", q)
	}
	pages := []int{}
	for _, h := range got.hits {
		pages = append(pages, h.page)
	}
	if want := []int{2, 9, 9, 15}; !equal(pages, want) {
		t.Fatalf("hits on pages %v, want %v", pages, want)
	}
	if cur := f.p.Read(s.find.current); cur != 3 {
		t.Errorf("current hit %d, want the one on page 16, the first from page 11 on", cur)
	}
	if label := f.p.Read(ggui.Derived(s.find.count)); label != "4 of 4" {
		t.Errorf("the bar says %q", label)
	}

	// On, round the document, and back.
	f.p.Key("f3")
	if cur := f.p.Read(s.find.current); cur != 0 {
		t.Fatalf("after F3 the current hit is %d, want the first", cur)
	}
	f.p.Frame()
	if at := f.on(t, s, 2, ggpdf.Point{X: 40, Y: 46}); at.Y < 0 || at.Y > 700 {
		t.Errorf("after F3 the hit on page 3 is at %v, out of the window", at)
	}
	f.p.Key("shift+f3")
	if cur := f.p.Read(s.find.current); cur != 3 {
		t.Errorf("after Shift+F3 the current hit is %d, want the last", cur)
	}
}

func TestFindHighlightsTheHitsOfAPage(t *testing.T) {
	f := newFixture(t, library{"/books/a.pdf": needles()})
	s := f.open(t, "/books/a.pdf")
	f.p.Do(func(u ggui.UI) { s.find.open(u); s.find.search(u, "NEEDLE") })
	f.searched(t, s)
	all, current := s.find.on(9)
	if got := f.p.Read(all); len(got) != 2 || got[0] != ggpdf.R(20, 40, 80, 52) || got[1] != ggpdf.R(60, 60, 120, 72) {
		t.Errorf("the hits on page 10 cover %v", got)
	}
	f.p.Do(func(u ggui.UI) { s.find.goTo(u, 2) })
	if got := f.p.Read(current); len(got) != 1 || got[0] != ggpdf.R(60, 60, 120, 72) {
		t.Errorf("the current hit on page 10 covers %v", got)
	}

	// Closed, the bar hides them, and opened again shows them.
	f.p.Do(s.find.close)
	if got := f.p.Read(all); got != nil {
		t.Errorf("with the bar closed the page shows %v", got)
	}
	f.p.Do(s.find.open)
	if got := f.p.Read(all); len(got) != 2 {
		t.Errorf("with the bar open again the page shows %v", got)
	}
}

func TestFindForNothing(t *testing.T) {
	f := newFixture(t, library{"/books/a.pdf": needles()})
	s := f.open(t, "/books/a.pdf")
	f.p.Do(func(u ggui.UI) { s.find.open(u); s.find.search(u, "haystacks") })
	f.searched(t, s)
	if label := f.p.Read(ggui.Derived(s.find.count)); label != "No matches" {
		t.Errorf("the bar says %q", label)
	}
	f.p.Do(func(u ggui.UI) { s.find.step(u, 1) })
	f.p.Do(func(u ggui.UI) { s.find.search(u, "  ") })
	if got := f.p.Read(s.find.found); got.query != "" || len(got.hits) != 0 {
		t.Errorf("a blank query found %+v", got)
	}
}

func equal(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
