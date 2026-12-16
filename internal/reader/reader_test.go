package reader

import (
	"context"
	"errors"
	"image"
	"math"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/abiriadev/ggpdf"
	"github.com/abiriadev/wdbps/internal/recent"
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/platform"
)

// fake is a document of blank pages, 200 by 300 points each.
type fake struct {
	pages   int
	outline []ggpdf.OutlineItem
	links   map[int][]ggpdf.Link
	// text is the text of pages, laid out by setText.
	text map[int]string

	mu     sync.Mutex
	closed bool
	// marks are the annotations of pages, and saves the times it was
	// saved; under mu.
	marks map[int][]ggpdf.Annotation
	saves int
	last  int // the last ID given
	// gate, when it is not nil, holds each add and save until it is
	// sent on or closed.
	gate chan struct{}
	// numbered gives annotations IDs by their place, "#0" on, as PDFium
	// does those without a name of their own.
	numbered bool
}

func (f *fake) NumPages() int                    { return f.pages }
func (f *fake) PageSize(int) (ggpdf.Size, error) { return ggpdf.Size{W: 200, H: 300}, nil }
func (f *fake) Text(_ context.Context, page int) (*ggpdf.Text, error) {
	return setText(f.text[page]), nil
}
func (f *fake) Outline(context.Context) ([]ggpdf.OutlineItem, error) { return f.outline, nil }
func (f *fake) Links(_ context.Context, page int) ([]ggpdf.Link, error) {
	return f.links[page], nil
}

func (f *fake) Render(_ context.Context, _ int, scale float64) (*image.RGBA, error) {
	return image.NewRGBA(image.Rect(0, 0, int(200*scale), int(300*scale))), nil
}

func (f *fake) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fake) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

// library opens the fakes it holds by path, and fails for any other.
type library map[string]*fake

func (l library) open(_ context.Context, path string) (ggpdf.Document, error) {
	if f, ok := l[path]; ok {
		return f, nil
	}
	return nil, errors.New("no such file")
}

type fixture struct {
	r      *Reader
	p      *ggui.Probe
	recent *recent.List
	dialog *platform.StubFilePicker
}

func newFixture(t *testing.T, docs library) *fixture {
	t.Helper()
	list, err := recent.Load(filepath.Join(t.TempDir(), "recent.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := New(Options{Open: docs.open, Recent: list})
	p := ggui.NewProbe(ggui.Component(r.Build), ggui.Sz(1000, 700))
	t.Cleanup(func() { p.Close(); list.Save() })
	dialog := p.Dialogs().(*platform.StubFilePicker)
	r.SetDialogs(dialog)
	p.Frame()
	return &fixture{r: r, p: p, recent: list, dialog: dialog}
}

// until runs frames until done, for what a goroutine posts back.
func (f *fixture) until(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		f.p.Frame()
		time.Sleep(time.Millisecond)
	}
	f.p.Frame()
}

func (f *fixture) open(t *testing.T, path string) *session {
	t.Helper()
	f.p.Do(func(u ggui.UI) { f.r.Open(u, path) })
	f.until(t, "the document to open", func() bool {
		s := f.p.Read(f.r.reading)
		return s != nil && s.path == path && s.placed
	})
	return f.p.Read(f.r.reading)
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestANewDocumentOpensFittedToTheWidth(t *testing.T) {
	f := newFixture(t, library{"/books/a.pdf": {pages: 20}})
	s := f.open(t, "/books/a.pdf")
	if got, want := f.p.Read(s.view.Zoom()), s.view.FitWidth(f.p.Read(s.view.Window()).W); !near(got, want) {
		t.Errorf("zoom %v, want the width's %v", got, want)
	}
	if got := f.p.Read(s.view.Current()); got != 0 {
		t.Errorf("opened at page %d, want the first", got)
	}
	if e, ok := f.recent.Find("/books/a.pdf"); !ok || e.Path != "/books/a.pdf" {
		t.Errorf("not in the recent list: %+v", e)
	}
}

func TestADocumentOpensWhereItWasLeft(t *testing.T) {
	f := newFixture(t, library{"/books/a.pdf": {pages: 20}})
	f.recent.Opened("/books/a.pdf", time.Now())
	f.recent.Left("/books/a.pdf", 12, 1.5)
	s := f.open(t, "/books/a.pdf")
	if got := f.p.Read(s.view.Zoom()); !near(got, 1.5) {
		t.Errorf("zoom %v, want 1.5", got)
	}
	if got := f.p.Read(s.view.Current()); got != 12 {
		t.Errorf("opened at page %d, want 12", got)
	}

	// Where it is now is kept for the next time.
	f.p.Do(func(u ggui.UI) { s.turn(u, 3) })
	f.p.Frame()
	if e, _ := f.recent.Find("/books/a.pdf"); e.Page != 15 {
		t.Errorf("kept page %d, want 15", e.Page)
	}
}

func TestAnotherDocumentTakesThePlaceOfTheFirst(t *testing.T) {
	a, b := &fake{pages: 3}, &fake{pages: 5}
	f := newFixture(t, library{"/books/a.pdf": a, "/books/b.pdf": b})
	f.open(t, "/books/a.pdf")
	f.open(t, "/books/b.pdf")
	f.until(t, "the first document to close", a.isClosed)
	if b.isClosed() {
		t.Error("the document being read was closed")
	}
	if got := f.recent.Entries(); len(got) != 2 || got[0].Path != "/books/b.pdf" {
		t.Errorf("recent %+v", got)
	}
}

func TestADocumentThatWillNotOpenIsSaid(t *testing.T) {
	a := &fake{pages: 3}
	f := newFixture(t, library{"/books/a.pdf": a})
	f.open(t, "/books/a.pdf")
	f.p.Do(func(u ggui.UI) { f.r.Open(u, "/books/missing.pdf") })
	f.until(t, "the failure", func() bool { return f.p.Read(f.r.status).failed != "" })
	if got := f.p.Read(f.r.status).failed; got != "Could not open missing.pdf: no such file" {
		t.Errorf("status %q", got)
	}
	if s := f.p.Read(f.r.reading); s == nil || s.path != "/books/a.pdf" || a.isClosed() {
		t.Error("the document being read did not stay")
	}
	f.p.Tap("Dismiss")
	if got := f.p.Read(f.r.status); got != (status{}) {
		t.Errorf("status after Dismiss %+v", got)
	}
}

func TestTheOutlineJumpsAndBackReturns(t *testing.T) {
	doc := &fake{pages: 30, outline: []ggpdf.OutlineItem{
		{Title: "Introduction", Target: ggpdf.Target{Page: 2}},
		{Title: "Chapter 1", Target: ggpdf.Target{Page: 10}, Children: []ggpdf.OutlineItem{
			{Title: "Section 1.1", Target: ggpdf.Target{Page: 11}},
		}},
	}}
	f := newFixture(t, library{"/books/a.pdf": doc})
	s := f.open(t, "/books/a.pdf")
	f.until(t, "the outline", func() bool { return len(f.p.Read(s.outline)) == 2 })

	f.p.Tap("Chapter 1")
	f.p.Frame()
	if got := f.p.Read(s.view.Current()); got != 10 {
		t.Fatalf("after the outline's Chapter 1 the page is %d, want 10", got)
	}
	f.p.Tap("Back")
	f.p.Frame()
	if got := f.p.Read(s.view.Current()); got != 0 {
		t.Errorf("Back went to page %d, want the first", got)
	}
	if got := f.p.Read(s.back); len(got) != 0 {
		t.Errorf("pages to go back to after Back: %v", got)
	}
}

func TestADocumentWithNoOutlineSaysSo(t *testing.T) {
	f := newFixture(t, library{"/books/a.pdf": {pages: 3}})
	f.open(t, "/books/a.pdf")
	if _, ok := f.p.Semantics().Find(ggui.RoleText, "This document has no outline."); !ok {
		t.Error("no word that the document has no outline")
	}
	f.p.Tap("Outline")
	f.p.Frame()
	if _, ok := f.p.Semantics().Find(ggui.RoleText, "This document has no outline."); ok {
		t.Error("the outline is still shown after the Outline button hid it")
	}
}

func TestTheDialogOpensADocument(t *testing.T) {
	f := newFixture(t, library{"/books/a.pdf": {pages: 3}})
	f.dialog.Paths = []string{"/books/a.pdf"}
	f.p.Tap("Open...")
	f.until(t, "the document to open", func() bool { return f.p.Read(f.r.reading) != nil })
	if asked := f.dialog.Asked; len(asked) != 1 || asked[0].Title != "Open a PDF" {
		t.Errorf("dialogs %+v", asked)
	}

	// A cancel changes nothing.
	f.dialog.Paths = nil
	f.p.Tap("Open...")
	f.p.Frame()
	if f.p.Read(f.r.status) != (status{}) || f.p.Read(f.r.reading).path != "/books/a.pdf" {
		t.Error("a canceled dialog changed the reader")
	}
}

func TestTheStartScreenListsTheDocumentsOpenedLately(t *testing.T) {
	f := newFixture(t, library{"/books/a.pdf": {pages: 3}, "/books/b.pdf": {pages: 3}})
	f.open(t, "/books/a.pdf")
	f.open(t, "/books/b.pdf")
	f.p.Do(f.r.Close)
	f.p.Frame()
	if f.p.Read(f.r.reading) != nil {
		t.Fatal("Close left the document")
	}
	for _, name := range []string{"a.pdf", "b.pdf"} {
		if _, ok := f.p.Semantics().Find(ggui.RoleLink, name); !ok {
			t.Errorf("%s is not listed", name)
		}
	}

	f.p.Tap("Forget a.pdf")
	f.p.Frame()
	if _, ok := f.p.Semantics().Find(ggui.RoleLink, "a.pdf"); ok {
		t.Error("a.pdf is listed after Forget")
	}

	f.p.Tap("b.pdf")
	f.until(t, "b.pdf to open", func() bool { s := f.p.Read(f.r.reading); return s != nil && s.path == "/books/b.pdf" })
}

func TestADroppedPDFOpens(t *testing.T) {
	f := newFixture(t, library{"/books/a.pdf": {pages: 3}})
	f.p.Do(func(ggui.UI) {
		f.r.drop(ggui.DropEvent{Files: []ggui.DroppedFile{{Path: "/books/notes.txt"}, {Path: "/books/a.pdf"}}})
	})
	f.until(t, "the dropped document to open", func() bool { return f.p.Read(f.r.reading) != nil })

	f.p.Do(func(ggui.UI) { f.r.drop(ggui.DropEvent{Files: []ggui.DroppedFile{{Path: "/books/notes.txt"}}}) })
	f.p.Frame()
	if got := f.p.Read(f.r.status).failed; got != "Only a PDF can be opened." {
		t.Errorf("status after dropping a text file %q", got)
	}
}
