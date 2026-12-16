package reader

import (
	"context"
	"sync"

	"github.com/abiriadev/ggpdf"
)

// texts is the text of a document's pages, read from it once each, for a
// search and a selection to share. Its methods may be called from any
// goroutine.
type texts struct {
	doc ggpdf.Document

	mu    sync.Mutex
	pages map[int]*ggpdf.Text
}

func newTexts(doc ggpdf.Document) *texts {
	return &texts{doc: doc, pages: map[int]*ggpdf.Text{}}
}

// cached is the text of a page if it has been read, for the UI goroutine,
// which does not wait for a document.
func (t *texts) cached(page int) (*ggpdf.Text, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	text, ok := t.pages[page]
	return text, ok
}

// page is the text of a page, read from the document the first time it
// is asked for. Two calls for a page not read yet may both read it.
func (t *texts) page(ctx context.Context, page int) (*ggpdf.Text, error) {
	t.mu.Lock()
	text, ok := t.pages[page]
	t.mu.Unlock()
	if ok {
		return text, nil
	}
	text, err := t.doc.Text(ctx, page)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	t.pages[page] = text
	t.mu.Unlock()
	return text, nil
}
