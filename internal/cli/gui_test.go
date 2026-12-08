package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"frostroot/internal/pki"
)

// newGuiRunApp returns an App that runs gui with its gui.json in a
// temporary runtime directory, and the path of that file.
func newGuiRunApp(t *testing.T, stdout, stderr *bytes.Buffer) (*App, string) {
	t.Helper()
	runtimeDir := t.TempDir()
	app, _ := newGuiApp(t, stdout, stderr)
	environment := app.Getenv
	app.Getenv = func(name string) string {
		if name == "XDG_RUNTIME_DIR" {
			return runtimeDir
		}
		return environment(name)
	}
	return app, filepath.Join(runtimeDir, "frostroot-gui.json")
}

// readLaunchPage reads the page the browser was opened at, checks that only
// its user can read it, and returns the address it sends the browser to.
func readLaunchPage(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("the page that opens the browser: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("%s has mode %v, want it readable by its user alone", path, info.Mode().Perm())
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(string(content), `http-equiv="refresh" content="0; url=`)
	refreshed, _, _ := strings.Cut(after, `"`)
	if !found || !strings.Contains(string(content), `<a href="`+refreshed+`">`) || strings.Contains(string(content), "<script") {
		t.Errorf("%s is not a page that sends the browser on with a refresh and a link, and no script:\n%s", path, content)
	}
	return html.UnescapeString(refreshed)
}

// readGuiState reads gui.json.
func readGuiState(t *testing.T, path string) guiState {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var state guiState
	if err := json.Unmarshal(content, &state); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return state
}

// TestGuiOpensTheServerThatRuns: a second frostroot gui finds the first
// through gui.json, asks it, and opens the browser at it, or prints its
// address with --no-browser, instead of starting another.
func TestGuiOpensTheServerThatRuns(t *testing.T) {
	for _, noBrowser := range []bool{false, true} {
		var stdout, stderr bytes.Buffer
		app, statePath := newGuiRunApp(t, &stdout, &stderr)
		running := "http://127.0.0.1:1/?token=" + strings.Repeat("ab", 32)
		if err := writeGuiState(statePath, guiState{URL: running, PID: 1}); err != nil {
			t.Fatal(err)
		}
		var probed, opened []string
		app.probeGui = func(_ context.Context, url string) bool {
			probed = append(probed, url)
			return true
		}
		app.openBrowser = func(url string) error {
			opened = append(opened, url)
			return nil
		}
		args := []string{"gui"}
		if noBrowser {
			args = append(args, "--no-browser")
		}
		if exitCode := app.Run(args); exitCode != exitSuccess {
			t.Fatalf("gui %v = %d, stderr %s", args, exitCode, stderr.String())
		}
		if len(probed) != 1 || probed[0] != running {
			t.Errorf("probed %q, want the running server", probed)
		}
		switch {
		case noBrowser && (len(opened) != 0 || stdout.String() != running+"\n"):
			t.Errorf("--no-browser opened %q and printed %q, want the address printed", opened, stdout.String())
		case !noBrowser && (len(opened) != 1 || opened[0] != strings.TrimSuffix(statePath, ".json")+"-open.html" || stdout.Len() != 0):
			t.Errorf("opened %q and printed %q, want the browser at the page beside gui.json", opened, stdout.String())
		case !noBrowser && readLaunchPage(t, opened[0]) != running:
			t.Errorf("the page sends the browser elsewhere than the running server")
		}
		if state := readGuiState(t, statePath); state.URL != running {
			t.Errorf("gui.json = %+v, want the running server's, untouched", state)
		}
	}
}

// TestGuiServesUntilInterrupted: a first frostroot gui listens at
// 127.0.0.1, writes gui.json readable by its user alone, opens the browser
// at the address that carries the token, answers there as a server does,
// refuses what has no cookie, and on Ctrl-C stops, exits 130 and removes
// gui.json. A gui.json whose server does not answer is no server.
func TestGuiServesUntilInterrupted(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app, statePath := newGuiRunApp(t, &stdout, &stderr)
	stale := "http://127.0.0.1:1/?token=" + strings.Repeat("cd", 32)
	if err := writeGuiState(statePath, guiState{URL: stale, PID: 1}); err != nil {
		t.Fatal(err)
	}
	app.probeGui = func(context.Context, string) bool { return false }
	ctx, interrupt := context.WithCancel(context.Background())
	defer interrupt()
	app.interruptContext = func() (context.Context, context.CancelFunc) { return ctx, interrupt }
	var opened, url string
	launchPath := strings.TrimSuffix(statePath, ".json") + "-open.html"
	app.openBrowser = func(target string) error {
		defer interrupt()
		opened = target
		url = readLaunchPage(t, target)
		state := readGuiState(t, statePath)
		if state.URL != url || state.URL == stale || state.PID != os.Getpid() {
			t.Errorf("gui.json = %+v, want this server's address %s", state, url)
		}
		if info, err := os.Stat(statePath); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
			t.Errorf("gui.json: %v, %v; want it readable by its user alone", info, err)
		}
		if !probeGuiServer(t.Context(), url) {
			t.Error("the server does not swap its token for a cookie")
		}
		if _, err := os.Stat(launchPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the page after the token was swapped: %v, want it removed", err)
		}
		client := &http.Client{Transport: pki.Transport(nil, false)}
		address, _, _ := strings.Cut(url, "?")
		response, err := client.Get(address + "api/session")
		if err != nil {
			t.Error(err)
			return nil
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusForbidden {
			t.Errorf("GET /api/session without the cookie = %d, want 403", response.StatusCode)
		}
		return nil
	}
	if exitCode := app.Run([]string{"gui"}); exitCode != exitInterrupted {
		t.Fatalf("gui = %d, want 130; stderr %s", exitCode, stderr.String())
	}
	if opened != launchPath {
		t.Errorf("opened %q, want the page beside gui.json, %s", opened, launchPath)
	}
	if !strings.HasPrefix(url, "http://127.0.0.1:") || !strings.Contains(url, "/?token=") {
		t.Errorf("the page sends the browser to %q, want the address with its token", url)
	}
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("gui.json after the server stopped: %v, want it removed", err)
	}
	if _, token, _ := strings.Cut(url, "token="); token == "" || strings.Contains(stderr.String(), token) || strings.Contains(opened, token) {
		t.Errorf("the opener's argument %q or stderr carries the token:\n%s", opened, stderr.String())
	}
}

// TestGuiPageIsRemovedWhenTheServerStops: a page the browser never read is
// removed when the server stops.
func TestGuiPageIsRemovedWhenTheServerStops(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app, statePath := newGuiRunApp(t, &stdout, &stderr)
	ctx, interrupt := context.WithCancel(context.Background())
	defer interrupt()
	app.interruptContext = func() (context.Context, context.CancelFunc) { return ctx, interrupt }
	var opened string
	app.openBrowser = func(target string) error {
		defer interrupt()
		opened = target
		readLaunchPage(t, target)
		return nil
	}
	if exitCode := app.Run([]string{"gui"}); exitCode != exitInterrupted {
		t.Fatalf("gui = %d, want 130; stderr %s", exitCode, stderr.String())
	}
	if want := strings.TrimSuffix(statePath, ".json") + "-open.html"; opened != want {
		t.Fatalf("opened %q, want %s", opened, want)
	}
	if _, err := os.Stat(opened); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the page after the server stopped: %v, want it removed", err)
	}
}

// TestGuiWithoutAPlaceForThePagePrintsTheAddress: with nowhere to write
// the page, the browser is not opened at the address, which would put the
// token in a program's arguments; the address is printed instead.
func TestGuiWithoutAPlaceForThePagePrintsTheAddress(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app, _ := newGuiApp(t, &stdout, &stderr)
	app.Getenv = environmentWith(map[string]string{})
	// Interrupted from the start: the server stops at once, after the
	// browser was to be opened.
	ctx, interrupt := context.WithCancel(context.Background())
	interrupt()
	app.interruptContext = func() (context.Context, context.CancelFunc) { return ctx, interrupt }
	var opened []string
	app.openBrowser = func(target string) error {
		opened = append(opened, target)
		return nil
	}
	if exitCode := app.Run([]string{"gui"}); exitCode != exitInterrupted {
		t.Fatalf("gui = %d, want 130; stderr %s", exitCode, stderr.String())
	}
	if len(opened) != 0 || !strings.HasPrefix(stdout.String(), "http://127.0.0.1:") || !strings.Contains(stderr.String(), "could not write the page") {
		t.Errorf("opened %q, printed %q and said %q; want no browser, the address printed and why", opened, stdout.String(), stderr.String())
	}
}

// TestGuiPrintsTheAddressWhenNoBrowserOpens: the address goes to standard
// output when the browser cannot be opened.
func TestGuiPrintsTheAddressWhenNoBrowserOpens(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app, _ := newGuiRunApp(t, &stdout, &stderr)
	ctx, interrupt := context.WithCancel(context.Background())
	defer interrupt()
	app.interruptContext = func() (context.Context, context.CancelFunc) { return ctx, interrupt }
	app.openBrowser = func(string) error {
		interrupt()
		return errors.New("no browser")
	}
	if exitCode := app.Run([]string{"gui"}); exitCode != exitInterrupted {
		t.Fatalf("gui = %d, want 130; stderr %s", exitCode, stderr.String())
	}
	if !strings.HasPrefix(stdout.String(), "http://127.0.0.1:") || !strings.Contains(stderr.String(), "could not open a browser") {
		t.Errorf("stdout %q, stderr %q; want the address printed and why", stdout.String(), stderr.String())
	}
}

// TestGuiRefusesWhatIsNoPort: --port is a TCP port.
func TestGuiRefusesWhatIsNoPort(t *testing.T) {
	for _, port := range []string{"-1", "65536", "http"} {
		var stdout, stderr bytes.Buffer
		app, _ := newGuiRunApp(t, &stdout, &stderr)
		if exitCode := app.Run([]string{"gui", "--port", port}); exitCode != exitUserError {
			t.Errorf("gui --port %s = %d, want 1", port, exitCode)
		}
	}
}

// TestGuiStatePath: gui.json is under LOCALAPPDATA on Windows, and in the
// runtime directory on Linux, or beside the images without one.
func TestGuiStatePath(t *testing.T) {
	// Absolute paths of the system the test runs on, which is what decides
	// whether a variable names a place.
	root := t.TempDir()
	localAppData, runtimeDir, home := filepath.Join(root, "Local"), filepath.Join(root, "run"), filepath.Join(root, "home")
	for _, test := range []struct {
		goos        string
		environment map[string]string
		want        string
	}{
		{"windows", map[string]string{"LOCALAPPDATA": localAppData, "XDG_RUNTIME_DIR": runtimeDir}, filepath.Join(localAppData, "frostroot", "gui.json")},
		{"windows", map[string]string{"XDG_RUNTIME_DIR": runtimeDir}, ""},
		{"linux", map[string]string{"XDG_RUNTIME_DIR": runtimeDir, "HOME": home}, filepath.Join(runtimeDir, "frostroot-gui.json")},
		{"linux", map[string]string{"HOME": home}, filepath.Join(home, ".local", "share", "frostroot", "gui.json")},
		{"linux", map[string]string{"XDG_RUNTIME_DIR": "relative"}, ""},
	} {
		if got := guiStatePath(environmentWith(test.environment), test.goos); got != test.want {
			t.Errorf("guiStatePath(%s, %v) = %q, want %q", test.goos, test.environment, got, test.want)
		}
	}
}
