//go:build !windows

package cli

import "errors"

// noConsole is console where a double-click never starts frostroot: it
// counts no process, so no arguments prints the usage as it always has.
type noConsole struct{}

// ProcessCount implements console.
func (noConsole) ProcessCount() int { return 0 }

// Free implements console.
func (noConsole) Free() error { return errors.New("only Windows frees a console") }

// ShowMessage implements console.
func (noConsole) ShowMessage(string, string) error {
	return errors.New("only Windows shows a message window")
}

// systemConsole returns this process's console.
func systemConsole() console { return noConsole{} }
