package cli

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"frostroot/internal/index/indextest"
	"frostroot/internal/sources"
)

// refusingTransport reaches the test's own servers and refuses every other
// host, writing down each one it refused: the cheap check that a command on
// a network whose only servers are a mirror and an internal repository asks
// nothing of anyone else. Go never sends a loopback request through a proxy,
// so what it lets through reaches the test's servers and nothing more.
type refusingTransport struct {
	allowed map[string]bool // host:port of each of the test's servers
	// t, when set, fails the test at the first refusal; nil only records,
	// for a test that pins which host was asked.
	t *testing.T
	// base reaches the test's servers; nil is http.DefaultTransport. A test
	// of a server that never answers gives one that stops waiting.
	base         http.RoundTripper
	mutex        sync.Mutex
	refusedHosts []string
}

// newRefusingClient returns a client that reaches serverURLs alone and
// fails t on a request to any other host.
func newRefusingClient(t *testing.T, serverURLs ...string) (*http.Client, *refusingTransport) {
	t.Helper()
	transport := newRecordingTransport(t, serverURLs...)
	transport.t = t
	return &http.Client{Transport: transport}, transport
}

// newRecordingClient returns a client that reaches serverURLs alone and
// refuses any other host without failing the test, which then reads what
// was refused.
func newRecordingClient(t *testing.T, serverURLs ...string) (*http.Client, *refusingTransport) {
	t.Helper()
	transport := newRecordingTransport(t, serverURLs...)
	return &http.Client{Transport: transport}, transport
}

func newRecordingTransport(t *testing.T, serverURLs ...string) *refusingTransport {
	t.Helper()
	transport := &refusingTransport{allowed: map[string]bool{}}
	for _, serverURL := range serverURLs {
		parsed, err := url.Parse(serverURL)
		if err != nil {
			t.Fatal(err)
		}
		transport.allowed[parsed.Host] = true
	}
	return transport
}

func (r *refusingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if r.allowed[request.URL.Host] {
		if r.base != nil {
			return r.base.RoundTrip(request)
		}
		return http.DefaultTransport.RoundTrip(request)
	}
	r.mutex.Lock()
	r.refusedHosts = append(r.refusedHosts, request.URL.Hostname())
	r.mutex.Unlock()
	if r.t != nil {
		r.t.Errorf("a request went to %s, which is not one of the test's servers", request.URL.Redacted())
	}
	return nil, errors.New("refused: not one of the test's servers")
}

// refused returns the hosts refused so far, in order, once each.
func (r *refusingTransport) refused() []string {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return slices.Compact(slices.Clone(r.refusedHosts))
}

// internalSourceRecipe is a recipe whose one extra source is an internal
// repository, written by hand, with its key saved beside it: what a
// network with no route out has.
const internalSourceRecipe = `[image]
name = "corp-lab"
release = "24.04"
arch = "amd64"

[user]
name = "student"
sudo = true

[wsl]
systemd = true
default_user = "student"

[locale]
lang = "en_US.UTF-8"
timezone = "UTC"

[packages]
include = ["corp-tools"]

[[sources]]
name = "corp"
url = "https://apt.corp.example/internal"
key = "keys/corp.asc"
`

// newInternalSourceRecipeDir returns a recipe directory holding
// internalSourceRecipe and its key.
func newInternalSourceRecipeDir(t *testing.T) string {
	t.Helper()
	recipeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(recipeDir, "frostroot.toml"), []byte(internalSourceRecipe), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(recipeDir, "keys"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recipeDir, "keys", "corp.asc"), dockerKeyFixture(t), 0o644); err != nil {
		t.Fatal(err)
	}
	return recipeDir
}

// runWithClient runs args in recipeDir with every client of frostroot's
// own, the index's and the keys', going through client.
func runWithClient(t *testing.T, recipeDir string, client *http.Client, answers []string, args ...string) (exitCode int, stdout, stderr string) {
	t.Helper()
	var stdoutBuffer, stderrBuffer bytes.Buffer
	app := App{
		Stdout: &stdoutBuffer, Stderr: &stderrBuffer, RecipeDir: recipeDir, ReadFile: noHostFile,
		Prompt:      &scriptedPrompt{answers: answers},
		Getenv:      environmentWith(map[string]string{"XDG_CACHE_HOME": t.TempDir()}),
		IndexClient: client,
		KeyClient:   sources.HTTPClient{Client: client},
	}
	exitCode = app.Run(args)
	return exitCode, stdoutBuffer.String(), stderrBuffer.String()
}

// TestPlainInitWithAMirrorAsksNoOtherHost: init --plain with a mirror named
// asks no host but the mirror.
func TestPlainInitWithAMirrorAsksNoOtherHost(t *testing.T) {
	mirror := indextest.Serve(t, "noble", noblePackages)
	client, _ := newRefusingClient(t, mirror.URL)
	answers := answersWith(map[int]string{answerRelease: "24.04", answerOtherPackages: "jq"})
	if exitCode, _, stderr := runWithClient(t, t.TempDir(), client, answers, "init", "--plain", "--mirror", mirror.URL); exitCode != exitSuccess {
		t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr)
	}
}

// TestPlainEditOfInternalSourcesWithAMirrorAsksNoOtherHost: edit --plain of
// a recipe whose sources are internal, with their keys saved, asks no host
// but the mirror.
func TestPlainEditOfInternalSourcesWithAMirrorAsksNoOtherHost(t *testing.T) {
	mirror := indextest.Serve(t, "noble", noblePackages)
	client, _ := newRefusingClient(t, mirror.URL)
	answers := []string{answerWrite: "y"}
	if exitCode, _, stderr := runWithClient(t, newInternalSourceRecipeDir(t), client, answers, "edit", "--plain", "--mirror", mirror.URL); exitCode != exitSuccess {
		t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr)
	}
}

// TestPlainInitWithAMirrorAndACatalogSourceFetchesNoKey: a recipe that names
// its own mirror is on a network with no route to a vendor's public host,
// so init asks none for a catalog source's key, and names the file to save,
// as it does for a source written by hand.
func TestPlainInitWithAMirrorAndACatalogSourceFetchesNoKey(t *testing.T) {
	mirror := indextest.Serve(t, "noble", noblePackages)
	client, transport := newRecordingClient(t, mirror.URL)
	answers := answersWith(map[int]string{answerRelease: "24.04", answerSources: "docker", answerOtherPackages: "docker-ce"})
	exitCode, _, stderr := runWithClient(t, t.TempDir(), client, answers, "init", "--plain", "--mirror", mirror.URL)
	if exitCode != exitUserError {
		t.Errorf("exit code = %d, want %d: the key is missing; stderr:\n%s", exitCode, exitUserError, stderr)
	}
	if got := transport.refused(); len(got) != 0 {
		t.Errorf("hosts asked besides the mirror = %q, want none", got)
	}
	for _, wantText := range []string{"frostroot init: save docker's signing key as keys/docker.asc\n", "frostroot validate will refuse it until every key is in place\n"} {
		if !strings.Contains(stderr, wantText) {
			t.Errorf("stderr lacks %q:\n%s", wantText, stderr)
		}
	}
	if strings.Contains(stderr, "fetches them again") {
		t.Errorf("stderr sends the person to a fetch the network cannot make:\n%s", stderr)
	}
}

// TestPlainInitWithoutAMirrorFetchesACatalogSourcesKey: without a mirror
// named, a catalog source's key is fetched from its vendor, as it always was.
func TestPlainInitWithoutAMirrorFetchesACatalogSourcesKey(t *testing.T) {
	client, transport := newRecordingClient(t)
	answers := answersWith(map[int]string{answerRelease: "24.04", answerSources: "docker", answerOtherPackages: "docker-ce"})
	if exitCode, _, stderr := runWithClient(t, t.TempDir(), client, answers, "init", "--plain"); exitCode != exitUserError {
		t.Errorf("exit code = %d, want %d: the refused fetch fails; stderr:\n%s", exitCode, exitUserError, stderr)
	}
	if got, want := transport.refused(), []string{"download.docker.com"}; !slices.Equal(got, want) {
		t.Errorf("hosts asked = %q, want %q", got, want)
	}
}
