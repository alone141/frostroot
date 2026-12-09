package wingui

import (
	"errors"

	"frostroot/internal/gui"
)

// RunOptions are what Run opens the window with.
type RunOptions struct {
	// Commands is frostroot.
	Commands gui.Commands
	// Version is frostroot's version.
	Version string
	// DataDir is where the window keeps its size and position, and what one
	// window at a time is kept for.
	DataDir string
	// Done, when it is closed, closes the window as an interrupt closes a
	// command: a job that runs is stopped first, and waited for.
	Done <-chan struct{}
	// Demo, when not nil, is the gui.Commands the window runs against in
	// place of Commands, and Spec the screen it opens on.
	Demo *Demo
	Spec DemoSpec
	// Hidden never puts the window on the screen, and NoDelay runs what
	// Host.After delays at once: tests set both. Spawn is Options.Spawn,
	// and Ready is called on the window's thread once the first page was
	// asked for, with the window's handle.
	Hidden  bool
	NoDelay bool
	Spawn   func(run func())
	Ready   func(handle uintptr, controller *Controller)
}

// ErrNotWindows is Run's answer where there is no Win32.
var ErrNotWindows = errors.New("frostroot's own window is a Windows program; here, frostroot gui opens frostroot in a browser")
