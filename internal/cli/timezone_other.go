//go:build !windows

package cli

// windowsTimezoneName names no zone off Windows; App.host only asks it
// on Windows, so /etc/timezone decides elsewhere.
func windowsTimezoneName() (string, error) { return "", nil }
