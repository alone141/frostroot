//go:build windows

package vm

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// Closing the job's last handle is what Windows does when frostroot ends,
// however it ends; QEMU must end with it.
func TestClosingTheJobEndsTheProcess(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable, "-netdev", "user,id=net0,hostfwd=tcp:127.0.0.1:47001-:22")
	command.Env = append(os.Environ(), helperEnvironment+"="+helperQEMU)
	release, err := startInOwnGroup(command)
	if err != nil {
		t.Fatalf("startInOwnGroup() error = %v", err)
	}
	if command.SysProcAttr.CreationFlags&syscall.CREATE_NEW_PROCESS_GROUP == 0 {
		t.Error("startInOwnGroup() did not start the process in a process group of its own")
	}
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	select {
	case err := <-exited:
		t.Fatalf("the helper ended before the job was closed: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	if err := release(); err != nil {
		t.Fatalf("release() error = %v", err)
	}
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		_ = command.Process.Kill() // the test failed; end the helper anyway
		t.Fatal("the helper is still running 10 s after its job was closed")
	}
}
