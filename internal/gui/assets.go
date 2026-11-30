package gui

import (
	"embed"
	"io/fs"
)

// The window's web page: index.html, app.js, style.css, the two brand fonts
// with their license, and the pictures under bilder/ (named by catalog key).
//
//go:embed all:frontend
var frontendFS embed.FS

// Frontend returns the web page's files, rooted at the page.
func Frontend() fs.FS {
	sub, err := fs.Sub(frontendFS, "frontend")
	if err != nil {
		panic(err) // the embed directive guarantees the folder
	}
	return sub
}

func init() {
	pictureExists = func(name string) bool {
		_, err := fs.Stat(Frontend(), name)
		return err == nil
	}
}
