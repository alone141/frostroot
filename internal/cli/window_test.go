package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"frostroot/internal/wingui"
)

// windowApp returns an App on Windows whose window is never opened: what
// it would have been opened with is kept, and opened answers for it.
func windowApp(stderr *bytes.Buffer, environment map[string]string, opened func() (bool, error)) (*App, *[]wingui.RunOptions) {
	var asked []wingui.RunOptions
	app := &App{
		Stdout: &bytes.Buffer{}, Stderr: stderr, GOOS: "windows",
		Getenv: func(name string) string { return environment[name] },
		openWindowHost: func(options wingui.RunOptions) (bool, error) {
			asked = append(asked, options)
			return opened()
		},
		// A shell's console, which frostroot window leaves alone.
		console: &fakeConsole{count: 2},
	}
	return app, &asked
}

func closedByThePerson() (bool, error) { return false, nil }

// TestWindowOpensFrostrootsOwnWindow: frostroot window opens the window
// on frostroot's own commands, with the data directory gui keeps its
// images in.
func TestWindowOpensFrostrootsOwnWindow(t *testing.T) {
	var stderr bytes.Buffer
	app, asked := windowApp(&stderr, map[string]string{"LOCALAPPDATA": `C:\Users\you\AppData\Local`}, closedByThePerson)
	if exitCode := app.Run([]string{"window"}); exitCode != exitSuccess {
		t.Fatalf("frostroot window = %d, stderr %q", exitCode, stderr.String())
	}
	if len(*asked) != 1 {
		t.Fatalf("the window was opened %d times", len(*asked))
	}
	options := (*asked)[0]
	if _, isFrostroot := options.Commands.(*guiCommands); !isFrostroot {
		t.Errorf("the window runs %T, want the commands frostroot gui serves", options.Commands)
	}
	if options.Demo != nil || options.Hidden || options.Done == nil {
		t.Errorf("the window was opened with %+v, want no demo, shown, and closed by an interrupt", options)
	}
	// Where the tests run off Windows, a Windows path is no absolute path,
	// and gui's data directory is none either.
	if want := guiDataDir(app.Getenv, "windows"); options.DataDir != want {
		t.Errorf("the data directory is %q, want gui's, %q", options.DataDir, want)
	}
}

func TestWindowExitCodes(t *testing.T) {
	cases := []struct {
		name   string
		opened func() (bool, error)
		want   int
		says   string
	}{
		{"closed", closedByThePerson, exitSuccess, ""},
		{"one is open already", func() (bool, error) { return true, nil }, exitSuccess, "open already; showing it"},
		{"it cannot be made", func() (bool, error) { return false, errors.New("creating the window: no desktop") }, exitBuildFailed, "frostroot window: creating the window: no desktop"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var stderr bytes.Buffer
			app, _ := windowApp(&stderr, nil, test.opened)
			if exitCode := app.Run([]string{"window"}); exitCode != test.want || !strings.Contains(stderr.String(), test.says) {
				t.Errorf("frostroot window = %d, stderr %q; want %d and %q", exitCode, stderr.String(), test.want, test.says)
			}
		})
	}
}

// TestWindowIsWindows: anywhere else the command says so, names gui, and
// exits 1 without opening anything.
func TestWindowIsWindows(t *testing.T) {
	var stderr bytes.Buffer
	app, asked := windowApp(&stderr, nil, closedByThePerson)
	app.GOOS = "linux"
	if exitCode := app.Run([]string{"window"}); exitCode != exitUserError || !strings.Contains(stderr.String(), "frostroot gui") {
		t.Errorf("frostroot window on Linux = %d, stderr %q; want exit 1 and frostroot gui named", exitCode, stderr.String())
	}
	if len(*asked) != 0 {
		t.Error("a window was opened off Windows")
	}
}

func TestWindowTakesNoArguments(t *testing.T) {
	var stderr bytes.Buffer
	app, asked := windowApp(&stderr, nil, closedByThePerson)
	if exitCode := app.Run([]string{"window", "lab"}); exitCode != exitUserError || len(*asked) != 0 {
		t.Errorf("frostroot window lab = %d, opened %d; want exit 1 and no window", exitCode, len(*asked))
	}
}

// TestWindowDemo: FROSTROOT_WINDOW_DEMO opens the window against the demo,
// and a spec it cannot read is said, not guessed at.
func TestWindowDemo(t *testing.T) {
	var stderr bytes.Buffer
	app, asked := windowApp(&stderr, map[string]string{windowDemoVariable: "screen=fail-package,dpi=144"}, closedByThePerson)
	if exitCode := app.Run([]string{"window"}); exitCode != exitSuccess {
		t.Fatalf("frostroot window = %d, stderr %q", exitCode, stderr.String())
	}
	options := (*asked)[0]
	if options.Demo == nil || options.Spec != (wingui.DemoSpec{Screen: "fail-package", DPI: 144}) {
		t.Errorf("the demo is %v with %+v", options.Demo, options.Spec)
	}
	stderr.Reset()
	app, asked = windowApp(&stderr, map[string]string{windowDemoVariable: "screen=nowhere"}, closedByThePerson)
	if exitCode := app.Run([]string{"window"}); exitCode != exitUserError || len(*asked) != 0 || !strings.Contains(stderr.String(), windowDemoVariable) {
		t.Errorf("a demo screen there is none of = %d, opened %d, stderr %q", exitCode, len(*asked), stderr.String())
	}
}

// TestADoubleClickOpensTheWindow: on Windows a double-click frees the
// console and opens frostroot's own window; FROSTROOT_DOUBLE_CLICK=gui
// keeps it on gui's.
func TestADoubleClickOpensTheWindow(t *testing.T) {
	var stderr bytes.Buffer
	clicked := &fakeConsole{count: 1}
	app, asked := windowApp(&stderr, nil, closedByThePerson)
	app.console = clicked
	if exitCode := app.Run(nil); exitCode != exitSuccess {
		t.Fatalf("a double-click = %d", exitCode)
	}
	if len(*asked) != 1 || !clicked.freed || len(clicked.messages) != 0 {
		t.Errorf("a double-click opened %d windows, freed the console %v, said %q; want one window, the console freed, nothing said", len(*asked), clicked.freed, clicked.messages)
	}
	if stderr.Len() != 0 {
		t.Errorf("a double-click printed %q to a console it freed", stderr.String())
	}

	app, _ = windowApp(&stderr, map[string]string{doubleClickVariable: "gui"}, closedByThePerson)
	if app.doubleClickOpensWindow() {
		t.Error("with FROSTROOT_DOUBLE_CLICK=gui a double-click still opens the window")
	}
	app.GOOS = "linux"
	app.Getenv = func(string) string { return "" }
	if app.doubleClickOpensWindow() {
		t.Error("off Windows a double-click opens the window")
	}
}

// TestADoubleClickedWindowThatCannotOpenSaysWhyInAWindow: with the
// console freed, what the command line would have printed is shown in a
// message window.
func TestADoubleClickedWindowThatCannotOpenSaysWhyInAWindow(t *testing.T) {
	var stderr bytes.Buffer
	clicked := &fakeConsole{count: 1}
	app, _ := windowApp(&stderr, nil, func() (bool, error) { return false, errors.New("creating the window: no desktop") })
	app.console = clicked
	if exitCode := app.Run(nil); exitCode != exitBuildFailed {
		t.Fatalf("a double-click that cannot open = %d", exitCode)
	}
	want := doubleClickTitle + ": frostroot window: creating the window: no desktop"
	if len(clicked.messages) != 1 || clicked.messages[0] != want {
		t.Errorf("the message window said %q, want %q", clicked.messages, want)
	}
}

func TestUsageNamesWindow(t *testing.T) {
	var stderr bytes.Buffer
	app := &App{Stdout: &bytes.Buffer{}, Stderr: &stderr, console: &fakeConsole{count: 2}}
	app.Run(nil)
	for _, want := range []string{"  window ", "double-clicked in Explorer runs\nwindow"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("the usage lacks %q", want)
		}
	}
}

// TestWindowFreesAConsoleMadeForItAlone: frostroot window started with a
// console of its own, as a shortcut or Start-Process starts it, frees that
// console as a double-click does, rather than leaving an empty console
// window beside it, and on the taskbar with Windows' generic icon. From a
// shell, which shares its console, the console is left alone.
func TestWindowFreesAConsoleMadeForItAlone(t *testing.T) {
	var stderr bytes.Buffer
	own := &fakeConsole{count: 1}
	app, asked := windowApp(&stderr, nil, closedByThePerson)
	app.console = own
	if exitCode := app.Run([]string{"window"}); exitCode != exitSuccess {
		t.Fatalf("frostroot window = %d", exitCode)
	}
	if len(*asked) != 1 || !own.freed || len(own.messages) != 0 || stderr.Len() != 0 {
		t.Errorf("with its own console: opened %d windows, freed %v, said %q, printed %q; want one window, the console freed, nothing said", len(*asked), own.freed, own.messages, stderr.String())
	}

	shell := &fakeConsole{count: 2}
	app, asked = windowApp(&stderr, nil, closedByThePerson)
	app.console = shell
	if exitCode := app.Run([]string{"window"}); exitCode != exitSuccess || len(*asked) != 1 || shell.freed {
		t.Errorf("from a shell: = %d, opened %d, freed %v; want the window, the console left alone", exitCode, len(*asked), shell.freed)
	}

	// Freed, a window that cannot open says why in a message window.
	own = &fakeConsole{count: 1}
	app, _ = windowApp(&stderr, nil, func() (bool, error) { return false, errors.New("creating the window: no desktop") })
	app.console = own
	if exitCode := app.Run([]string{"window"}); exitCode != exitBuildFailed || len(own.messages) != 1 {
		t.Errorf("with its own console, a window that cannot open = %d, said %q", exitCode, own.messages)
	}
}
