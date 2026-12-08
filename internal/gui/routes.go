package gui

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// route is one thing the server answers: a method and a path.
type route struct {
	method, path string
	handle       http.HandlerFunc
}

// routeTable is every route, in one place, so that a test can go over all
// of them. Only a POST changes anything; a GET only reads.
func (s *Server) routeTable() []route {
	var routes []route
	for _, file := range servedPages() {
		routes = append(routes, route{http.MethodGet, file.path, s.servePage(file)})
	}
	return append(routes, []route{
		{http.MethodGet, "/api/session", s.sessionInfo},
		{http.MethodGet, "/api/readiness", s.readiness},
		{http.MethodGet, "/api/images", s.images},
		{http.MethodGet, "/api/image", s.image},
		{http.MethodPost, "/api/images/open", s.openFolder},
		{http.MethodPost, "/api/images/new", s.newImage},
		{http.MethodPost, "/api/images/write", s.writeImage},
		{http.MethodGet, "/api/form", s.formFields},
		{http.MethodPost, "/api/form/check", s.checkAnswers},
		{http.MethodPost, "/api/search", s.search},
		{http.MethodGet, "/api/job", s.currentJob},
		{http.MethodGet, "/api/events", s.events},
		{http.MethodPost, "/api/jobs/build", s.startBuild},
		{http.MethodPost, "/api/jobs/vendor", s.startVendor},
		{http.MethodPost, "/api/jobs/guest-fetch", s.startGuestFetch},
		{http.MethodPost, "/api/jobs/import", s.startImport},
		{http.MethodPost, "/api/jobs/cancel", s.cancelJob},
		{http.MethodPost, "/api/show", s.showInFolder},
		{http.MethodGet, "/api/browse", s.browse},
		{http.MethodPost, "/api/certificates/add", s.addCertificate},
		{http.MethodPost, "/api/quit", s.quitServer},
		{http.MethodGet, "/api/images/folder", s.checkFolder},
		{http.MethodGet, "/api/import/name", s.checkImportName},
		{http.MethodGet, "/api/certificates/store", s.storeCertificate},
		{http.MethodPost, "/api/certificates/store/save", s.saveStoreCertificate},
	}...)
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

// readiness answers GET /api/readiness: whether this host can build, and
// the first thing it lacks when it cannot.
func (s *Server) readiness(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, s.options.Commands.Readiness(r.Context()))
}

// images answers GET /api/images.
func (s *Server) images(w http.ResponseWriter, _ *http.Request) {
	images := s.options.Commands.Images()
	if images == nil {
		images = []Image{}
	}
	s.writeJSON(w, http.StatusOK, images)
}

// image answers GET /api/image?dir=: one image the GUI knows.
func (s *Server) image(w http.ResponseWriter, r *http.Request) {
	image, known := s.knownImage(r.URL.Query().Get("dir"))
	if !known {
		s.writeError(w, http.StatusNotFound, "no image the GUI knows is in that folder")
		return
	}
	s.writeJSON(w, http.StatusOK, image)
}

// openFolder answers POST /api/images/open: a folder with a frostroot.toml
// becomes an image the GUI knows, wherever it is.
func (s *Server) openFolder(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Dir string `json:"dir"`
	}
	if err := readJSON(w, r, &request); err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !filepath.IsAbs(request.Dir) {
		s.writeError(w, http.StatusBadRequest, "the folder is not an absolute path")
		return
	}
	image, err := s.options.Commands.OpenFolder(filepath.Clean(request.Dir))
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, image)
}

// showInFolder answers POST /api/show: the file manager opens at an image's
// folder, or at a file in it. Only a server the person sits at offers it.
func (s *Server) showInFolder(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Dir  string `json:"dir"`
		File string `json:"file"`
	}
	if !s.readKnownDir(w, r, &request, func() string { return request.Dir }) {
		return
	}
	if !s.options.ShowFolders {
		s.writeError(w, http.StatusNotFound, "Show in folder is not offered by a server started with --no-browser")
		return
	}
	path := request.Dir
	if request.File != "" {
		if !filepath.IsLocal(filepath.FromSlash(request.File)) {
			s.writeError(w, http.StatusBadRequest, "the file is not in the image's folder")
			return
		}
		path = filepath.Join(request.Dir, filepath.FromSlash(request.File))
	}
	if err := s.options.Commands.ShowInFolder(path); err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, struct{}{})
}

// listing is what the picker shows of a folder.
type listing struct {
	// Dir is the folder listed, "" for the starting places alone, and
	// Parent the folder above it, "" at the top of a drive.
	Dir    string `json:"dir"`
	Parent string `json:"parent,omitempty"`
	// Roots are where the picker starts: the home folder, and the drives.
	Roots   []string `json:"roots"`
	Entries []entry  `json:"entries"`
}

// entry is a folder, or a file the picker asked for, in a listing.
type entry struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Folder bool   `json:"folder"`
}

// browse answers GET /api/browse?dir=&files=: the folders in dir, and the
// files whose names end in one of files, comma-separated, such as
// ".img.gz" or ".pem,.crt,.cer". A browser gives a page a file's contents
// and not its path, so a folder for an image and a file a command reads are
// picked here. It only reads names; what is picked is checked where it is
// used.
func (s *Server) browse(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	answer := listing{Roots: s.options.Roots(), Entries: []entry{}}
	if answer.Roots == nil {
		answer.Roots = []string{}
	}
	dir := query.Get("dir")
	if dir == "" {
		s.writeJSON(w, http.StatusOK, answer)
		return
	}
	if !filepath.IsAbs(dir) {
		s.writeError(w, http.StatusBadRequest, "the folder is not an absolute path")
		return
	}
	dir = filepath.Clean(dir)
	var suffixes []string
	for suffix := range strings.SplitSeq(query.Get("files"), ",") {
		if suffix = strings.ToLower(strings.TrimSpace(suffix)); suffix != "" {
			suffixes = append(suffixes, suffix)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		s.writeError(w, http.StatusNotFound, fmt.Sprintf("cannot list %s: %v", dir, err))
		return
	}
	answer.Dir = dir
	if parent := filepath.Dir(dir); parent != dir {
		answer.Parent = parent
	}
	for _, found := range entries {
		name := found.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		path := filepath.Join(dir, name)
		// A link is listed as what it leads to.
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if info.IsDir() {
			answer.Entries = append(answer.Entries, entry{Name: name, Path: path, Folder: true})
			continue
		}
		if info.Mode().IsRegular() && hasAnySuffix(strings.ToLower(name), suffixes) {
			answer.Entries = append(answer.Entries, entry{Name: name, Path: path})
		}
	}
	s.writeJSON(w, http.StatusOK, answer)
}

// addCertificate answers POST /api/certificates/add: the certificate
// authority in file, a file the picker chose, is copied into the image's
// certs/ folder as PEM, and the answer is the path the recipe names it by.
// The recipe is not changed: the page adds the path to the certificates
// answer, and the write checks it as edit does.
func (s *Server) addCertificate(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Dir  string `json:"dir"`
		File string `json:"file"`
	}
	if !s.readKnownDir(w, r, &request, func() string { return request.Dir }) {
		return
	}
	if !filepath.IsAbs(request.File) {
		s.writeError(w, http.StatusBadRequest, "the certificate file is not an absolute path")
		return
	}
	path, err := s.options.Commands.AddCertificate(request.Dir, filepath.Clean(request.File))
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, struct {
		Path string `json:"path"`
	}{path})
}

// checkFolder answers GET /api/images/folder?dir=: whether a folder the
// picker chose can take a new image. It only reads.
func (s *Server) checkFolder(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("dir")
	if !filepath.IsAbs(dir) {
		s.writeError(w, http.StatusBadRequest, "the folder is not an absolute path")
		return
	}
	s.writeJSON(w, http.StatusOK, s.options.Commands.CheckFolder(filepath.Clean(dir)))
}

// checkImportName answers GET /api/import/name?name=: whether import would
// take the name, asked before the import starts. It only reads.
func (s *Server) checkImportName(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, s.options.Commands.CheckImportName(r.URL.Query().Get("name")))
}

// failedHost returns the host whose certificate the last job's failure
// says was not trusted, or "".
func (s *Server) failedHost() string {
	job := s.jobs.snapshot()
	if job == nil || job.Outcome == nil || job.Outcome.Failure == nil {
		return ""
	}
	return job.Outcome.Failure.Host
}

// storeCertificate answers GET /api/certificates/store: the authority in
// this machine's store that signed what the host the last job failed on
// presents. Only that host is asked, never one a page names, and the one
// connection reads its certificates and sends nothing.
func (s *Server) storeCertificate(w http.ResponseWriter, r *http.Request) {
	host := s.failedHost()
	if host == "" {
		s.writeError(w, http.StatusNotFound, "no job failed on a host's certificate")
		return
	}
	offer, err := s.options.Commands.StoreCertificate(r.Context(), host)
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, offer)
}

// saveStoreCertificate answers POST /api/certificates/store/save {sha256}:
// the certificate the store offered is written as PEM, and the answer is
// its file, which the page uses as a file it chose.
func (s *Server) saveStoreCertificate(w http.ResponseWriter, r *http.Request) {
	var request struct {
		SHA256 string `json:"sha256"`
	}
	if err := readJSON(w, r, &request); err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	file, err := s.options.Commands.SaveStoreCertificate(request.SHA256)
	if err != nil {
		s.writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, struct {
		File string `json:"file"`
	}{file})
}

// hasAnySuffix reports whether name ends in one of suffixes.
func hasAnySuffix(name string, suffixes []string) bool {
	for _, suffix := range suffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// quitServer answers POST /api/quit: the server stops at once, as it would
// after ten minutes with no page. Not while a job runs, which it would
// leave behind or have to wait for.
func (s *Server) quitServer(w http.ResponseWriter, r *http.Request) {
	if err := readJSON(w, r, &struct{}{}); err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if running := s.jobs.runningJob(); running != nil {
		s.writeJSON(w, http.StatusConflict, apiError{Error: jobNoun[running.Name] + " is running; cancel it first", Job: running})
		return
	}
	s.quitOnce.Do(func() { close(s.quit) })
	s.writeJSON(w, http.StatusAccepted, struct{}{})
}
