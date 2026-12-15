package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// hostileArguments are arguments a shell would read as something other
// than themselves, were they not quoted.
var hostileArguments = []string{
	"two words",
	"it's",
	`"double"`,
	"$HOME",
	"$(touch pwned)",
	"`touch pwned`",
	"line one\nline two",
	"-n",
	"--",
	"*",
	"",
	`back\slash`,
	"'; touch pwned; '",
	"a;b|c&d>e<f",
	"tab\there",
	"~root",
	"C:\\Users\\name with space\\frostroot",
	"/var/tmp/x y",
	"ünïcödé",
}

// waitForCommand returns the next command line guest received. Tests call
// it from goroutines of their own too, so it reports with t.Error.
func waitForCommand(t *testing.T, guest *testGuest) string {
	t.Helper()
	select {
	case command := <-guest.commands:
		return command
	case <-time.After(10 * time.Second):
		t.Error("the guest received no command")
		return ""
	}
}

func TestRunReturnsTheExitStatus(t *testing.T) {
	for _, status := range []uint32{0, 1, 2, 130} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			_, config := startGuest(t, newTestKeys(t), guestOptions{
				run: func(session *testSession) { session.exit(status) },
			})
			client := dialForTest(t, config)
			got, err := client.Run(t.Context(), Command{Args: []string{"frostroot", "build"}})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got != int(status) {
				t.Errorf("Run = %d, want %d", got, status)
			}
		})
	}
}

func TestRunReportsASignal(t *testing.T) {
	_, config := startGuest(t, newTestKeys(t), guestOptions{
		run: func(session *testSession) {
			payload := ssh.Marshal(struct {
				Signal     string
				CoreDumped bool
				Error      string
				Lang       string
			}{Signal: "KILL"})
			_, _ = session.channel.SendRequest("exit-signal", false, payload) // a failure shows in the test's result
			_ = session.channel.Close()                                       // a failure shows in the test's result
		},
	})
	client := dialForTest(t, config)
	_, err := client.Run(t.Context(), Command{Args: []string{"frostroot"}})
	var signalErr *SignalError
	if !errors.As(err, &signalErr) {
		t.Fatalf("Run = %v, want a *SignalError", err)
	}
	if signalErr.Signal != "KILL" {
		t.Errorf("Signal = %q, want KILL", signalErr.Signal)
	}
	if errors.Is(err, ErrConnectionLost) {
		t.Errorf("Run = %v, want a signal, not a lost connection", err)
	}
}

func TestRunReportsASessionClosedWithoutAnExitStatus(t *testing.T) {
	_, config := startGuest(t, newTestKeys(t), guestOptions{
		run: func(session *testSession) { _ = session.channel.Close() }, // a failure shows in the test's result
	})
	client := dialForTest(t, config)
	_, err := client.Run(t.Context(), Command{Args: []string{"frostroot"}})
	if !errors.Is(err, ErrConnectionLost) {
		t.Errorf("Run = %v, want ErrConnectionLost", err)
	}
}

func TestRunReportsAClosedClient(t *testing.T) {
	guest, config := startGuest(t, newTestKeys(t), guestOptions{
		run: func(session *testSession) { <-session.ended },
	})
	client := dialForTest(t, config)
	go func() {
		waitForCommand(t, guest)
		_ = client.Close() // a failure shows in Run's result
	}()
	_, err := client.Run(t.Context(), Command{Args: []string{"frostroot"}})
	if !errors.Is(err, ErrConnectionLost) {
		t.Errorf("Run = %v, want ErrConnectionLost", err)
	}

	_, err = client.Run(t.Context(), Command{Args: []string{"frostroot"}})
	if !errors.Is(err, ErrConnectionLost) {
		t.Errorf("Run after Close = %v, want ErrConnectionLost", err)
	}
}

func TestRunCarriesEachArgumentQuoted(t *testing.T) {
	guest, config := startGuest(t, newTestKeys(t), guestOptions{})
	client := dialForTest(t, config)
	args := append([]string{"frostroot", "guest", "receive"}, hostileArguments...)
	if _, err := client.Run(t.Context(), Command{Args: args}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want, err := commandLine(args)
	if err != nil {
		t.Fatal(err)
	}
	if got := waitForCommand(t, guest); got != want {
		t.Errorf("the guest received %q, want %q", got, want)
	}
}

func TestCommandLine(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"frostroot", "build", "--plain"}, `'frostroot' 'build' '--plain'`},
		{[]string{"echo", "it's"}, `'echo' 'it'\''s'`},
		{[]string{"echo", ""}, `'echo' ''`},
		{[]string{"echo", "$(id)"}, `'echo' '$(id)'`},
		{[]string{"echo", "a\nb"}, "'echo' 'a\nb'"},
		{[]string{"-x"}, `'-x'`},
	}
	for _, test := range tests {
		got, err := commandLine(test.args)
		if err != nil {
			t.Errorf("commandLine(%q): %v", test.args, err)
			continue
		}
		if got != test.want {
			t.Errorf("commandLine(%q) = %q, want %q", test.args, got, test.want)
		}
	}
}

func TestCommandLineRefusesWhatNoCommandLineCarries(t *testing.T) {
	for _, args := range [][]string{nil, {}, {"echo", "a\x00b"}} {
		if got, err := commandLine(args); err == nil {
			t.Errorf("commandLine(%q) = %q, want an error", args, got)
		}
	}
}

// TestCommandLineSurvivesAShell runs the quoted line through a real sh,
// as the guest's sshd does, and checks that each argument arrives as it
// was and nothing in one of them runs.
func TestCommandLineSurvivesAShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX sh, as the guest has; Windows has none of its own")
	}
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	line, err := commandLine(append([]string{"printf", "[%s]"}, hostileArguments...))
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	command := exec.Command(shell, "-c", line)
	command.Dir = directory
	got, err := command.Output()
	if err != nil {
		t.Fatalf("sh -c %q: %v", line, err)
	}
	var want strings.Builder
	for _, arg := range hostileArguments {
		want.WriteString("[" + arg + "]")
	}
	if string(got) != want.String() {
		t.Errorf("sh printed %q, want %q", got, want.String())
	}
	if _, err := os.Stat(filepath.Join(directory, "pwned")); err == nil {
		t.Error("an argument ran as a command: pwned exists")
	}
}

func TestRunCarriesBinaryStreams(t *testing.T) {
	_, config := startGuest(t, newTestKeys(t), guestOptions{
		run: func(session *testSession) {
			// Echo standard input to standard output, as cat would.
			if _, err := io.Copy(session.channel, session.channel); err != nil {
				return
			}
			_, _ = session.channel.Stderr().Write([]byte("done\n")) // a failure shows in the test's result
			session.exit(0)
		},
	})
	client := dialForTest(t, config)
	input := make([]byte, 1<<20)
	if _, err := rand.Read(input); err != nil {
		t.Fatal(err)
	}
	for value := range 256 {
		input = append(input, byte(value))
	}
	var stdout, stderr bytes.Buffer
	status, err := client.Run(t.Context(), Command{
		Args:   []string{"cat"},
		Stdin:  bytes.NewReader(input),
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err != nil || status != 0 {
		t.Fatalf("Run = %d, %v, want 0, nil", status, err)
	}
	if !bytes.Equal(stdout.Bytes(), input) {
		t.Errorf("standard output is %d bytes, not the %d sent", stdout.Len(), len(input))
	}
	if got := stderr.String(); got != "done\n" {
		t.Errorf("standard error = %q, want %q", got, "done\n")
	}
}

func TestRunInterruptsWhenTheContextIsCanceled(t *testing.T) {
	guest, config := startGuest(t, newTestKeys(t), guestOptions{
		run: func(session *testSession) {
			select {
			case signal := <-session.signals:
				_, _ = fmt.Fprintf(session.channel, "got %s\n", signal) // a failure shows in the test's result
				session.exit(130)
			case <-session.ended:
			}
		},
	})
	client := dialForTest(t, config)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		waitForCommand(t, guest)
		cancel()
	}()
	var stdout bytes.Buffer
	status, err := client.Run(ctx, Command{Args: []string{"frostroot", "build"}, Stdout: &stdout})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if status != 130 {
		t.Errorf("Run = %d, want 130", status)
	}
	if got := stdout.String(); got != "got INT\n" {
		t.Errorf("standard output = %q, want %q: the command was not sent SIGINT", got, "got INT\n")
	}
}

// TestRunRetriesAnInterruptThatFailed: an interrupt that runs before the
// command can take it, as before the guest's wrapper has written its
// process ID, fails, and is run again until it reaches the command, within
// the grace; once it succeeded it is not run again.
func TestRunRetriesAnInterruptThatFailed(t *testing.T) {
	interrupted := make(chan struct{})
	var attempts atomic.Int32
	guest, config := startGuest(t, newTestKeys(t), guestOptions{
		run: func(session *testSession) {
			if session.command == "'interrupt'" {
				if attempts.Add(1) == 1 {
					session.exit(1)
					return
				}
				close(interrupted)
				session.exit(0)
				return
			}
			// Signals do nothing, as for a root session: only the
			// interrupt ends the command.
			select {
			case <-interrupted:
				session.exit(130)
			case <-session.ended:
			}
		},
	})
	config.InterruptGrace = 20 * time.Second
	client := dialForTest(t, config)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		waitForCommand(t, guest)
		cancel()
	}()
	status, err := client.Run(ctx, Command{Args: []string{"frostroot", "build"}, Interrupt: []string{"interrupt"}})
	if err != nil || status != 130 {
		t.Fatalf("Run = %d, %v; want 130, from the interrupt's second attempt", status, err)
	}
	time.Sleep(2 * interruptRetryInterval)
	if got := attempts.Load(); got != 2 {
		t.Errorf("the interrupt ran %d times, want 2", got)
	}
}

func TestRunClosesWhenAnInterruptIsIgnored(t *testing.T) {
	signals := make(chan string, 1)
	guest, config := startGuest(t, newTestKeys(t), guestOptions{
		run: func(session *testSession) {
			select {
			case signal := <-session.signals:
				signals <- signal
			case <-session.ended:
				return
			}
			<-session.ended
		},
	})
	config.InterruptGrace = 300 * time.Millisecond
	client := dialForTest(t, config)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		waitForCommand(t, guest)
		cancel()
	}()

	_, err := client.Run(ctx, Command{Args: []string{"frostroot", "build"}})
	if !errors.Is(err, ErrInterruptIgnored) {
		t.Errorf("Run = %v, want ErrInterruptIgnored", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Run = %v, want it to wrap context.Canceled", err)
	}
	select {
	case signal := <-signals:
		if signal != "INT" {
			t.Errorf("the guest was sent %q, want INT", signal)
		}
	default:
		t.Error("the guest was sent no signal")
	}
	select {
	case <-guest.ended:
	case <-time.After(10 * time.Second):
		t.Error("the connection is still open after the interrupt was ignored")
	}
}

func TestRunKeepsAQuietSessionAlive(t *testing.T) {
	_, config := startGuest(t, newTestKeys(t), guestOptions{
		run: func(session *testSession) {
			// Say nothing for several idle timeouts, as an offline build can.
			select {
			case <-time.After(2 * time.Second):
				session.exit(0)
			case <-session.ended:
			}
		},
	})
	config.IdleTimeout = 500 * time.Millisecond
	config.KeepaliveInterval = 100 * time.Millisecond
	client := dialForTest(t, config)
	status, err := client.Run(t.Context(), Command{Args: []string{"frostroot", "build"}})
	if err != nil || status != 0 {
		t.Errorf("Run = %d, %v, want 0, nil: a quiet healthy session was ended", status, err)
	}
}

func TestRunNoticesAGuestThatStopsAnswering(t *testing.T) {
	guest, config := startGuest(t, newTestKeys(t), guestOptions{
		run: func(session *testSession) { <-session.ended },
	})
	proxy := startFreezingProxy(t, config.Port)
	config.Port = proxy.port
	config.IdleTimeout = 500 * time.Millisecond
	config.KeepaliveInterval = 100 * time.Millisecond
	client := dialForTest(t, config)
	go func() {
		waitForCommand(t, guest)
		proxy.freeze()
	}()

	start := time.Now()
	_, err := client.Run(t.Context(), Command{Args: []string{"frostroot", "build"}})
	elapsed := time.Since(start)
	if !errors.Is(err, ErrConnectionLost) {
		t.Errorf("Run = %v, want ErrConnectionLost", err)
	}
	if elapsed > 10*time.Second {
		t.Errorf("Run noticed the silent guest after %s, want about the idle timeout of %s", elapsed, config.IdleTimeout)
	}
}

// freezingProxy forwards a loopback port to another until it is frozen,
// then holds both connections open and passes nothing more: a guest that
// stopped answering, with its TCP connection still up.
type freezingProxy struct {
	port     int
	listener net.Listener
	frozen   atomic.Bool
	release  chan struct{}

	mu    sync.Mutex
	conns []net.Conn
	wg    sync.WaitGroup
}

func startFreezingProxy(t *testing.T, targetPort int) *freezingProxy {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxy := &freezingProxy{
		port:     loopbackPort(t, listener),
		listener: listener,
		release:  make(chan struct{}),
	}
	t.Cleanup(proxy.stop)
	proxy.wg.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			target, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(targetPort)))
			if err != nil {
				_ = conn.Close() // the client sees the failure
				continue
			}
			proxy.mu.Lock()
			proxy.conns = append(proxy.conns, conn, target)
			proxy.mu.Unlock()
			proxy.wg.Go(func() { proxy.forward(target, conn) })
			proxy.wg.Go(func() { proxy.forward(conn, target) })
		}
	})
	return proxy
}

func (p *freezingProxy) freeze() {
	p.frozen.Store(true)
}

func (p *freezingProxy) forward(destination, source net.Conn) {
	buffer := make([]byte, 32<<10)
	for {
		count, err := source.Read(buffer)
		if count > 0 {
			if p.frozen.Load() {
				<-p.release
				return
			}
			if _, err := destination.Write(buffer[:count]); err != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (p *freezingProxy) stop() {
	close(p.release)
	_ = p.listener.Close() // the test is over
	p.mu.Lock()
	for _, conn := range p.conns {
		_ = conn.Close() // the test is over
	}
	p.mu.Unlock()
	p.wg.Wait()
}
