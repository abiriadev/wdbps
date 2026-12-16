package reader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/abiriadev/ggpdf"
	"github.com/ironpark/ggui"
)

// The fake is an Annotator that keeps its annotations in memory and
// saves a line that counts them.

func (f *fake) Annotations(_ context.Context, page int) ([]ggpdf.Annotation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	got := slices.Clone(f.marks[page])
	if f.numbered {
		for i := range got {
			got[i].ID = "#" + strconv.Itoa(i)
		}
	}
	return got, nil
}

// at is where on a page the annotation with an ID is, or -1.
func (f *fake) at(page int, id string) int {
	if n, ok := strings.CutPrefix(id, "#"); ok && f.numbered {
		if i, err := strconv.Atoi(n); err == nil && i < len(f.marks[page]) {
			return i
		}
		return -1
	}
	return slices.IndexFunc(f.marks[page], func(a ggpdf.Annotation) bool { return a.ID == id })
}

func (f *fake) AddAnnotation(_ context.Context, page int, a ggpdf.Annotation) (ggpdf.Annotation, error) {
	f.wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.marks == nil {
		f.marks = map[int][]ggpdf.Annotation{}
	}
	f.last++
	a.ID = "m" + strconv.Itoa(f.last)
	f.marks[page] = append(f.marks[page], a)
	return a, nil
}

func (f *fake) UpdateAnnotation(_ context.Context, page int, a ggpdf.Annotation) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i := f.at(page, a.ID); i >= 0 {
		old := &f.marks[page][i]
		old.Color, old.Contents, old.Author = a.Color, a.Contents, a.Author
		return nil
	}
	return errors.New("no such annotation")
}

func (f *fake) RemoveAnnotation(_ context.Context, page int, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.at(page, id)
	if i < 0 {
		return errors.New("no such annotation")
	}
	f.marks[page] = slices.Delete(f.marks[page], i, i+1)
	return nil
}

func (f *fake) Save(_ context.Context, w io.Writer) error {
	f.wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saves++
	n := 0
	for _, marks := range f.marks {
		n += len(marks)
	}
	_, err := fmt.Fprintf(w, "saved with %d annotations", n)
	return err
}

// annotations are the annotations the fake has on a page now.
func (f *fake) annotations(page int) []ggpdf.Annotation {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.marks[page])
}

// file is a file to read a fake from, holding "original".
func file(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.pdf")
	if err := os.WriteFile(path, []byte("original"), 0o640); err != nil {
		t.Fatal(err)
	}
	return path
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAHighlightMarksTheSelectionAndIsSaved(t *testing.T) {
	path := file(t)
	doc := &fake{pages: 3, text: map[int]string{0: "hello world"}}
	f := newFixture(t, library{path: doc})
	s := f.open(t, path)
	f.until(t, "the text of the first page", func() bool { _, ok := s.texts.cached(0); return ok })

	from, to := f.on(t, s, 0, ggpdf.Point{X: 21, Y: 46}), f.on(t, s, 0, ggpdf.Point{X: 69, Y: 46})
	f.p.Press(from)
	f.p.Move(to)
	f.p.Release(to)
	f.p.Tap("Highlight")
	f.until(t, "the highlight", func() bool { return len(doc.annotations(0)) == 1 })
	got := doc.annotations(0)[0]
	if want := []ggpdf.Rect{ggpdf.R(20, 40, 70, 52)}; got.Kind != ggpdf.Highlight || !slices.Equal(got.Lines, want) || got.Color != palette[0].color {
		t.Fatalf("added %+v, want a yellow highlight over %v", got, want)
	}
	if f.p.Read(s.selected) != noSelection {
		t.Error("the text stayed selected once marked")
	}
	f.until(t, "the page's annotations to be read again", func() bool { return len(f.p.Read(s.marks.on(0))) == 1 })
	if !f.p.Read(s.marks.dirty) || s.title(true) != "*a.pdf" {
		t.Fatal("a document with a highlight has no changes to save")
	}

	f.p.Tap("Save")
	f.until(t, "the save", func() bool { return !f.p.Read(s.marks.dirty) })
	if got := read(t, path); got != "saved with 1 annotations" {
		t.Errorf("the file holds %q", got)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("the saved file is %v, %v; want it to keep 0640", info.Mode(), err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".*")); len(left) != 0 {
		t.Errorf("the save left %v behind", left)
	}
}

func TestATapChoosesAnAnnotationToCommentOnRecolourAndRemove(t *testing.T) {
	doc := &fake{pages: 3, text: map[int]string{0: "hello world"}, marks: map[int][]ggpdf.Annotation{
		0: {{ID: "h1", Kind: ggpdf.Highlight, Area: ggpdf.R(20, 40, 70, 52), Lines: []ggpdf.Rect{ggpdf.R(20, 40, 70, 52)}, Color: palette[0].color}},
	}}
	f := newFixture(t, library{"/books/a.pdf": doc})
	s := f.open(t, "/books/a.pdf")
	f.until(t, "the annotations of the first page", func() bool { return len(f.p.Read(s.marks.on(0))) == 1 })

	// A tap beside it chooses nothing; on it, the highlight.
	f.p.Click(f.on(t, s, 0, ggpdf.Point{X: 150, Y: 200}))
	if got := f.p.Read(s.marks.chosen); got != noPick {
		t.Fatalf("a tap on nothing chose %+v", got)
	}
	f.p.Click(f.on(t, s, 0, ggpdf.Point{X: 45, Y: 46}))
	if got := f.p.Read(s.marks.chosen); got != (pick{page: 0, id: "h1"}) {
		t.Fatalf("a tap on the highlight chose %+v", got)
	}

	f.p.Tap("Comment")
	f.p.Text("worth a second look")
	f.p.Key("enter")
	f.until(t, "the comment", func() bool { return doc.annotations(0)[0].Contents == "worth a second look" })
	f.p.Tap("Green")
	f.until(t, "the colour", func() bool { return doc.annotations(0)[0].Color == palette[1].color })
	if got := doc.annotations(0)[0]; got.Contents != "worth a second look" {
		t.Errorf("a new colour lost the comment: %+v", got)
	}

	f.p.Tap("Remove")
	f.until(t, "the removal", func() bool { return len(doc.annotations(0)) == 0 })
	if got := f.p.Read(s.marks.chosen); got != noPick {
		t.Errorf("a removed annotation is still chosen: %+v", got)
	}
}

func TestLeavingADocumentWithChangesAsksFirst(t *testing.T) {
	path := file(t)
	doc := &fake{pages: 3, text: map[int]string{0: "hello world"}}
	f := newFixture(t, library{path: doc})
	s := f.open(t, path)
	f.until(t, "the text of the first page", func() bool { _, ok := s.texts.cached(0); return ok })
	f.p.Do(func(u ggui.UI) {
		u.Set(s.selected, selection{page: 0, anchor: 0, caret: 5})
		s.marks.mark(u, ggpdf.Underline)
	})
	f.until(t, "the change", func() bool { return f.p.Read(s.marks.dirty) })

	// Closing the document asks; Cancel keeps it.
	f.p.Do(f.r.Close)
	f.p.Frame()
	f.p.Tap("Cancel")
	f.p.Frame()
	if f.p.Read(f.r.reading) != s {
		t.Fatal("Cancel closed the document")
	}

	// Closing the window asks too; Save saves, then closes it.
	if f.p.RequestClose() {
		t.Fatal("the window closed without asking")
	}
	f.p.Frame()
	f.tapInDialog(t, "Save")
	f.until(t, "the save", func() bool { return read(t, path) == "saved with 1 annotations" })
	f.until(t, "the window to close", func() bool { return !f.p.Port().Post(func(ggui.UI) {}) })
}

func TestDontSaveLeavesTheFileAsItWas(t *testing.T) {
	path := file(t)
	doc := &fake{pages: 3, text: map[int]string{0: "hello world"}}
	f := newFixture(t, library{path: doc, "/books/b.pdf": {pages: 2}})
	s := f.open(t, path)
	f.until(t, "the text of the first page", func() bool { _, ok := s.texts.cached(0); return ok })
	f.p.Do(func(u ggui.UI) {
		u.Set(s.selected, selection{page: 0, anchor: 0, caret: 5})
		s.marks.mark(u, ggpdf.StrikeOut)
	})
	f.until(t, "the change", func() bool { return f.p.Read(s.marks.dirty) })

	f.p.Do(func(u ggui.UI) { f.r.Open(u, "/books/b.pdf") })
	f.p.Frame()
	f.p.Tap("Don't save")
	f.until(t, "the other document", func() bool {
		next := f.p.Read(f.r.reading)
		return next != nil && next.path == "/books/b.pdf"
	})
	if got := read(t, path); got != "original" || doc.saves != 0 {
		t.Errorf("Don't save wrote %q", got)
	}
}

// tapInDialog taps the button of the dialog up with label, which the
// toolbar may have a button of too: the dialog's is painted last.
func (f *fixture) tapInDialog(t *testing.T, label string) {
	t.Helper()
	var last *ggui.Found
	for _, b := range f.p.FindAll(ggui.RoleButton) {
		if b.Label == label {
			last = &b
		}
	}
	if last == nil {
		t.Fatalf("no button %q", label)
	}
	f.p.Click(last.Center())
}

// wait holds a call while the gate is shut.
func (f *fake) wait() {
	f.mu.Lock()
	gate := f.gate
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
}

// marked opens a file with "hello world" on its first page and marks
// "hello" on it.
func marked(t *testing.T, doc *fake) (*fixture, *session, string) {
	t.Helper()
	path := file(t)
	doc.pages, doc.text = 3, map[int]string{0: "hello world"}
	f := newFixture(t, library{path: doc, "/books/b.pdf": {pages: 2}})
	s := f.open(t, path)
	f.until(t, "the text of the first page", func() bool { _, ok := s.texts.cached(0); return ok })
	f.p.Do(func(u ggui.UI) {
		u.Set(s.selected, selection{page: 0, anchor: 0, caret: 5})
		s.marks.mark(u, ggpdf.Highlight)
	})
	return f, s, path
}

func TestAnEditInFlightIsAChangeToSave(t *testing.T) {
	doc := &fake{gate: make(chan struct{})}
	f, s, path := marked(t, doc)
	// The add is still with the document.
	if !f.p.Read(s.marks.dirty) {
		t.Fatal("an add on its way is no change to save")
	}
	f.p.Do(f.r.Close)
	f.p.Frame()
	f.tapInDialog(t, "Save")
	close(doc.gate)
	f.until(t, "the document to close", func() bool { return f.p.Read(f.r.reading) == nil })
	if got := read(t, path); got != "saved with 1 annotations" {
		t.Errorf("the file holds %q, want the add that was on its way", got)
	}
}

func TestAnEditMadeWhileSavingStaysToSave(t *testing.T) {
	doc := &fake{}
	f, s, _ := marked(t, doc)
	f.until(t, "the highlight", func() bool { return len(f.p.Read(s.marks.on(0))) == 1 })
	doc.mu.Lock()
	doc.gate = make(chan struct{})
	doc.mu.Unlock()
	f.p.Key("cmd+s")
	// Another mark while the file is written.
	f.p.Do(func(u ggui.UI) {
		u.Set(s.selected, selection{page: 0, anchor: 6, caret: 11})
		s.marks.mark(u, ggpdf.Underline)
	})
	close(doc.gate)
	f.until(t, "the underline", func() bool { return len(doc.annotations(0)) == 2 })
	f.until(t, "the save", func() bool {
		doc.mu.Lock()
		defer doc.mu.Unlock()
		return doc.saves == 1
	})
	f.until(t, "what follows the save", func() bool { return len(f.p.Read(s.marks.on(0))) == 2 })
	if !f.p.Read(s.marks.dirty) {
		t.Error("the underline made while saving is not a change to save")
	}
}

func TestACommentAndAColourMadeTogetherAreBothKept(t *testing.T) {
	doc := &fake{}
	f, s, _ := marked(t, doc)
	f.until(t, "the highlight", func() bool { return len(f.p.Read(s.marks.on(0))) == 1 })
	f.p.Click(f.on(t, s, 0, ggpdf.Point{X: 45, Y: 46}))
	f.p.Tap("Comment")
	f.p.Text("note")
	f.p.Tap("Green") // the field commits as it loses the focus
	f.until(t, "both edits", func() bool {
		a := doc.annotations(0)[0]
		return a.Contents == "note" && a.Color == palette[1].color
	})
	f.p.Frame()
	if a := doc.annotations(0)[0]; a.Contents != "note" || a.Color != palette[1].color {
		t.Fatalf("after both edits the document has %+v", a)
	}
}

func TestACommentBeingTypedIsKept(t *testing.T) {
	doc := &fake{}
	f, s, path := marked(t, doc)
	f.until(t, "the highlight", func() bool { return len(f.p.Read(s.marks.on(0))) == 1 })
	f.p.Click(f.on(t, s, 0, ggpdf.Point{X: 45, Y: 46}))
	f.p.Tap("Comment")
	f.p.Text("typed")
	f.p.Key("cmd+s")
	f.until(t, "the save", func() bool { return !f.p.Read(s.marks.dirty) })
	if got := doc.annotations(0)[0].Contents; got != "typed" {
		t.Errorf("saved with the comment %q, want the one typed", got)
	}
	if got := read(t, path); got != "saved with 1 annotations" {
		t.Errorf("the file holds %q", got)
	}

	// Typed on, then Escape: the comment stays and is a change to save.
	f.p.Text(" more")
	f.p.Key("escape")
	f.until(t, "the comment", func() bool { return doc.annotations(0)[0].Contents == "typed more" })
	if !f.p.Read(s.marks.dirty) {
		t.Error("a comment committed by Escape is no change to save")
	}
}

func TestSavingThroughALinkWritesTheFileItLeadsTo(t *testing.T) {
	target := file(t)
	link := filepath.Join(t.TempDir(), "link.pdf")
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	if err := replace(link, func(w io.Writer) error { _, err := io.WriteString(w, "new"); return err }); err != nil {
		t.Fatal(err)
	}
	if got := read(t, target); got != "new" {
		t.Errorf("the file the link leads to holds %q", got)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is now %v, %v", info.Mode(), err)
	}
}

func TestTheCommentOfARemovedAnnotationGoesWithIt(t *testing.T) {
	doc := &fake{numbered: true}
	f, s, _ := marked(t, doc)
	f.p.Do(func(u ggui.UI) {
		u.Set(s.selected, selection{page: 0, anchor: 6, caret: 11})
		s.marks.mark(u, ggpdf.Underline)
	})
	f.until(t, "both marks", func() bool { return len(f.p.Read(s.marks.on(0))) == 2 })
	f.p.Click(f.on(t, s, 0, ggpdf.Point{X: 45, Y: 46}))
	f.p.Tap("Comment")
	f.p.Text("first")
	f.p.Key("enter")
	f.until(t, "the comment", func() bool { return doc.annotations(0)[0].Contents == "first" })
	f.p.Tap("Remove")
	f.p.Key("cmd+s")
	f.until(t, "the save", func() bool { return !f.p.Read(s.marks.dirty) })
	if got := doc.annotations(0); len(got) != 1 || got[0].Contents != "" {
		t.Errorf("after the removal the document has %+v, want the underline with no comment", got)
	}
}

func TestAnEditMadeWhileSavingBeforeClosingIsAskedAbout(t *testing.T) {
	doc := &fake{}
	f, s, path := marked(t, doc)
	f.until(t, "the highlight", func() bool { return len(f.p.Read(s.marks.on(0))) == 1 })
	doc.mu.Lock()
	doc.gate = make(chan struct{})
	doc.mu.Unlock()
	f.p.Do(f.r.Close)
	f.p.Frame()
	f.tapInDialog(t, "Save")
	f.p.Do(func(u ggui.UI) {
		u.Set(s.selected, selection{page: 0, anchor: 6, caret: 11})
		s.marks.mark(u, ggpdf.Underline)
	})
	close(doc.gate)
	f.until(t, "the save", func() bool { return read(t, path) == "saved with 1 annotations" })
	f.until(t, "the question again", func() bool { return f.p.Read(s.marks.asking) })
	if f.p.Read(f.r.reading) != s {
		t.Fatal("closed with the underline unsaved")
	}
	f.p.Frame()
	f.tapInDialog(t, "Save")
	f.until(t, "the document to close", func() bool { return f.p.Read(f.r.reading) == nil })
	if got := read(t, path); got != "saved with 2 annotations" {
		t.Errorf("the file holds %q", got)
	}
}
