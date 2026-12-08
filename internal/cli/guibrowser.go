package cli

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// guiBrowserVariable names the program gui opens its window with, in place
// of the Edge or Chrome it looks for: a browser elsewhere, or another one
// built on Chromium, which takes the same --app.
const guiBrowserVariable = "FROSTROOT_GUI_BROWSER"

// guiWindowSize is the size gui's window opens at, as Chromium's
// --window-size takes it. The pages are at most 720 pixels wide with 12 of
// margin on each side; this leaves room for a scroll bar and the window's
// frame, and is tall enough for the new image's form to show its first
// sections.
const guiWindowSize = "820,860"

// browserFamily is whose browser a program is, to match it with the
// default browser Windows names.
type browserFamily int

// The families a browser of gui's window may be of.
const (
	familyOther browserFamily = iota
	familyEdge
	familyChrome
)

// windowBrowser is a browser gui's window may be opened with, where it
// would be.
type windowBrowser struct {
	path   string
	family browserFamily
}

// browserHost is what finding gui's browser asks of the machine.
type browserHost struct {
	// isFile reports whether path names a regular file.
	isFile func(path string) bool
	// lookPath finds a program on PATH, as exec.LookPath does.
	lookPath func(name string) (string, error)
	// defaultBrowser returns the ProgId Windows has for the default
	// browser of http addresses, "" when it is not known; it is asked only
	// where GOOS is windows.
	defaultBrowser func() string
}

// systemBrowserHost is browserHost answered by this machine.
func systemBrowserHost() browserHost {
	return browserHost{
		isFile: func(path string) bool {
			info, err := os.Stat(path)
			return err == nil && info.Mode().IsRegular()
		},
		lookPath:       exec.LookPath,
		defaultBrowser: defaultBrowserProgID,
	}
}

// findWindowBrowser returns the browser gui opens its window with: the
// program FROSTROOT_GUI_BROWSER names; otherwise, of Edge and Chrome at
// their standard places on Windows, or on PATH elsewhere, the default
// browser when it is one of them, or the first found. It returns "" when
// there is none, and an error when the variable names no file.
func findWindowBrowser(goos string, getenv func(string) string, host browserHost) (string, error) {
	if named := getenv(guiBrowserVariable); named != "" {
		if !filepath.IsAbs(named) {
			return "", fmt.Errorf("%s is %q, which is not an absolute path: name the browser's program by its full path, or unset it", guiBrowserVariable, named)
		}
		if !host.isFile(named) {
			return "", fmt.Errorf("%s is %q, which is not a file: name the browser's program by its full path, or unset it", guiBrowserVariable, named)
		}
		return named, nil
	}
	var found []windowBrowser
	preferred := familyOther
	if goos == "windows" {
		for _, candidate := range windowsBrowserCandidates(getenv) {
			if host.isFile(candidate.path) {
				found = append(found, candidate)
			}
		}
		preferred = familyOfProgID(host.defaultBrowser())
	} else {
		for _, candidate := range pathBrowserCandidates() {
			if path, err := host.lookPath(candidate.path); err == nil {
				found = append(found, windowBrowser{path: path, family: candidate.family})
			}
		}
	}
	if len(found) == 0 {
		return "", nil
	}
	for _, browser := range found {
		if preferred != familyOther && browser.family == preferred {
			return browser.path, nil
		}
	}
	return found[0].path, nil
}

// windowsBrowserCandidates returns where Edge and then Chrome are installed
// on Windows, for all users and for one, in the order they are looked for.
// A variable that is not an absolute path names no place.
func windowsBrowserCandidates(getenv func(string) string) []windowBrowser {
	var candidates []windowBrowser
	add := func(family browserFamily, variables []string, parts ...string) {
		for _, variable := range variables {
			if base := getenv(variable); filepath.IsAbs(base) {
				candidates = append(candidates, windowBrowser{path: filepath.Join(append([]string{base}, parts...)...), family: family})
			}
		}
	}
	add(familyEdge, []string{"ProgramFiles(x86)", "ProgramFiles", "LOCALAPPDATA"}, "Microsoft", "Edge", "Application", "msedge.exe")
	add(familyChrome, []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"}, "Google", "Chrome", "Application", "chrome.exe")
	return candidates
}

// pathBrowserCandidates returns the names Edge, Chrome and Chromium have
// on PATH off Windows, in the order they are looked for.
func pathBrowserCandidates() []windowBrowser {
	return []windowBrowser{
		{"microsoft-edge", familyEdge},
		{"google-chrome", familyChrome},
		{"google-chrome-stable", familyChrome},
		{"chromium", familyOther},
		{"chromium-browser", familyOther},
	}
}

// familyOfProgID returns whose browser a ProgId of Windows' URL
// associations names: Edge's are MSEdgeHTM, Chrome's ChromeHTML, each
// sometimes with a suffix of its own.
func familyOfProgID(progID string) browserFamily {
	switch {
	case strings.HasPrefix(progID, "MSEdgeHTM"):
		return familyEdge
	case strings.HasPrefix(progID, "ChromeHTML"):
		return familyChrome
	}
	return familyOther
}

// fileURL returns the file:// address of the absolute path, escaped as
// net/url escapes a path: a space, a '#' or a letter outside ASCII is
// percent-encoded.
func fileURL(path string) string {
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed // C:/x is file:///C:/x
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}
