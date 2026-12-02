//go:build unix

package vm

import (
	"os/exec"
	"syscall"
)

// startInOwnGroup starts command in a process group of its own, so that a
// terminal's Ctrl-C, which goes to the foreground group, reaches frostroot
// and not QEMU. There is nothing to release afterwards.
func startInOwnGroup(command *exec.Cmd) (release func() error, err error) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := command.Start(); err != nil {
		return nil, err
	}
	return func() error { return nil }, nil
}
