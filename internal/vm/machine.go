package vm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
)

// ErrQEMUExited means QEMU ended before the guest answered: it refused its
// command line, could not open a file, or found no loopback port it could
// forward.
var ErrQEMUExited = errors.New("QEMU exited before the guest answered")

// forwardingRefused is what QEMU writes when it cannot listen on the
// forwarded loopback port, as QEMU 11.1.0 for Windows wrote it for a port
// another program held: "Could not set up host forwarding rule
// 'tcp:127.0.0.1:60558-:22'".
const forwardingRefused = "Could not set up host forwarding rule"

// portAttempts is how many free ports Start tries before it gives up. A
// port found free is taken by another program in the moment before QEMU
// listens on it only rarely; five in a row means something else is wrong.
const portAttempts = 5

// Launch is what Start needs to boot the guest once.
type Launch struct {
	// Program is qemu-system-x86_64.
	Program string
	// Spec is the boot; Start sets its Port.
	Spec Spec
	// Connect waits for the guest to answer on the loopback port and
	// returns nil once it has, or an error once it gives up. It must
	// return soon after its context is done: Start cancels it when QEMU
	// ends first.
	Connect func(ctx context.Context, port int) error
	// PickPort returns a loopback port no program listens on; nil means
	// asking the system for one.
	PickPort func() (int, error)
}

// Machine is a running QEMU. Its process is in a process group of its
// own, so that the console's Ctrl-C reaches frostroot and not QEMU, and on
// Windows in a job object that ends it when frostroot ends, however
// frostroot ends (spike 7).
type Machine struct {
	command *exec.Cmd
	port    int
	// output keeps the end of what QEMU writes; it is read only once
	// exited is closed.
	output *tail
	exited chan struct{}
	// waitErr is how QEMU ended; it is set before exited is closed.
	waitErr error
}

// Start starts QEMU with launch.Spec on a free loopback port and returns
// once launch.Connect says the guest answers. When QEMU says it could not
// listen on the port, Start starts it again on another, at most
// portAttempts times in all. When QEMU ends for another reason, Start
// returns an error wrapping ErrQEMUExited with the last line QEMU wrote;
// when Connect fails, or ctx is done, Start ends QEMU and returns
// Connect's error. In each case QEMU has ended when Start returns an
// error.
func Start(ctx context.Context, launch Launch) (*Machine, error) {
	pickPort := launch.PickPort
	if pickPort == nil {
		pickPort = freeLoopbackPort
	}
	for range portAttempts {
		port, err := pickPort()
		if err != nil {
			return nil, fmt.Errorf("choosing a loopback port for the guest: %w", err)
		}
		spec := launch.Spec
		spec.Port = port
		arguments, err := Arguments(spec)
		if err != nil {
			return nil, err
		}
		machine, err := startMachine(launch.Program, arguments, port)
		if err != nil {
			return nil, err
		}
		connectCtx, cancelConnect := context.WithCancel(ctx)
		connected := make(chan struct{})
		var connectErr error
		go func() {
			connectErr = launch.Connect(connectCtx, port)
			close(connected)
		}()
		select {
		case <-connected:
			cancelConnect()
			if connectErr == nil {
				return machine, nil
			}
			if killErr := machine.Kill(); killErr != nil {
				return nil, errors.Join(connectErr, killErr)
			}
			return nil, connectErr
		case <-machine.exited:
			cancelConnect()
			// QEMU's end says why the guest did not answer; Connect only
			// saw that it did not.
			<-connected
			output := strings.TrimSpace(machine.output.String())
			if strings.Contains(output, forwardingRefused) {
				continue
			}
			if output == "" {
				return nil, fmt.Errorf("%w: %w", ErrQEMUExited, machine.waitErr)
			}
			return nil, fmt.Errorf("%w: %w: %s", ErrQEMUExited, machine.waitErr, lastLine(output))
		}
	}
	return nil, fmt.Errorf("%w: it could not listen on any of %d free loopback ports in a row", ErrQEMUExited, portAttempts)
}

// startMachine starts program with arguments in a process group of its
// own, and on Windows in a kill-on-close job object, and watches it end.
func startMachine(program string, arguments []string, port int) (*Machine, error) {
	machine := &Machine{
		command: exec.Command(program, arguments...),
		port:    port,
		output:  newTail(outputTailBytes),
		exited:  make(chan struct{}),
	}
	// Nothing reads QEMU's standard input: the guest's console is the
	// serial log, and there is no monitor.
	machine.command.Stdout = machine.output
	machine.command.Stderr = machine.output
	release, err := startInOwnGroup(machine.command)
	if err != nil {
		return nil, fmt.Errorf("starting %s: %w", program, err)
	}
	go func() {
		machine.waitErr = machine.command.Wait()
		// QEMU has ended, so closing the job ends nothing.
		_ = release()
		close(machine.exited)
	}()
	return machine, nil
}

// Port returns the loopback port forwarded to the guest's SSH server.
func (m *Machine) Port() int { return m.port }

// Exited returns a channel that is closed once QEMU has ended.
func (m *Machine) Exited() <-chan struct{} { return m.exited }

// Stop ends the guest: first by powerOff, which asks the guest to power
// off through the session and returns once it has asked, and then, when
// powerOff fails or QEMU has not ended by the time ctx is done, by ending
// QEMU's process. A nil powerOff ends the process at once. Give ctx the
// time a guest needs to power off; a done ctx is the second Ctrl-C. The
// overlay is thrown away either way, so a failed ask is not an error.
func (m *Machine) Stop(ctx context.Context, powerOff func(context.Context) error) error {
	if powerOff != nil && powerOff(ctx) == nil {
		select {
		case <-m.exited:
			return nil
		case <-ctx.Done():
		}
	}
	return m.Kill()
}

// Kill ends QEMU's process at once and returns once it has ended.
func (m *Machine) Kill() error {
	if err := m.command.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		select {
		case <-m.exited:
		default:
			return fmt.Errorf("ending QEMU: %w", err)
		}
	}
	<-m.exited
	return nil
}

// freeLoopbackPort returns a TCP port on 127.0.0.1 that no program listens
// on, as the system chose it.
func freeLoopbackPort() (int, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	address, _ := listener.Addr().(*net.TCPAddr) // a "tcp4" listener's address is always a *net.TCPAddr
	if err := listener.Close(); err != nil {
		return 0, err
	}
	return address.Port, nil
}
