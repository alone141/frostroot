//go:build !windows

package wingui

// Run opens the window, on Windows. Anywhere else it returns
// ErrNotWindows.
func Run(RunOptions) (alreadyRunning bool, err error) {
	return false, ErrNotWindows
}
