package cli

import (
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

// fakeBrowserHost is a machine with the files in files, the programs on
// PATH in path, and progID as the default browser's ProgId.
func fakeBrowserHost(files []string, path map[string]string, progID string) browserHost {
	return browserHost{
		isFile: func(name string) bool {
			for _, file := range files {
				if file == name {
					return true
				}
			}
			return false
		},
		lookPath: func(name string) (string, error) {
			if found, onPath := path[name]; onPath {
				return found, nil
			}
			return "", errors.New("not on PATH")
		},
		defaultBrowser: func() string { return progID },
	}
}

// noBrowserHost is a machine with no browser for gui's window.
func noBrowserHost() *browserHost {
	host := fakeBrowserHost(nil, nil, "")
	return &host
}

// TestFindWindowBrowserOnWindows: Edge and Chrome are looked for at their
// standard places; the default browser wins when it is one of them, the
// first found otherwise, and FROSTROOT_GUI_BROWSER over both.
func TestFindWindowBrowserOnWindows(t *testing.T) {
	// Absolute paths of the system the test runs on, which is what decides
	// whether a variable names a place.
	root := t.TempDir()
	programFiles, programFilesX86, localAppData := filepath.Join(root, "Program Files"), filepath.Join(root, "Program Files (x86)"), filepath.Join(root, "Local")
	environment := map[string]string{"ProgramFiles": programFiles, "ProgramFiles(x86)": programFilesX86, "LOCALAPPDATA": localAppData}
	edge := filepath.Join(programFilesX86, "Microsoft", "Edge", "Application", "msedge.exe")
	userEdge := filepath.Join(localAppData, "Microsoft", "Edge", "Application", "msedge.exe")
	chrome := filepath.Join(programFiles, "Google", "Chrome", "Application", "chrome.exe")
	userChrome := filepath.Join(localAppData, "Google", "Chrome", "Application", "chrome.exe")
	named := filepath.Join(root, "Brave", "brave.exe")
	for _, test := range []struct {
		name     string
		files    []string
		progID   string
		variable string
		want     string
		refused  bool
	}{
		{name: "Edge is the default", files: []string{edge, chrome}, progID: "MSEdgeHTM", want: edge},
		{name: "Chrome is the default", files: []string{edge, chrome}, progID: "ChromeHTML", want: chrome},
		{name: "Chrome with a suffix is the default", files: []string{edge, userChrome}, progID: "ChromeHTML.ABCDEF", want: userChrome},
		{name: "Firefox is the default", files: []string{chrome, edge}, progID: "FirefoxURL-308046B0AF4A39CB", want: edge},
		{name: "no default", files: []string{chrome}, want: chrome},
		{name: "Edge for one user", files: []string{userEdge, userChrome}, want: userEdge},
		{name: "the default is not installed", files: []string{chrome}, progID: "MSEdgeHTM", want: chrome},
		{name: "none found", progID: "MSEdgeHTM", want: ""},
		{name: "the variable wins", files: []string{edge, chrome, named}, progID: "MSEdgeHTM", variable: named, want: named},
		{name: "the variable names nothing", files: []string{edge}, variable: filepath.Join(root, "missing.exe"), refused: true},
		{name: "the variable is relative", files: []string{edge, "brave.exe"}, variable: "brave.exe", refused: true},
	} {
		variables := map[string]string{guiBrowserVariable: test.variable}
		for name, value := range environment {
			variables[name] = value
		}
		got, err := findWindowBrowser("windows", environmentWith(variables), fakeBrowserHost(test.files, nil, test.progID))
		switch {
		case test.refused && (err == nil || !strings.Contains(err.Error(), guiBrowserVariable)):
			t.Errorf("%s: findWindowBrowser = %q, %v; want a refusal that names %s", test.name, got, err, guiBrowserVariable)
		case !test.refused && (err != nil || got != test.want):
			t.Errorf("%s: findWindowBrowser = %q, %v; want %q", test.name, got, err, test.want)
		}
	}
}

// TestFindWindowBrowserOnLinux: Edge, Chrome and Chromium are looked for
// on PATH, in that order; Windows' default browser is not asked.
func TestFindWindowBrowserOnLinux(t *testing.T) {
	for _, test := range []struct {
		path map[string]string
		want string
	}{
		{map[string]string{"chromium": "/usr/bin/chromium", "google-chrome-stable": "/usr/bin/google-chrome-stable"}, "/usr/bin/google-chrome-stable"},
		{map[string]string{"google-chrome": "/usr/bin/google-chrome", "microsoft-edge": "/usr/bin/microsoft-edge"}, "/usr/bin/microsoft-edge"},
		{map[string]string{"chromium-browser": "/snap/bin/chromium-browser"}, "/snap/bin/chromium-browser"},
		{map[string]string{"firefox": "/usr/bin/firefox"}, ""},
	} {
		host := fakeBrowserHost(nil, test.path, "ChromeHTML")
		host.defaultBrowser = func() string {
			t.Error("the default browser was asked off Windows")
			return ""
		}
		if got, err := findWindowBrowser("linux", environmentWith(map[string]string{}), host); err != nil || got != test.want {
			t.Errorf("findWindowBrowser with %v on PATH = %q, %v; want %q", test.path, got, err, test.want)
		}
	}
}

// TestFileURL: the launch page's path becomes a file:// address net/url
// reads back as that path, with a space and a letter outside ASCII
// escaped.
func TestFileURL(t *testing.T) {
	for _, test := range []struct {
		path, want string
	}{
		{"/run/user/1000/frostroot-gui-open.html", "file:///run/user/1000/frostroot-gui-open.html"},
		{"/home/ayşe/my files/frostroot/gui-open.html", "file:///home/ay%C5%9Fe/my%20files/frostroot/gui-open.html"},
		{"/tmp/a#b?c%d/gui-open.html", "file:///tmp/a%23b%3Fc%25d/gui-open.html"},
	} {
		path := filepath.FromSlash(test.path)
		got := fileURL(path)
		if got != test.want {
			t.Errorf("fileURL(%q) = %q, want %q", path, got, test.want)
		}
		parsed, err := url.Parse(got)
		if err != nil || parsed.Scheme != "file" || parsed.Host != "" || parsed.Path != test.path {
			t.Errorf("url.Parse(%q) = %+v, %v; want the path %q back", got, parsed, err, test.path)
		}
	}
}
