package cli

import (
	"bytes"
	"net"
	"strconv"
	"strings"
	"testing"
)

// TestDoubleClicked: only no arguments on a console no other process
// shares is a double-click; a shell shares its console, and a process
// without one counts none.
func TestDoubleClicked(t *testing.T) {
	for _, test := range []struct {
		args  []string
		count int
		want  bool
	}{
		{nil, 1, true},
		{[]string{}, 1, true},
		{nil, 0, false},
		{nil, 2, false},
		{nil, 3, false},
		{[]string{"gui"}, 1, false},
		{[]string{"build"}, 1, false},
		{[]string{"--help"}, 2, false},
	} {
		if got := doubleClicked(test.args, test.count); got != test.want {
			t.Errorf("doubleClicked(%q, %d) = %v, want %v", test.args, test.count, got, test.want)
		}
	}
}

// fakeConsole is console with a count of processes, recording what it was
// asked to do.
type fakeConsole struct {
	count    int
	freed    bool
	freeErr  error
	messages []string
}

func (f *fakeConsole) ProcessCount() int { return f.count }

func (f *fakeConsole) Free() error {
	f.freed = true
	return f.freeErr
}

func (f *fakeConsole) ShowMessage(title, text string) error {
	f.messages = append(f.messages, title+": "+text)
	return nil
}

// TestNoArgumentsInAShellPrintsTheUsage: from a shell, frostroot with no
// arguments prints the usage and exits 1, as it always has, and the
// console is left alone.
func TestNoArgumentsInAShellPrintsTheUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	shell := &fakeConsole{count: 2}
	app := &App{Stdout: &stdout, Stderr: &stderr, console: shell}
	if exitCode := app.Run(nil); exitCode != exitUserError || !strings.Contains(stderr.String(), "usage: frostroot <command>") {
		t.Errorf("Run() = %d, stderr %q; want the usage, exit 1", exitCode, stderr.String())
	}
	if shell.freed || len(shell.messages) > 0 {
		t.Errorf("the console was freed %v, told %q; want it left alone", shell.freed, shell.messages)
	}
}

// TestADoubleClickThatCannotServeSaysWhyInAWindow: a double-click frees
// the console and starts the GUI; when the GUI cannot start, what the
// command line would have printed is shown in a window instead.
func TestADoubleClickThatCannotServeSaysWhyInAWindow(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }() // a listener the test holds
	address, isTCP := taken.Addr().(*net.TCPAddr)
	if !isTCP {
		t.Fatalf("the listener is at %v, not a TCP address", taken.Addr())
	}
	port := address.Port
	// What the command line prints for the same failure, typed in a shell.
	var typedOut, typedErr bytes.Buffer
	typed, _ := newGuiRunApp(t, &typedOut, &typedErr)
	if exitCode := typed.Run([]string{"gui", "--port", strconv.Itoa(port), "--no-browser"}); exitCode == exitSuccess {
		t.Fatal("gui served on a port that is taken")
	}
	want := strings.TrimSpace(typedErr.String())
	clicked := &fakeConsole{count: 1}
	var stdout, stderr bytes.Buffer
	app, _ := newGuiRunApp(t, &stdout, &stderr)
	app.console = clicked
	exitCode := app.runDoubleClicked(clicked, []string{"--port", strconv.Itoa(port), "--no-browser"})
	if exitCode == exitSuccess || !clicked.freed {
		t.Errorf("a double-click on a taken port = %d, freed %v; want a failure, the console freed", exitCode, clicked.freed)
	}
	if len(clicked.messages) != 1 || clicked.messages[0] != doubleClickTitle+": "+want || want == "" {
		t.Errorf("the window said %q, want %q", clicked.messages, want)
	}
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Errorf("a double-click printed %q %q to a console it freed", stdout.String(), stderr.String())
	}
}
