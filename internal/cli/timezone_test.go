package cli

import (
	"bytes"
	"io"
	"os"
	"slices"
	"testing"

	"frostroot/internal/form"
)

// windowsTimezoneNamed is a Windows machine whose timezone is name.
func windowsTimezoneNamed(name string) func() (string, error) {
	return func() (string, error) { return name, nil }
}

// runDefaultInit runs the plain init in a temporary directory, accepting
// every default, and returns what it asked and the recipe's timezone.
func runDefaultInit(t *testing.T, app App) (*scriptedPrompt, string) {
	t.Helper()
	prompt := &scriptedPrompt{}
	app.Stdout, app.Stderr, app.Prompt, app.RecipeDir = io.Discard, io.Discard, prompt, t.TempDir()
	if exitCode := app.Run([]string{"init"}); exitCode != exitSuccess {
		t.Fatalf("init: exit code = %d", exitCode)
	}
	return prompt, loadWrittenRecipe(t, app.RecipeDir).Locale.Timezone
}

// TestInitTakesTheWindowsTimezone: on Windows, init's timezone is the
// machine's, by the owner's decision, and the plain interface asks the
// same questions in the same order as on Linux: people pipe answers into
// it. Only the default shown for the timezone differs.
func TestInitTakesTheWindowsTimezone(t *testing.T) {
	windowsPrompt, windowsZone := runDefaultInit(t, App{GOOS: "windows", ReadFile: noHostFile, windowsTimezone: windowsTimezoneNamed("Turkey Standard Time")})
	if windowsZone != "Europe/Istanbul" {
		t.Errorf("init on Windows wrote timezone %q, want Europe/Istanbul", windowsZone)
	}
	linuxPrompt, linuxZone := runDefaultInit(t, App{GOOS: "linux", ReadFile: noHostFile})
	if linuxZone != "UTC" {
		t.Errorf("init on Linux without /etc/timezone wrote timezone %q, want UTC", linuxZone)
	}
	if !slices.Equal(windowsPrompt.questionsAsked, linuxPrompt.questionsAsked) {
		t.Errorf("questions on Windows = %q, want Linux's %q", windowsPrompt.questionsAsked, linuxPrompt.questionsAsked)
	}
	for i := range min(len(windowsPrompt.defaultsOffered), len(linuxPrompt.defaultsOffered)) {
		windowsDefault, linuxDefault := windowsPrompt.defaultsOffered[i], linuxPrompt.defaultsOffered[i]
		if i == answerTimezone {
			if windowsDefault != "Europe/Istanbul" || linuxDefault != "UTC" {
				t.Errorf("timezone defaults = %q on Windows and %q on Linux, want Europe/Istanbul and UTC", windowsDefault, linuxDefault)
			}
			continue
		}
		if windowsDefault != linuxDefault {
			t.Errorf("default of question %d = %q on Windows, want Linux's %q", i, windowsDefault, linuxDefault)
		}
	}
}

// TestInitOnLinuxNeverAsksWindows: on Linux /etc/timezone decides, and
// the Windows source is not consulted.
func TestInitOnLinuxNeverAsksWindows(t *testing.T) {
	readFile := func(name string) ([]byte, error) {
		if name == "/etc/timezone" {
			return []byte("Asia/Tokyo\n"), nil
		}
		return nil, os.ErrNotExist
	}
	asked := false
	windows := func() (string, error) {
		asked = true
		return "Turkey Standard Time", nil
	}
	if _, zone := runDefaultInit(t, App{GOOS: "linux", ReadFile: readFile, windowsTimezone: windows}); zone != "Asia/Tokyo" {
		t.Errorf("init on Linux wrote timezone %q, want /etc/timezone's Asia/Tokyo", zone)
	}
	if asked {
		t.Error("init on Linux asked Windows for its timezone")
	}
}

// TestHostAsksWindowsOnlyOnWindows: the form's host carries the Windows
// source on Windows alone, and a real App reads the registry only when it
// reads the real files too.
func TestHostAsksWindowsOnlyOnWindows(t *testing.T) {
	windows := windowsTimezoneNamed("Turkey Standard Time")
	if host := (&App{GOOS: "windows", windowsTimezone: windows}).host(); host.WindowsTimezone == nil {
		t.Error("the host on Windows has no Windows timezone source")
	}
	if host := (&App{GOOS: "linux", windowsTimezone: windows}).host(); host.WindowsTimezone != nil {
		t.Error("the host on Linux has a Windows timezone source")
	}
	if app := (&App{ReadFile: noHostFile}).withDefaults(); app.windowsTimezone != nil {
		t.Error("an App whose ReadFile a test set reads the real registry")
	}
	if app := New(); app.windowsTimezone == nil {
		t.Error("New left the Windows timezone source unset")
	}
}

// TestGuiNewImageTakesTheWindowsTimezone: a new image made in the GUI on
// Windows starts with the machine's timezone, as init does.
func TestGuiNewImageTakesTheWindowsTimezone(t *testing.T) {
	app, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	app.GOOS = "windows"
	app.windowsTimezone = windowsTimezoneNamed("Turkey Standard Time")
	questions, err := commands.Form("")
	if err != nil {
		t.Fatal(err)
	}
	if got := questions.Values.String(form.KeyTimezone); got != "Europe/Istanbul" {
		t.Errorf("a new image's timezone on Windows = %q, want Europe/Istanbul", got)
	}
}
