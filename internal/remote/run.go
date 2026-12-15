package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Command is one command to run in the guest, with its streams. They are
// carried as bytes, without a terminal, so a binary stream crosses intact.
type Command struct {
	// Args is the program and its arguments. Each is quoted for the
	// guest's login shell, which must be a POSIX shell, so no argument is
	// parsed as anything but itself. An argument may not hold a NUL byte,
	// which no command line can carry.
	Args []string
	// Stdin is copied to the command's standard input, which is closed at
	// its end. Nil gives the command an empty standard input.
	Stdin io.Reader
	// Stdout and Stderr receive the command's standard output and error as
	// they come. Nil discards them.
	Stdout io.Writer
	Stderr io.Writer
	// Interrupt, when set, is a command Run runs in a session of its own
	// when ctx is done, besides sending SIGINT: one that interrupts this
	// command in the guest, and exits 0 only when it did. Run runs it
	// again while it fails, within the interrupt grace. sshd delivers no
	// signal to a session that logged in as root, since OpenSSH runs a
	// root login's session without privilege separation and session
	// signaling needs it, so a command run as root is interrupted only
	// this way. It is quoted as Args are.
	Interrupt []string
}

// SignalError is returned by Run when the command was ended by a signal
// rather than exiting.
type SignalError struct {
	// Signal is the signal's name as SSH carries it, without "SIG": "KILL".
	Signal string
}

func (e *SignalError) Error() string {
	return "the command in the guest was killed by signal " + e.Signal
}

// Run runs command in the guest, waits for it to exit and for its output
// to be written, and returns its exit status.
//
// When ctx is done first, Run sends the command SIGINT, which sshd delivers
// to the command's process group unless the session is root's, runs
// command.Interrupt when it is set until it succeeds, and keeps relaying
// its output while it exits. If it exits within the interrupt grace, Run
// returns its exit status, 130 for a frostroot that was interrupted, with
// a nil error; the caller knows it canceled ctx. If it does not, Run
// closes the whole connection and returns ErrInterruptIgnored.
//
// Run returns a *SignalError when the command was killed by a signal, and
// ErrConnectionLost when the connection ended before the command reported
// an exit status. Run does not wait for Stdin to be read to its end: a
// command that exits first ends Run, and a Read of Stdin under way then is
// the last.
func (c *Client) Run(ctx context.Context, command Command) (int, error) {
	line, err := commandLine(command.Args)
	if err != nil {
		return -1, err
	}
	session, err := c.client.NewSession()
	if err != nil {
		return -1, fmt.Errorf("%w: %w", ErrConnectionLost, err)
	}
	defer func() { _ = session.Close() }() // the exit status, if any, is already read

	session.Stdout = command.Stdout
	session.Stderr = command.Stderr
	var stdinPipe io.WriteCloser
	if command.Stdin != nil {
		stdinPipe, err = session.StdinPipe()
		if err != nil {
			return -1, fmt.Errorf("%w: %w", ErrConnectionLost, err)
		}
	}
	if err := session.Start(line); err != nil {
		return -1, fmt.Errorf("%w: %w", ErrConnectionLost, err)
	}
	if stdinPipe != nil {
		go func() {
			// A failed copy needs no report of its own: the command sees
			// its input end early, and its exit status says what that did.
			_, _ = io.Copy(stdinPipe, command.Stdin)
			_ = stdinPipe.Close()
		}()
	}

	done := make(chan error, 1)
	go func() { done <- session.Wait() }()
	select {
	case err := <-done:
		return exitResult(err)
	case <-ctx.Done():
	}

	// A refused or undelivered signal is not an error of its own: the
	// grace below ends a command that did not get it.
	_ = session.Signal(ssh.SIGINT)
	if len(command.Interrupt) > 0 {
		stopInterrupting := make(chan struct{})
		defer close(stopInterrupting)
		go c.interrupt(command.Interrupt, stopInterrupting)
	}
	grace := time.NewTimer(c.interruptGrace)
	defer grace.Stop()
	select {
	case err := <-done:
		return exitResult(err)
	case <-grace.C:
	}
	closeErr := c.Close()
	// An exit status that arrived as the grace ran out still wins. Any
	// other result is the ErrConnectionLost the close made, which says
	// less than the error below.
	if status, err := exitResult(<-done); err == nil {
		return status, nil
	}
	return -1, errors.Join(
		fmt.Errorf("%w within %s: %w", ErrInterruptIgnored, c.interruptGrace, context.Cause(ctx)),
		closeErr)
}

// interruptRetryInterval is the pause before an interrupt that failed is
// run again: one that runs before the command can take it, as before the
// guest's wrapper has written the command's process ID, fails.
const interruptRetryInterval = time.Second

// interrupt runs args in a session of its own until it exits 0, stop is
// closed, or the interrupt grace is over. What it did shows in the
// interrupted command's exit, or the grace ends that command, so its own
// result is not reported.
func (c *Client) interrupt(args []string, stop <-chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), c.interruptGrace)
	defer cancel()
	retry := time.NewTicker(interruptRetryInterval)
	defer retry.Stop()
	for ctx.Err() == nil {
		if status, err := c.Run(ctx, Command{Args: args}); err == nil && status == 0 {
			return
		}
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-retry.C:
		}
	}
}

// exitResult turns what Session.Wait returned into Run's results.
func exitResult(waitErr error) (int, error) {
	if waitErr == nil {
		return 0, nil
	}
	var exitErr *ssh.ExitError
	if errors.As(waitErr, &exitErr) {
		if exitErr.Signal() != "" {
			return -1, &SignalError{Signal: exitErr.Signal()}
		}
		return exitErr.ExitStatus(), nil
	}
	var missingErr *ssh.ExitMissingError
	if errors.As(waitErr, &missingErr) {
		return -1, fmt.Errorf("%w: %w", ErrConnectionLost, waitErr)
	}
	// The command exited without an exit status error, but its output
	// could not be written where the caller asked.
	return -1, fmt.Errorf("relaying the output of the command in the guest: %w", waitErr)
}

// commandLine joins args into the one string an SSH exec request carries,
// each argument single-quoted for the POSIX shell that sshd runs it with.
func commandLine(args []string) (string, error) {
	if len(args) == 0 {
		return "", errors.New("no command to run in the guest")
	}
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		if strings.ContainsRune(arg, 0) {
			return "", fmt.Errorf("argument %q holds a NUL byte", arg)
		}
		quoted = append(quoted, shellQuote(arg))
	}
	return strings.Join(quoted, " "), nil
}

// shellQuote single-quotes value for a POSIX shell: inside single quotes
// every byte is itself, and a single quote inside value ends the quoting,
// is written escaped, and starts it again.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
