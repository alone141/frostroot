//go:build unix

package cli

import (
	"os/exec"
	"syscall"
	"testing"
)

// TestDetachedProgramIsInAGroupOfItsOwn: a program gui starts is not in
// frostroot's process group, which a Ctrl-C in the terminal reaches.
func TestDetachedProgramIsInAGroupOfItsOwn(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep on PATH to start")
	}
	command := exec.Command(sleep, "5")
	command.SysProcAttr = detachedAttributes()
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = command.Process.Kill() // the test is done with it
		_ = command.Wait()
	}()
	group, err := syscall.Getpgid(command.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if group != command.Process.Pid || group == syscall.Getpgrp() {
		t.Errorf("the program is in process group %d, frostroot in %d; want a group of its own, %d", group, syscall.Getpgrp(), command.Process.Pid)
	}
}
