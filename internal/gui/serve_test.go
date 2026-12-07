package gui

import (
	"context"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"
)

// fakeClock is a clock the test moves.
type fakeClock struct {
	mutex sync.Mutex
	now   time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.now
}

func (c *fakeClock) set(now time.Time) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.now = now
}

// servedServer is a server that Serve runs on a listener of its own, with a
// clock and ticks the test drives.
type servedServer struct {
	testServer
	clock *fakeClock
	ticks chan time.Time
	start time.Time
	// result is what Serve returned, once it has.
	result chan servedResult
	cancel context.CancelFunc
}

// servedResult is what Serve returned.
type servedResult struct {
	stopped Stopped
	err     error
}

// portOf returns the TCP port listener listens on.
func portOf(t *testing.T, listener net.Listener) int {
	t.Helper()
	address, isTCP := listener.Addr().(*net.TCPAddr)
	if !isTCP {
		t.Fatalf("%v is not a TCP address", listener.Addr())
	}
	return address.Port
}

// serve starts a server with commands at a port of 127.0.0.1, under Serve.
func serve(t *testing.T, commands *fakeCommands) *servedServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if commands.images == nil {
		commands.images = []Image{{Dir: knownDir, Name: "lab"}}
	}
	start := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	clock := &fakeClock{now: start}
	ticks := make(chan time.Time)
	server, err := New(Options{Port: portOf(t, listener), Commands: commands, Now: clock.Now, Ticks: ticks})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := &servedServer{
		testServer: testServer{Server: server, commands: commands, address: listener.Addr().String()},
		clock:      clock, ticks: ticks, start: start,
		result: make(chan servedResult, 1), cancel: cancel,
	}
	go func() {
		stopped, err := server.Serve(ctx, listener)
		served.result <- servedResult{stopped, err}
	}()
	t.Cleanup(func() {
		cancel()
		<-served.result
	})
	return served
}

// tick tells the server the clock reads after, and returns once the server
// has looked: the ticks are not buffered, so the second send waits for the
// first to be handled.
func (s *servedServer) tick(t *testing.T, after time.Duration) {
	t.Helper()
	s.clock.set(s.start.Add(after))
	select {
	case s.ticks <- s.clock.Now():
	case result := <-s.result:
		s.result <- result
		t.Fatalf("Serve returned %v, %v before the tick at %v", result.stopped, result.err, after)
	}
}

// stillServing reports whether Serve has not returned.
func (s *servedServer) stillServing(t *testing.T) bool {
	t.Helper()
	select {
	case result := <-s.result:
		s.result <- result
		return false
	default:
		return true
	}
}

// TestStopsAfterTenIdleMinutes: with no page, no job and no request for
// ten minutes, and not before, the server stops; a request, a page and a
// job each keep it up.
func TestStopsAfterTenIdleMinutes(t *testing.T) {
	commands := &fakeCommands{release: make(chan struct{}), jobOutcome: Outcome{Result: &Result{}}}
	served := serve(t, commands)
	served.tick(t, 5*time.Minute)
	served.tick(t, 9*time.Minute+59*time.Second)
	served.tick(t, 9*time.Minute+59*time.Second)
	if !served.stillServing(t) {
		t.Fatal("stopped before ten minutes")
	}
	// A request at 9:59 starts the ten minutes again.
	readBody(t, served.do(t, request{method: http.MethodGet, target: "/api/session"}))
	served.tick(t, 19*time.Minute)
	served.tick(t, 19*time.Minute)
	if !served.stillServing(t) {
		t.Fatal("stopped nine minutes after a request")
	}
	// A page that follows the events keeps it up, however long.
	page, _, _ := served.jobs.subscribe(0)
	served.tick(t, 60*time.Minute)
	served.tick(t, 60*time.Minute)
	if !served.stillServing(t) {
		t.Fatal("stopped with a page open")
	}
	served.jobs.unsubscribe(page)
	// So does a job, which the page started at 60:00.
	readBody(t, served.do(t, request{method: http.MethodPost, target: "/api/jobs/build", body: `{"dir":` + knownDirJSON + `}`}))
	served.tick(t, 120*time.Minute)
	served.tick(t, 120*time.Minute)
	if !served.stillServing(t) {
		t.Fatal("stopped with a job running")
	}
	served.clock.set(served.start.Add(121 * time.Minute))
	close(commands.release)
	waitForJob(t, served.testServer)
	served.tick(t, 130*time.Minute+59*time.Second)
	served.tick(t, 130*time.Minute+59*time.Second)
	if !served.stillServing(t) {
		t.Fatal("stopped less than ten minutes after the job ended")
	}
	served.tick(t, 131*time.Minute)
	if result := <-served.result; result.stopped != StoppedIdle || result.err != nil {
		t.Errorf("Serve = %v, %v; want it stopped for being idle", result.stopped, result.err)
	}
	served.result <- servedResult{}
}

// TestQuitStopsTheServer: Quit stops it at once.
func TestQuitStopsTheServer(t *testing.T) {
	served := serve(t, &fakeCommands{})
	readBody(t, served.do(t, request{method: http.MethodPost, target: "/api/quit"}))
	result := <-served.result
	served.result <- result
	if result.stopped != StoppedQuit || result.err != nil {
		t.Errorf("Serve = %v, %v; want it stopped by quit", result.stopped, result.err)
	}
}

// TestAnInterruptEndsTheJobAndWaitsForIt: Ctrl-C at the server is Ctrl-C
// at its job, and Serve returns once the job has; no job starts after.
func TestAnInterruptEndsTheJobAndWaitsForIt(t *testing.T) {
	commands := &fakeCommands{release: make(chan struct{}), started: make(chan struct{})}
	served := serve(t, commands)
	readBody(t, served.do(t, request{method: http.MethodPost, target: "/api/jobs/build", body: `{"dir":` + knownDirJSON + `}`}))
	<-commands.started
	served.cancel()
	result := <-served.result
	served.result <- result
	if result.stopped != StoppedInterrupted || result.err != nil {
		t.Errorf("Serve = %v, %v; want it interrupted", result.stopped, result.err)
	}
	job := served.jobs.snapshot()
	if job == nil || job.State != JobFailed || job.Outcome.Failure.Kind != FailureInterrupted {
		t.Errorf("the job = %+v, want it ended and interrupted before Serve returned", job)
	}
	response := served.do(t, request{method: http.MethodPost, target: "/api/jobs/build", body: `{"dir":` + knownDirJSON + `}`})
	readBody(t, response)
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("a job after the server stopped = %d, want 503", response.StatusCode)
	}
}

// TestServeListensOnlyOnItsOwnAddress: a listener elsewhere than
// 127.0.0.1 at the server's port is refused.
func TestServeListensOnlyOnItsOwnAddress(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	server, err := New(Options{Port: portOf(t, listener) + 1, Commands: &fakeCommands{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.Serve(t.Context(), listener); err == nil {
		t.Error("Serve on another port = nil error, want a refusal")
	}
}
