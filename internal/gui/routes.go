package gui

import (
	"net/http"
)

// route is one thing the server answers: a method and a path.
type route struct {
	method, path string
	handle       http.HandlerFunc
}

// routeTable is every route, in one place, so that a test can go over all
// of them. Only a POST changes anything; a GET only reads.
func (s *Server) routeTable() []route {
	return []route{
		{http.MethodGet, "/", s.page},
		{http.MethodGet, "/api/session", s.sessionInfo},
		{http.MethodGet, "/api/job", s.currentJob},
		{http.MethodGet, "/api/events", s.events},
		{http.MethodPost, "/api/jobs/build", s.startBuild},
		{http.MethodPost, "/api/jobs/vendor", s.startVendor},
		{http.MethodPost, "/api/jobs/guest-fetch", s.startGuestFetch},
		{http.MethodPost, "/api/jobs/import", s.startImport},
		{http.MethodPost, "/api/jobs/cancel", s.cancelJob},
	}
}

// routes returns the handler that answers the route table.
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	for _, r := range s.routeTable() {
		pattern := r.method + " " + r.path
		if r.path == "/" {
			pattern += "{$}"
		}
		mux.HandleFunc(pattern, r.handle)
	}
	return mux
}

// placeholderPage is what "/" shows until the pages come: the server is
// driven through its API meanwhile.
const placeholderPage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>frostroot</title></head>
<body><p>frostroot is running. Its pages come in a later version; until
then the API under /api/ is what answers.</p></body></html>
`

// page answers "/".
func (s *Server) page(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if _, err := w.Write([]byte(placeholderPage)); err != nil {
		s.logger.Printf("writing the page: %v", err)
	}
}

// session is what a page learns of the server it talks to.
type session struct {
	Version string `json:"version"`
	// ShowFolders says whether Show in folder is offered.
	ShowFolders bool `json:"showFolders"`
}

// sessionInfo answers GET /api/session.
func (s *Server) sessionInfo(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, session{Version: s.options.Version, ShowFolders: s.options.ShowFolders})
}
