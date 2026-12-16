package recent

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenedKeepsTheLatestFirst(t *testing.T) {
	file := filepath.Join(t.TempDir(), "recent.json")
	l, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	l.Opened("/books/a.pdf", start)
	l.Opened("/books/b.pdf", start.Add(time.Minute))
	l.Left("/books/a.pdf", 41, 1.5)

	// Opened again: first, where it was left.
	e := l.Opened("/books/a.pdf", start.Add(2*time.Minute))
	if e.Page != 41 || e.Zoom != 1.5 {
		t.Errorf("reopened at page %d, zoom %v; want 41, 1.5", e.Page, e.Zoom)
	}
	got := l.Entries()
	if len(got) != 2 || got[0].Path != "/books/a.pdf" || got[1].Path != "/books/b.pdf" {
		t.Fatalf("entries %+v", got)
	}

	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	again, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := again.Find("/books/a.pdf"); !ok || e.Page != 41 || !e.Opened.Equal(start.Add(2*time.Minute)) {
		t.Errorf("after a reload: %+v, %v", e, ok)
	}
}

func TestTheListIsBounded(t *testing.T) {
	l, _ := Load(filepath.Join(t.TempDir(), "recent.json"))
	now := time.Now()
	for i := range Max + 5 {
		l.Opened(filepath.Join("/books", string(rune('a'+i%26))+string(rune('0'+i/26))+".pdf"), now)
	}
	if got := len(l.Entries()); got != Max {
		t.Errorf("%d entries, want %d", got, Max)
	}
	l.Save()
}

func TestAPathIsOneEntryFromAnyFolder(t *testing.T) {
	dir := t.TempDir()
	l, _ := Load(filepath.Join(dir, "recent.json"))
	t.Chdir(dir)
	l.Opened("book.pdf", time.Now())
	if _, ok := l.Find(filepath.Join(dir, "book.pdf")); !ok {
		t.Error("a relative path was not found by its absolute one")
	}
	l.Forget(filepath.Join(dir, "sub", "..", "book.pdf"))
	if len(l.Entries()) != 0 {
		t.Error("Forget by another spelling of the path left the entry")
	}
	l.Save()
}

func TestAChangeIsSavedSoon(t *testing.T) {
	file := filepath.Join(t.TempDir(), "recent.json")
	l, _ := Load(file)
	l.Opened("/books/a.pdf", time.Now())
	deadline := time.Now().Add(5 * saveDelay)
	for {
		if _, err := os.Stat(file); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the change was not saved")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestABrokenFileIsAnErrorAndAnEmptyList(t *testing.T) {
	file := filepath.Join(t.TempDir(), "recent.json")
	os.WriteFile(file, []byte("{not json"), 0o644)
	l, err := Load(file)
	if err == nil {
		t.Error("a broken file read without an error")
	}
	if len(l.Entries()) != 0 {
		t.Error("a broken file gave entries")
	}
}
