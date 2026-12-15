// Package remote is the SSH session between frostroot on Windows and the
// Linux guest it builds in: it connects to the guest's forwarded port on
// the host's loopback, runs one command at a time there with its streams
// carried as bytes, and returns the command's exit status.
//
// The guest is trusted by one thing only, the ed25519 host key the caller
// made for this boot and passed in before sshd started; there is no
// first-key-wins, no known_hosts file and nothing read from the user's
// ~/.ssh. The client proves itself with the one ed25519 key the caller
// made for it. The address is always 127.0.0.1: the API takes a port, not
// a host.
//
// No read or write on the connection waits longer than
// Config.IdleTimeout. A healthy connection over which nothing is said, as
// during a quiet offline build, is kept busy by a keepalive request every
// Config.KeepaliveInterval, whose reply is a read; a guest that stops
// answering is therefore noticed within the idle timeout, and every call
// waiting on it fails with ErrConnectionLost.
//
// The package also holds the pin of the guest image that guest boots, and
// fetches it: FetchGuest and InstallGuest put the image in place only once
// its bytes are the pinned ones. And it holds the launcher, which runs one
// build in a fresh guest: Launcher.Build takes its steps through a Backend
// and a GuestSession, QEMUBackend in QEMU and over SSH, a fake in a test,
// and places what comes back with export.Place.
//
// golang.org/x/crypto/ssh is imported here and nowhere else in frostroot.
package remote

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

// loopbackAddress is the only host Dial connects to.
const loopbackAddress = "127.0.0.1"

// The defaults Config's zero fields take.
const (
	defaultBootTimeout       = 10 * time.Minute
	defaultRetryInterval     = 2 * time.Second
	defaultAttemptTimeout    = 30 * time.Second
	defaultIdleTimeout       = 60 * time.Second
	defaultKeepaliveInterval = 15 * time.Second
	defaultInterruptGrace    = 5 * time.Minute
)

// keepaliveRequest is the global request OpenSSH's own client sends for
// ServerAliveInterval. sshd answers it with a failure, which is a reply
// all the same, and a reply is all a keepalive needs.
const keepaliveRequest = "keepalive@openssh.com"

// validUserName is a user name as Ubuntu's adduser accepts one by default.
var validUserName = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// BootError is a guest that did not start, with the end of what its
// serial console said, which the launcher keeps with a failed build's
// logs: the console goes with the boot's files, and it is the one account
// of where a guest that never answered stopped.
type BootError struct {
	Err     error
	Console []byte
}

func (e *BootError) Error() string { return e.Err.Error() }

func (e *BootError) Unwrap() error { return e.Err }

var (
	// ErrNoAnswer means the guest did not complete an SSH handshake within
	// the boot timeout: it did not boot, or sshd never started.
	ErrNoAnswer = errors.New("the guest did not answer within the boot timeout")
	// ErrHostKeyMismatch means something answered on the port with a host
	// key other than the pinned one. Dial never retries it.
	ErrHostKeyMismatch = errors.New("the guest answered with another host key than the one it was given")
	// ErrAuthentication means the guest, having shown the pinned host key,
	// refused the client's key. Dial never retries it.
	ErrAuthentication = errors.New("the guest refused the client key")
	// ErrConnectionLost means the connection ended, or the guest stopped
	// answering for longer than the idle timeout, before the command
	// reported an exit status.
	ErrConnectionLost = errors.New("the connection to the guest was lost")
	// ErrInterruptIgnored means the command was sent SIGINT and did not
	// exit within the interrupt grace, so the connection was closed.
	ErrInterruptIgnored = errors.New("the command did not exit after an interrupt")
)

// Config says where the guest is and how it is trusted. Port, User,
// ClientKey and HostKey are required; a zero duration takes its default.
type Config struct {
	// Port is the TCP port on 127.0.0.1 that QEMU forwards to the guest's
	// port 22.
	Port int
	// User is the user to log in as.
	User string
	// ClientKey is the private key the guest was given the public half of.
	ClientKey ed25519.PrivateKey
	// HostKey is the public half of the host key the guest was given. It
	// is the only key accepted.
	HostKey ed25519.PublicKey
	// BootTimeout bounds how long Dial keeps trying, from its call.
	// Default 10 minutes.
	BootTimeout time.Duration
	// RetryInterval is the pause between two attempts. Default 2 seconds.
	RetryInterval time.Duration
	// AttemptTimeout bounds one attempt, the TCP connection and the SSH
	// handshake together. Default 30 seconds.
	AttemptTimeout time.Duration
	// IdleTimeout bounds every read and every write on the connection.
	// Default 60 seconds. It must be longer than KeepaliveInterval.
	IdleTimeout time.Duration
	// KeepaliveInterval is how often a keepalive is sent. Default 15
	// seconds.
	KeepaliveInterval time.Duration
	// InterruptGrace is how long Run waits, once its context is done and
	// the command was sent SIGINT, for the command to exit before it
	// closes the connection. Default 5 minutes.
	InterruptGrace time.Duration
}

// withDefaults returns config with every zero duration set to its default,
// or an error naming what is wrong with it.
func (config Config) withDefaults() (Config, error) {
	defaults := []struct {
		field        *time.Duration
		defaultValue time.Duration
	}{
		{&config.BootTimeout, defaultBootTimeout},
		{&config.RetryInterval, defaultRetryInterval},
		{&config.AttemptTimeout, defaultAttemptTimeout},
		{&config.IdleTimeout, defaultIdleTimeout},
		{&config.KeepaliveInterval, defaultKeepaliveInterval},
		{&config.InterruptGrace, defaultInterruptGrace},
	}
	for _, duration := range defaults {
		if *duration.field < 0 {
			return Config{}, fmt.Errorf("negative duration %s", *duration.field)
		}
		if *duration.field == 0 {
			*duration.field = duration.defaultValue
		}
	}
	var problems []error
	if config.Port < 1 || config.Port > 65535 {
		problems = append(problems, fmt.Errorf("port %d out of range", config.Port))
	}
	if !validUserName.MatchString(config.User) {
		problems = append(problems, fmt.Errorf("invalid user name %q", config.User))
	}
	if len(config.ClientKey) != ed25519.PrivateKeySize {
		problems = append(problems, errors.New("client key is not an ed25519 private key"))
	}
	if len(config.HostKey) != ed25519.PublicKeySize {
		problems = append(problems, errors.New("host key is not an ed25519 public key"))
	}
	if config.KeepaliveInterval >= config.IdleTimeout {
		problems = append(problems, fmt.Errorf("keepalive interval %s is not shorter than the idle timeout %s",
			config.KeepaliveInterval, config.IdleTimeout))
	}
	if err := errors.Join(problems...); err != nil {
		return Config{}, err
	}
	return config, nil
}

// Client is a connection to the guest. Its methods may be called from
// several goroutines.
type Client struct {
	client         *ssh.Client
	interruptGrace time.Duration
	closeOnce      sync.Once
	closeErr       error
	// lost is closed when the connection has ended, for whatever reason.
	lost chan struct{}
}

// Dial connects to the guest, trying again after a pause while nothing
// answers on the port, until the boot timeout. Under emulation the guest
// takes most of a minute to start sshd, and until then QEMU's forwarded
// port refuses, or accepts and closes, or stays silent.
//
// It returns ErrNoAnswer, wrapping the last attempt's error, when the boot
// timeout passes; ErrHostKeyMismatch or ErrAuthentication at once, since
// waiting cannot change either; and the context's error when ctx is done.
func Dial(ctx context.Context, config Config) (*Client, error) {
	config, err := config.withDefaults()
	if err != nil {
		return nil, fmt.Errorf("connecting to the guest: %w", err)
	}
	signer, err := ssh.NewSignerFromKey(config.ClientKey)
	if err != nil {
		return nil, fmt.Errorf("connecting to the guest: %w", err)
	}
	pinnedKey, err := ssh.NewPublicKey(config.HostKey)
	if err != nil {
		return nil, fmt.Errorf("connecting to the guest: %w", err)
	}

	deadline := time.Now().Add(config.BootTimeout)
	var lastErr error
	for {
		attemptCtx, cancelAttempt := context.WithDeadline(ctx, deadline)
		client, err := dialOnce(attemptCtx, config, signer, pinnedKey)
		cancelAttempt()
		switch {
		case err == nil:
			return client, nil
		case ctx.Err() != nil:
			return nil, fmt.Errorf("connecting to the guest: %w", context.Cause(ctx))
		case errors.Is(err, ErrHostKeyMismatch), errors.Is(err, ErrAuthentication):
			return nil, err
		}
		lastErr = err
		if !time.Now().Add(config.RetryInterval).Before(deadline) {
			return nil, fmt.Errorf("%w (%s): %w", ErrNoAnswer, config.BootTimeout, lastErr)
		}
		pause := time.NewTimer(config.RetryInterval)
		select {
		case <-ctx.Done():
			pause.Stop()
			return nil, fmt.Errorf("connecting to the guest: %w", context.Cause(ctx))
		case <-pause.C:
		}
	}
}

// dialOnce makes one attempt: a TCP connection and an SSH handshake,
// bounded together by the attempt timeout and by ctx.
func dialOnce(ctx context.Context, config Config, signer ssh.Signer, pinnedKey ssh.PublicKey) (*Client, error) {
	address := net.JoinHostPort(loopbackAddress, strconv.Itoa(config.Port))
	attemptCtx, cancel := context.WithTimeout(ctx, config.AttemptTimeout)
	defer cancel()

	var dialer net.Dialer
	conn, err := dialer.DialContext(attemptCtx, "tcp", address)
	if err != nil {
		return nil, err
	}
	// The handshake reads through conn; closing conn is what ends a
	// handshake that ctx or the attempt timeout gives up on.
	stopClosing := context.AfterFunc(attemptCtx, func() { _ = conn.Close() }) // the attempt is abandoned: nothing to lose

	// The handshake calls back from a goroutine of its own.
	var hostKeyShown, hostKeyWrong atomic.Bool
	clientConfig := &ssh.ClientConfig{
		User: config.User,
		Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			hostKeyShown.Store(true)
			if key.Type() != ssh.KeyAlgoED25519 || !keysEqual(key, pinnedKey) {
				hostKeyWrong.Store(true)
				return ErrHostKeyMismatch
			}
			return nil
		},
		HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
	}
	idleConn := &deadlineConn{Conn: conn, idleTimeout: config.IdleTimeout}
	sshConn, channels, requests, err := ssh.NewClientConn(idleConn, address, clientConfig)
	if !stopClosing() {
		// ctx ended the attempt, perhaps as the handshake finished.
		if sshConn != nil {
			_ = sshConn.Close() // conn is already closed
		}
		if err == nil {
			err = context.Cause(attemptCtx)
		}
		return nil, err
	}
	if err != nil {
		_ = conn.Close() // the handshake failed: nothing was said yet
		switch {
		case hostKeyWrong.Load() && errors.Is(err, ErrHostKeyMismatch):
			return nil, err // the handshake's error already says it
		case hostKeyWrong.Load():
			return nil, fmt.Errorf("%w: %w", ErrHostKeyMismatch, err)
		case hostKeyShown.Load() && !isConnectionError(err):
			return nil, fmt.Errorf("%w: %w", ErrAuthentication, err)
		}
		return nil, err
	}

	client := &Client{
		client:         ssh.NewClient(sshConn, channels, requests),
		interruptGrace: config.InterruptGrace,
		lost:           make(chan struct{}),
	}
	go func() {
		_ = client.client.Wait() // why it ended does not matter: every call waiting on it fails
		close(client.lost)
	}()
	go client.keepAlive(config.KeepaliveInterval)
	return client, nil
}

// keysEqual reports whether two public keys are the same key.
func keysEqual(a, b ssh.PublicKey) bool {
	return string(a.Marshal()) == string(b.Marshal())
}

// isConnectionError reports whether err says the connection ended or
// failed, rather than that the server refused something.
func isConnectionError(err error) bool {
	var netErr net.Error
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) || errors.As(err, &netErr)
}

// keepAlive sends a keepalive request every interval until the connection
// ends. It does not judge the reply: the reply is a read, and a read that
// does not come within the idle timeout ends the connection.
func (c *Client) keepAlive(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-c.lost:
			return
		case <-ticker.C:
			if _, _, err := c.client.SendRequest(keepaliveRequest, true, nil); err != nil {
				return
			}
		}
	}
}

// Close ends the connection. Every Run still waiting returns
// ErrConnectionLost.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		err := c.client.Close()
		if err != nil && !errors.Is(err, net.ErrClosed) {
			c.closeErr = err
		}
	})
	return c.closeErr
}

// deadlineConn is a connection whose every read and write fails when it
// cannot complete within idleTimeout.
type deadlineConn struct {
	net.Conn
	idleTimeout time.Duration
}

func (c *deadlineConn) Read(buffer []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(c.idleTimeout)); err != nil {
		return 0, err
	}
	return c.Conn.Read(buffer)
}

func (c *deadlineConn) Write(buffer []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(c.idleTimeout)); err != nil {
		return 0, err
	}
	return c.Conn.Write(buffer)
}
