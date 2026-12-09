package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"frostroot/internal/builder"
	"frostroot/internal/gui"
	"frostroot/internal/pki"
)

const guiUsageText = `usage: frostroot gui [--port PORT] [--tab | --no-browser]

Deprecated: the pages and their server get no new features and a later
release removes them. On Windows, frostroot window opens the same commands
in a window of Windows' own. frostroot gui says so on standard error each
time it starts, and works as before until it is removed.

Open frostroot in a window of its own: a server at 127.0.0.1 on a random
port, which runs what init, edit, build, vendor, guest fetch and import
run, in this process, one job at a time, shown in a window of the Edge or
Chrome already installed, in its app mode, with no tabs and no address
bar. Its pages are in this binary and need nothing from the network; they
work in current Chrome, Edge and Firefox. The API under /api/ answers too.

On Windows, unzip the release's zip and double-click frostroot.exe, which
runs frostroot gui. A build runs as frostroot build does, with the QEMU the
zip carries in the qemu folder beside frostroot.exe and the guest image,
which the window offers to fetch before the first build.

On Windows, Edge and Chrome are looked for where they install, for all
users and for one, and the default browser is used when it is one of
them; elsewhere microsoft-edge, google-chrome, google-chrome-stable,
chromium and chromium-browser are looked for on PATH, in that order.
FROSTROOT_GUI_BROWSER names another browser built on Chromium by its full
path. The window is that browser's, with its own profile: frostroot
writes no profile of its own. With none of them, a tab of the default
browser opens instead, and frostroot says so.

A new image starts from init's answers with build-essential, python3 and
git ticked, and the timezone of this machine as init reads it. A
certificate file chosen for an image is copied into its certs/ folder, as
PEM. On Windows, after a download or a build fails on a certificate, the
authority in Windows' own ROOT store that signed what the host presented is
offered first, with its subject, issuer, validity and SHA-256, and used only
when chosen, as a chosen file is.

The address it opens carries a token, once: the server swaps it for a
cookie and answers nothing without that cookie, nothing whose Host is not
its own, and no POST from another site. The address and the token are kept
where only you can read them, in %LOCALAPPDATA%\frostroot\gui.json on
Windows and $XDG_RUNTIME_DIR/frostroot-gui.json on Linux (or gui.json
beside the images where XDG_RUNTIME_DIR is not set), so that a second
frostroot gui, or a second double-click, opens a window at the server that
runs instead of starting another. On Linux the browser is not opened at
the address itself, since a program's arguments are readable by every
local user, but at a page beside that file that only you can read and
that sends it on; the page is removed when the browser has swapped the
token, and when the server stops.

New images go in %LOCALAPPDATA%\frostroot\images\<name> on Windows and
$XDG_DATA_HOME/frostroot/images/<name>, or ~/.local/share/frostroot/images,
on Linux, unless a new or empty folder is chosen for one; a folder with a
frostroot.toml anywhere else can be opened too, and is never written over.
Import registers the distribution in %LOCALAPPDATA%\frostroot\wsl\<name>,
or in a new or empty folder chosen for it.

Closing the window closes frostroot: the server stops 20 seconds after
the last page left (exit 0). A build goes on when its window is closed,
and frostroot stops 20 seconds after it ends unless a window came back.
The server also stops when a page asks it to, and after 10 minutes with
no page, no job and no request, which is the only rule in a tab (exit 0).
Ctrl-C interrupts a job that runs, as build's first Ctrl-C does, waits
for it to clean up, and exits 130.

--tab opens a tab of the default browser instead of a window, as frostroot
does when it finds neither Edge nor Chrome.

--no-browser prints the address, with its token, on standard output instead
of opening a browser, and Show in folder is not offered: the server may be
on another machine than the browser. For a build machine without a
desktop: ssh -L 8765:127.0.0.1:8765 HOST frostroot gui --port 8765 --no-browser,
then open the printed address on your own machine.

`

// guiIdleCheck is how often the server looks at whether it has been idle
// long enough to stop, or its window closed long enough ago: a quarter of
// the window's grace, so that a closed window ends frostroot within 25
// seconds.
const guiIdleCheck = 5 * time.Second

// guiDeprecation is what gui says on standard error each time it starts,
// by the owner's decision of 2026-12-09: information, which changes
// neither what gui does nor its exit code.
const guiDeprecation = "frostroot gui: deprecated: the pages and their server get no new features and a later release removes them; on Windows, frostroot window opens the same commands in a window of Windows' own\n"

// guiShowing is how gui shows its pages.
type guiShowing int

// The ways gui shows its pages.
const (
	// showInWindow opens a window of Edge or Chrome, or a tab of the
	// default browser when there is neither.
	showInWindow guiShowing = iota
	// showInTab opens a tab of the default browser: --tab.
	showInTab
	// showAddress prints the address: --no-browser.
	showAddress
)

// guiProbeTimeout bounds the question a second frostroot gui asks the
// first.
const guiProbeTimeout = 3 * time.Second

// guiState is what gui.json holds: where the server that runs answers, with
// its token.
type guiState struct {
	URL string `json:"url"`
	PID int    `json:"pid"`
}

func (a *App) runGui(args []string) int {
	flags := a.newFlagSet("gui", guiUsageText)
	port := flags.Int("port", 0, "listen on this `PORT` of 127.0.0.1 instead of a random one, for ssh -L")
	noBrowser := flags.Bool("no-browser", false, "print the address instead of opening a browser, and offer no Show in folder")
	// --tab, the words the usage uses for what it opens: a tab of the
	// default browser, the opposite of the window.
	tab := flags.Bool("tab", false, "open a tab of the default browser instead of a window of Edge or Chrome")
	if exitCode, stop := a.parseFlags(flags, args); stop {
		return exitCode
	}
	a.stderrf(guiDeprecation)
	if *port < 0 || *port > 65535 {
		a.stderrf("frostroot gui: --port %d is not a TCP port\n", *port)
		return exitUserError
	}
	showing := showInWindow
	switch {
	case *tab && *noBrowser:
		a.stderrf("frostroot gui: --tab opens a browser and --no-browser opens none; give one of them\n")
		return exitUserError
	case *tab:
		showing = showInTab
	case *noBrowser:
		showing = showAddress
	}
	browser := ""
	if showing == showInWindow {
		host := a.browserHost
		if host == nil {
			system := systemBrowserHost()
			host = &system
		}
		found, err := findWindowBrowser(a.GOOS, a.Getenv, *host)
		if err != nil {
			a.stderrf("frostroot gui: %v\n", err)
			return exitUserError
		}
		browser = found
	}
	ctx, stopSignalHandling := a.notifyInterrupt()
	defer stopSignalHandling()
	statePath := guiStatePath(a.Getenv, a.GOOS)
	launchPath := guiLaunchPath(statePath, a.GOOS)
	if running, found := a.runningGui(ctx, statePath); found {
		a.stderrf("frostroot gui: frostroot gui is already running; opening it\n")
		// The server that runs removes the page, which has this name for
		// it too, when the browser swaps the token or the server stops.
		a.showGui(running.URL, showing, browser, launchPath)
		return exitSuccess
	}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(*port)))
	if err != nil {
		a.stderrf("frostroot gui: %v\n", err)
		return exitUserError
	}
	listenedPort := 0
	if address, isTCP := listener.Addr().(*net.TCPAddr); isTCP {
		listenedPort = address.Port
	}
	ticker := time.NewTicker(guiIdleCheck)
	defer ticker.Stop()
	// Set once the window has opened, which is after the server is made:
	// until then, and in a tab, the ten idle minutes alone stop it.
	var inWindow atomic.Bool
	server, err := gui.New(gui.Options{
		Port:        listenedPort,
		Commands:    newGuiCommands(a, a.showInFolder),
		Version:     builder.Version,
		ShowFolders: showing != showAddress,
		Roots:       a.pickerRoots,
		Log:         a.Stderr,
		Ticks:       ticker.C,
		InWindow:    inWindow.Load,
		// The page that sent the browser here is read once it has; the
		// token's swap is the only request that removes it.
		OnTokenSwapped: func() { removeLaunchPage(launchPath) },
	})
	if err != nil {
		_ = listener.Close() // nothing was served on it
		a.stderrf("frostroot gui: %v\n", err)
		return exitBuildFailed
	}
	if statePath != "" {
		if err := writeGuiState(statePath, guiState{URL: server.URL(), PID: os.Getpid()}); err != nil {
			a.stderrf("warning: could not write %s, so a second frostroot gui starts another server: %v\n", statePath, err)
		}
		defer removeGuiState(statePath, server.URL())
	}
	defer removeLaunchPage(launchPath)
	type served struct {
		stopped gui.Stopped
		err     error
	}
	result := make(chan served, 1)
	go func() {
		stopped, err := server.Serve(ctx, listener)
		result <- served{stopped, err}
	}()
	a.stderrf("frostroot gui: serving at http://127.0.0.1:%d/; Ctrl-C stops it\n", listenedPort)
	inWindow.Store(a.showGui(server.URL(), showing, browser, launchPath))
	ended := <-result
	switch {
	case ended.err != nil:
		a.stderrf("frostroot gui: %v\n", ended.err)
		return exitBuildFailed
	case ended.stopped == gui.StoppedInterrupted:
		a.stderrf("frostroot gui: interrupted\n")
		return exitInterrupted
	case ended.stopped == gui.StoppedIdle:
		a.stderrf("frostroot gui: no page and no job for %d minutes; stopped\n", int(gui.DefaultIdleTimeout.Minutes()))
	case ended.stopped == gui.StoppedWindowClosed:
		a.stderrf("frostroot gui: its window was closed; stopped\n")
	default:
		a.stderrf("frostroot gui: stopped\n")
	}
	return exitSuccess
}

// showGui shows the pages at url as showing says: in a window of browser,
// in a tab of the default browser when there is no browser for a window or
// it did not start, or by printing url, as --no-browser does and as is
// done when no browser opens. It reports whether the pages are in a
// window.
//
// Off Windows no browser is given url itself: the arguments of a browser,
// and of xdg-open, are in /proc, which every local user reads, and url
// carries the token. It is given the page at launchPath instead, which
// only this user can read and which sends the browser on to url. On
// Windows a process's command line is read only by the same user's
// processes and administrators, and both the window's browser and the URL
// handler that opens the default browser are given url.
func (a *App) showGui(url string, showing guiShowing, browser string, launchPath string) bool {
	if showing == showAddress {
		a.stdoutf("%s\n", url)
		return false
	}
	target := url
	if a.GOOS != "windows" {
		if err := writeLaunchPage(launchPath, url); err != nil {
			a.stderrf("frostroot gui: could not write the page that opens a browser (%v); open this address in one:\n", err)
			a.stdoutf("%s\n", url)
			return false
		}
		target = launchPath
	}
	if showing == showInWindow {
		address := url
		if target != url {
			address = fileURL(target)
		}
		err := a.openWindow(browser, address)
		if err == nil {
			return true
		}
		if browser == "" {
			a.stderrf("frostroot gui: opening a tab of the default browser; with Edge or Chrome installed, frostroot opens in a window of its own\n")
		} else {
			a.stderrf("frostroot gui: could not start %s (%v); opening a tab of the default browser instead\n", browser, err)
		}
	}
	open := a.openBrowser
	if open == nil {
		open = a.openDefaultBrowser
	}
	if err := open(target); err != nil {
		if target != url {
			removeLaunchPage(target)
		}
		a.stderrf("frostroot gui: could not open a browser (%v); open this address in one:\n", err)
		a.stdoutf("%s\n", url)
	}
	return false
}

// errNoWindowBrowser is openWindow's answer when there is no browser to
// open a window with.
var errNoWindowBrowser = errors.New("neither Edge nor Chrome was found")

// openWindow starts browser in its app mode at address: a window of its
// own, with no tabs and no address bar. No --user-data-dir is given, so
// the window is of the browser's own profile, as the browser's other
// windows are: frostroot writes no profile anywhere and no first-run
// screens appear, and a browser that already runs opens the window and
// the process started here exits.
func (a *App) openWindow(browser, address string) error {
	if browser == "" {
		return errNoWindowBrowser
	}
	start := a.startWindow
	if start == nil {
		start = startDetached
	}
	return start(browser, "--app="+address, "--window-size="+guiWindowSize)
}

// guiLaunchPath returns where the page that sends the browser to the
// server goes: beside gui.json, which only its user can read too; "" on
// Windows, which opens the browser at the address itself, and when there
// is no gui.json.
func guiLaunchPath(statePath, goos string) string {
	if goos == "windows" || statePath == "" {
		return ""
	}
	return strings.TrimSuffix(statePath, ".json") + "-open.html"
}

// launchPage is the page that sends the browser to the server, with the
// address, escaped, in place of each %[1]s: a refresh, and a link for a
// browser that follows none. No script, since nothing promises one runs
// from a file, and no referrer, so that the address goes nowhere else.
const launchPage = `<!DOCTYPE html>
<html>
<head>
<meta charset="utf-8">
<meta name="referrer" content="no-referrer">
<meta http-equiv="refresh" content="0; url=%[1]s">
<title>frostroot</title>
</head>
<body>
<p><a href="%[1]s">Open frostroot</a></p>
</body>
</html>
`

// writeLaunchPage writes the page that sends the browser to url at path,
// readable by its user alone.
func writeLaunchPage(path, url string) error {
	if path == "" {
		return errors.New("there is no directory for it: none of XDG_RUNTIME_DIR, XDG_DATA_HOME and HOME is an absolute path")
	}
	return writePrivateFile(path, fmt.Appendf(nil, launchPage, html.EscapeString(url)))
}

// removeLaunchPage removes the page at path, if there is one.
func removeLaunchPage(path string) {
	if path != "" {
		_ = os.Remove(path) // best effort: a page left behind holds a token no server answers
	}
}

// guiStatePath returns where gui.json goes: under %LOCALAPPDATA% on
// Windows, in $XDG_RUNTIME_DIR on Linux, which only its user can read, and
// beside the images where that is not set; "" when none is an absolute
// path.
func guiStatePath(getenv func(string) string, goos string) string {
	if goos != "windows" {
		if runtimeDir := getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(runtimeDir) {
			return filepath.Join(runtimeDir, "frostroot-gui.json")
		}
	}
	if dataDir := guiDataDir(getenv, goos); dataDir != "" {
		return filepath.Join(dataDir, "gui.json")
	}
	return ""
}

// runningGui returns the server gui.json names when it answers with its
// token: a second frostroot gui then opens it rather than starting
// another. A file a server that ended left behind is no running server.
func (a *App) runningGui(ctx context.Context, statePath string) (guiState, bool) {
	if statePath == "" {
		return guiState{}, false
	}
	content, err := os.ReadFile(statePath)
	if err != nil {
		return guiState{}, false
	}
	var state guiState
	if json.Unmarshal(content, &state) != nil || state.URL == "" {
		return guiState{}, false
	}
	probe := a.probeGui
	if probe == nil {
		probe = probeGuiServer
	}
	return state, probe(ctx, state.URL)
}

// probeGuiServer reports whether a gui server answers at url, which carries
// its token, as one does: by swapping the token for a cookie. The address
// is 127.0.0.1, which no proxy is asked for.
func probeGuiServer(ctx context.Context, url string) bool {
	client := &http.Client{
		Transport: pki.Transport(nil, false),
		Timeout:   guiProbeTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	response, err := client.Do(request)
	if err != nil {
		return false
	}
	_ = response.Body.Close() // the answer is its status; the body is not read
	return response.StatusCode == http.StatusSeeOther
}

// writeGuiState writes gui.json to a temporary file beside it and renames
// it into place. The file holds the token, so it is created readable by
// its owner alone, and its directory too when it makes one; nothing is
// chmodded afterwards.
func writeGuiState(path string, state guiState) error {
	content, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFile(path, append(content, '\n'))
}

// writePrivateFile writes content to a temporary file beside path, created
// readable by its owner alone, and its directory too when it makes one,
// and renames it into place; nothing is chmodded afterwards.
func writePrivateFile(path string, content []byte) (err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			// Best effort: writing has already failed, and that error is the
			// one returned.
			_ = temporary.Close()
			_ = os.Remove(temporary.Name())
		}
	}()
	if _, err = temporary.Write(content); err != nil {
		return err
	}
	if err = temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), path)
}

// removeGuiState removes gui.json when it still names this server: a
// server started since owns it otherwise.
func removeGuiState(path, url string) {
	content, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var state guiState
	if json.Unmarshal(content, &state) == nil && state.URL == url {
		_ = os.Remove(path) // best effort: a stale file is probed before it is trusted
	}
}

// openDefaultBrowser opens url in the default browser: through the URL
// handler Windows registers, or xdg-open.
func (a *App) openDefaultBrowser(url string) error {
	if a.GOOS == "windows" {
		return startDetached(windowsProgram(a.Getenv, "System32", "rundll32.exe"), "url.dll,FileProtocolHandler", url)
	}
	return startDetached("xdg-open", url)
}

// showInFolder opens the file manager at path: Explorer with the file
// selected, or xdg-open at its folder.
func (a *App) showInFolder(path string) error {
	if a.GOOS == "windows" {
		return startDetached(windowsProgram(a.Getenv, "", "explorer.exe"), "/select,"+path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		path = filepath.Dir(path)
	}
	return startDetached("xdg-open", path)
}

// windowsProgram returns the full path of a program in the Windows
// directory, so that a program of the same name elsewhere on PATH is not
// the one run.
func windowsProgram(getenv func(string) string, subdir, name string) string {
	systemRoot := getenv("SystemRoot")
	if !filepath.IsAbs(systemRoot) {
		return name
	}
	return filepath.Join(systemRoot, subdir, name)
}

// startDetached starts a program and does not wait for it: a browser or a
// file manager outlives the request that opened it, and frostroot too. Its
// exit is collected so that it leaves no zombie.
func startDetached(program string, args ...string) error {
	command := exec.Command(program, args...)
	command.SysProcAttr = detachedAttributes()
	if err := command.Start(); err != nil {
		return err
	}
	go func() { _ = command.Wait() }() // its status says nothing: Explorer exits 1 when it worked
	return nil
}

// pickerRoots returns where the folder and file picker starts: the home
// folder, and on Windows every drive there is.
func (a *App) pickerRoots() []string {
	var roots []string
	home := a.Getenv("HOME")
	if a.GOOS == "windows" {
		home = a.Getenv("USERPROFILE")
	}
	if filepath.IsAbs(home) {
		roots = append(roots, home)
	}
	if a.GOOS != "windows" {
		return append(roots, "/")
	}
	// From C: on: A: and B: are floppy drives, which a look can hold up.
	for letter := 'C'; letter <= 'Z'; letter++ {
		drive := string(letter) + `:\`
		if info, err := os.Stat(drive); err == nil && info.IsDir() {
			roots = append(roots, drive)
		}
	}
	return roots
}
