// Package reader is the window of wdbps: a start screen with the documents
// opened lately, and the document being read.
package reader

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"path/filepath"
	"strings"
	"time"

	"github.com/abiriadev/ggpdf"
	"github.com/abiriadev/wdbps/internal/recent"
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/platform"
	"github.com/ironpark/ggui/ui"
	"github.com/ironpark/ggui/ui/icons"
	"github.com/ironpark/ggui/widget"
)

// Opener opens the document at path. It runs on a goroutine of its own.
type Opener func(ctx context.Context, path string) (ggpdf.Document, error)

// Options is what a Reader is made from.
type Options struct {
	// Open opens a document.
	Open Opener
	// Recent is the documents opened lately; nil for a list kept nowhere.
	Recent *recent.List
	// Browse opens a link that leads out of the document, as to a web page;
	// nil to follow none.
	Browse func(url string) error
	// Now is the time, for the list of documents opened lately; nil for
	// time.Now.
	Now func() time.Time
}

// Reader is the window's content. Make it with New and show what Build
// returns; its methods that take a ggui.UI run on the UI goroutine.
type Reader struct {
	open    Opener
	recent  *recent.List
	browse  func(string) error
	now     func() time.Time
	dialogs platform.FilePicker

	port ggui.Port // set by Build
	// reading is the document being read, nil on the start screen.
	reading *ggui.StateValue[*session]
	status  *ggui.StateValue[status]
	// opens counts the calls of Open, so that a document that finishes
	// opening after another was asked for is dropped.
	opens int
	// outline says whether the outline is shown beside the pages, and
	// split how much of the width it takes.
	outline *ggui.StateValue[bool]
	split   *ggui.StateValue[float64]
	// lately is what the start screen lists of r.recent.
	lately *ggui.StateValue[[]recent.Entry]
}

// status is the line above the window's content: a document being opened,
// or why the last one could not be.
type status struct {
	opening string
	failed  string
}

// New makes a Reader that shows the start screen.
func New(o Options) *Reader {
	if o.Recent == nil {
		o.Recent, _ = recent.Load(filepath.Join("/nonexistent", "wdbps-recent.json"))
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Reader{
		open:    o.Open,
		recent:  o.Recent,
		browse:  o.Browse,
		now:     o.Now,
		reading: ggui.State[*session](nil),
		status:  ggui.State(status{}),
		outline: ggui.State(true),
		split:   ggui.State(0.25),
		lately:  ggui.State(o.Recent.Entries()),
	}
}

// SetDialogs gives the Reader the file dialogs of the window it is in,
// which exist only once the App does.
func (r *Reader) SetDialogs(d platform.FilePicker) { r.dialogs = d }

// Build is the window's content.
func (r *Reader) Build(b ggui.Build) ggui.Widget {
	r.port = b.Port()
	content := ggui.View(r.reading, func(s *session) ggui.Widget {
		if s == nil {
			return r.start()
		}
		return s.build()
	})
	root := widget.Column(
		ggui.View(r.status, r.statusLine),
		widget.Expanded(content),
	).Stretch()
	open := widget.Shortcut(root, ggui.MustChord("cmd+o"), func() { ggui.RunAction(r.choose) })
	// A window closed with changes to save asks first.
	host := ggui.CurrentHost()
	host.OnCloseRequest(func() bool {
		allow := true
		ggui.RunAction(func(u ggui.UI) {
			if s := u.Peek(r.reading); s != nil && u.Peek(s.marks.dirty) {
				allow = false
				s.marks.leave(u, func(ggui.UI) { host.Close() })
			}
		})
		return allow
	})
	return widget.Pointer(open).OnDrop(r.drop)
}

// leave runs then once the document being read, if there is one, has
// had its changes saved or let go.
func (r *Reader) leave(u ggui.UI, then func(ggui.UI)) {
	if s := u.Peek(r.reading); s != nil {
		s.marks.leave(u, then)
		return
	}
	then(u)
}

// Open opens the document at path in place of the one being read, once
// that one's changes are saved or let go.
func (r *Reader) Open(u ggui.UI, path string) {
	r.leave(u, func(u ggui.UI) { r.openNow(u, path) })
}

func (r *Reader) openNow(u ggui.UI, path string) {
	r.opens++
	n := r.opens
	u.Set(r.status, status{opening: path})
	port := r.port
	go func() {
		doc, err := r.open(context.Background(), path)
		port.Post(func(u ggui.UI) {
			if n != r.opens {
				// Another was asked for since.
				if doc != nil {
					doc.Close()
				}
				return
			}
			r.opened(u, path, doc, err)
		})
	}()
}

// opened shows a document Open has opened, or says why it could not.
func (r *Reader) opened(u ggui.UI, path string, doc ggpdf.Document, err error) {
	if err != nil {
		u.Set(r.status, status{failed: fmt.Sprintf("Could not open %s: %v", filepath.Base(path), err)})
		return
	}
	u.Set(r.status, status{})
	left := r.recent.Opened(path, r.now())
	u.Set(r.lately, r.recent.Entries())
	old := u.Peek(r.reading)
	u.Set(r.reading, newSession(r, left, doc))
	if w := ggui.CurrentWindow(); w != nil {
		w.SetTitle(filepath.Base(path) + " - wdbps")
	}
	if old != nil {
		// Once the pages of the old document are gone from the window.
		r.port.Post(func(ggui.UI) { go old.doc.Close() })
	}
}

// Close closes the document being read and shows the start screen, once
// its changes are saved or let go.
func (r *Reader) Close(u ggui.UI) { r.leave(u, r.closeNow) }

func (r *Reader) closeNow(u ggui.UI) {
	old := u.Peek(r.reading)
	if old == nil {
		return
	}
	u.Set(r.reading, nil)
	u.Set(r.lately, r.recent.Entries()) // with where the document was left
	if w := ggui.CurrentWindow(); w != nil {
		w.SetTitle("wdbps")
	}
	r.port.Post(func(ggui.UI) { go old.doc.Close() })
}

// Reading is the path of the document being read, empty on the start
// screen.
func (r *Reader) Reading(u ggui.UI) string {
	if s := u.Peek(r.reading); s != nil {
		return s.path
	}
	return ""
}

var pdfs = []platform.FileFilter{
	{Name: "PDF documents", Extensions: []string{"pdf"}},
	{Name: "All files"},
}

// choose asks for a document in the platform's dialog and opens it.
func (r *Reader) choose(u ggui.UI) {
	if r.dialogs == nil {
		return
	}
	dir := ""
	if s := u.Peek(r.reading); s != nil {
		dir = filepath.Dir(s.path)
	}
	path, err := r.dialogs.OpenFile(platform.FileDialog{Title: "Open a PDF", Directory: dir, Filters: pdfs})
	switch {
	case errors.Is(err, platform.ErrCanceled):
	case err != nil:
		u.Set(r.status, status{failed: "Could not show the file dialog: " + err.Error()})
	default:
		r.Open(u, path)
	}
}

// drop opens the first PDF dropped onto the window.
func (r *Reader) drop(ev ggui.DropEvent) {
	ggui.RunAction(func(u ggui.UI) {
		for _, path := range ev.Paths() {
			if strings.EqualFold(filepath.Ext(path), ".pdf") {
				r.Open(u, path)
				return
			}
		}
		u.Set(r.status, status{failed: "Only a PDF can be opened."})
	})
}

var (
	failedFill = color.NRGBA{R: 0xfd, G: 0xec, B: 0xec, A: 0xff}
	openFill   = color.NRGBA{R: 0xec, G: 0xf2, B: 0xfd, A: 0xff}
)

func (r *Reader) statusLine(st status) ggui.Widget {
	switch {
	case st.failed != "":
		return widget.Box(widget.Row(
			widget.Expanded(widget.Text(st.failed)),
			ui.Button("Dismiss", func(u ggui.UI) { u.Set(r.status, status{}) }).Ghost(),
		).Space(1).Align(widget.AlignCenter)).Pad(4, 12).Fill(failedFill)
	case st.opening != "":
		return widget.Box(widget.Row(
			ui.Spinner(),
			widget.Text("Opening "+filepath.Base(st.opening)+"..."),
		).Space(1).Align(widget.AlignCenter)).Pad(8, 12).Fill(openFill)
	}
	return ggui.Empty()
}

// start is the start screen: a way to open a document and the documents
// opened lately.
func (r *Reader) start() ggui.Widget {
	list := ggui.View(r.lately, func(entries []recent.Entry) ggui.Widget {
		if len(entries) == 0 {
			return ui.Caption("The documents you open will be listed here.")
		}
		items := make([]ggui.Widget, len(entries))
		for i, e := range entries {
			items[i] = r.lateItem(e)
		}
		return widget.Scroll(widget.Column(items...).Space(0.25).Stretch())
	})
	column := widget.Column(
		ui.Title("We deserve better PDF support"),
		ui.Caption("Open a PDF, or drop one onto the window."),
		widget.Row(ui.Button("Open...", r.choose).Icon(icons.RoleSpec(icons.File))),
		ui.Divider(),
		widget.Expanded(list),
	).Space(1).Stretch()
	return widget.Align(widget.Box(column).MaxWidth(640).Pad(32)).Top()
}

// lateItem is a document of the start screen's list, which opens it, with
// a button that takes it off the list.
func (r *Reader) lateItem(e recent.Entry) ggui.Widget {
	name := filepath.Base(e.Path)
	forget := ui.ButtonWith(ui.Icon(icons.Close), func(u ggui.UI) {
		r.recent.Forget(e.Path)
		u.Set(r.lately, r.recent.Entries())
	}).Ghost().Size(ui.ButtonIconSmall).Name("Forget " + name)
	return ui.Item(name, fmt.Sprintf("%s, page %d", filepath.Dir(e.Path), e.Page+1)).
		MediaIcon(icons.File).
		Action(forget).
		OnTap(func() { ggui.RunAction(func(u ggui.UI) { r.Open(u, e.Path) }) })
}
