package gui

import (
	"embed"
	"net/http"
)

// pageFiles are the page, its stylesheet and its script: plain HTML, CSS and
// JavaScript, with no framework, no build step and nothing from the
// network, so that what the browser runs is what this binary holds.
//
//go:embed pages
var pageFiles embed.FS

// pageFile is one embedded file and the path it is served at.
type pageFile struct {
	path, name, contentType string
}

// servedPages returns every embedded file the server serves. The page at
// "/" draws every screen from the API; its stylesheet, its script and its
// icon, which a window shows in its title bar and the task bar, are the
// only other files, and the page names nothing else. The icon is at
// /favicon.svg, behind the guard as every file is; a browser's own ask for
// /favicon.ico, which carries no cookie, is refused as any other request
// without one.
func servedPages() []pageFile {
	return []pageFile{
		{"/", "pages/index.html", "text/html; charset=utf-8"},
		{"/frostroot.css", "pages/frostroot.css", "text/css; charset=utf-8"},
		{"/frostroot.js", "pages/frostroot.js", "text/javascript; charset=utf-8"},
		{"/favicon.svg", "pages/favicon.svg", "image/svg+xml"},
	}
}

// servePage returns the handler of an embedded file. It is behind the
// guard, as every route is: a page is served only to a session, with the
// same Content-Security-Policy.
func (s *Server) servePage(file pageFile) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		content, err := pageFiles.ReadFile(file.name)
		if err != nil {
			s.logger.Printf("reading %s: %v", file.name, err)
			http.Error(w, "the page is missing from this binary", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", file.contentType)
		if _, err := w.Write(content); err != nil {
			s.logger.Printf("writing %s: %v", file.path, err)
		}
	}
}
