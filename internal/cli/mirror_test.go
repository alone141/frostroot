package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// mirrorServer is a mirror of Ubuntu that answers the build's question:
// each path it is asked for gets the status answers names for it, and 404
// when it names none.
type mirrorServer struct {
	*httptest.Server
	requests atomic.Int64
}

// serveMirror runs a mirror that answers paths below dists/ by answers,
// such as "noble/InRelease": 200; it stops with the test.
func serveMirror(t *testing.T, answers map[string]int) *mirrorServer {
	t.Helper()
	mirror := &mirrorServer{}
	mirror.Server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mirror.requests.Add(1)
		status, named := answers[strings.TrimPrefix(request.URL.Path, "/ubuntu/dists/")]
		if !named {
			status = http.StatusNotFound
		}
		writer.WriteHeader(status)
		_, _ = writer.Write([]byte("Origin: Ubuntu\n"))
	}))
	t.Cleanup(mirror.Close)
	return mirror
}

// pocketsAnswering is a mirror's answers for pockets that have InRelease.
func pocketsAnswering(pockets ...string) map[string]int {
	answers := map[string]int{}
	for _, pocket := range pockets {
		answers[pocket+"/InRelease"] = http.StatusOK
	}
	return answers
}

// skipWhereAListFileCannotNameAPort skips a test that builds from a mirror
// on a test server's port. apt names its list files after the host and the
// port, "127.0.0.1:8081_ubuntu_dists_noble_…", and so does the fake
// bootstrapper, which Windows refuses: a file name there has no ":". No
// build runs on Windows.
func skipWhereAListFileCannotNameAPort(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no \":\" in a file name, and apt's list files of a mirror on a port need one")
	}
}

// runMirrorBuild builds archive.toml with its [archive] at mirrorURL,
// through client, and returns the exit code, what was written and the
// bootstrapper.
func runMirrorBuild(t *testing.T, mirrorURL string, client *http.Client, args ...string) (exitCode int, stdout, stderr string, bootstrapper *fakeBootstrapper) {
	t.Helper()
	var stdoutBuffer, stderrBuffer bytes.Buffer
	bootstrapper = &fakeBootstrapper{}
	app := newBuildApp(t, archiveRecipeDir(t, mirrorURL), bootstrapper, &stdoutBuffer, &stderrBuffer)
	app.IndexClient = client
	exitCode = app.Run(append([]string{"build", "--plain"}, args...))
	return exitCode, stdoutBuffer.String(), stderrBuffer.String(), bootstrapper
}

// noblePocketLine is the image's line for pocket of a mirror at mirrorURL.
func noblePocketLine(mirrorURL, pocket string) string {
	return "deb [trusted=yes] " + mirrorURL + " " + pocket + " main restricted universe multiverse"
}

// TestBuildAsksTheMirrorWhichPocketsItHas: a pocket is there when its
// InRelease or its Release answers 200, and the image gets a line for each
// one there; a missing -security is worth a line on stderr and nothing more.
func TestBuildAsksTheMirrorWhichPocketsItHas(t *testing.T) {
	testCases := []struct {
		name         string
		answers      map[string]int
		wantPockets  []string
		wantSecurity bool // whether the -security note is printed
	}{
		{name: "three", answers: pocketsAnswering("noble", "noble-updates", "noble-security"), wantPockets: []string{"noble", "noble-updates", "noble-security"}},
		{name: "two", answers: pocketsAnswering("noble", "noble-security"), wantPockets: []string{"noble", "noble-security"}},
		{name: "one", answers: pocketsAnswering("noble"), wantPockets: []string{"noble"}, wantSecurity: true},
		{name: "a Release and no InRelease", answers: map[string]int{"noble/Release": http.StatusOK, "noble-updates/Release": http.StatusOK}, wantPockets: []string{"noble", "noble-updates"}, wantSecurity: true},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			skipWhereAListFileCannotNameAPort(t)
			mirror := serveMirror(t, testCase.answers)
			mirrorURL := mirror.URL + "/ubuntu"
			client, _ := newRefusingClient(t, mirror.URL)
			exitCode, stdout, stderr, bootstrapper := runMirrorBuild(t, mirrorURL, client)
			if exitCode != exitSuccess {
				t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr)
			}
			var wantLines []string
			for _, pocket := range testCase.wantPockets {
				wantLines = append(wantLines, noblePocketLine(mirrorURL, pocket))
			}
			if !slices.Equal(bootstrapper.lastSpec.SourceLines, wantLines) {
				t.Errorf("lines = %q, want %q", bootstrapper.lastSpec.SourceLines, wantLines)
			}
			const securityNote = "frostroot: the mirror has no noble-security: this image gets no security updates from it\n"
			if said := strings.Contains(stderr, securityNote); said != testCase.wantSecurity {
				t.Errorf("stderr says %q: %v, want %v:\n%s", securityNote, said, testCase.wantSecurity, stderr)
			}
			if strings.Contains(stdout, "security") {
				t.Errorf("stdout carries the note:\n%s", stdout)
			}
		})
	}
}

// TestBuildRefusesAMirrorThatCannotBeBuiltFrom: a mirror that does not
// answer, lacks the release, answers something else or stalls is said so
// before any work directory is made, and is the user's to fix.
func TestBuildRefusesAMirrorThatCannotBeBuiltFrom(t *testing.T) {
	stopped := httptest.NewServer(http.NotFoundHandler())
	stoppedURL := stopped.URL + "/ubuntu"
	stopped.Close()
	stalled := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		<-request.Context().Done()
	}))
	t.Cleanup(stalled.Close)
	broken := serveMirror(t, map[string]int{"noble/InRelease": http.StatusInternalServerError})
	empty := serveMirror(t, nil)
	updatesBroken := serveMirror(t, map[string]int{"noble/InRelease": http.StatusOK, "noble-updates/InRelease": http.StatusForbidden, "noble-updates/Release": http.StatusNotFound})

	testCases := []struct {
		name      string
		mirrorURL string
		args      []string
		wantText  string
	}{
		{name: "no listener", mirrorURL: stoppedURL, wantText: "frostroot: cannot reach the mirror " + stoppedURL + " (connection refused). frostroot.toml names it under [archive].\n"},
		{name: "no listener, named by the flag", mirrorURL: "http://mirror.corp.example/ubuntu", args: []string{"--mirror", stoppedURL}, wantText: "frostroot: cannot reach the mirror " + stoppedURL + " (connection refused). --mirror names it for this build.\n"},
		{name: "a stalled answer", mirrorURL: stalled.URL + "/ubuntu", wantText: "frostroot: cannot reach the mirror " + stalled.URL + "/ubuntu (timeout awaiting response headers). frostroot.toml names it under [archive].\n"},
		{name: "no release", mirrorURL: empty.URL + "/ubuntu", wantText: "frostroot: the mirror has no noble: " + empty.URL + "/ubuntu/dists/noble/Release answered 404. Mirror that release, or choose one the mirror has.\n"},
		{name: "a 500", mirrorURL: broken.URL + "/ubuntu", wantText: "frostroot: the mirror answered 500 (Internal Server Error) for " + broken.URL + "/ubuntu/dists/noble/InRelease. frostroot.toml names it under [archive].\n"},
		{name: "a 403 for -updates", mirrorURL: updatesBroken.URL + "/ubuntu", wantText: "frostroot: the mirror answered 403 (Forbidden) for " + updatesBroken.URL + "/ubuntu/dists/noble-updates/InRelease. frostroot.toml names it under [archive].\n"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			client, transport := newRefusingClient(t, stoppedURL, stalled.URL, broken.URL, empty.URL, updatesBroken.URL)
			transport.base = &http.Transport{ResponseHeaderTimeout: 200 * time.Millisecond}
			exitCode, _, stderr, bootstrapper := runMirrorBuild(t, testCase.mirrorURL, client, testCase.args...)
			if exitCode != exitUserError {
				t.Errorf("exit code = %d, want %d", exitCode, exitUserError)
			}
			// Go's words for a refused connection are the system's: Windows
			// says it in the language it is set to.
			wantPattern := regexp.QuoteMeta(testCase.wantText)
			if runtime.GOOS == "windows" {
				wantPattern = strings.Replace(wantPattern, "connection refused", "[^\n]+", 1)
			}
			if !regexp.MustCompile(wantPattern).MatchString(stderr) {
				t.Errorf("stderr lacks %q:\n%s", testCase.wantText, stderr)
			}
			if bootstrapper.bootstrapRan() || strings.Contains(stderr, "work directory") {
				t.Errorf("the build went on:\n%s", stderr)
			}
		})
	}
}

// TestBuildWithoutArchiveAsksNothing: without [archive] the archive is
// Ubuntu's, or --mirror's faithful copy, with its three pockets, and
// nothing is asked before the build.
func TestBuildWithoutArchiveAsksNothing(t *testing.T) {
	for _, args := range [][]string{nil, {"--mirror", "http://mirror.example/ubuntu"}} {
		client, _ := newRefusingClient(t)
		exitCode, _, stderr, bootstrapper := runMirrorBuild(t, "", client, args...)
		if exitCode != exitSuccess {
			t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr)
		}
		if lines := bootstrapper.lastSpec.SourceLines; len(lines) != 3 || strings.Contains(strings.Join(lines, "\n"), "trusted") {
			t.Errorf("lines = %q, want three pockets checked with Ubuntu's keyring", lines)
		}
	}
}
