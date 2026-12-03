package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"frostroot/internal/vm"
)

// qemuInstallation makes the files of a QEMU installation in a temporary
// directory, named as on Linux, and returns a Finder that finds it there
// and reads its version as 11.1.0.
func qemuInstallation(t *testing.T) vm.Finder {
	t.Helper()
	directory := t.TempDir()
	for _, name := range []string{"qemu-system-x86_64", "qemu-img", "share/edk2-x86_64-code.fd", "share/edk2-i386-vars.fd"} {
		path := filepath.Join(directory, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return vm.Finder{
		Getenv: mapGetenv(map[string]string{vm.QEMUEnvironment: directory}),
		GOOS:   "linux",
		Output: func(context.Context, string, ...string) ([]byte, error) {
			return []byte("QEMU emulator version 11.1.0\n"), nil
		},
	}
}

// fetchedGuestImage writes a small raw image into a guest directory and
// returns the directory and a pin of it.
func fetchedGuestImage(t *testing.T) (string, GuestImage) {
	t.Helper()
	guestDir := t.TempDir()
	content := []byte("a raw guest image")
	digest := sha256.Sum256(content)
	image := GuestImage{
		FileName:         "guest.img",
		CompressedSize:   1,
		CompressedSHA256: strings.Repeat("a", 64),
		Size:             int64(len(content)),
		SHA256:           hex.EncodeToString(digest[:]),
	}
	if err := os.WriteFile(filepath.Join(guestDir, image.FileName), content, 0o644); err != nil {
		t.Fatal(err)
	}
	return guestDir, image
}

func TestQEMUBackendCheckHost(t *testing.T) {
	newBackend := func(t *testing.T) *QEMUBackend {
		t.Helper()
		guestDir, image := fetchedGuestImage(t)
		return &QEMUBackend{
			Finder:    qemuInstallation(t),
			Image:     image,
			GuestDir:  guestDir,
			WorkRoot:  filepath.Join(t.TempDir(), "vm"),
			FreeSpace: func(string) (int64, error) { return 10 << 30, nil },
		}
	}
	if err := newBackend(t).CheckHost(t.Context(), 8<<30); err != nil {
		t.Fatalf("a host with all it needs was refused: %v", err)
	}

	backend := newBackend(t)
	backend.Finder.Getenv = mapGetenv(nil)
	backend.Finder.Stat = func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	if err := backend.CheckHost(t.Context(), 0); !errors.Is(err, vm.ErrNoQEMU) {
		t.Errorf("without QEMU: error = %v, want vm.ErrNoQEMU", err)
	}

	backend = newBackend(t)
	if err := os.Remove(filepath.Join(backend.GuestDir, backend.Image.FileName)); err != nil {
		t.Fatal(err)
	}
	if err := backend.CheckHost(t.Context(), 0); !errors.Is(err, ErrNoGuest) || !strings.Contains(err.Error(), "frostroot guest fetch") {
		t.Errorf("without the guest image: error = %v, want ErrNoGuest naming guest fetch", err)
	}

	backend = newBackend(t)
	if err := os.WriteFile(filepath.Join(backend.GuestDir, backend.Image.FileName), []byte("another raw image"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := backend.CheckHost(t.Context(), 0); !errors.Is(err, ErrNoGuest) {
		t.Errorf("with another image: error = %v, want ErrNoGuest", err)
	}

	backend = newBackend(t)
	if err := backend.CheckHost(t.Context(), 11<<30); !errors.Is(err, ErrNoRoom) {
		t.Errorf("with 10 GiB free for 11: error = %v, want ErrNoRoom", err)
	}
	if _, err := backend.StartGuest(t.Context()); err == nil {
		t.Error("a guest started on a host that failed its check")
	}
}

// wrapped is how every command of a qemuGuest starts: a shell that writes
// its process ID where interruptScript reads it, and becomes the command.
const wrapped = `'sh' '-c' 'echo $$ > /run/frostroot-command.pid && exec "$@"' 'frostroot-command'`

// TestQEMUGuestInterruptsTheBuildInBand: sshd sends no signal to a root
// session, so the real guest's build ignored a Ctrl-C for the whole grace.
// A done context runs interruptScript in a session of its own, and the
// build's exit status, 130, comes back long before the grace.
func TestQEMUGuestInterruptsTheBuildInBand(t *testing.T) {
	interrupted := make(chan struct{})
	guest, server := startQEMUGuestSession(t, func(session *testSession) {
		if strings.Contains(session.command, interruptScript) {
			close(interrupted)
			session.exit(0)
			return
		}
		// Signals are refused, as sshd refuses them for root: only the
		// interrupt command ends the build.
		select {
		case <-interrupted:
			session.exit(130)
		case <-session.ended:
		}
	})
	guest.client.interruptGrace = time.Minute
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	began := time.Now()
	status, err := guest.Build(ctx, []string{"build", "--plain"}, nil, io.Discard)
	if err != nil || status != 130 {
		t.Fatalf("Build = %d, %v; want 130", status, err)
	}
	if elapsed := time.Since(began); elapsed > 30*time.Second {
		t.Errorf("the interrupt took %s, as long as a grace", elapsed)
	}
	<-server.commands // the build
	if command := <-server.commands; command != `'sh' '-c' '`+interruptScript+`'` {
		t.Errorf("the interrupt ran %q", command)
	}
}

// startQEMUGuestSession returns a qemuGuest connected to a testGuest that
// runs each command with run, without a machine.
func startQEMUGuestSession(t *testing.T, run func(session *testSession)) (*qemuGuest, *testGuest) {
	t.Helper()
	server, config := startGuest(t, newTestKeys(t), guestOptions{run: run})
	return &qemuGuest{client: dialForTest(t, config)}, server
}

// TestQEMUGuestInstallBinary: the binary goes in on standard input through
// a fixed script, and the checksum is what sha256sum printed.
func TestQEMUGuestInstallBinary(t *testing.T) {
	guest, server := startQEMUGuestSession(t, func(session *testSession) {
		content, _ := io.ReadAll(session.channel) // the test reads what it was sent
		digest := sha256.Sum256(content)
		_, _ = io.WriteString(session.channel, hex.EncodeToString(digest[:])+"  /root/frostroot\n")
		session.exit(0)
	})
	checksum, err := guest.InstallBinary(t.Context(), strings.NewReader("the Linux frostroot"))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("the Linux frostroot"))
	if checksum != hex.EncodeToString(digest[:]) {
		t.Errorf("checksum %q, want the binary's", checksum)
	}
	if command := <-server.commands; command != wrapped+" 'sh' '-c' '"+installScript+"'" {
		t.Errorf("the guest ran %q", command)
	}
}

// TestQEMUGuestBuildPassesTheEnvironmentAsArguments: sshd refuses SSH's
// environment requests, so the variables reach the build through env, in
// the recipe directory, each its own quoted argument.
func TestQEMUGuestBuildPassesTheEnvironmentAsArguments(t *testing.T) {
	guest, server := startQEMUGuestSession(t, func(session *testSession) {
		_, _ = io.WriteString(session.channel.Stderr(), "frostroot: building\n")
		session.exit(2)
	})
	var stderr strings.Builder
	status, err := guest.Build(t.Context(), []string{"build", "--plain"}, []Variable{{Name: "http_proxy", Value: "http://u:p'w@10.0.2.2:3128"}}, &stderr)
	if err != nil || status != 2 {
		t.Fatalf("Build = %d, %v; want 2", status, err)
	}
	want := wrapped + ` 'env' '-C' '/root/in/recipe' 'http_proxy=http://u:p'\''w@10.0.2.2:3128' '/root/frostroot' 'build' '--plain'`
	if command := <-server.commands; command != want {
		t.Errorf("the guest ran\n%s\nwant\n%s", command, want)
	}
	if stderr.String() != "frostroot: building\n" {
		t.Errorf("stderr %q", stderr.String())
	}
}

// TestQEMUGuestSendFilesSaysWhyTheGuestRefused: a guest receive that fails
// is an error with the last line it wrote.
func TestQEMUGuestSendFilesSaysWhyTheGuestRefused(t *testing.T) {
	guest, server := startQEMUGuestSession(t, func(session *testSession) {
		_, _ = io.Copy(io.Discard, session.channel) // the stream is not the test's point
		_, _ = io.WriteString(session.channel.Stderr(), "frostroot guest receive: file not expected: \"x\"\n")
		session.exit(2)
	})
	err := guest.SendFiles(t.Context(), GuestTrustDir, strings.NewReader("x\n\n"))
	if err == nil || !strings.Contains(err.Error(), "file not expected") {
		t.Fatalf("SendFiles error = %v, want the guest's own words", err)
	}
	if command := <-server.commands; command != wrapped+" '/root/frostroot' 'guest' 'receive' '/root/in/trust'" {
		t.Errorf("the guest ran %q", command)
	}
}

func TestGuestWorkAndLogRoots(t *testing.T) {
	getenv := mapGetenv(map[string]string{"LOCALAPPDATA": filepath.Join(t.TempDir(), "Local")})
	guestDir := GuestImageDir(getenv, "windows")
	if got, want := GuestWorkRoot(getenv, "windows"), filepath.Join(filepath.Dir(guestDir), "vm"); got != want {
		t.Errorf("GuestWorkRoot = %q, want %q", got, want)
	}
	if got, want := GuestLogRoot(getenv, "windows"), filepath.Join(filepath.Dir(guestDir), "logs"); got != want {
		t.Errorf("GuestLogRoot = %q, want %q", got, want)
	}
	if got := GuestWorkRoot(mapGetenv(nil), "windows"); got != "" {
		t.Errorf("without LOCALAPPDATA, GuestWorkRoot = %q, want \"\"", got)
	}
}
