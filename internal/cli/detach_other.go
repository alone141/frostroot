//go:build !unix

package cli

import "syscall"

// detachedAttributes sets nothing off Unix: on Windows a Ctrl-C goes to the
// processes attached to the console, and a browser, a program with windows
// of its own, attaches to none.
func detachedAttributes() *syscall.SysProcAttr { return nil }
