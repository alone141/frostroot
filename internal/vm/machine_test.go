package vm

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeQEMULaunch returns a Launch that runs the test binary as helperQEMU,
// with a Spec of paths under a temporary directory, which it never opens,
// and ports from ports in turn.
func fakeQEMULaunch(t *testing.T, connect func(context.Context, int) error, ports ...int) Launch {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperEnvironment, helperQEMU)
	directory := t.TempDir()
	var mutex sync.Mutex
	return Launch{
		Program: executable,
		Spec: Spec{
			FirmwareCode:      filepath.Join(directory, "code.fd"),
			FirmwareVariables: filepath.Join(directory, "vars.fd"),
			Overlay:           filepath.Join(directory, "overlay.qcow2"),
			SerialLog:         filepath.Join(directory, "serial.log"),
			MemoryMiB:         2048,
			Processors:        4,
		},
		Connect: connect,
		PickPort: func() (int, error) {
			mutex.Lock()
			defer mutex.Unlock()
			if len(ports) == 0 {
				return 0, errors.New("no port left")
			}
			port := ports[0]
			ports = ports[1:]
			return port, nil
		},
	}
}

// connectRecorder is a Launch.Connect that answers at once on answerPort,
// waits for its context on any other port, and records the ports.
type connectRecorder struct {
	mutex      sync.Mutex
	answerPort int
	answerErr  error
	ports      []int
}

func (c *connectRecorder) connect(ctx context.Context, port int) error {
	c.mutex.Lock()
	c.ports = append(c.ports, port)
	c.mutex.Unlock()
	if port == c.answerPort {
		return c.answerErr
	}
	<-ctx.Done()
	return ctx.Err()
}

func (c *connectRecorder) recorded() []int {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return slices.Clone(c.ports)
}

// waitExited fails t unless machine's QEMU ends within a few seconds.
func waitExited(t *testing.T, machine *Machine) {
	t.Helper()
	select {
	case <-machine.Exited():
	case <-time.After(10 * time.Second):
		t.Fatal("QEMU is still running 10 s after it was ended")
	}
}

func TestStartChoosesAnotherPortWhenQEMUCannotListen(t *testing.T) {
	recorder := &connectRecorder{answerPort: 40003}
	t.Setenv(helperBusyPorts, "40001,40002")
	machine, err := Start(context.Background(), fakeQEMULaunch(t, recorder.connect, 40001, 40002, 40003))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() { _ = machine.Kill() }() // ends the helper if a check below fails first
	if machine.Port() != 40003 {
		t.Errorf("Port() = %d, want 40003, the first port QEMU could listen on", machine.Port())
	}
	// Connect is started with each QEMU; it may not have begun on a port
	// QEMU refused before QEMU ended.
	if ports := recorder.recorded(); len(ports) == 0 || ports[len(ports)-1] != 40003 {
		t.Errorf("Connect() was called on %v, want 40003 last", ports)
	}
	if err := machine.Kill(); err != nil {
		t.Errorf("Kill() error = %v", err)
	}
	waitExited(t, machine)
}

func TestStartGivesUpWhenNoPortWillDo(t *testing.T) {
	recorder := &connectRecorder{}
	ports := []int{41001, 41002, 41003, 41004, 41005, 41006}
	var busy []string
	for _, port := range ports {
		busy = append(busy, strconv.Itoa(port))
	}
	t.Setenv(helperBusyPorts, strings.Join(busy, ","))
	_, err := Start(context.Background(), fakeQEMULaunch(t, recorder.connect, ports...))
	if !errors.Is(err, ErrQEMUExited) || !strings.Contains(err.Error(), "5 free loopback ports") {
		t.Errorf("Start() error = %v, want ErrQEMUExited after five ports", err)
	}
}

func TestStartReportsWhyQEMUEnded(t *testing.T) {
	recorder := &connectRecorder{}
	t.Setenv(helperFailure, `qemu-system-x86_64: -drive file=C:\x\overlay.qcow2: Could not open backing file`)
	_, err := Start(context.Background(), fakeQEMULaunch(t, recorder.connect, 42001, 42002))
	if !errors.Is(err, ErrQEMUExited) || !strings.Contains(err.Error(), "Could not open backing file") {
		t.Errorf("Start() error = %v, want ErrQEMUExited with QEMU's last line", err)
	}
	if strings.Contains(err.Error(), "falling back to tcg") {
		t.Errorf("Start() error = %v, which quotes more than QEMU's last line", err)
	}
	if ports := recorder.recorded(); slices.Contains(ports, 42002) {
		t.Errorf("Connect() was called on %v: Start tried another port after a failure that was not the port's", ports)
	}
}

func TestStartEndsQEMUWhenTheGuestDoesNotAnswer(t *testing.T) {
	bootTimeout := errors.New("the guest did not answer within the boot timeout")
	recorder := &connectRecorder{answerPort: 43001, answerErr: bootTimeout}
	stopFile := filepath.Join(t.TempDir(), "stop")
	t.Setenv(helperStopFile, stopFile)
	started := time.Now()
	_, err := Start(context.Background(), fakeQEMULaunch(t, recorder.connect, 43001))
	if !errors.Is(err, bootTimeout) {
		t.Errorf("Start() error = %v, want Connect's", err)
	}
	// Start returns once QEMU has ended; a helper left running would wait
	// for the stop file for helperLifetime.
	if elapsed := time.Since(started); elapsed > helperLifetime/2 {
		t.Errorf("Start() took %v, as if it waited for QEMU to end by itself", elapsed)
	}
}

func TestStartEndsQEMUWhenTheContextIsDone(t *testing.T) {
	recorder := &connectRecorder{}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	_, err := Start(ctx, fakeQEMULaunch(t, recorder.connect, 44001))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Start() error = %v, want context.Canceled", err)
	}
}

func TestStopAsksTheGuestFirst(t *testing.T) {
	recorder := &connectRecorder{answerPort: 45001}
	stopFile := filepath.Join(t.TempDir(), "stop")
	t.Setenv(helperStopFile, stopFile)
	machine, err := Start(context.Background(), fakeQEMULaunch(t, recorder.connect, 45001))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() { _ = machine.Kill() }() // ends the helper if a check below fails first
	asked := 0
	powerOff := func(context.Context) error {
		asked++
		return os.WriteFile(stopFile, nil, 0o600)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := machine.Stop(ctx, powerOff); err != nil {
		t.Errorf("Stop() error = %v", err)
	}
	waitExited(t, machine)
	if asked != 1 {
		t.Errorf("Stop() asked the guest %d times, want once", asked)
	}
	if machine.waitErr != nil {
		t.Errorf("QEMU ended with %v, want it to end by itself, as a guest that powers off ends it", machine.waitErr)
	}
}

func TestStopEndsTheProcess(t *testing.T) {
	tests := []struct {
		name     string
		powerOff func(context.Context) error
		timeout  time.Duration
	}{
		{"when there is no session", nil, 30 * time.Second},
		{"when asking fails", func(context.Context) error { return net.ErrClosed }, 30 * time.Second},
		{"when the guest does not power off in time", func(context.Context) error { return nil }, 300 * time.Millisecond},
	}
	for i, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := &connectRecorder{answerPort: 46001 + i}
			machine, err := Start(context.Background(), fakeQEMULaunch(t, recorder.connect, 46001+i))
			if err != nil {
				t.Fatalf("Start() error = %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), test.timeout)
			defer cancel()
			started := time.Now()
			if err := machine.Stop(ctx, test.powerOff); err != nil {
				t.Errorf("Stop() error = %v", err)
			}
			waitExited(t, machine)
			if machine.waitErr == nil {
				t.Error("QEMU ended by itself, want it ended by Stop")
			}
			if elapsed := time.Since(started); elapsed > 20*time.Second {
				t.Errorf("Stop() took %v", elapsed)
			}
		})
	}
}

func TestFreeLoopbackPortIsFree(t *testing.T) {
	port, err := freeLoopbackPort()
	if err != nil {
		t.Fatalf("freeLoopbackPort() error = %v", err)
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("listening on the port freeLoopbackPort() returned: %v", err)
	}
	_ = listener.Close() // only opened to show the port was free
}
