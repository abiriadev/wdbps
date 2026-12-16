// Command wdbps reads PDF documents.
//
//	wdbps [file.pdf]
//
// It opens the file it is given, or a start screen with the documents
// opened lately. The name stands for "we deserve better PDF support".
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/abiriadev/ggpdf"
	"github.com/abiriadev/ggpdf/pdfium"
	"github.com/abiriadev/wdbps/internal/reader"
	"github.com/abiriadev/wdbps/internal/recent"
	"github.com/ironpark/ggui"
	"github.com/ironpark/ggui/platform"
)

func main() {
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: wdbps [file.pdf]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() > 1 {
		flag.Usage()
		os.Exit(2)
	}

	config, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}
	list, err := recent.Load(filepath.Join(config, "wdbps", "recent.json"))
	if err != nil {
		log.Printf("the documents opened lately could not be read: %v", err)
	}

	engine := startEngine()
	r := reader.New(reader.Options{
		Open: func(ctx context.Context, path string) (ggpdf.Document, error) {
			e, err := engine()
			if err != nil {
				return nil, err
			}
			return e.Open(path)
		},
		Recent: list,
		Browse: platform.OpenURL,
	})

	app := ggui.NewApp(ggui.AppConfig{
		ID:        "dev.abiria.wdbps",
		Title:     "wdbps",
		Width:     1200,
		Height:    900,
		MinWidth:  480,
		MinHeight: 360,
		Resizable: true,
	}, func(b ggui.Build) ggui.Widget {
		content := r.Build(b)
		if flag.NArg() == 1 {
			path := flag.Arg(0)
			b.Port().Post(func(u ggui.UI) { r.Open(u, path) })
		}
		return content
	})
	r.SetDialogs(app.Dialogs())
	runErr := app.Run()

	if err := list.Save(); err != nil {
		log.Printf("the documents opened lately could not be saved: %v", err)
	}
	if e, err := engine(); err == nil {
		e.Close()
	}
	if runErr != nil {
		log.Fatal(runErr)
	}
}

// startEngine starts PDFium on a goroutine of its own, for the first start
// on a machine compiles it, and returns what waits for it. The compiled
// code is kept in the user's cache, so later starts take a moment.
func startEngine() func() (*pdfium.Engine, error) {
	var (
		once   sync.Once
		e      *pdfium.Engine
		err    error
		ready  = make(chan struct{})
		create = func() {
			defer close(ready)
			cache, cerr := os.UserCacheDir()
			if cerr != nil {
				err = cerr
				return
			}
			e, err = pdfium.New(pdfium.Options{CacheDir: filepath.Join(cache, "wdbps", "pdfium")})
		}
	)
	go once.Do(create)
	return func() (*pdfium.Engine, error) {
		<-ready
		return e, err
	}
}
