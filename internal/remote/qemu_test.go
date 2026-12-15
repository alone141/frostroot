package remote

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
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

// wrapperPrefix is how every command of a qemuGuest starts: a shell that
// writes its process ID to the file named next, and becomes the command.
const wrapperPrefix = `'sh' '-c' 'echo $$ > "$1" && shift && exec "$@"' 'frostroot-command' `

// pidFilePattern is the process ID file of one command in the guest.
var pidFilePattern = regexp.MustCompile(`^/run/frostroot-command-[A-Z2-7]+\.pid$`)

// unwrap returns the command a qemuGuest ran, without its wrapper, and the
// process ID file the wrapper writes, failing unless command was wrapped
// as interruptible wraps it.
func unwrap(t *testing.T, command string) (unwrapped, pidFile string) {
	t.Helper()
	after, found := strings.CutPrefix(command, wrapperPrefix)
	if !found {
		t.Fatalf("the guest ran %q, which is not wrapped to be interruptible", command)
	}
	quotedPIDFile, unwrapped, _ := strings.Cut(after, " ")
	pidFile = strings.TrimSuffix(strings.TrimPrefix(quotedPIDFile, "'"), "'")
	if !pidFilePattern.MatchString(pidFile) {
		t.Fatalf("the guest ran %q, whose process ID file %q is not one of a run's own", command, pidFile)
	}
	return unwrapped, pidFile
}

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
	_, pidFile := unwrap(t, <-server.commands) // the build
	if command, want := <-server.commands, `'sh' '-c' '`+interruptScript+`' 'frostroot-interrupt' '`+pidFile+`'`; command != want {
		t.Errorf("the interrupt ran\n%s\nwant\n%s", command, want)
	}
}

// TestQEMUGuestGivesEachCommandItsOwnPIDFile: a Ctrl-C just after the build
// starts, before its wrapper has written its process ID, must not read the
// ID of the guest receive that ran before it.
func TestQEMUGuestGivesEachCommandItsOwnPIDFile(t *testing.T) {
	guest, server := startQEMUGuestSession(t, func(session *testSession) {
		_, _ = io.Copy(io.Discard, session.channel) // the stream is not the test's point
		session.exit(0)
	})
	if err := guest.SendFiles(t.Context(), GuestRecipeDir, strings.NewReader("")); err != nil {
		t.Fatalf("SendFiles: %v", err)
	}
	if _, err := guest.Build(t.Context(), []string{"build", "--plain"}, nil, io.Discard); err != nil {
		t.Fatalf("Build: %v", err)
	}
	_, receivePIDFile := unwrap(t, <-server.commands)
	_, buildPIDFile := unwrap(t, <-server.commands)
	if receivePIDFile == buildPIDFile {
		t.Errorf("guest receive and the build both write their process ID to %s", buildPIDFile)
	}
}

// TestInterruptScriptsInAShell runs the wrapper and the interrupt through
// a real sh, as the guest does: an interrupt before the wrapper has
// written its file fails, so that Run sends it again, and one after it
// reaches the command itself.
func TestInterruptScriptsInAShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX sh and SIGINT, as the guest has; Windows has neither")
	}
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh on PATH")
	}
	pidFile := filepath.Join(t.TempDir(), "command.pid")
	if err := exec.Command(shell, "-c", interruptScript, "frostroot-interrupt", pidFile).Run(); err == nil {
		t.Error("an interrupt without a process ID file exited 0, so it would not be sent again")
	}

	// The command is this test binary, which catches SIGINT whatever the
	// shell that started the tests ignores.
	command := exec.Command(shell, "-c", commandWrapper, "frostroot-command", pidFile, os.Args[0], "-test.run=^TestHelperInterruptedCommand$")
	command.Env = append(os.Environ(), "FROSTROOT_HELPER=interrupted")
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = command.Process.Kill() }() // gone already when the test passes
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("the command said %q, %v; want ready", line, err)
	}
	content, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(content)), strconv.Itoa(command.Process.Pid); got != want {
		t.Errorf("the wrapper wrote %q, want the command's own process ID %s", got, want)
	}
	if output, err := exec.Command(shell, "-c", interruptScript, "frostroot-interrupt", pidFile).CombinedOutput(); err != nil {
		t.Fatalf("the interrupt failed: %v: %s", err, output)
	}
	var exitErr *exec.ExitError
	if err := command.Wait(); !errors.As(err, &exitErr) || exitErr.ExitCode() != helperInterruptedStatus {
		t.Errorf("the command ended with %v, want status %d, from its SIGINT", err, helperInterruptedStatus)
	}
}

// helperInterruptedStatus is what TestHelperInterruptedCommand exits with
// when it got SIGINT.
const helperInterruptedStatus = 42

// TestHelperInterruptedCommand is not a real test. TestInterruptScriptsInAShell
// runs the test binary as the command the interrupt is for, selected by
// FROSTROOT_HELPER: it says it is ready once it catches SIGINT, and exits
// helperInterruptedStatus when one comes.
func TestHelperInterruptedCommand(*testing.T) {
	if os.Getenv("FROSTROOT_HELPER") != "interrupted" {
		return
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	_, _ = os.Stdout.WriteString("ready\n") // the test sees a missing line
	select {
	case <-interrupts:
		os.Exit(helperInterruptedStatus)
	case <-time.After(time.Minute):
		os.Exit(1)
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
	if command, _ := unwrap(t, <-server.commands); command != "'sh' '-c' '"+installScript+"'" {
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
	want := `'env' '-C' '/root/in/recipe' 'http_proxy=http://u:p'\''w@10.0.2.2:3128' '/root/frostroot' 'build' '--plain'`
	if command, _ := unwrap(t, <-server.commands); command != want {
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
	if command, _ := unwrap(t, <-server.commands); command != "'/root/frostroot' 'guest' 'receive' '/root/in/trust'" {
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

func TestReadConsoleTailKeepsTheEnd(t *testing.T) {
	dir := t.TempDir()
	short := filepath.Join(dir, "short.log")
	if err := os.WriteFile(short, []byte("booting\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readConsoleTail(short); string(got) != "booting\n" {
		t.Errorf("a short console came back as %q", got)
	}
	long := filepath.Join(dir, "long.log")
	content := append(bytes.Repeat([]byte("a"), maxBootConsoleBytes), []byte("the end\n")...)
	if err := os.WriteFile(long, content, 0o644); err != nil {
		t.Fatal(err)
	}
	got := readConsoleTail(long)
	if len(got) != maxBootConsoleBytes || !bytes.HasSuffix(got, []byte("the end\n")) {
		t.Errorf("a long console came back as %d bytes ending %q, want its last %d", len(got), got[max(0, len(got)-8):], maxBootConsoleBytes)
	}
	if got := readConsoleTail(filepath.Join(dir, "missing.log")); got != nil {
		t.Errorf("a missing console came back as %q", got)
	}
	if got := readConsoleTail(dir); got != nil {
		t.Errorf("a directory came back as %q", got)
	}
}
