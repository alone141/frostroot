//go:build !windows

package cli

// defaultBrowserProgID names no browser off Windows, where findWindowBrowser
// does not ask it: the first browser found on PATH is used.
func defaultBrowserProgID() string { return "" }
