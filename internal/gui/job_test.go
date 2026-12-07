package gui

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// waitForJob waits until the current job has returned and its outcome is
// recorded.
func waitForJob(t *testing.T, server testServer) {
	t.Helper()
	server.jobs.mutex.Lock()
	done := server.jobs.done
	server.jobs.mutex.Unlock()
	if done == nil {
		t.Fatal("no job was started")
	}
	<-done
}

// decodeJob decodes a response that is a job, or an error with one.
func decodeJob(t *testing.T, response *http.Response) (Job, string) {
	t.Helper()
	body := readBody(t, response)
	var refusal apiError
	if err := json.Unmarshal([]byte(body), &refusal); err == nil && refusal.Error != "" {
		if refusal.Job == nil {
			return Job{}, refusal.Error
		}
		return *refusal.Job, refusal.Error
	}
	var job Job
	if err := json.Unmarshal([]byte(body), &job); err != nil {
		t.Fatalf("%s is not a job: %v", body, err)
	}
	return job, ""
}

// TestASecondJobIsRefusedNamingTheFirst: one job at a time, and the
// refusal says which one runs, and where.
func TestASecondJobIsRefusedNamingTheFirst(t *testing.T) {
	commands := &fakeCommands{release: make(chan struct{}), jobOutcome: Outcome{Result: &Result{}}}
	server := newTestServer(t, commands)
	response := server.do(t, request{method: http.MethodPost, target: "/api/jobs/build", body: `{"dir":` + knownDirJSON + `}`})
	job, refusal := decodeJob(t, response)
	if response.StatusCode != http.StatusAccepted || job.Name != JobBuild || job.State != JobRunning || refusal != "" {
		t.Fatalf("the first build = %d %+v %q, want 202 and a running build", response.StatusCode, job, refusal)
	}
	for _, second := range []request{
		{method: http.MethodPost, target: "/api/jobs/vendor", body: `{"dir":` + knownDirJSON + `}`},
		{method: http.MethodPost, target: "/api/jobs/build", body: `{"dir":` + knownDirJSON + `,"offline":true}`},
		{method: http.MethodPost, target: "/api/jobs/guest-fetch", body: `{}`},
		{method: http.MethodPost, target: "/api/jobs/import", body: `{"dir":` + knownDirJSON + `,"name":"lab"}`},
	} {
		response := server.do(t, second)
		job, refusal := decodeJob(t, response)
		if response.StatusCode != http.StatusConflict || job.Name != JobBuild || !strings.Contains(refusal, "a build of "+knownDir+" is running") {
			t.Errorf("POST %s during a build = %d %+v %q, want 409 naming the build", second.target, response.StatusCode, job, refusal)
		}
	}
	close(commands.release)
	waitForJob(t, server)
	if calls := commands.called(); slices.Index(calls, "Build") < 0 || slices.Contains(calls, "Vendor") || slices.Contains(calls, "GuestFetch") || slices.Contains(calls, "Import") {
		t.Errorf("calls = %v, want the one build", calls)
	}
	response = server.do(t, request{method: http.MethodPost, target: "/api/jobs/vendor", body: `{"dir":` + knownDirJSON + `}`})
	if job, _ := decodeJob(t, response); response.StatusCode != http.StatusAccepted || job.Name != JobVendor {
		t.Errorf("vendor after the build = %d %+v, want 202", response.StatusCode, job)
	}
	waitForJob(t, server)
}

// TestAJobNeedsAnImageTheGUIKnows: a folder the GUI did not list is
// refused before anything runs.
func TestAJobNeedsAnImageTheGUIKnows(t *testing.T) {
	server := newTestServer(t, &fakeCommands{})
	for _, body := range []string{`{"dir":"/images/other"}`, `{"dir":"images/lab"}`, `{"dir":""}`, `{}`} {
		response := server.do(t, request{method: http.MethodPost, target: "/api/jobs/build", body: body})
		readBody(t, response)
		if response.StatusCode != http.StatusNotFound {
			t.Errorf("POST /api/jobs/build %s = %d, want 404", body, response.StatusCode)
		}
	}
	response := server.do(t, request{method: http.MethodPost, target: "/api/jobs/build", body: `{"dir":` + knownDirJSON + `,"flags":"--insecure"}`})
	readBody(t, response)
	if response.StatusCode != http.StatusBadRequest {
		t.Errorf("POST /api/jobs/build with an unknown field = %d, want 400", response.StatusCode)
	}
	if calls := server.commands.changed(); len(calls) > 0 {
		t.Errorf("refused jobs ran: %v", calls)
	}
}

// TestCancelEndsTheJobsContext: cancel is one Ctrl-C: the job's context
// ends, the job is stopping until it returns, and it ends interrupted.
func TestCancelEndsTheJobsContext(t *testing.T) {
	commands := &fakeCommands{release: make(chan struct{}), started: make(chan struct{})}
	server := newTestServer(t, commands)
	readBody(t, server.do(t, request{method: http.MethodPost, target: "/api/jobs/build", body: `{"dir":` + knownDirJSON + `}`}))
	<-commands.started
	response := server.do(t, request{method: http.MethodPost, target: "/api/jobs/cancel"})
	job, refusal := decodeJob(t, response)
	if response.StatusCode != http.StatusAccepted || refusal != "" || (job.State != JobStopping && job.State != JobFailed) {
		t.Fatalf("cancel = %d %+v %q, want 202 and a stopping build", response.StatusCode, job, refusal)
	}
	waitForJob(t, server)
	job, _ = decodeJob(t, server.do(t, request{method: http.MethodGet, target: "/api/job"}))
	if job.State != JobFailed || job.Outcome == nil || job.Outcome.Failure == nil || job.Outcome.Failure.Kind != FailureInterrupted || job.Ended == "" {
		t.Errorf("the canceled job =%+v, want it failed as interrupted", job)
	}
	response = server.do(t, request{method: http.MethodPost, target: "/api/jobs/cancel"})
	if _, refusal := decodeJob(t, response); response.StatusCode != http.StatusConflict || refusal != "no job is running" {
		t.Errorf("cancel with no job = %d %q, want 409", response.StatusCode, refusal)
	}
}

// TestCancelSaysWhenTheJobCannotBeStopped: once a job says cancel cannot
// stop it, cancel refuses with the reason, and the job runs to its end.
func TestCancelSaysWhenTheJobCannotBeStopped(t *testing.T) {
	commands := &fakeCommands{
		release:    make(chan struct{}),
		started:    make(chan struct{}),
		jobEvents:  []Event{{Kind: EventCannotCancel, Text: "Windows is registering the distribution"}},
		jobOutcome: Outcome{Result: &Result{Name: "lab"}},
	}
	server := newTestServer(t, commands)
	readBody(t, server.do(t, request{method: http.MethodPost, target: "/api/jobs/import", body: `{"dir":` + knownDirJSON + `,"name":"lab"}`}))
	<-commands.started
	response := server.do(t, request{method: http.MethodPost, target: "/api/jobs/cancel"})
	job, refusal := decodeJob(t, response)
	if response.StatusCode != http.StatusConflict || !strings.Contains(refusal, "Windows is registering") || job.Cancellable || job.State != JobRunning {
		t.Errorf("cancel during the second stage = %d %+v %q, want 409 saying why", response.StatusCode, job, refusal)
	}
	close(commands.release)
	waitForJob(t, server)
	job, _ = decodeJob(t, server.do(t, request{method: http.MethodGet, target: "/api/job"}))
	if job.State != JobSucceeded || job.Outcome == nil || job.Outcome.Result == nil || job.Outcome.Result.Name != "lab" {
		t.Errorf("the import = %+v, want it to have succeeded", job)
	}
}

// streamedEvent is one event of the stream, with the ID it was sent with.
type streamedEvent struct {
	id    string
	event Event
}

// readStream reads server-sent events until stop says it has what it
// wants, or the stream ends.
func readStream(t *testing.T, stream *bufio.Reader, stop func([]streamedEvent) bool) []streamedEvent {
	t.Helper()
	var events []streamedEvent
	var current streamedEvent
	for {
		line, err := stream.ReadString('\n')
		if err != nil {
			if err != io.EOF {
				t.Fatal(err)
			}
			return events
		}
		line = strings.TrimSuffix(line, "\n")
		switch {
		case strings.HasPrefix(line, "id: "):
			current.id = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "data: "):
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &current.event); err != nil {
				t.Fatal(err)
			}
		case line == "" && current.event.Kind != "":
			events = append(events, current)
			current = streamedEvent{}
			if stop(events) {
				return events
			}
		}
	}
}

// kinds returns the kinds of events.
func kinds(events []streamedEvent) []EventKind {
	var found []EventKind
	for _, streamed := range events {
		found = append(found, streamed.event.Kind)
	}
	return found
}

// buildEvents are what the fake build tells: a phase with three steps of
// progress, a line and a note.
var buildEvents = []Event{
	{Kind: EventStarted, Title: "lab · Ubuntu 26.04", Phases: []string{"Update package index", "Download packages"}},
	{Kind: EventPhaseStarted, Phase: "Update package index"},
	{Kind: EventProgress, Phase: "Update package index", Done: 1, Total: 3, Unit: "files"},
	{Kind: EventProgress, Phase: "Update package index", Done: 2, Total: 3, Unit: "files"},
	{Kind: EventProgress, Phase: "Update package index", Done: 3, Total: 3, Unit: "files"},
	{Kind: EventLog, Phase: "Update package index", Text: "Get:1 http://archive.ubuntu.com/ubuntu resolute InRelease"},
	{Kind: EventNote, Text: "frostroot: building lab\n"},
}

// TestALatePageGetsTheState: a page that connects after the job ended gets
// the job with its outcome, then the job's events, a run of progress as its
// last; one that reconnects gets only what it missed.
func TestALatePageGetsTheState(t *testing.T) {
	commands := &fakeCommands{jobEvents: buildEvents, jobOutcome: Outcome{Result: &Result{Output: "/images/lab/dist/lab.tar.gz", Noun: "tarball"}}}
	server := newTestServer(t, commands)
	readBody(t, server.do(t, request{method: http.MethodPost, target: "/api/jobs/build", body: `{"dir":` + knownDirJSON + `}`}))
	waitForJob(t, server)
	response := server.do(t, request{method: http.MethodGet, target: "/api/events", ctx: stoppedContext()})
	if got := response.Header.Get("Content-Type"); response.StatusCode != http.StatusOK || got != "text/event-stream" {
		t.Fatalf("GET /api/events = %d %q, want 200 and an event stream", response.StatusCode, got)
	}
	events := readStream(t, bufio.NewReader(strings.NewReader(readBody(t, response))), func([]streamedEvent) bool { return false })
	want := []EventKind{EventJob, EventJob, EventStarted, EventPhaseStarted, EventProgress, EventLog, EventNote, EventJob}
	if !slices.Equal(kinds(events), want) {
		t.Fatalf("a late page's events = %v, want %v", kinds(events), want)
	}
	state := events[0]
	if state.id != "" || state.event.Job == nil || state.event.Job.State != JobSucceeded || state.event.Job.Outcome.Result.Noun != "tarball" {
		t.Errorf("the state first = %+v, want the succeeded build, without an ID", state)
	}
	if progress := events[4].event; progress.Done != 3 {
		t.Errorf("the kept progress = %+v, want the last of the run", progress)
	}
	for i := 2; i < len(events); i++ {
		previous, _ := strconv.ParseUint(events[i-1].id, 10, 64)
		if current, err := strconv.ParseUint(events[i].id, 10, 64); err != nil || current <= previous {
			t.Errorf("IDs %q then %q, want them increasing", events[i-1].id, events[i].id)
		}
	}
	response = server.do(t, request{method: http.MethodGet, target: "/api/events?lastEventId=" + events[5].id, ctx: stoppedContext()})
	missed := readStream(t, bufio.NewReader(strings.NewReader(readBody(t, response))), func([]streamedEvent) bool { return false })
	if want := []EventKind{EventJob, EventNote, EventJob}; !slices.Equal(kinds(missed), want) {
		t.Errorf("a page that had up to the log line gets %v, want %v", kinds(missed), want)
	}
	response = server.do(t, request{method: http.MethodGet, target: "/api/events?lastEventId=nine", ctx: stoppedContext()})
	readBody(t, response)
	if response.StatusCode != http.StatusBadRequest {
		t.Errorf("a Last-Event-ID that is no event's = %d, want 400", response.StatusCode)
	}
}

// streamWriter is a ResponseWriter that streams what is written to a pipe,
// as a connection to a browser would.
type streamWriter struct {
	header http.Header
	pipe   *io.PipeWriter
}

func (w *streamWriter) Header() http.Header            { return w.header }
func (w *streamWriter) WriteHeader(int)                {}
func (w *streamWriter) Write(data []byte) (int, error) { return w.pipe.Write(data) }
func (w *streamWriter) Flush()                         {}

// eventsRequest is a page's request for the event stream, which lasts
// until ctx ends.
func (s testServer) eventsRequest(ctx context.Context) *http.Request {
	httpRequest := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/events", nil)
	httpRequest.Host = ownHost
	httpRequest.AddCookie(&http.Cookie{Name: s.cookieName, Value: s.session})
	return httpRequest
}

// openPage connects a page to the event stream and returns what it reads,
// once it has the job as it stands, and how to close it.
func openPage(t *testing.T, server testServer) (*bufio.Reader, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	reader, writer := io.Pipe()
	streamed := &streamWriter{header: http.Header{}, pipe: writer}
	httpRequest := server.eventsRequest(ctx)
	served := make(chan struct{})
	go func() {
		defer close(served)
		server.Handler().ServeHTTP(streamed, httpRequest)
		_ = writer.Close()
	}()
	stream := bufio.NewReader(reader)
	readStream(t, stream, func(events []streamedEvent) bool { return len(events) == 1 })
	return stream, func() {
		cancel()
		_ = reader.Close()
		<-served
	}
}

// TestEventsReachEveryConnectedPage: two pages follow one job, and both
// get every event as it comes, the end included.
func TestEventsReachEveryConnectedPage(t *testing.T) {
	commands := &fakeCommands{jobEvents: buildEvents, release: make(chan struct{}), jobOutcome: Outcome{Result: &Result{}}}
	server := newTestServer(t, commands)
	first, closeFirst := openPage(t, server)
	defer closeFirst()
	second, closeSecond := openPage(t, server)
	defer closeSecond()
	if idle := server.jobs.idleAt(server.options.Now().Add(time.Hour)); idle != 0 {
		t.Errorf("idle for %v with two pages, want 0", idle)
	}
	readBody(t, server.do(t, request{method: http.MethodPost, target: "/api/jobs/build", body: `{"dir":` + knownDirJSON + `}`}))
	close(commands.release)
	ended := func(events []streamedEvent) bool {
		last := events[len(events)-1].event
		return last.Kind == EventJob && last.Job != nil && last.Job.State == JobSucceeded
	}
	want := []EventKind{EventJob, EventStarted, EventPhaseStarted, EventProgress, EventProgress, EventProgress, EventLog, EventNote, EventJob}
	for page, stream := range []*bufio.Reader{first, second} {
		if got := kinds(readStream(t, stream, ended)); !slices.Equal(got, want) {
			t.Errorf("page %d got %v, want %v", page+1, got, want)
		}
	}
	waitForJob(t, server)
}

// TestEachFailureKindArrivesAsItsKind: the kind a job's failure has is the
// kind a page gets, in the job and in the event that ends it.
func TestEachFailureKindArrivesAsItsKind(t *testing.T) {
	for _, kind := range []FailureKind{
		FailureFailed, FailureInterrupted, FailurePackageMissing, FailureArchiveUnreachable, FailureMirrorUnreachable,
		FailureRecipe, FailureFixable, FailureCertificate, FailureCannotMount, FailureDiskTooSmall, FailurePackageCacheConflict,
		FailureNotLinux, FailureNoMmdebstrap, FailureNoMount, FailureNoFedoraTool, FailureMkosiVersion, FailureFedoraOption,
		FailureUserNamespacesOff, FailureNoUserNamespaces, FailureWSL1, FailureNoDiskTool, FailureNoKeyring, FailureBadWorkRoot,
		FailureUnwritableOutput, FailureNoLock, FailureRecipeDirBusy, FailureLockMismatch, FailurePoolIncomplete, FailureSourceKey,
		FailureBadSourceDateEpoch, FailureNoChecksums, FailureBadLock, FailurePoolRead, FailureNoQEMU, FailureQEMUVersion,
		FailureNoGuest, FailureNoLinuxBinary, FailureNoRoom, FailureVMSetting, FailureProxyValue, FailureOutputInTheWay,
		FailureMissingInput, FailureInGuest,
	} {
		t.Run(string(kind), func(t *testing.T) {
			failure := &Failure{Kind: kind, ExitCode: 1, Message: "what frostroot said", Missing: []string{"nosuchpackage"}}
			server := newTestServer(t, &fakeCommands{jobOutcome: Outcome{Failure: failure}})
			readBody(t, server.do(t, request{method: http.MethodPost, target: "/api/jobs/build", body: `{"dir":` + knownDirJSON + `}`}))
			waitForJob(t, server)
			job, _ := decodeJob(t, server.do(t, request{method: http.MethodGet, target: "/api/job"}))
			if job.State != JobFailed || job.Outcome == nil || job.Outcome.Failure == nil || job.Outcome.Failure.Kind != kind || job.Outcome.Failure.Missing[0] != "nosuchpackage" {
				t.Errorf("the job = %+v, want it failed as %s", job, kind)
			}
			response := server.do(t, request{method: http.MethodGet, target: "/api/events", ctx: stoppedContext()})
			events := readStream(t, bufio.NewReader(strings.NewReader(readBody(t, response))), func([]streamedEvent) bool { return false })
			last := events[len(events)-1].event
			if last.Kind != EventJob || last.Job.Outcome.Failure.Kind != kind {
				t.Errorf("the last event = %+v, want the job's end with %s", last, kind)
			}
		})
	}
}
