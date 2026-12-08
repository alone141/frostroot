package gui

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// secretBytes is how long the token and the session are: 256 bits.
const secretBytes = 32

// tokenParameter is the query parameter of the opened URL that carries the
// token.
const tokenParameter = "token"

// Options are what a Server is made of. Everything a test would replace is
// here: the clock, the randomness, the log.
type Options struct {
	// Port is the port the server listens on, at 127.0.0.1: what the Host
	// and Origin checks hold requests to.
	Port int
	// Commands is frostroot.
	Commands Commands
	// Version is frostroot's, which the session route says.
	Version string
	// ShowFolders says whether Show in folder is offered: a server started
	// without --no-browser runs on the machine the person sits at.
	ShowFolders bool
	// Roots are where the folder and file picker starts: the home folder,
	// and the drives on Windows.
	Roots func() []string
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Random is where the token and the session come from; nil means
	// crypto/rand.
	Random io.Reader
	// Log is where refusals and errors are written, never with a query, a
	// cookie or a token; nil writes nothing.
	Log io.Writer
	// IdleTimeout is how long the server waits with no page and no job
	// before it stops; 0 means DefaultIdleTimeout.
	IdleTimeout time.Duration
	// Ticks are when the server looks at whether it has been idle long
	// enough, each carrying the time it looks at, as a time.Ticker's do;
	// nil means it never stops for that.
	Ticks <-chan time.Time
	// InWindow reports whether the pages are in a window frostroot opened
	// for them, whose closing is the program's end; nil means they are not.
	// It is asked at each tick, since the window is opened after the server
	// is made, and a window that did not open falls back to a tab. Once a
	// page has followed the events, a server whose pages are in a window
	// stops when there has been no page, no job and no request for
	// WindowGrace. Before any page has, the idle timeout decides, so that a
	// window that never appeared does not end the server at once.
	InWindow func() bool
	// WindowGrace is how long a server whose pages are in a window waits
	// with no page before it stops: long enough for a reload, or for the
	// event stream to reconnect; 0 means DefaultWindowGrace.
	WindowGrace time.Duration
	// OnTokenSwapped is called each time a request with the token is given
	// the cookie, before it is answered; nil calls nothing. Only a request
	// that carries the token calls it, so no page of another origin can.
	OnTokenSwapped func()
}

// DefaultIdleTimeout is how long a server with no page and no job waits
// before it stops.
const DefaultIdleTimeout = 10 * time.Minute

// DefaultWindowGrace is how long a server whose window was closed waits for
// a page to come back before it stops. A reload reconnects within a second
// or two and EventSource retries a dropped stream after about three, so 20
// seconds covers both, and a moment's hiccup, while closing the window
// still reads as closing the program.
const DefaultWindowGrace = 20 * time.Second

// Server is the local server: its secrets, its routes and its one job.
type Server struct {
	options Options
	// token is what the opened URL carries; session is what the cookie
	// holds once the token is swapped for it. They differ, so that no
	// response ever carries the token.
	token, session string
	cookieName     string
	// hosts are the Host values a request may carry, and origins the Origin
	// values a POST may carry.
	hosts, origins []string
	logger         *log.Logger
	handler        http.Handler
	jobs           *jobs
	// quit is closed when a page asks the server to stop.
	quit     chan struct{}
	quitOnce sync.Once
	// stopping is closed when Serve stops, which ends every event stream:
	// a stream never ends on its own.
	stopping chan struct{}
	stopOnce sync.Once
}

// New returns the server for options, with fresh secrets.
func New(options Options) (*Server, error) {
	if options.Port <= 0 || options.Port > 65535 {
		return nil, fmt.Errorf("port %d is not a TCP port", options.Port)
	}
	if options.Commands == nil {
		return nil, errors.New("no commands to serve")
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Random == nil {
		options.Random = rand.Reader
	}
	if options.IdleTimeout <= 0 {
		options.IdleTimeout = DefaultIdleTimeout
	}
	if options.WindowGrace <= 0 {
		options.WindowGrace = DefaultWindowGrace
	}
	if options.InWindow == nil {
		options.InWindow = func() bool { return false }
	}
	if options.Roots == nil {
		options.Roots = func() []string { return nil }
	}
	token, err := newSecret(options.Random)
	if err != nil {
		return nil, err
	}
	session, err := newSecret(options.Random)
	if err != nil {
		return nil, err
	}
	port := strconv.Itoa(options.Port)
	logOutput := options.Log
	if logOutput == nil {
		logOutput = io.Discard
	}
	s := &Server{
		options: options,
		token:   token,
		session: session,
		// Browsers keep cookies by host and not by port, so two servers on
		// one machine, one reached through ssh -L, would each replace the
		// other's under one name.
		cookieName: "frostroot-session-" + port,
		hosts:      []string{"127.0.0.1:" + port, "localhost:" + port},
		origins:    []string{"http://127.0.0.1:" + port, "http://localhost:" + port},
		logger:     log.New(logOutput, "frostroot gui: ", 0),
		jobs:       newJobs(options.Now),
		quit:       make(chan struct{}),
		stopping:   make(chan struct{}),
	}
	s.handler = s.guard(s.routes())
	return s, nil
}

// newSecret returns 256 random bits in hex.
func newSecret(random io.Reader) (string, error) {
	secret := make([]byte, secretBytes)
	if _, err := io.ReadFull(random, secret); err != nil {
		return "", fmt.Errorf("making a secret: %w", err)
	}
	return hex.EncodeToString(secret), nil
}

// URL is the address that opens the pages: the one URL that carries the
// token. Whoever has it can use the server, so it goes only to the browser
// and to the file only its user can read.
func (s *Server) URL() string {
	return "http://127.0.0.1:" + strconv.Itoa(s.options.Port) + "/?" + tokenParameter + "=" + s.token
}

// Handler is the server's whole HTTP handler, the checks included.
func (s *Server) Handler() http.Handler { return s.handler }

// guard checks every request before next sees it: the Host, then the
// token or the cookie, then the Origin of a POST. It sets the headers every
// response carries, and never a CORS header.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Cache-Control", "no-store")
		if !contains(s.hosts, r.Host) {
			// A page of another site that resolved its own name to 127.0.0.1:
			// DNS rebinding.
			s.refuse(w, r, "the Host is not this server's")
			return
		}
		if r.URL.Path == "/" && r.URL.Query().Has(tokenParameter) {
			s.swapToken(w, r)
			return
		}
		if !s.hasSession(r) {
			s.refuse(w, r, "no session")
			return
		}
		if r.Method == http.MethodPost && !contains(s.origins, r.Header.Get("Origin")) {
			// A form or a fetch from another site, which the cookie alone
			// would not stop: SameSite keeps the cookie from a cross-site
			// request, and this keeps the request from mattering.
			s.refuse(w, r, "the Origin is not this server's")
			return
		}
		s.jobs.touch()
		next.ServeHTTP(w, r)
	})
}

// swapToken answers the opened URL: with the right token, it sets the
// session cookie and sends the browser to the same page without the token,
// so that the token stays out of the page's address and of every response.
func (s *Server) swapToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || !sameSecret(r.URL.Query().Get(tokenParameter), s.token) {
		s.refuse(w, r, "not this server's token")
		return
	}
	if s.options.OnTokenSwapped != nil {
		s.options.OnTokenSwapped()
	}
	http.SetCookie(w, &http.Cookie{
		Name:     s.cookieName,
		Value:    s.session,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// hasSession reports whether the request carries the session cookie.
func (s *Server) hasSession(r *http.Request) bool {
	cookie, err := r.Cookie(s.cookieName)
	return err == nil && sameSecret(cookie.Value, s.session)
}

// sameSecret compares a secret in constant time.
func sameSecret(given, secret string) bool {
	return subtle.ConstantTimeCompare([]byte(given), []byte(secret)) == 1
}

// refuse answers 403 and logs the method and the path, never the query,
// which may hold the token.
func (s *Server) refuse(w http.ResponseWriter, r *http.Request, reason string) {
	s.logger.Printf("refused %s %s: %s", r.Method, r.URL.Path, reason)
	http.Error(w, "forbidden", http.StatusForbidden)
}

// contains reports whether values holds value.
func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// maxRequestBytes bounds a request's JSON body.
const maxRequestBytes = 1 << 20

// apiError is the body of an answer that is not a success.
type apiError struct {
	Error string `json:"error"`
	// Job is the job that keeps the request from being done: the one that
	// runs.
	Job *Job `json:"job,omitempty"`
}

// writeJSON answers with value as JSON.
func (s *Server) writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		s.logger.Printf("writing an answer: %v", err)
	}
}

// writeError answers status with message.
func (s *Server) writeError(w http.ResponseWriter, status int, message string) {
	s.writeJSON(w, status, apiError{Error: message})
}

// readJSON decodes the request's body into value, strictly: an unknown
// field is an error, so that a page and the server cannot drift apart
// unnoticed.
func readJSON(w http.ResponseWriter, r *http.Request, value any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return fmt.Errorf("the request's body: %w", err)
	}
	if decoder.More() {
		return errors.New("the request's body holds more than one value")
	}
	return nil
}
