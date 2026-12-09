package cli

import (
	"strings"
	"sync"
)

// console is what frostroot asks of the console it was started with, to
// tell a double-click in Explorer from a command typed in a shell.
type console interface {
	// ProcessCount returns how many processes are attached to this
	// process's console: 1 when Windows made the console for this process
	// alone, as it does for a program Explorer starts; 0 with no console.
	ProcessCount() int
	// Free detaches this process from its console, which then closes.
	Free() error
	// ShowMessage shows text in a window of its own, for when there is no
	// console to print to.
	ShowMessage(title, text string) error
}

// doubleClicked reports whether frostroot was started by a double-click:
// with no arguments, on a console no other process shares, which Windows
// made for it. From cmd, PowerShell or Git Bash the shell shares the
// console, and no arguments prints the usage as it always has.
func doubleClicked(args []string, consoleProcesses int) bool {
	return len(args) == 0 && consoleProcesses == 1
}

// doubleClickTitle is the title of the window that says why the GUI did
// not start after a double-click.
const doubleClickTitle = "frostroot"

// maxKeptOutput is how much of what gui prints after a double-click is
// kept for the window that says why it stopped: its last lines.
const maxKeptOutput = 8 << 10

// tailBuffer keeps the last maxKeptOutput bytes written to it: what gui
// prints while it serves, which nobody sees once the console is freed, and
// whose end says why it stopped.
type tailBuffer struct {
	mutex sync.Mutex
	kept  []byte
}

// Write implements io.Writer.
func (b *tailBuffer) Write(data []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	b.kept = append(b.kept, data...)
	if len(b.kept) > maxKeptOutput {
		b.kept = append([]byte(nil), b.kept[len(b.kept)-maxKeptOutput:]...)
	}
	return len(data), nil
}

// String returns what is kept.
func (b *tailBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return string(b.kept)
}

// runDoubleClicked runs gui, with guiArgs, as a double-click starts it: the
// console Explorer made is freed, so that no black window stays, and what
// gui prints is kept instead; when gui ends with a failure, what it printed
// is shown in a window, since nothing printed can be seen any more.
func (a *App) runDoubleClicked(con console, guiArgs []string) int {
	return a.runDoubleClickedCommand(con, a.runGui, "gui", guiArgs)
}

// runDoubleClickedCommand runs the command a double-click opens, gui or
// window, as runDoubleClicked says.
func (a *App) runDoubleClickedCommand(con console, run func(args []string) int, command string, args []string) int {
	output := &tailBuffer{}
	a.Stdout, a.Stderr = output, output
	_ = con.Free() // a console that cannot be freed is a window left open, and the command runs all the same
	exitCode := run(args)
	if exitCode != exitSuccess {
		_ = con.ShowMessage(doubleClickTitle, doubleClickMessage(command, output.String())) // a window that cannot be shown leaves nowhere to say it
	}
	return exitCode
}

// doubleClickMessage is what the window says: what the command printed, as
// it printed it.
func doubleClickMessage(command, printed string) string {
	printed = strings.TrimSpace(printed)
	if printed == "" {
		return "frostroot " + command + " stopped without saying why."
	}
	return printed
}
