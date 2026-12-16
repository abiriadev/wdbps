package reader

import (
	"context"
	"fmt"
	"image/color"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/abiriadev/ggpdf"
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	"github.com/ironpark/ggui/widget"
)

// swatch is a colour an annotation can be given, by name.
type swatch struct {
	name  string
	color color.NRGBA
}

// palette is the colours an annotation can be given.
var palette = []swatch{
	{"Yellow", color.NRGBA{R: 255, G: 226, B: 52, A: 255}},
	{"Green", color.NRGBA{R: 120, G: 220, B: 110, A: 255}},
	{"Blue", color.NRGBA{R: 110, G: 180, B: 255, A: 255}},
	{"Pink", color.NRGBA{R: 255, G: 140, B: 200, A: 255}},
	{"Red", color.NRGBA{R: 230, G: 50, B: 40, A: 255}},
}

// colorFor is the colour a new annotation of a kind takes: yellow behind
// text, red for a line under or through it.
func colorFor(k ggpdf.AnnotationKind) color.NRGBA {
	if k == ggpdf.Highlight {
		return palette[0].color
	}
	return palette[4].color
}

// kindNames are the names the panel gives the kinds.
var kindNames = map[ggpdf.AnnotationKind]string{
	ggpdf.Highlight: "Highlight",
	ggpdf.Underline: "Underline",
	ggpdf.StrikeOut: "Strike-out",
	ggpdf.Squiggly:  "Squiggly underline",
	ggpdf.Note:      "Note",
}

var chosenFill = color.NRGBA{R: 40, G: 110, B: 255, A: 90}

// pick is an annotation chosen with a tap, to comment on, recolour or
// remove.
type pick struct {
	// page is the page, -1 for none.
	page int
	id   string
}

var noPick = pick{page: -1}

// marks are the annotations of the document being read: those read so
// far, the one chosen, and whether there are changes to save.
//
// What reads or changes the document runs away from the UI goroutine, one
// thing at a time in the order it was asked for, so that a save writes
// every change asked for before it and an edit follows the one before.
// An edit shows at once in pages, before the document has it.
type marks struct {
	s *session
	// an changes the document's annotations, nil for a document that
	// cannot be changed.
	an ggpdf.Annotator
	// pages are the annotations of the pages read so far, with the edits
	// made since.
	pages  *ggui.StateValue[map[int][]ggpdf.Annotation]
	chosen *ggui.StateValue[pick]
	// dirty says the document has changes it has not been saved with,
	// from the moment one is asked for.
	dirty *ggui.StateValue[bool]
	// asking is whether the question about unsaved changes is up.
	asking *ggui.StateValue[bool]

	// The rest is the UI goroutine's alone.

	// last is closed once the last thing asked of the document is done.
	last chan struct{}
	// reading are the pages whose annotations are being read.
	reading map[int]bool
	// edits counts the edits of each page, so that a reading made before
	// the last of them is not taken for the page's annotations.
	edits map[int]int
	// changes counts every edit, so that a save tells whether one was
	// made while it was written.
	changes int
	// shifted are the pages an annotation was removed from and that are
	// not read again since: the others there may have other IDs now, as
	// for a document that numbers them.
	shifted map[int]bool
	// flush commits the comment being typed, nil when none is.
	flush func(ggui.UI)
	// stopped says the document was let go: what is still done to it
	// shows nowhere.
	stopped bool
}

func newMarks(s *session) *marks {
	an, _ := s.doc.(ggpdf.Annotator)
	done := make(chan struct{})
	close(done)
	return &marks{
		s:       s,
		an:      an,
		pages:   ggui.State(map[int][]ggpdf.Annotation{}),
		chosen:  ggui.State(noPick),
		dirty:   ggui.State(false),
		asking:  ggui.State(false),
		last:    done,
		reading: map[int]bool{},
		edits:   map[int]int{},
		shifted: map[int]bool{},
	}
}

// queue runs job after everything asked of the document before it, away
// from the UI goroutine, and then, unless the document was let go, after
// on the UI goroutine with what job returned.
func (m *marks) queue(job func(context.Context) error, after func(ggui.UI, error)) {
	prev, next := m.last, make(chan struct{})
	m.last = next
	port := m.s.r.port
	go func() {
		<-prev
		err := run(job)
		close(next)
		port.Post(func(u ggui.UI) {
			if !m.stopped {
				after(u, err)
			}
		})
	}()
}

// run runs job, and makes an error of a panic in it, so that what was
// asked after it still runs.
func run(job func(context.Context) error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("%v", p)
		}
	}()
	return job(context.Background())
}

// stop lets the document go: what is still asked of it is done, and the
// channel returned is closed once it is, after which it may be closed.
func (m *marks) stop() <-chan struct{} {
	m.stopped = true
	return m.last
}

// load reads the annotations of a page, unless they are read or being
// read already.
func (m *marks) load(u ggui.UI, page int) {
	if m.an == nil || m.reading[page] {
		return
	}
	if _, ok := u.Peek(m.pages)[page]; ok {
		return
	}
	m.reread(page)
}

// reread reads the annotations of a page again, as after a change. What
// it reads is dropped if the page was edited again since it was asked
// for: the reading that edit asks for comes after.
func (m *marks) reread(page int) {
	m.reading[page] = true
	edits := m.edits[page]
	var got []ggpdf.Annotation
	m.queue(func(ctx context.Context) (err error) {
		got, err = m.an.Annotations(ctx, page)
		return err
	}, func(u ggui.UI, err error) {
		if m.edits[page] != edits {
			return
		}
		delete(m.reading, page)
		delete(m.shifted, page)
		if err != nil {
			m.failed(u, "read the annotations of page %d", page, err)
			return
		}
		m.set(u, page, got)
	})
}

// set gives a page the annotations it has.
func (m *marks) set(u ggui.UI, page int, annotations []ggpdf.Annotation) {
	pages := maps.Clone(u.Peek(m.pages))
	pages[page] = annotations
	u.Set(m.pages, pages)
}

// failed says in the status line what could not be done.
func (m *marks) failed(u ggui.UI, what string, page int, err error) {
	u.Set(m.s.r.status, status{failed: fmt.Sprintf("Could not "+what+": %v", page+1, err)})
}

// change asks the document for an edit of a page's annotations, which
// is a change to save from now on; once it is made, the page is drawn
// again and read again.
func (m *marks) change(u ggui.UI, what string, page int, fn func(context.Context) error) {
	m.edits[page]++
	m.changes++
	u.Set(m.dirty, true)
	m.queue(fn, func(u ggui.UI, err error) {
		if err != nil {
			m.failed(u, what, page, err)
		}
		m.s.view.Redraw(u, page)
	})
	m.reread(page)
}

// canMark says whether the text selected can be marked.
func (m *marks) canMark(r ggui.Read) bool {
	return m.an != nil && !r.Get(m.s.selected).empty()
}

// mark marks the text selected with an annotation of a kind.
func (m *marks) mark(u ggui.UI, kind ggpdf.AnnotationKind) {
	sel := u.Peek(m.s.selected)
	if m.an == nil || sel.empty() {
		return
	}
	text, ok := m.s.texts.cached(sel.page)
	if !ok {
		return
	}
	a := ggpdf.Annotation{Kind: kind, Lines: text.Areas(sel.run()), Color: colorFor(kind)}
	u.Set(m.s.selected, noSelection)
	m.change(u, "mark the text on page %d", sel.page, func(ctx context.Context) error {
		_, err := m.an.AddAnnotation(ctx, sel.page, a)
		return err
	})
}

// on is the annotations of a page, nil while they are read.
func (m *marks) on(page int) ggui.Source[[]ggpdf.Annotation] {
	return ggui.Map(m.pages, func(pages map[int][]ggpdf.Annotation) []ggpdf.Annotation { return pages[page] })
}

// at is the annotation of a page under a point, the one on top when they
// overlap.
func at(annotations []ggpdf.Annotation, p ggpdf.Point) (ggpdf.Annotation, bool) {
	for _, a := range slices.Backward(annotations) {
		if !a.Kind.Marks() {
			if a.Area.Contains(p) {
				return a, true
			}
			continue
		}
		for _, l := range a.Lines {
			if l.Contains(p) {
				return a, true
			}
		}
	}
	return ggpdf.Annotation{}, false
}

// choose chooses the annotation of a page under a point, or none when
// there is none there, and reports whether there was.
func (m *marks) choose(u ggui.UI, page int, p ggpdf.Point) bool {
	if m.shifted[page] {
		// Chosen now, it could be another once read again.
		m.unchoose(u)
		return false
	}
	a, ok := at(u.Peek(m.pages)[page], p)
	if !ok {
		u.Set(m.chosen, noPick)
		return false
	}
	u.Set(m.chosen, pick{page: page, id: a.ID})
	return true
}

// find is the annotation picked among the pages read, as it was last
// read.
func find(pages map[int][]ggpdf.Annotation, c pick) (ggpdf.Annotation, bool) {
	if c.page < 0 {
		return ggpdf.Annotation{}, false
	}
	for _, a := range pages[c.page] {
		if a.ID == c.id {
			return a, true
		}
	}
	return ggpdf.Annotation{}, false
}

// chosenOn is the areas of the annotation chosen, if it is on page.
func (m *marks) chosenOn(page int) ggui.Source[[]ggpdf.Rect] {
	return ggui.Derived(func(r ggui.Read) []ggpdf.Rect {
		c := r.Get(m.chosen)
		a, ok := find(r.Get(m.pages), c)
		if !ok || c.page != page {
			return nil
		}
		if a.Kind.Marks() {
			return a.Lines
		}
		return []ggpdf.Rect{a.Area}
	})
}

// update gives the annotation picked what fn makes of it: in pages at
// once, so that the next edit starts from it, and in the document after
// what was asked of it before.
func (m *marks) update(u ggui.UI, at pick, fn func(*ggpdf.Annotation)) {
	if m.an == nil || at.page < 0 {
		return
	}
	annotations := slices.Clone(u.Peek(m.pages)[at.page])
	i := slices.IndexFunc(annotations, func(a ggpdf.Annotation) bool { return a.ID == at.id })
	if i < 0 {
		return
	}
	fn(&annotations[i])
	a := annotations[i]
	m.set(u, at.page, annotations)
	m.change(u, "change an annotation on page %d", at.page, func(ctx context.Context) error {
		return m.an.UpdateAnnotation(ctx, at.page, a)
	})
}

// remove removes the annotation chosen.
func (m *marks) remove(u ggui.UI) {
	c := u.Peek(m.chosen)
	if c.page < 0 || m.an == nil {
		return
	}
	m.flush = nil
	m.shifted[c.page] = true
	u.Set(m.chosen, noPick)
	annotations := slices.DeleteFunc(slices.Clone(u.Peek(m.pages)[c.page]), func(a ggpdf.Annotation) bool { return a.ID == c.id })
	m.set(u, c.page, annotations)
	m.change(u, "remove an annotation from page %d", c.page, func(ctx context.Context) error {
		return m.an.RemoveAnnotation(ctx, c.page, c.id)
	})
}

// commit commits the comment being typed, if one is.
func (m *marks) commit(u ggui.UI) {
	if m.flush != nil {
		m.flush(u)
	}
}

// save writes the document, with every change asked for before it and
// the comment being typed, over its file, and then runs then, if it is
// not nil, once it is written.
func (m *marks) save(u ggui.UI, then func(ggui.UI)) {
	if m.an == nil {
		return
	}
	m.commit(u)
	changes, path := m.changes, m.s.path
	m.queue(func(ctx context.Context) error {
		return replace(path, func(w io.Writer) error { return m.an.Save(ctx, w) })
	}, func(u ggui.UI, err error) {
		if err != nil {
			u.Set(m.s.r.status, status{failed: fmt.Sprintf("Could not save %s: %v", filepath.Base(path), err)})
			return
		}
		// An edit asked for while it was written is not in the file: what
		// was to follow the save asks again about it.
		if m.changes != changes {
			if then != nil {
				m.leave(u, then)
			}
			return
		}
		u.Set(m.dirty, false)
		if then != nil {
			then(u)
		}
	})
}

// replace writes a file anew with write: into a file beside it, which
// then takes its place, so that a write that fails leaves it as it was.
// The new file keeps the old one's permissions, and a link the file it
// leads to.
func replace(path string, write func(io.Writer) error) error {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // gone already once renamed
	err = write(tmp)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), info.Mode().Perm())
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	return err
}

// leave runs then once the changes are saved or let go: at once when
// there are none, and otherwise after asking.
func (m *marks) leave(u ggui.UI, then func(ggui.UI)) {
	m.commit(u)
	if !u.Peek(m.dirty) {
		then(u)
		return
	}
	if u.Peek(m.asking) {
		return
	}
	u.Set(m.asking, true)
	name := filepath.Base(m.s.path)
	u.Present(ui.AlertDialog(fmt.Sprintf("Save the changes to %s?", name),
		"The annotations made since it was last saved are lost if it is not.").
		Confirm("Save", func(u ggui.UI) { u.Set(m.asking, false); m.save(u, then) }).
		Secondary("Don't save", func(u ggui.UI) { u.Set(m.asking, false); then(u) }).
		Cancel("Cancel").
		OnDismiss(func() { ggui.RunAction(func(u ggui.UI) { u.Set(m.asking, false) }) }))
}

// tools are the toolbar's buttons that mark the text selected.
func (m *marks) tools() ggui.Widget {
	if m.an == nil {
		return widget.Row()
	}
	cannot := ggui.Derived(func(r ggui.Read) bool { return !m.canMark(r) })
	tool := func(name string, kind ggpdf.AnnotationKind) ggui.Widget {
		return ui.Button(name, func(u ggui.UI) { m.mark(u, kind) }).Ghost().BindDisabled(cannot)
	}
	clean := ggui.Map(m.dirty, func(dirty bool) bool { return !dirty })
	return widget.Row(
		tool("Highlight", ggpdf.Highlight),
		tool("Underline", ggpdf.Underline),
		tool("Strike out", ggpdf.StrikeOut),
		widget.Box(ui.Divider().Vertical()).Height(20),
		ui.Button("Save", func(u ggui.UI) { m.save(u, nil) }).Ghost().BindDisabled(clean),
	).Space(0.5).Align(widget.AlignCenter)
}

// comment gives the annotation picked a comment, if it has another.
func (m *marks) comment(u ggui.UI, at pick, text string) {
	if a, ok := find(u.Peek(m.pages), at); ok && a.Contents != text {
		m.update(u, at, func(a *ggpdf.Annotation) { a.Contents = text })
	}
}

// panel is the row, below the toolbar, that shows the annotation chosen:
// its comment, its colour, and the button that removes it.
func (m *marks) panel() ggui.Widget {
	// Built again for another annotation, not for an edit of this one, so
	// that the field keeps the focus.
	type shown struct {
		at    pick
		found bool
		kind  ggpdf.AnnotationKind
	}
	chosen := ggui.Derived(func(r ggui.Read) shown {
		c := r.Get(m.chosen)
		a, ok := find(r.Get(m.pages), c)
		return shown{at: c, found: ok, kind: a.Kind}
	})
	return ggui.View(chosen, func(s shown) ggui.Widget {
		if !s.found {
			m.flush = nil
			return widget.Row()
		}
		// Read without tracking it, so that an edit does not build the
		// panel again and take the field's focus.
		var contents string
		ggui.RunAction(func(u ggui.UI) {
			a, _ := find(u.Peek(m.pages), s.at)
			contents = a.Contents
		})
		comment := ggui.State(contents)
		// Kept past the panel, it is for the annotation chosen alone.
		m.flush = func(u ggui.UI) {
			if u.Peek(m.chosen) == s.at {
				m.comment(u, s.at, u.Peek(comment))
			}
		}
		field := ui.TextField(comment).Placeholder("Add a comment").Name("Comment").
			OnCommit(func(text string) {
				ggui.RunAction(func(u ggui.UI) { m.comment(u, s.at, text) })
			})
		shade := ggui.Bind(
			func(r ggui.Read) int {
				a, _ := find(r.Get(m.pages), s.at)
				return slices.IndexFunc(palette, func(s swatch) bool { return s.color == a.Color })
			},
			func(u ggui.UI, i int) {
				if i >= 0 && i < len(palette) {
					m.update(u, s.at, func(a *ggpdf.Annotation) { a.Color = palette[i].color })
				}
			},
		)
		shades := ui.ToggleGroup(shade).Options([]int{0, 1, 2, 3, 4}).
			Format(func(i int) string { return palette[i].name }).Name("Colour").Outline().Size(ui.ButtonSmall)
		return widget.Box(widget.Row(
			widget.Text(kindNames[s.kind]).NoWrap(),
			widget.Expanded(field),
			shades,
			ui.Button("Remove", m.remove).Ghost(),
			icon(icons.Close, "Close annotation", m.unchoose),
		).Space(0.5).Align(widget.AlignCenter)).Pad(4, 8)
	})
}

// unchoose lets the annotation chosen go, with the comment being typed
// on it.
func (m *marks) unchoose(u ggui.UI) {
	m.commit(u)
	m.flush = nil
	u.Set(m.chosen, noPick)
}
