package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
		app.probeGui = func(_ context.Context, address string) bool {
			probed = append(probed, address)
			return true
		}
		app.openBrowser = func(address string) error {
			opened = append(opened, address)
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
	var opened, sentTo string
	launchPath := strings.TrimSuffix(statePath, ".json") + "-open.html"
	app.openBrowser = func(target string) error {
		defer interrupt()
		opened = target
		sentTo = readLaunchPage(t, target)
		state := readGuiState(t, statePath)
		if state.URL != sentTo || state.URL == stale || state.PID != os.Getpid() {
			t.Errorf("gui.json = %+v, want this server's address %s", state, sentTo)
		}
		if info, err := os.Stat(statePath); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
			t.Errorf("gui.json: %v, %v; want it readable by its user alone", info, err)
		}
		if !probeGuiServer(t.Context(), sentTo) {
			t.Error("the server does not swap its token for a cookie")
		}
		if _, err := os.Stat(launchPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the page after the token was swapped: %v, want it removed", err)
		}
		client := &http.Client{Transport: pki.Transport(nil, false)}
		address, _, _ := strings.Cut(sentTo, "?")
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
	if !strings.HasPrefix(sentTo, "http://127.0.0.1:") || !strings.Contains(sentTo, "/?token=") {
		t.Errorf("the page sends the browser to %q, want the address with its token", sentTo)
	}
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("gui.json after the server stopped: %v, want it removed", err)
	}
	if _, token, _ := strings.Cut(sentTo, "token="); token == "" || strings.Contains(stderr.String(), token) || strings.Contains(opened, token) {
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

// startedWindow is what gui started a window's browser with.
type startedWindow struct {
	program string
	args    []string
}

// interruptedOnShow makes app's gui interrupted once it has shown its pages
// in a window or a tab, which it records, and fails the test at a tab when
// wantTab is false or at a window when it is true.
func interruptedOnShow(t *testing.T, app *App, wantTab bool) (windows *[]startedWindow, tabs *[]string) {
	t.Helper()
	ctx, interrupt := context.WithCancel(context.Background())
	t.Cleanup(interrupt)
	app.interruptContext = func() (context.Context, context.CancelFunc) { return ctx, interrupt }
	windows, tabs = &[]startedWindow{}, &[]string{}
	app.startWindow = func(program string, args ...string) error {
		defer interrupt()
		if wantTab {
			t.Errorf("a window was opened with %s %q, want a tab", program, args)
		}
		*windows = append(*windows, startedWindow{program, args})
		return nil
	}
	app.openBrowser = func(target string) error {
		defer interrupt()
		if !wantTab {
			t.Errorf("a tab was opened at %s, want a window", target)
		}
		*tabs = append(*tabs, target)
		return nil
	}
	return windows, tabs
}

// TestGuiOpensAWindowOnLinux: with Chrome on PATH, gui starts it in its app
// mode at the file:// address of the page that sends it on, and never with
// the token; the page sends it to the server.
func TestGuiOpensAWindowOnLinux(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app, statePath := newGuiRunApp(t, &stdout, &stderr)
	host := fakeBrowserHost(nil, map[string]string{"google-chrome": "/usr/bin/google-chrome"}, "")
	app.browserHost = &host
	windows, _ := interruptedOnShow(t, app, false)
	var sentTo string
	app.startWindow = func(program string, args ...string) error {
		*windows = append(*windows, startedWindow{program, args})
		if len(args) > 0 {
			if parsed, err := url.Parse(strings.TrimPrefix(args[0], "--app=")); err == nil && parsed.Scheme == "file" {
				path := parsed.Path
				if runtime.GOOS == "windows" {
					path = strings.TrimPrefix(path, "/") // /C:/x is C:/x
				}
				sentTo = readLaunchPage(t, filepath.FromSlash(path))
			}
		}
		_, cancel := app.interruptContext()
		cancel()
		return nil
	}
	if exitCode := app.Run([]string{"gui"}); exitCode != exitInterrupted {
		t.Fatalf("gui = %d, want 130; stderr %s", exitCode, stderr.String())
	}
	launchPath := strings.TrimSuffix(statePath, ".json") + "-open.html"
	want := []string{"--app=" + fileURL(launchPath), "--window-size=" + guiWindowSize}
	if len(*windows) != 1 || (*windows)[0].program != "/usr/bin/google-chrome" || !slices.Equal((*windows)[0].args, want) {
		t.Fatalf("started %+v, want /usr/bin/google-chrome %q", *windows, want)
	}
	_, token, _ := strings.Cut(sentTo, "token=")
	if !strings.HasPrefix(sentTo, "http://127.0.0.1:") || token == "" {
		t.Errorf("the page sends the window to %q, want the address with its token", sentTo)
	}
	if strings.Contains(strings.Join((*windows)[0].args, " "), token) || strings.Contains(stderr.String(), token) {
		t.Errorf("the browser's arguments %q or stderr carry the token", (*windows)[0].args)
	}
	if strings.Contains(stderr.String(), "tab") {
		t.Errorf("stderr speaks of a tab with a window opened:\n%s", stderr.String())
	}
}

// TestGuiOpensAWindowOnWindows: on Windows the browser found where it
// installs is started in its app mode at the address that carries the
// token, as the URL handler is given it in a tab.
func TestGuiOpensAWindowOnWindows(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app, _ := newGuiApp(t, &stdout, &stderr)
	root := t.TempDir()
	localAppData, programFiles := filepath.Join(root, "Local"), filepath.Join(root, "Program Files")
	app.GOOS = "windows"
	app.Getenv = environmentWith(map[string]string{"LOCALAPPDATA": localAppData, "ProgramFiles": programFiles})
	chrome := filepath.Join(programFiles, "Google", "Chrome", "Application", "chrome.exe")
	host := fakeBrowserHost([]string{chrome}, nil, "FirefoxURL-308046B0AF4A39CB")
	app.browserHost = &host
	windows, _ := interruptedOnShow(t, app, false)
	if exitCode := app.Run([]string{"gui"}); exitCode != exitInterrupted {
		t.Fatalf("gui = %d, want 130; stderr %s", exitCode, stderr.String())
	}
	if len(*windows) != 1 || (*windows)[0].program != chrome || len((*windows)[0].args) != 2 {
		t.Fatalf("started %+v, want %s with two arguments", *windows, chrome)
	}
	address := strings.TrimPrefix((*windows)[0].args[0], "--app=")
	if !strings.HasPrefix(address, "http://127.0.0.1:") || !strings.Contains(address, "/?token=") || (*windows)[0].args[1] != "--window-size="+guiWindowSize {
		t.Errorf("started %s with %q, want --app= the address with its token, and the window's size", chrome, (*windows)[0].args)
	}
}

// TestGuiFallsBackToATab: with neither Edge nor Chrome, or with one that
// does not start, gui opens a tab of the default browser as it did before
// it had a window, and says so once.
func TestGuiFallsBackToATab(t *testing.T) {
	for _, test := range []struct {
		name   string
		host   browserHost
		start  error
		saying string
	}{
		{"no browser", fakeBrowserHost(nil, nil, ""), nil, "with Edge or Chrome installed, frostroot opens in a window of its own"},
		{"a browser that does not start", fakeBrowserHost(nil, map[string]string{"chromium": "/usr/bin/chromium"}, ""), errors.New("exec format error"), "could not start /usr/bin/chromium (exec format error); opening a tab"},
	} {
		var stdout, stderr bytes.Buffer
		app, statePath := newGuiRunApp(t, &stdout, &stderr)
		app.browserHost = &test.host
		_, tabs := interruptedOnShow(t, app, true)
		app.startWindow = func(string, ...string) error { return test.start }
		if exitCode := app.Run([]string{"gui"}); exitCode != exitInterrupted {
			t.Fatalf("%s: gui = %d, want 130; stderr %s", test.name, exitCode, stderr.String())
		}
		if want := strings.TrimSuffix(statePath, ".json") + "-open.html"; len(*tabs) != 1 || (*tabs)[0] != want {
			t.Errorf("%s: tabs opened at %q, want one at %s", test.name, *tabs, want)
		}
		if strings.Count(stderr.String(), test.saying) != 1 || strings.Count(stderr.String(), "tab") != 1 {
			t.Errorf("%s: stderr says\n%s\nwant %q once", test.name, stderr.String(), test.saying)
		}
	}
}

// TestGuiTabOpensATabWithABrowserThere: --tab opens a tab of the default
// browser even with Chrome installed, and says nothing of a window.
func TestGuiTabOpensATabWithABrowserThere(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app, _ := newGuiRunApp(t, &stdout, &stderr)
	host := fakeBrowserHost(nil, map[string]string{"google-chrome": "/usr/bin/google-chrome"}, "")
	app.browserHost = &host
	_, tabs := interruptedOnShow(t, app, true)
	if exitCode := app.Run([]string{"gui", "--tab"}); exitCode != exitInterrupted {
		t.Fatalf("gui --tab = %d, want 130; stderr %s", exitCode, stderr.String())
	}
	// The deprecation names frostroot window; what gui says of its own
	// showing is the rest.
	if len(*tabs) != 1 || strings.Contains(strings.TrimPrefix(stderr.String(), guiDeprecation), "window") {
		t.Errorf("tabs opened at %q, stderr %q; want one tab and no word of a window", *tabs, stderr.String())
	}
}

// TestGuiOpensAWindowAtTheServerThatRuns: a second frostroot gui opens a
// window at the server that runs, as it opens a tab without a browser.
func TestGuiOpensAWindowAtTheServerThatRuns(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app, statePath := newGuiRunApp(t, &stdout, &stderr)
	running := "http://127.0.0.1:1/?token=" + strings.Repeat("ef", 32)
	if err := writeGuiState(statePath, guiState{URL: running, PID: 1}); err != nil {
		t.Fatal(err)
	}
	app.probeGui = func(context.Context, string) bool { return true }
	host := fakeBrowserHost(nil, map[string]string{"microsoft-edge": "/usr/bin/microsoft-edge"}, "")
	app.browserHost = &host
	windows, _ := interruptedOnShow(t, app, false)
	if exitCode := app.Run([]string{"gui"}); exitCode != exitSuccess {
		t.Fatalf("gui = %d, want 0; stderr %s", exitCode, stderr.String())
	}
	launchPath := strings.TrimSuffix(statePath, ".json") + "-open.html"
	if len(*windows) != 1 || (*windows)[0].program != "/usr/bin/microsoft-edge" || (*windows)[0].args[0] != "--app="+fileURL(launchPath) {
		t.Fatalf("started %+v, want Edge at the page beside gui.json", *windows)
	}
	if readLaunchPage(t, launchPath) != running {
		t.Error("the page sends the window elsewhere than the running server")
	}
}

// TestGuiSaysItIsDeprecated: gui says on standard error that it is
// deprecated and names frostroot window, whatever it goes on to do, and its
// usage says so too.
func TestGuiSaysItIsDeprecated(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app, _ := newGuiRunApp(t, &stdout, &stderr)
	if exitCode := app.Run([]string{"gui", "--tab", "--no-browser"}); exitCode != exitUserError {
		t.Fatalf("gui --tab --no-browser = %d, want 1", exitCode)
	}
	for _, saying := range []string{"frostroot gui: deprecated", "frostroot window"} {
		if !strings.Contains(stderr.String(), saying) {
			t.Errorf("stderr %q does not say %q", stderr.String(), saying)
		}
	}
	for _, saying := range []string{"Deprecated", "frostroot window"} {
		if !strings.Contains(guiUsageText, saying) {
			t.Errorf("the usage does not say %q", saying)
		}
	}
	if stdout.Len() != 0 {
		t.Errorf("the deprecation reached standard output: %q", stdout.String())
	}
}

// TestGuiRefusesWhatCannotBeOpened: --tab and --no-browser together, and a
// FROSTROOT_GUI_BROWSER that names no file, are refused before anything is
// served.
func TestGuiRefusesWhatCannotBeOpened(t *testing.T) {
	for _, test := range []struct {
		args     []string
		variable string
		saying   string
	}{
		{[]string{"gui", "--tab", "--no-browser"}, "", "give one of them"},
		{[]string{"gui"}, filepath.Join(t.TempDir(), "brave"), guiBrowserVariable},
		{[]string{"gui"}, "brave", "not an absolute path"},
	} {
		var stdout, stderr bytes.Buffer
		app, statePath := newGuiRunApp(t, &stdout, &stderr)
		environment := app.Getenv
		app.Getenv = func(name string) string {
			if name == guiBrowserVariable {
				return test.variable
			}
			return environment(name)
		}
		app.startWindow = func(program string, _ ...string) error {
			t.Errorf("%q started %s", test.args, program)
			return nil
		}
		app.openBrowser = func(target string) error {
			t.Errorf("%q opened a tab at %s", test.args, target)
			return nil
		}
		if exitCode := app.Run(test.args); exitCode != exitUserError {
			t.Errorf("%q with %s=%q = %d, want 1", test.args, guiBrowserVariable, test.variable, exitCode)
		}
		if !strings.Contains(stderr.String(), test.saying) {
			t.Errorf("%q: stderr %q, want it to say %q", test.args, stderr.String(), test.saying)
		}
		if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%q wrote gui.json: %v", test.args, err)
		}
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
