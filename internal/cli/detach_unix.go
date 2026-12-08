//go:build unix

package cli

import "syscall"

// detachedAttributes puts a program gui starts in a process group of its
// own: a Ctrl-C in the terminal goes to the terminal's foreground group,
// which is frostroot's, and must not end a browser that frostroot happened
// to start, with every window it holds.
func detachedAttributes() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}
