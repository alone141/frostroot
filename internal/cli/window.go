package cli

import (
	"time"

	"frostroot/internal/builder"
	"frostroot/internal/wingui"
)

const windowUsageText = `usage: frostroot window

Open frostroot in a window of Windows' own: a Windows program with
Windows' controls, no browser and no server. It runs what init, edit,
build, vendor, guest fetch and import run, in this process, one job at a
time, as frostroot gui does in its pages; only Windows has it. On Windows,
frostroot.exe double-clicked in Explorer opens it. Started with a console
of its own, as a shortcut or Start-Process starts it, it closes that
console as a double-click does, and says in a message window why it
stopped if it fails; from a shell it leaves the shell's console alone.

A new image starts from init's answers with build-essential, python3 and
git ticked, and the timezone of this machine as init reads it. A
certificate file chosen for an image is copied into its certs/ folder, as
PEM. After a download or a build fails on a certificate, the authority in
Windows' own ROOT store that signed what the host presented is offered
first, with its subject, issuer, validity and SHA-256, and used only when
chosen, as a chosen file is.

New images go in %LOCALAPPDATA%\frostroot\images\<name>, unless a new or
empty folder is chosen for one; a folder with a frostroot.toml anywhere
else can be opened too, and is never written over. Import registers the
distribution in %LOCALAPPDATA%\frostroot\wsl\<name>, or in a new or empty
folder chosen for it. The window's size and position are kept in
%LOCALAPPDATA%\frostroot\window.json.

One window at a time: a second frostroot window, or a second double-click,
shows the one that is open and exits 0. Closing the window while a job
runs asks whether the job goes on without it; if it does, the window is
hidden, and comes back when the job ends or frostroot is started again.
Ctrl-C in the console it was started from stops a job that runs, as
build's first Ctrl-C does, waits for it to clean up, and exits 130.

frostroot gui is the same in a browser's window, and is what Linux has.
FROSTROOT_DOUBLE_CLICK=gui makes a double-click open that instead.

`

// windowDemoVariable names the screen frostroot window opens on against a
// gui.Commands that builds nothing, for looking at a screen without a
// build: wingui.ParseDemo reads it.
const windowDemoVariable = "FROSTROOT_WINDOW_DEMO"

// windowDemoPace is how long the demo's jobs wait between two events.
const windowDemoPace = 120 * time.Millisecond

// doubleClickVariable chooses what a double-click on frostroot.exe opens:
// "gui" is frostroot gui's window of a browser; anything else, and
// nothing, is frostroot window.
const doubleClickVariable = "FROSTROOT_DOUBLE_CLICK"

func (a *App) runWindow(args []string) int {
	flags := a.newFlagSet("window", windowUsageText)
	if exitCode, stop := a.parseFlags(flags, args); stop {
		return exitCode
	}
	if a.GOOS != "windows" {
		a.stderrf("frostroot window: %v\n", wingui.ErrNotWindows)
		return exitUserError
	}
	options := wingui.RunOptions{
		Commands: newGuiCommands(a, a.showInFolder),
		Version:  builder.Version,
		DataDir:  guiDataDir(a.Getenv, a.GOOS),
	}
	if spec := a.Getenv(windowDemoVariable); spec != "" {
		parsed, err := wingui.ParseDemo(spec)
		if err != nil {
			a.stderrf("frostroot window: %s: %v\n", windowDemoVariable, err)
			return exitUserError
		}
		demo := wingui.NewDemo()
		demo.Pace = windowDemoPace
		options.Demo, options.Spec = demo, parsed
	}
	ctx, stopSignalHandling := a.notifyInterrupt()
	defer stopSignalHandling()
	options.Done = ctx.Done()
	open := a.openWindowHost
	if open == nil {
		open = wingui.Run
	}
	alreadyRunning, err := open(options)
	switch {
	case err != nil:
		a.stderrf("frostroot window: %v\n", err)
		return exitBuildFailed
	case alreadyRunning:
		a.stderrf("frostroot window: frostroot's window is open already; showing it\n")
	case ctx.Err() != nil:
		a.stderrf("frostroot window: interrupted\n")
		return exitInterrupted
	}
	return exitSuccess
}

// doubleClickOpensWindow reports whether a double-click opens frostroot's
// own window rather than gui's: on Windows, unless the environment asks
// for gui.
func (a *App) doubleClickOpensWindow() bool {
	return a.GOOS == "windows" && a.Getenv(doubleClickVariable) != "gui"
}
