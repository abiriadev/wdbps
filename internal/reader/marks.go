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
type marks struct {
	s *session
	// an changes the document's annotations, nil for a document that
	// cannot be changed.
	an ggpdf.Annotator
	// pages are the annotations of the pages read so far.
	pages *ggui.StateValue[map[int][]ggpdf.Annotation]
	// reading are the pages whose annotations are being read. UI goroutine
	// only.
	reading map[int]bool
	chosen  *ggui.StateValue[pick]
	// dirty says the document has changes it has not been saved with.
	dirty *ggui.StateValue[bool]
	// saving says a save is being written.
	saving *ggui.StateValue[bool]
	// asking is whether the question about unsaved changes is up.
	asking *ggui.StateValue[bool]
}

func newMarks(s *session) *marks {
	an, _ := s.doc.(ggpdf.Annotator)
	return &marks{
		s:       s,
		an:      an,
		pages:   ggui.State(map[int][]ggpdf.Annotation{}),
		reading: map[int]bool{},
		chosen:  ggui.State(noPick),
		dirty:   ggui.State(false),
		saving:  ggui.State(false),
		asking:  ggui.State(false),
	}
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

// reread reads the annotations of a page again, as after a change.
func (m *marks) reread(page int) {
	m.reading[page] = true
	port := m.s.r.port
	go func() {
		got, err := m.an.Annotations(context.Background(), page)
		port.Post(func(u ggui.UI) {
			delete(m.reading, page)
			if err != nil {
				m.failed(u, "read the annotations of page %d", page, err)
				return
			}
			pages := maps.Clone(u.Peek(m.pages))
			pages[page] = got
			u.Set(m.pages, pages)
		})
	}()
}

// failed says in the status line what could not be done.
func (m *marks) failed(u ggui.UI, what string, page int, err error) {
	u.Set(m.s.r.status, status{failed: fmt.Sprintf("Could not "+what+": %v", page+1, err)})
}

// changed is what follows a change of a page's annotations: the page is
// drawn again with them, read again, and the document has a change to
// save.
func (m *marks) changed(u ggui.UI, page int) {
	m.s.view.Redraw(u, page)
	m.reread(page)
	u.Set(m.dirty, true)
}

// change runs fn, which changes the annotations of a page, away from the
// UI goroutine, and then what follows a change.
func (m *marks) change(what string, page int, fn func(context.Context) error) {
	port := m.s.r.port
	go func() {
		err := fn(context.Background())
		port.Post(func(u ggui.UI) {
			if err != nil {
				m.failed(u, what, page, err)
				return
			}
			m.changed(u, page)
		})
	}()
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
	m.change("mark the text on page %d", sel.page, func(ctx context.Context) error {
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

// update gives the annotation chosen what fn makes of it.
func (m *marks) update(u ggui.UI, fn func(*ggpdf.Annotation)) {
	page := u.Peek(m.chosen).page
	a, ok := find(u.Peek(m.pages), u.Peek(m.chosen))
	if !ok {
		return
	}
	fn(&a)
	m.change("change an annotation on page %d", page, func(ctx context.Context) error {
		return m.an.UpdateAnnotation(ctx, page, a)
	})
}

// remove removes the annotation chosen.
func (m *marks) remove(u ggui.UI) {
	c := u.Peek(m.chosen)
	if c.page < 0 || m.an == nil {
		return
	}
	u.Set(m.chosen, noPick)
	m.change("remove an annotation from page %d", c.page, func(ctx context.Context) error {
		return m.an.RemoveAnnotation(ctx, c.page, c.id)
	})
}

// save writes the document, with its changes, over its file, and then
// runs then, if it is not nil, once it is written.
func (m *marks) save(u ggui.UI, then func(ggui.UI)) {
	if m.an == nil || u.Peek(m.saving) {
		return
	}
	u.Set(m.saving, true)
	port, path := m.s.r.port, m.s.path
	go func() {
		err := replace(path, func(w io.Writer) error { return m.an.Save(context.Background(), w) })
		port.Post(func(u ggui.UI) {
			u.Set(m.saving, false)
			if err != nil {
				u.Set(m.s.r.status, status{failed: fmt.Sprintf("Could not save %s: %v", filepath.Base(path), err)})
				return
			}
			u.Set(m.dirty, false)
			if then != nil {
				then(u)
			}
		})
	}()
}

// replace writes a file anew with write: into a file beside it, which
// then takes its place, so that a write that fails leaves it as it was.
// The new file keeps the old one's permissions.
func replace(path string, write func(io.Writer) error) error {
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

// panel is the row, below the toolbar, that shows the annotation chosen:
// its comment, its colour, and the button that removes it.
func (m *marks) panel() ggui.Widget {
	// Built again for another annotation, or when its comment changes, but
	// not when only another annotation of its page does.
	type shown struct {
		at    pick
		found bool
		a     struct {
			kind     ggpdf.AnnotationKind
			contents string
		}
	}
	chosen := ggui.Derived(func(r ggui.Read) shown {
		c := r.Get(m.chosen)
		a, ok := find(r.Get(m.pages), c)
		s := shown{at: c, found: ok}
		s.a.kind, s.a.contents = a.Kind, a.Contents
		return s
	})
	return ggui.View(chosen, func(s shown) ggui.Widget {
		if !s.found {
			return widget.Row()
		}
		a := ggpdf.Annotation{Kind: s.a.kind, Contents: s.a.contents}
		comment := ggui.State(a.Contents)
		field := ui.TextField(comment).Placeholder("Add a comment").Name("Comment").
			OnCommit(func(text string) {
				ggui.RunAction(func(u ggui.UI) {
					if cur, ok := find(u.Peek(m.pages), u.Peek(m.chosen)); ok && cur.Contents != text {
						m.update(u, func(a *ggpdf.Annotation) { a.Contents = text })
					}
				})
			})
		shade := ggui.Bind(
			func(r ggui.Read) int {
				a, _ := find(r.Get(m.pages), r.Get(m.chosen))
				return slices.IndexFunc(palette, func(s swatch) bool { return s.color == a.Color })
			},
			func(u ggui.UI, i int) {
				if i >= 0 && i < len(palette) {
					m.update(u, func(a *ggpdf.Annotation) { a.Color = palette[i].color })
				}
			},
		)
		shades := ui.ToggleGroup(shade).Options([]int{0, 1, 2, 3, 4}).
			Format(func(i int) string { return palette[i].name }).Name("Colour").Outline().Size(ui.ButtonSmall)
		return widget.Box(widget.Row(
			widget.Text(kindNames[a.Kind]).NoWrap(),
			widget.Expanded(field),
			shades,
			ui.Button("Remove", m.remove).Ghost(),
			icon(icons.Close, "Close annotation", func(u ggui.UI) { u.Set(m.chosen, noPick) }),
		).Space(0.5).Align(widget.AlignCenter)).Pad(4, 8)
	})
}
