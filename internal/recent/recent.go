// Package recent keeps the documents a reader opened lately, and where in
// each it was, in a file of its own between runs.
package recent

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Max is how many documents a List keeps; the one opened longest ago goes
// first.
const Max = 30

// Entry is one document and where the reader left it.
type Entry struct {
	Path   string    `json:"path"`
	Page   int       `json:"page"`           // from zero
	Zoom   float64   `json:"zoom,omitempty"` // zero for none kept
	Opened time.Time `json:"opened"`
}

// List is the documents opened lately, the latest first. Its methods may be
// called from any goroutine.
type List struct {
	file string

	mu      sync.Mutex
	entries []Entry
	// pending is the save that a change has asked for and that has not
	// run yet; see saveSoon.
	pending *time.Timer
}

// Load reads the List kept in file. A file that is not there yet is an
// empty List; one that cannot be read is an error, with an empty List that
// will write over it.
func Load(file string) (*List, error) {
	l := &List{file: file}
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, err
	}
	if err := json.Unmarshal(data, &l.entries); err != nil {
		l.entries = nil
		return l, err
	}
	return l, nil
}

// Entries is a copy of the List, the latest first.
func (l *List) Entries() []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.entries)
}

// Find is the entry for path, if the List has one.
func (l *List) Find(path string) (Entry, bool) {
	path = clean(path)
	l.mu.Lock()
	defer l.mu.Unlock()
	if i := l.index(path); i >= 0 {
		return l.entries[i], true
	}
	return Entry{}, false
}

// Opened puts path first, as opened at now, keeping where it was left, and
// returns its entry.
func (l *List) Opened(path string, now time.Time) Entry {
	path = clean(path)
	l.mu.Lock()
	defer l.mu.Unlock()
	e := Entry{Path: path}
	if i := l.index(path); i >= 0 {
		e = l.entries[i]
		l.entries = slices.Delete(l.entries, i, i+1)
	}
	e.Opened = now
	l.entries = slices.Insert(l.entries, 0, e)
	if len(l.entries) > Max {
		l.entries = l.entries[:Max]
	}
	l.saveSoon()
	return e
}

// Left notes where in path the reader is: its page and zoom. It does
// nothing for a path the List does not have.
func (l *List) Left(path string, page int, zoom float64) {
	path = clean(path)
	l.mu.Lock()
	defer l.mu.Unlock()
	i := l.index(path)
	if i < 0 || (l.entries[i].Page == page && l.entries[i].Zoom == zoom) {
		return
	}
	l.entries[i].Page, l.entries[i].Zoom = page, zoom
	l.saveSoon()
}

// Forget takes path off the List.
func (l *List) Forget(path string) {
	path = clean(path)
	l.mu.Lock()
	defer l.mu.Unlock()
	if i := l.index(path); i >= 0 {
		l.entries = slices.Delete(l.entries, i, i+1)
		l.saveSoon()
	}
}

// Save writes the List to its file now, in place of any save a change has
// asked for.
func (l *List) Save() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending != nil {
		l.pending.Stop()
		l.pending = nil
	}
	return l.write()
}

// saveDelay is how long a change waits to be saved, so that a reader
// turning page after page writes the file once.
const saveDelay = time.Second

// saveSoon saves the List a moment after the last change. l.mu is held.
func (l *List) saveSoon() {
	if l.pending != nil {
		l.pending.Stop()
	}
	l.pending = time.AfterFunc(saveDelay, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.pending = nil
		_ = l.write() // a later change or Save tries again
	})
}

// write writes the List to a file beside l.file and moves it over l.file,
// so that a run stopped halfway leaves the old List. l.mu is held.
func (l *List) write() error {
	data, err := json.MarshalIndent(l.entries, "", "\t")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.file), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(l.file), ".recent-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), l.file)
}

func (l *List) index(path string) int {
	return slices.IndexFunc(l.entries, func(e Entry) bool { return e.Path == path })
}

// clean makes path absolute, so that one document opened from two folders
// is one entry.
func clean(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return filepath.Clean(path)
}
