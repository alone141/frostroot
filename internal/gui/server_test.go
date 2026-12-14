package gui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"frostroot/internal/form"
)

// testPort is the port the test servers say they listen on. Nothing listens
// on it: the tests call the handler directly.
const testPort = 41234

// fakeCommands answers for frostroot, records every call, and holds a job
// until the test lets it end.
type fakeCommands struct {
	mutex sync.Mutex
	calls []string
	// images are what Images lists.
	images []Image
	// release is what a job waits for before it returns jobOutcome, unless
	// its context ends first; nil means it returns at once.
	release    chan struct{}
	jobOutcome Outcome
	// jobEvents are told before the job waits.
	jobEvents []Event
	// started is closed when a job has told its events.
	started chan struct{}
}

func (f *fakeCommands) record(call string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.calls = append(f.calls, call)
}

// called returns the calls so far.
func (f *fakeCommands) called() []string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return slices.Clone(f.calls)
}

// mutatingCalls are the calls that change something.
var mutatingCalls = []string{"OpenFolder", "WriteAnswers", "WriteNewImage", "Build", "Vendor", "GuestFetch", "Import", "ShowInFolder", "AddCertificate"}

// changed returns the calls so far that change something.
func (f *fakeCommands) changed() []string {
	var changing []string
	for _, call := range f.called() {
		if slices.Contains(mutatingCalls, call) {
			changing = append(changing, call)
		}
	}
	return changing
}

func (f *fakeCommands) Readiness(context.Context) Readiness {
	f.record("Readiness")
	return Readiness{Ready: true}
}

func (f *fakeCommands) Images() []Image {
	f.record("Images")
	return f.images
}

func (f *fakeCommands) OpenFolder(dir string) (Image, error) {
	f.record("OpenFolder")
	return Image{Dir: dir}, nil
}

func (f *fakeCommands) Form(string) (Form, error) {
	f.record("Form")
	fields := form.Fields(form.Host{})
	return Form{Fields: fields, Values: form.Defaults(form.Host{})}, nil
}

func (f *fakeCommands) CheckAnswers(string, form.Values) (Check, error) {
	f.record("CheckAnswers")
	return Check{}, nil
}

func (f *fakeCommands) WriteAnswers(context.Context, string, form.Values) (Written, error) {
	f.record("WriteAnswers")
	return Written{Wrote: true}, nil
}

func (f *fakeCommands) Search(context.Context, SearchRequest) (SearchResult, error) {
	f.record("Search")
	return SearchResult{}, nil
}

// job is every job: it tells its events, then waits for the test or its
// context.
func (f *fakeCommands) job(ctx context.Context, name string, report func(Event)) Outcome {
	f.record(name)
	for _, event := range f.jobEvents {
		report(event)
	}
	if f.started != nil {
		close(f.started)
	}
	if f.release == nil {
		return f.jobOutcome
	}
	select {
	case <-f.release:
		return f.jobOutcome
	case <-ctx.Done():
		return Outcome{Failure: &Failure{Kind: FailureInterrupted, ExitCode: 130, Message: "interrupted"}}
	}
}

func (f *fakeCommands) Build(ctx context.Context, _ BuildRequest, report func(Event)) Outcome {
	return f.job(ctx, "Build", report)
}

func (f *fakeCommands) Vendor(ctx context.Context, _ VendorRequest, report func(Event)) Outcome {
	return f.job(ctx, "Vendor", report)
}

func (f *fakeCommands) GuestFetch(ctx context.Context, _ GuestFetchRequest, report func(Event)) Outcome {
	return f.job(ctx, "GuestFetch", report)
}

func (f *fakeCommands) Import(ctx context.Context, _ ImportRequest, report func(Event)) Outcome {
	return f.job(ctx, "Import", report)
}

func (f *fakeCommands) ShowInFolder(string) error {
	f.record("ShowInFolder")
	return nil
}

func (f *fakeCommands) AddCertificate(string, string) (string, error) {
	f.record("AddCertificate")
	return "certs/proxy.pem", nil
}

func (f *fakeCommands) CheckFolder(folder string) FolderCheck {
	f.record("CheckFolder")
	return FolderCheck{Folder: folder, Usable: true}
}

func (f *fakeCommands) WriteNewImage(_ context.Context, folder string, _ form.Values) (Written, error) {
	f.record("WriteNewImage")
	return Written{Wrote: true, Image: &Image{Dir: folder}}, nil
}

func (f *fakeCommands) StoreCertificate(_ context.Context, host string) (StoreCertificate, error) {
	f.record("StoreCertificate " + host)
	return StoreCertificate{Host: host, Found: true, Subject: "CN=Proxy Root", SHA256: "ab12"}, nil
}

func (f *fakeCommands) RemoveImage(dir string) (Removed, error) {
	f.record("RemoveImage " + dir)
	return Removed{}, nil
}

func (f *fakeCommands) SaveStoreCertificate(sha256 string) (string, error) {
	f.record("SaveStoreCertificate")
	if sha256 != "ab12" {
		return "", errors.New("that certificate was not offered")
	}
	return "/data/certificates/store-ab12.pem", nil
}

func (f *fakeCommands) CheckImportName(name string) NameCheck {
	f.record("CheckImportName")
	return NameCheck{Name: name, Offered: true, Free: name != "taken"}
}

// testServer is a server with fake commands, its log, and its clock.
type testServer struct {
	*Server
	commands *fakeCommands
	log      *bytes.Buffer
	// address is the server's own host and port, when it is not ownHost.
	address string
}

// newTestServer returns a server on testPort with commands, which knows
// one image, and a log the test can read.
func newTestServer(t *testing.T, commands *fakeCommands) testServer {
	t.Helper()
	if commands.images == nil {
		commands.images = []Image{{Dir: knownDir, Name: "lab"}}
	}
	logged := &bytes.Buffer{}
	server, err := New(Options{
		Port:        testPort,
		Commands:    commands,
		Version:     "9.9.9",
		ShowFolders: true,
		Now:         func() time.Time { return time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) },
		Log:         &lockedWriter{writer: logged},
	})
	if err != nil {
		t.Fatal(err)
	}
	return testServer{Server: server, commands: commands, log: logged}
}

// knownDir is the image folder the test servers know, an absolute path on
// the system the test runs on, and knownDirJSON the same as a JSON string.
var knownDir, knownDirJSON = func() (string, string) {
	dir := "/images/lab"
	if runtime.GOOS == "windows" {
		dir = `C:\images\lab`
	}
	quoted, err := json.Marshal(dir)
	if err != nil {
		panic(err)
	}
	return dir, string(quoted)
}()

// lockedWriter is a writer several goroutines may write to.
type lockedWriter struct {
	mutex  sync.Mutex
	writer io.Writer
}

func (w *lockedWriter) Write(data []byte) (int, error) {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	return w.writer.Write(data)
}

// ownHost is the Host the server answers to.
var ownHost = "127.0.0.1:41234"

// request builds a request to the server: from its own page, with the
// session, unless the test takes them away.
type request struct {
	method, target, body string
	host, origin         string
	noSession            bool
	ctx                  context.Context
}

// do sends the request to the handler and returns the response.
func (s testServer) do(t *testing.T, req request) *http.Response {
	t.Helper()
	if req.host == "" {
		req.host = ownHost
		if s.address != "" {
			req.host = s.address
		}
	}
	if req.origin == "" && req.method == http.MethodPost {
		req.origin = "http://" + req.host
	}
	if req.body == "" && req.method == http.MethodPost {
		req.body = "{}"
	}
	httpRequest := httptest.NewRequest(req.method, req.target, strings.NewReader(req.body))
	if req.ctx != nil {
		httpRequest = httpRequest.WithContext(req.ctx)
	}
	httpRequest.Host = req.host
	if req.origin != "-" && req.origin != "" {
		httpRequest.Header.Set("Origin", req.origin)
	}
	if !req.noSession {
		httpRequest.AddCookie(&http.Cookie{Name: s.cookieName, Value: s.session})
	}
	recorder := httptest.NewRecorder()
	s.Handler().ServeHTTP(recorder, httpRequest)
	return recorder.Result()
}

// readBody returns a response's body, and closes it.
func readBody(t *testing.T, response *http.Response) string {
	t.Helper()
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// stoppedContext is a context that has ended, for a GET of the event
// stream, which then says what it has and returns.
func stoppedContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// everyRoute returns a request of every route, as its own page sends it:
// a GET with what it reads, a POST with a body it takes.
func everyRoute(s testServer) []request {
	var requests []request
	for _, r := range s.routeTable() {
		requests = append(requests, request{method: r.method, target: exampleTarget(r.path), body: exampleBody[r.path], ctx: stoppedContext()})
	}
	return requests
}

// exampleTarget is a route's path with what a page would ask of it.
func exampleTarget(path string) string {
	switch path {
	case "/api/image", "/api/form", "/api/images/folder":
		return path + "?dir=" + url.QueryEscape(knownDir)
	case "/api/import/name":
		return path + "?name=lab"
	case "/api/browse":
		return path + "?dir="
	}
	return path
}

// exampleBody is what a page sends a POST route.
var exampleBody = map[string]string{
	"/api/images/open":      `{"dir":"/elsewhere"}`,
	"/api/images/new":       `{"answers":{}}`,
	"/api/images/write":     `{"dir":` + knownDirJSON + `,"answers":{}}`,
	"/api/form/check":       `{"dir":` + knownDirJSON + `,"answers":{}}`,
	"/api/search":           `{"dir":` + knownDirJSON + `,"answers":{},"field":"other_packages","query":"git"}`,
	"/api/jobs/build":       `{"dir":` + knownDirJSON + `}`,
	"/api/jobs/vendor":      `{"dir":` + knownDirJSON + `}`,
	"/api/jobs/guest-fetch": `{}`,
	"/api/jobs/import":      `{"dir":` + knownDirJSON + `,"name":"lab"}`,
	"/api/jobs/cancel":      `{}`,
	"/api/show":             `{"dir":` + knownDirJSON + `}`,
	"/api/certificates/add": `{"dir":` + knownDirJSON + `,"file":` + knownDirJSON + `}`,
	"/api/quit":             `{}`,

	"/api/certificates/store/save": `{"sha256":"ab12"}`,
}

// TestRefusesARequestWithoutTheSession: every route, read or write, wants
// the cookie the token was swapped for.
func TestRefusesARequestWithoutTheSession(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	for _, req := range everyRoute(server) {
		req.noSession = true
		response := server.do(t, req)
		readBody(t, response)
		if response.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s without the session = %d, want 403", req.method, req.target, response.StatusCode)
		}
	}
	if calls := server.commands.called(); len(calls) > 0 {
		t.Errorf("refused requests reached frostroot: %v", calls)
	}
}

// TestRefusesAnotherHost: a Host that is not the server's is refused, with
// the session or without it, which is what defeats DNS rebinding.
func TestRefusesAnotherHost(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	for _, host := range []string{"evil.example", "evil.example:41234", "127.0.0.1:41235", "localhost", "127.0.0.1", "[::1]:41234", "0.0.0.0:41234"} {
		for _, req := range everyRoute(server) {
			req.host = host
			response := server.do(t, req)
			readBody(t, response)
			if response.StatusCode != http.StatusForbidden {
				t.Errorf("%s %s with Host %s = %d, want 403", req.method, req.target, host, response.StatusCode)
			}
		}
	}
	if calls := server.commands.called(); len(calls) > 0 {
		t.Errorf("refused requests reached frostroot: %v", calls)
	}
}

// TestAcceptsLocalhost: the server answers to localhost as to 127.0.0.1,
// which is what a browser at the end of ssh -L uses.
func TestAcceptsLocalhost(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	response := server.do(t, request{method: http.MethodGet, target: "/api/session", host: "localhost:41234"})
	readBody(t, response)
	if response.StatusCode != http.StatusOK {
		t.Errorf("GET /api/session at localhost = %d, want 200", response.StatusCode)
	}
}

// TestRefusesACrossOriginPost: a POST must come from the server's own page,
// whatever cookie it carries.
func TestRefusesACrossOriginPost(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	for _, origin := range []string{"-", "null", "http://evil.example", "http://127.0.0.1:41235", "https://127.0.0.1:41234", "http://127.0.0.1:41234/"} {
		for _, req := range everyRoute(server) {
			if req.method != http.MethodPost {
				continue
			}
			req.origin = origin
			response := server.do(t, req)
			readBody(t, response)
			if response.StatusCode != http.StatusForbidden {
				t.Errorf("POST %s from Origin %q = %d, want 403", req.target, origin, response.StatusCode)
			}
		}
	}
	if calls := server.commands.called(); len(calls) > 0 {
		t.Errorf("refused requests reached frostroot: %v", calls)
	}
}

// TestNoGetChangesAnything: over every route, a GET changes nothing, and a
// route that changes something answers a GET with 405.
func TestNoGetChangesAnything(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	for _, r := range server.routeTable() {
		req := request{method: http.MethodGet, target: exampleTarget(r.path), ctx: stoppedContext()}
		response := server.do(t, req)
		readBody(t, response)
		if r.method == http.MethodPost && response.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("GET %s, a POST route, = %d, want 405", r.path, response.StatusCode)
		}
		if r.method != http.MethodGet && r.method != http.MethodPost {
			t.Errorf("%s %s: a route is a GET or a POST", r.method, r.path)
		}
	}
	if changed := server.commands.changed(); len(changed) > 0 {
		t.Errorf("GETs changed something: %v", changed)
	}
	if server.jobs.snapshot() != nil {
		t.Error("a GET started a job")
	}
	select {
	case <-server.quit:
		t.Error("a GET stopped the server")
	default:
	}
}

// TestSwapsTheTokenForACookie: the opened URL sets an HttpOnly, SameSite
// Strict cookie that is not the token and sends the browser to the page
// without the token; the cookie then opens every route.
func TestSwapsTheTokenForACookie(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	response := server.do(t, request{method: http.MethodGet, target: "/?token=" + server.token, noSession: true})
	readBody(t, response)
	if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/" {
		t.Fatalf("GET /?token= = %d to %q, want 303 to /", response.StatusCode, response.Header.Get("Location"))
	}
	cookies := response.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %v, want one", cookies)
	}
	cookie := cookies[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" {
		t.Errorf("cookie = %+v, want HttpOnly, SameSite=Strict, Path=/", cookie)
	}
	if cookie.Value == server.token || len(cookie.Value) != 2*secretBytes {
		t.Errorf("cookie value = %q, want a 256-bit secret that is not the token", cookie.Value)
	}
	httpRequest := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	httpRequest.Host = ownHost
	httpRequest.AddCookie(cookie)
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, httpRequest)
	if recorder.Code != http.StatusOK {
		t.Errorf("GET /api/session with the swapped cookie = %d, want 200", recorder.Code)
	}
	if !strings.HasPrefix(server.URL(), "http://127.0.0.1:41234/?token=") || !strings.HasSuffix(server.URL(), server.token) {
		t.Errorf("URL() = %q, want the address with the token", server.URL())
	}
}

// TestRefusesAWrongToken: a token that is not the server's opens nothing.
func TestRefusesAWrongToken(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	for _, req := range []request{
		{method: http.MethodGet, target: "/?token=" + strings.Repeat("0", 2*secretBytes), noSession: true},
		{method: http.MethodGet, target: "/?token=", noSession: true},
		{method: http.MethodPost, target: "/?token=" + server.token, noSession: true},
	} {
		response := server.do(t, req)
		readBody(t, response)
		if response.StatusCode != http.StatusForbidden || len(response.Cookies()) > 0 {
			t.Errorf("%s %s = %d with cookies %v, want 403 and none", req.method, req.target, response.StatusCode, response.Cookies())
		}
	}
}

// TestOnlyTheTokenCallsOnTokenSwapped: the request that swaps the token
// for the cookie calls OnTokenSwapped, which removes the page that opened
// the browser, and nothing without the token does.
func TestOnlyTheTokenCallsOnTokenSwapped(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	swaps := 0
	server.options.OnTokenSwapped = func() { swaps++ }
	for _, req := range []request{
		{method: http.MethodGet, target: "/?token=" + strings.Repeat("0", 2*secretBytes), noSession: true},
		{method: http.MethodGet, target: "/?token=", noSession: true},
		{method: http.MethodPost, target: "/?token=" + server.token, noSession: true},
		{method: http.MethodGet, target: "/?token=" + server.token, host: "evil.example", noSession: true},
		{method: http.MethodGet, target: "/", noSession: true},
		{method: http.MethodGet, target: "/api/session"},
	} {
		readBody(t, server.do(t, req))
	}
	if swaps != 0 {
		t.Fatalf("OnTokenSwapped was called %d times without the token", swaps)
	}
	readBody(t, server.do(t, request{method: http.MethodGet, target: "/?token=" + server.token, noSession: true}))
	if swaps != 1 {
		t.Errorf("OnTokenSwapped was called %d times by the token's swap, want once", swaps)
	}
}

// TestTheTokenIsNeverInAResponseOrTheLog: whatever is asked, with the
// token or without, refused or answered, no header, no body and no line of
// the log carries it.
func TestTheTokenIsNeverInAResponseOrTheLog(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	requests := []request{
		{method: http.MethodGet, target: "/?token=" + server.token, noSession: true},
		{method: http.MethodPost, target: "/?token=" + server.token, noSession: true},
		{method: http.MethodGet, target: "/api/session?token=" + server.token, noSession: true},
		{method: http.MethodGet, target: "/?token=" + server.token, host: "evil.example"},
		{method: http.MethodGet, target: "/nowhere?token=" + server.token},
	}
	for _, req := range everyRoute(server) {
		requests = append(requests, req)
		req.target += "?token=" + server.token
		req.noSession = true
		requests = append(requests, req)
	}
	for _, req := range requests {
		response := server.do(t, req)
		body := readBody(t, response)
		var headers strings.Builder
		if err := response.Header.Write(&headers); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(body, server.token) || strings.Contains(headers.String(), server.token) {
			t.Errorf("%s %s: the response carries the token:\n%s\n%s", req.method, req.target, headers.String(), body)
		}
	}
	if server.log.Len() == 0 {
		t.Error("the refusals were not logged")
	}
	if strings.Contains(server.log.String(), server.token) || strings.Contains(server.log.String(), server.session) {
		t.Errorf("the log carries a secret:\n%s", server.log.String())
	}
}

// TestEveryResponseHasTheSecurityHeadersAndNoCORS: the policy on every
// answer, a refusal's included, and never a header that lets another site
// read one.
func TestEveryResponseHasTheSecurityHeadersAndNoCORS(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	requests := everyRoute(server)
	for _, req := range everyRoute(server) {
		req.noSession = true
		requests = append(requests, req)
	}
	requests = append(requests,
		request{method: http.MethodOptions, target: "/api/jobs/build", origin: "http://evil.example", noSession: true},
		request{method: http.MethodOptions, target: "/api/jobs/build"},
		request{method: http.MethodGet, target: "/api/session", host: "evil.example"},
	)
	for _, req := range requests {
		response := server.do(t, req)
		readBody(t, response)
		if got := response.Header.Get("Content-Security-Policy"); !strings.Contains(got, "default-src 'self'") {
			t.Errorf("%s %s: Content-Security-Policy = %q, want default-src 'self'", req.method, req.target, got)
		}
		if got := response.Header.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s %s: X-Content-Type-Options = %q, want nosniff", req.method, req.target, got)
		}
		for name := range response.Header {
			if strings.HasPrefix(strings.ToLower(name), "access-control-") {
				t.Errorf("%s %s: a CORS header, %s", req.method, req.target, name)
			}
		}
	}
}

// TestNewRefusesWhatCannotServe: a port that is not one, and no commands.
func TestNewRefusesWhatCannotServe(t *testing.T) {
	for _, options := range []Options{
		{Port: 0, Commands: &fakeCommands{}},
		{Port: 70000, Commands: &fakeCommands{}},
		{Port: testPort},
	} {
		if _, err := New(options); err == nil {
			t.Errorf("New(port %d, commands %v) = nil error, want a refusal", options.Port, options.Commands != nil)
		}
	}
}
