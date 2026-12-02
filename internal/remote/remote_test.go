package remote

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// testGuest is an SSH server on a loopback port, the library's own, that
// stands in for the guest's sshd.
type testGuest struct {
	listener     net.Listener
	serverConfig *ssh.ServerConfig
	options      guestOptions
	// accepted counts the TCP connections the listener took.
	accepted atomic.Int32
	// commands receives each command line an exec request carried.
	commands chan string
	// ended receives once for each SSH connection that ended.
	ended chan struct{}

	mu    sync.Mutex
	conns []net.Conn
	wg    sync.WaitGroup
}

// guestOptions says how a testGuest behaves. The zero value is a guest
// with an ed25519 host key that accepts the client's key and runs nothing.
type guestOptions struct {
	// hostSigner is the guest's host key; nil makes an ed25519 one.
	hostSigner ssh.Signer
	// refuseClientKey makes the guest refuse every client key.
	refuseClientKey bool
	// closeFirst is how many connections the guest closes at once before
	// it answers one, as QEMU's forward does before sshd listens.
	closeFirst int32
	// run is what an exec request does; nil exits 0 at once.
	run func(session *testSession)
}

// testSession is one exec request the guest received.
type testSession struct {
	command string
	channel ssh.Channel
	// signals receives the name of each signal the client sends.
	signals <-chan string
	// ended is closed when the session's requests end: the client closed
	// it, or the connection went.
	ended <-chan struct{}
}

// exit reports status as the command's exit status and closes the session.
func (s *testSession) exit(status uint32) {
	// The client may be gone, which the test's result shows.
	_, _ = s.channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
	_ = s.channel.Close()
}

// testKeys are the keys of one boot: the client's, and the guest's host key.
type testKeys struct {
	client     ed25519.PrivateKey
	host       ed25519.PrivateKey
	hostPublic ed25519.PublicKey
}

func newTestKeys(t *testing.T) testKeys {
	t.Helper()
	_, client, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostPublic, host, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return testKeys{client: client, host: host, hostPublic: hostPublic}
}

// loopbackPort returns the port listener listens on.
func loopbackPort(t *testing.T, listener net.Listener) int {
	t.Helper()
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address %v is not TCP", listener.Addr())
	}
	return address.Port
}

// testConfig is a Config for a guest on port, with timeouts short enough
// for a test and long enough for a slow machine.
func testConfig(port int, keys testKeys) Config {
	return Config{
		Port:              port,
		User:              "root",
		ClientKey:         keys.client,
		HostKey:           keys.hostPublic,
		BootTimeout:       10 * time.Second,
		RetryInterval:     20 * time.Millisecond,
		AttemptTimeout:    2 * time.Second,
		IdleTimeout:       5 * time.Second,
		KeepaliveInterval: time.Second,
		InterruptGrace:    5 * time.Second,
	}
}

// startGuest starts a testGuest with keys and returns it with a Config
// that pins its host key.
func startGuest(t *testing.T, keys testKeys, options guestOptions) (*testGuest, Config) {
	t.Helper()
	if options.hostSigner == nil {
		signer, err := ssh.NewSignerFromKey(keys.host)
		if err != nil {
			t.Fatal(err)
		}
		options.hostSigner = signer
	}
	clientPublic, err := ssh.NewPublicKey(keys.client.Public())
	if err != nil {
		t.Fatal(err)
	}
	serverConfig := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if options.refuseClientKey || !keysEqual(key, clientPublic) {
				return nil, errors.New("key refused")
			}
			return &ssh.Permissions{}, nil
		},
	}
	serverConfig.AddHostKey(options.hostSigner)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	guest := &testGuest{
		listener:     listener,
		serverConfig: serverConfig,
		options:      options,
		commands:     make(chan string, 16),
		ended:        make(chan struct{}, 16),
	}
	t.Cleanup(guest.stop)
	guest.wg.Go(guest.accept)
	return guest, testConfig(loopbackPort(t, listener), keys)
}

func (g *testGuest) accept() {
	for {
		conn, err := g.listener.Accept()
		if err != nil {
			return
		}
		g.mu.Lock()
		g.conns = append(g.conns, conn)
		g.mu.Unlock()
		if g.accepted.Add(1) <= g.options.closeFirst {
			_ = conn.Close() // closing at once is the point
			continue
		}
		g.wg.Go(func() { g.serve(conn) })
	}
}

func (g *testGuest) serve(conn net.Conn) {
	defer func() {
		select {
		case g.ended <- struct{}{}:
		default:
		}
	}()
	_, channels, requests, err := ssh.NewServerConn(conn, g.serverConfig)
	if err != nil {
		_ = conn.Close() // the handshake failed, as some tests want
		return
	}
	g.wg.Go(func() { ssh.DiscardRequests(requests) })
	for newChannel := range channels {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "sessions only") // the client may be gone
			continue
		}
		channel, channelRequests, err := newChannel.Accept()
		if err != nil {
			continue
		}
		g.wg.Go(func() { g.serveSession(channel, channelRequests) })
	}
}

func (g *testGuest) serveSession(channel ssh.Channel, requests <-chan *ssh.Request) {
	signals := make(chan string, 8)
	ended := make(chan struct{})
	defer close(ended)
	for request := range requests {
		switch request.Type {
		case "exec":
			var payload struct{ Command string }
			if err := ssh.Unmarshal(request.Payload, &payload); err != nil {
				_ = request.Reply(false, nil) // the client may be gone
				continue
			}
			_ = request.Reply(true, nil) // the client may be gone
			select {
			case g.commands <- payload.Command:
			default:
			}
			session := &testSession{command: payload.Command, channel: channel, signals: signals, ended: ended}
			g.wg.Go(func() {
				if g.options.run == nil {
					session.exit(0)
					return
				}
				g.options.run(session)
			})
		case "signal":
			var payload struct{ Signal string }
			if err := ssh.Unmarshal(request.Payload, &payload); err == nil {
				select {
				case signals <- payload.Signal:
				default:
				}
			}
		default:
			if request.WantReply {
				_ = request.Reply(false, nil) // the client may be gone
			}
		}
	}
}

func (g *testGuest) stop() {
	_ = g.listener.Close() // the test is over
	g.mu.Lock()
	for _, conn := range g.conns {
		_ = conn.Close() // the test is over
	}
	g.mu.Unlock()
	g.wg.Wait()
}

// silentListener accepts connections and never says anything on them, as
// QEMU's forward can before the guest's sshd answers.
func silentListener(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
		}
	})
	t.Cleanup(func() {
		_ = listener.Close() // the test is over
		wg.Wait()
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close() // the test is over
		}
	})
	return loopbackPort(t, listener)
}

// unusedPort returns a loopback port nothing listens on.
func unusedPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := loopbackPort(t, listener)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

func dialForTest(t *testing.T, config Config) *Client {
	t.Helper()
	client, err := Dial(t.Context(), config)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() }) // a test may have closed it already
	return client
}

func TestDialConnectsWithThePinnedKeys(t *testing.T) {
	guest, config := startGuest(t, newTestKeys(t), guestOptions{})
	client := dialForTest(t, config)
	if err := client.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if got := guest.accepted.Load(); got != 1 {
		t.Errorf("guest accepted %d connections, want 1", got)
	}
}

func TestDialRefusesAnotherHostKey(t *testing.T) {
	keys := newTestKeys(t)
	guest, config := startGuest(t, keys, guestOptions{})
	otherKeys := newTestKeys(t)
	config.HostKey = otherKeys.hostPublic

	_, err := Dial(t.Context(), config)
	if !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("Dial with another pinned key = %v, want ErrHostKeyMismatch", err)
	}
	if errors.Is(err, ErrNoAnswer) {
		t.Errorf("Dial with another pinned key = %v, also ErrNoAnswer", err)
	}
	if got := guest.accepted.Load(); got != 1 {
		t.Errorf("guest accepted %d connections, want 1: a wrong host key is never retried", got)
	}
}

func TestDialRefusesAHostKeyOfAnotherType(t *testing.T) {
	ecdsaKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(ecdsaKey)
	if err != nil {
		t.Fatal(err)
	}
	_, config := startGuest(t, newTestKeys(t), guestOptions{hostSigner: signer})
	config.BootTimeout = 500 * time.Millisecond

	client, err := Dial(t.Context(), config)
	if err == nil {
		_ = client.Close() // the test has failed already
		t.Fatal("Dial to a guest with only an ECDSA host key succeeded")
	}
}

func TestDialRetriesUntilTheGuestAnswers(t *testing.T) {
	guest, config := startGuest(t, newTestKeys(t), guestOptions{closeFirst: 3})
	dialForTest(t, config)
	if got := guest.accepted.Load(); got != 4 {
		t.Errorf("guest accepted %d connections, want 4: three closed, one answered", got)
	}
}

func TestDialGivesUpAfterTheBootTimeout(t *testing.T) {
	keys := newTestKeys(t)
	tests := []struct {
		name string
		port int
	}{
		{"connection refused", unusedPort(t)},
		{"connection silent", silentListener(t)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := testConfig(test.port, keys)
			config.BootTimeout = 700 * time.Millisecond
			config.AttemptTimeout = 200 * time.Millisecond
			start := time.Now()
			_, err := Dial(t.Context(), config)
			elapsed := time.Since(start)
			if !errors.Is(err, ErrNoAnswer) {
				t.Fatalf("Dial = %v, want ErrNoAnswer", err)
			}
			if elapsed > 5*time.Second {
				t.Errorf("Dial gave up after %s, want about the boot timeout of %s", elapsed, config.BootTimeout)
			}
		})
	}
}

func TestDialStopsWhenTheContextIsCanceled(t *testing.T) {
	config := testConfig(silentListener(t), newTestKeys(t))
	config.BootTimeout = time.Minute
	config.AttemptTimeout = 30 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := Dial(ctx, config)
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Dial = %v, want the context's error", err)
	}
	if errors.Is(err, ErrNoAnswer) {
		t.Errorf("Dial = %v, want not ErrNoAnswer", err)
	}
	if elapsed > 5*time.Second {
		t.Errorf("Dial returned %s after the context ended, want at once", elapsed)
	}
}

func TestDialDoesNotRetryARefusedClientKey(t *testing.T) {
	guest, config := startGuest(t, newTestKeys(t), guestOptions{refuseClientKey: true})
	_, err := Dial(t.Context(), config)
	if !errors.Is(err, ErrAuthentication) {
		t.Fatalf("Dial = %v, want ErrAuthentication", err)
	}
	if got := guest.accepted.Load(); got != 1 {
		t.Errorf("guest accepted %d connections, want 1: a refused key is never retried", got)
	}
}

func TestDialRefusesAnInvalidConfig(t *testing.T) {
	keys := newTestKeys(t)
	valid := testConfig(2222, keys)
	tests := []struct {
		name   string
		change func(config *Config)
	}{
		{"port zero", func(config *Config) { config.Port = 0 }},
		{"port too large", func(config *Config) { config.Port = 65536 }},
		{"user empty", func(config *Config) { config.User = "" }},
		{"user with a shell word", func(config *Config) { config.User = "root;id" }},
		{"user with an at", func(config *Config) { config.User = "root@host" }},
		{"no client key", func(config *Config) { config.ClientKey = nil }},
		{"no host key", func(config *Config) { config.HostKey = nil }},
		{"negative timeout", func(config *Config) { config.IdleTimeout = -time.Second }},
		{"keepalive not shorter than idle", func(config *Config) { config.KeepaliveInterval = config.IdleTimeout }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := valid
			test.change(&config)
			if _, err := Dial(t.Context(), config); err == nil {
				t.Error("Dial succeeded, want the config refused")
			}
		})
	}
}

func TestConfigDefaults(t *testing.T) {
	keys := newTestKeys(t)
	config, err := Config{
		Port:      2222,
		User:      "root",
		ClientKey: keys.client,
		HostKey:   keys.hostPublic,
	}.withDefaults()
	if err != nil {
		t.Fatalf("withDefaults: %v", err)
	}
	if config.BootTimeout != defaultBootTimeout {
		t.Errorf("BootTimeout = %s, want %s", config.BootTimeout, defaultBootTimeout)
	}
	if config.IdleTimeout != defaultIdleTimeout {
		t.Errorf("IdleTimeout = %s, want %s", config.IdleTimeout, defaultIdleTimeout)
	}
	if config.KeepaliveInterval >= config.IdleTimeout {
		t.Errorf("default KeepaliveInterval %s is not shorter than IdleTimeout %s", config.KeepaliveInterval, config.IdleTimeout)
	}
}
