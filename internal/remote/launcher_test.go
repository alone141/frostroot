package remote

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"frostroot/internal/recipe"
	"frostroot/internal/transfer"
)

// The names a finished build of the test recipe leaves, as the guest's
// frostroot guest send names them.
const (
	testLockName   = "frostroot.lock"
	testOutputName = "dist/lab-ubuntu-24.04-amd64.tar.gz"
	testOutput     = "the image the guest built"
)

// fakeBackend stands in for QEMU on this machine.
type fakeBackend struct {
	checkErr error
	startErr error
	// blockStart makes StartGuest wait for its context, as a guest that
	// has not answered yet does.
	blockStart bool
	guest      *fakeGuest
	// needBytes is what CheckHost was asked for.
	needBytes int64
	started   bool
}

func (b *fakeBackend) CheckHost(_ context.Context, needBytes int64) error {
	b.needBytes = needBytes
	return b.checkErr
}

func (b *fakeBackend) StartGuest(ctx context.Context) (GuestSession, error) {
	if b.blockStart {
		<-ctx.Done()
		return nil, fmt.Errorf("connecting to the guest: %w", context.Cause(ctx))
	}
	if b.startErr != nil {
		return nil, b.startErr
	}
	b.started = true
	return b.guest, nil
}

// fakeGuest is a build guest without a machine: its file system is a
// temporary directory, its frostroot guest receive and send are
// internal/transfer as the real ones are, and its build is whatever the
// test says.
type fakeGuest struct {
	t   *testing.T
	dir string // the guest's file system

	// build is what the build does; nil writes the lock and the output of
	// a successful online build.
	build func(ctx context.Context, guest *fakeGuest, stderr io.Writer) (int, error)
	// installedChecksum, when set, is what InstallBinary says landed.
	installedChecksum string
	// corruptOutput flips a byte of the output on its way back, after its
	// checksum was computed.
	corruptOutput bool
	// fetchOutputs, when set, replaces sending the outputs.
	fetchOutputs func(ctx context.Context, stream io.Writer) error
	// logs are the files FetchLogs sends, by name.
	logs map[string]string

	mu          sync.Mutex
	installed   []byte
	received    map[GuestDir][]string
	args        []string
	environment []Variable
	abandoned   chan struct{}
	stops       []StopOptions
}

func newFakeGuest(t *testing.T) *fakeGuest {
	t.Helper()
	return &fakeGuest{t: t, dir: t.TempDir(), received: map[GuestDir][]string{}, abandoned: make(chan struct{})}
}

// recipeDir is the guest's recipe directory.
func (g *fakeGuest) recipeDir() string { return filepath.Join(g.dir, "recipe") }

func (g *fakeGuest) InstallBinary(_ context.Context, program io.Reader) (string, error) {
	content, err := io.ReadAll(program)
	if err != nil {
		return "", err
	}
	g.installed = content
	if g.installedChecksum != "" {
		return g.installedChecksum, nil
	}
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:]), nil
}

func (g *fakeGuest) SendFiles(ctx context.Context, into GuestDir, stream io.Reader) error {
	directory := g.recipeDir()
	if into == GuestTrustDir {
		directory = filepath.Join(g.dir, "trust")
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	input := bufio.NewReader(stream)
	var names []string
	for {
		line, err := input.ReadString('\n')
		if err != nil {
			return err
		}
		if line == "\n" {
			break
		}
		names = append(names, strings.TrimSuffix(line, "\n"))
	}
	landed, err := transfer.Receive(ctx, input, transfer.ReceiveOptions{Directory: directory, Names: names, MaxFileSize: 1 << 20, MaxTotalSize: 1 << 20})
	for _, file := range landed {
		g.received[into] = append(g.received[into], file.Name)
	}
	return err
}

func (g *fakeGuest) Build(ctx context.Context, args []string, environment []Variable, stderr io.Writer) (int, error) {
	g.args, g.environment = args, environment
	if g.build != nil {
		return g.build(ctx, g, stderr)
	}
	_, _ = io.WriteString(stderr, "frostroot: building lab\nfrostroot: Place tarball\n")
	g.writeOutputs(testLock(g.t, ""))
	return 0, nil
}

// writeOutputs leaves what a finished build leaves in the guest's recipe
// directory: lock, and the output.
func (g *fakeGuest) writeOutputs(lock string) {
	g.t.Helper()
	if lock != "" {
		if err := os.WriteFile(filepath.Join(g.recipeDir(), testLockName), []byte(lock), 0o644); err != nil {
			g.t.Fatal(err)
		}
	}
	output := filepath.Join(g.recipeDir(), filepath.FromSlash(testOutputName))
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(output, []byte(testOutput), 0o644); err != nil {
		g.t.Fatal(err)
	}
}

func (g *fakeGuest) FetchOutputs(ctx context.Context, stream io.Writer) error {
	if g.fetchOutputs != nil {
		return g.fetchOutputs(ctx, stream)
	}
	var sent bytes.Buffer
	if _, err := transfer.Send(ctx, &sent, g.recipeDir(), []string{testLockName, testOutputName}); err != nil {
		return err
	}
	content := sent.Bytes()
	if g.corruptOutput {
		at := bytes.Index(content, []byte(testOutput))
		content[at] ^= 0xff
	}
	_, err := stream.Write(content)
	return err
}

func (g *fakeGuest) FetchLogs(ctx context.Context, stream io.Writer) error {
	logDir := filepath.Join(g.dir, "work")
	var names []string
	for name, content := range g.logs {
		path := filepath.Join(logDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
		names = append(names, name)
	}
	slices.Sort(names)
	_, err := transfer.Send(ctx, stream, logDir, names)
	return err
}

func (g *fakeGuest) Abandon() {
	g.mu.Lock()
	defer g.mu.Unlock()
	select {
	case <-g.abandoned:
	default:
		close(g.abandoned)
	}
}

func (g *fakeGuest) Stop(_ context.Context, options StopOptions) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stops = append(g.stops, options)
	if len(g.stops) > 1 {
		g.t.Errorf("the guest was stopped %d times", len(g.stops))
	}
	if options.ConsoleDir != "" {
		if err := os.WriteFile(filepath.Join(options.ConsoleDir, "serial.log"), []byte("the console"), 0o644); err != nil {
			return "", err
		}
	}
	if options.KeepWorkspace {
		return filepath.Join(g.dir, "workspace"), nil
	}
	return "", nil
}

// stopped returns the options the guest was stopped with, and false when
// it was not stopped exactly once.
func (g *fakeGuest) stopped() (StopOptions, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.stops) != 1 {
		return StopOptions{}, false
	}
	return g.stops[0], true
}

// testLock returns a lock of the test recipe, with extra in front of it.
func testLock(t *testing.T, extra string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "frostroot.lock")
	lock := recipe.Lockfile{
		Version: 1, Distro: "ubuntu", Release: "24.04", Suite: "noble", Arch: "amd64",
		FrostrootVersion: "0.16.0", Requested: []string{"git"}, SourceDateEpoch: 1758067200,
		Packages: []recipe.LockPackage{{Name: "git", Version: "1:2.43.0", Arch: "amd64"}},
	}
	if err := recipe.SaveLock(path, lock); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return extra + string(content)
}

// launchSetup is one build's recipe directory, Linux binary and request.
type launchSetup struct {
	recipeDir string
	request   Request
	backend   *fakeBackend
	guest     *fakeGuest
	steps     []Step
	lines     []string
}

// newLaunchSetup returns a recipe directory holding a recipe, a key and a
// previous lock and image, a pinned Linux binary, and a request to build
// it online in a fake guest.
func newLaunchSetup(t *testing.T) *launchSetup {
	t.Helper()
	recipeDir := t.TempDir()
	files := map[string]string{
		"frostroot.toml":  "[image]\nname = \"lab\"\n",
		"keys/source.asc": "a key",
		testLockName:      "previous lock",
		testOutputName:    "previous image",
	}
	for name, content := range files {
		path := filepath.Join(recipeDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	linuxBinary := filepath.Join(t.TempDir(), "frostroot-linux-amd64")
	if err := os.WriteFile(linuxBinary, []byte("the Linux frostroot"), 0o755); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("the Linux frostroot"))
	guest := newFakeGuest(t)
	setup := &launchSetup{
		recipeDir: recipeDir,
		backend:   &fakeBackend{guest: guest},
		guest:     guest,
	}
	setup.request = Request{
		RecipeDir:         recipeDir,
		Inputs:            []string{"frostroot.toml", testLockName, "keys/source.asc"},
		LockName:          testLockName,
		OutputName:        testOutputName,
		OutputNoun:        "tarball",
		Lock:              LockIdentity{Distro: "ubuntu", Release: "24.04", Arch: "amd64"},
		LogNames:          []string{"mmdebstrap.log", "mkosi.log"},
		LogRoot:           filepath.Join(t.TempDir(), "logs"),
		LinuxBinary:       linuxBinary,
		LinuxBinarySHA256: hex.EncodeToString(digest[:]),
		OnStep:            func(step Step) { setup.steps = append(setup.steps, step) },
		OnGuestLine:       func(line string) { setup.lines = append(setup.lines, line) },
	}
	return setup
}

func (s *launchSetup) build(ctx context.Context) (Result, error) {
	launcher := Launcher{Backend: s.backend, FreeSpace: func(string) (int64, error) { return 1 << 40, nil }}
	return launcher.Build(ctx, s.request)
}

// assertPreviousPair fails unless the recipe directory holds the previous
// lock and image as they were, and nothing temporary.
func (s *launchSetup) assertPreviousPair(t *testing.T) {
	t.Helper()
	for name, want := range map[string]string{testLockName: "previous lock", testOutputName: "previous image"} {
		content, err := os.ReadFile(filepath.Join(s.recipeDir, filepath.FromSlash(name)))
		if err != nil || string(content) != want {
			t.Errorf("%s holds %q, %v; want %q as it was", name, content, err, want)
		}
	}
	s.assertNoTemporaryFiles(t)
}

// assertNoTemporaryFiles fails if the recipe directory or dist/ holds a
// temporary file or the directory outputs came back into.
func (s *launchSetup) assertNoTemporaryFiles(t *testing.T) {
	t.Helper()
	for _, pattern := range []string{"*.tmp", ".frostroot-guest-*", filepath.Join("dist", "*.tmp")} {
		leftovers, err := filepath.Glob(filepath.Join(s.recipeDir, pattern))
		if err != nil {
			t.Fatal(err)
		}
		if len(leftovers) != 0 {
			t.Errorf("left behind: %q", leftovers)
		}
	}
}

func TestLaunchBuildsAndPlaces(t *testing.T) {
	setup := newLaunchSetup(t)
	setup.request.Environment = []Variable{{Name: "SOURCE_DATE_EPOCH", Value: "1758067200"}}
	result, err := setup.build(t.Context())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if content, err := os.ReadFile(result.OutputPath); err != nil || string(content) != testOutput {
		t.Errorf("the output holds %q, %v", content, err)
	}
	if content, err := os.ReadFile(result.LockPath); err != nil || string(content) != testLock(t, "") {
		t.Errorf("the lock holds %q, %v", content, err)
	}
	if result.Lock.SourceDateEpoch != 1758067200 || len(result.Lock.Packages) != 1 {
		t.Errorf("the parsed lock is %+v", result.Lock)
	}
	if string(setup.guest.installed) != "the Linux frostroot" {
		t.Errorf("the guest was given %q as its frostroot", setup.guest.installed)
	}
	if got := setup.guest.received[GuestRecipeDir]; !slices.Equal(got, setup.request.Inputs) {
		t.Errorf("the guest received %q, want %q", got, setup.request.Inputs)
	}
	if _, sent := setup.guest.received[GuestTrustDir]; sent {
		t.Error("a build without --ca-bundle sent a bundle")
	}
	if want := []string{"guest", "build", "--plain"}; !slices.Equal(setup.guest.args, want) {
		t.Errorf("the guest ran frostroot %q, want %q", setup.guest.args, want)
	}
	if !slices.Equal(setup.guest.environment, setup.request.Environment) {
		t.Errorf("the guest's build got %v, want %v", setup.guest.environment, setup.request.Environment)
	}
	wantSteps := []Step{StepCheckHost, StepStartGuest, StepInstallBinary, StepSendFiles, StepBuild, StepFetchOutputs, StepPlace}
	if !slices.Equal(setup.steps, wantSteps) {
		t.Errorf("steps %v, want %v", setup.steps, wantSteps)
	}
	if want := []string{"frostroot: building lab", "frostroot: Place tarball"}; !slices.Equal(setup.lines, want) {
		t.Errorf("relayed %q, want %q", setup.lines, want)
	}
	options, once := setup.guest.stopped()
	if !once || options.ConsoleDir != "" || options.KeepWorkspace {
		t.Errorf("the guest was stopped with %+v (once: %v), want once, keeping nothing", options, once)
	}
	if result.LogsDir != "" || result.KeptWorkspace != "" || result.CleanupErr != nil {
		t.Errorf("result %+v, want no logs, no kept workspace and no cleanup error", result)
	}
	if want := minFreeBytesTarball + int64(len("[image]\nname = \"lab\"\n")+len("previous lock")+len("a key")); setup.backend.needBytes != want {
		t.Errorf("the host was asked for %d free bytes, want %d", setup.backend.needBytes, want)
	}
	setup.assertNoTemporaryFiles(t)
}

// TestLaunchSendsTheFlagsAndTheBundle: every flag the user gave is
// rebuilt for the guest's build, and --ca-bundle's certificates go beside
// the recipe directory, not into it.
func TestLaunchSendsTheFlagsAndTheBundle(t *testing.T) {
	setup := newLaunchSetup(t)
	setup.request.CABundle = []byte("certificates")
	setup.request.MirrorURL = "http://mirror.example/ubuntu"
	setup.request.Insecure = true
	setup.request.KeepWork = true
	setup.request.Disk = true
	result, err := setup.build(t.Context())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	want := []string{"guest", "build", "--plain", "--mirror", "http://mirror.example/ubuntu", "--ca-bundle", "../trust/ca-bundle.pem", "--insecure", "--keep-work"}
	if !slices.Equal(setup.guest.args, want) {
		t.Errorf("the guest ran frostroot %q, want %q", setup.guest.args, want)
	}
	if content, err := os.ReadFile(filepath.Join(setup.guest.dir, "trust", "ca-bundle.pem")); err != nil || string(content) != "certificates" {
		t.Errorf("the guest's bundle holds %q, %v", content, err)
	}
	if result.KeptWorkspace == "" {
		t.Error("--keep-work kept no workspace")
	}
	if options, _ := setup.guest.stopped(); !options.KeepWorkspace {
		t.Error("--keep-work did not ask the guest to keep its overlay")
	}
	if setup.backend.needBytes < minFreeBytesDisk {
		t.Errorf("a disk build asked for %d free bytes, under the floor of %d", setup.backend.needBytes, minFreeBytesDisk)
	}
}

// TestLaunchOfflineKeepsTheLock: an offline build writes no lock; the one
// the guest sends back must be the one it was sent, and is not placed.
func TestLaunchOfflineKeepsTheLock(t *testing.T) {
	setup := newLaunchSetup(t)
	lock := testLock(t, "")
	if err := os.WriteFile(filepath.Join(setup.recipeDir, testLockName), []byte(lock), 0o644); err != nil {
		t.Fatal(err)
	}
	setup.request.Offline = true
	setup.guest.build = func(_ context.Context, guest *fakeGuest, _ io.Writer) (int, error) {
		guest.writeOutputs("") // the lock it was sent stays
		return 0, nil
	}
	result, err := setup.build(t.Context())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if want := []string{"guest", "build", "--plain", "--offline"}; !slices.Equal(setup.guest.args, want) {
		t.Errorf("the guest ran frostroot %q, want %q", setup.guest.args, want)
	}
	if content, err := os.ReadFile(result.OutputPath); err != nil || string(content) != testOutput {
		t.Errorf("the output holds %q, %v", content, err)
	}
	setup.assertNoTemporaryFiles(t)

	// A guest that sends back another lock is refused, and nothing placed.
	setup = newLaunchSetup(t)
	if err := os.WriteFile(filepath.Join(setup.recipeDir, testLockName), []byte(lock), 0o644); err != nil {
		t.Fatal(err)
	}
	setup.request.Offline = true
	setup.guest.build = func(_ context.Context, guest *fakeGuest, _ io.Writer) (int, error) {
		guest.writeOutputs(testLock(t, "# rewritten\n"))
		return 0, nil
	}
	if _, err := setup.build(t.Context()); !errors.Is(err, ErrGuestLock) {
		t.Fatalf("Build error = %v, want ErrGuestLock", err)
	}
	if content, err := os.ReadFile(filepath.Join(setup.recipeDir, testOutputName)); err != nil || string(content) != "previous image" {
		t.Errorf("the previous image was touched: %q, %v", content, err)
	}
	setup.assertNoTemporaryFiles(t)
}

// TestLaunchPassesTheGuestsExitCode: a build in the guest that fails exits
// as it would on Linux, and its logs and the guest's console come back.
func TestLaunchPassesTheGuestsExitCode(t *testing.T) {
	for _, code := range []int{1, 2, 130} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			setup := newLaunchSetup(t)
			setup.guest.logs = map[string]string{"mmdebstrap.log": "E: Unable to locate package gti"}
			setup.guest.build = func(_ context.Context, _ *fakeGuest, stderr io.Writer) (int, error) {
				_, _ = io.WriteString(stderr, "frostroot: build failed")
				return code, nil
			}
			result, err := setup.build(t.Context())
			var exitErr *GuestExitError
			if !errors.As(err, &exitErr) || exitErr.Code != code {
				t.Fatalf("Build error = %v, want the guest's exit code %d", err, code)
			}
			if result.LogsDir == "" {
				t.Fatal("no logs came back")
			}
			if content, err := os.ReadFile(filepath.Join(result.LogsDir, "mmdebstrap.log")); err != nil || !strings.Contains(string(content), "gti") {
				t.Errorf("the log holds %q, %v", content, err)
			}
			if _, err := os.Stat(filepath.Join(result.LogsDir, "serial.log")); err != nil {
				t.Errorf("the guest's console did not come back: %v", err)
			}
			if want := []string{"frostroot: build failed"}; !slices.Equal(setup.lines, want) {
				t.Errorf("relayed %q, want %q: a last line without its line break is relayed too", setup.lines, want)
			}
			setup.assertPreviousPair(t)
		})
	}
}

// TestLaunchFailuresLeaveThePreviousPair: each failure of the launcher
// itself, before and after the guest starts, ends as the error the cli
// gives its exit code by, writes nothing, and stops a guest it started.
func TestLaunchFailuresLeaveThePreviousPair(t *testing.T) {
	cases := []struct {
		name    string
		arrange func(setup *launchSetup)
		want    error
	}{
		{"no guest image", func(s *launchSetup) { s.backend.checkErr = fmt.Errorf("%w: test", ErrNoGuest) }, ErrNoGuest},
		{"too little disk", func(s *launchSetup) { s.backend.checkErr = fmt.Errorf("%w: test", ErrNoRoom) }, ErrNoRoom},
		{"no Linux binary", func(s *launchSetup) { s.request.LinuxBinary = filepath.Join(t.TempDir(), "missing") }, ErrNoLinuxBinary},
		{"another Linux binary", func(s *launchSetup) { s.request.LinuxBinarySHA256 = strings.Repeat("0", 64) }, ErrNoLinuxBinary},
		{"no pin of the Linux binary", func(s *launchSetup) { s.request.LinuxBinarySHA256 = "" }, ErrNoLinuxBinary},
		{"no answer", func(s *launchSetup) { s.backend.startErr = fmt.Errorf("%w (10m0s)", ErrNoAnswer) }, ErrNoAnswer},
		{"a binary that changed on the way", func(s *launchSetup) { s.guest.installedChecksum = strings.Repeat("1", 64) }, ErrGuestChecksum},
		{"the connection lost", func(s *launchSetup) {
			s.guest.build = func(context.Context, *fakeGuest, io.Writer) (int, error) { return -1, ErrConnectionLost }
		}, ErrConnectionLost},
		{"an output with another checksum", func(s *launchSetup) { s.guest.corruptOutput = true }, ErrGuestChecksum},
		{"no output", func(s *launchSetup) {
			s.guest.build = func(_ context.Context, guest *fakeGuest, _ io.Writer) (int, error) { return 0, nil }
			s.guest.fetchOutputs = func(ctx context.Context, stream io.Writer) error {
				_, err := transfer.Send(ctx, stream, s.guest.dir, nil)
				return err
			}
		}, ErrGuestFiles},
		{"a lock with an unknown field", func(s *launchSetup) {
			s.guest.build = func(_ context.Context, guest *fakeGuest, _ io.Writer) (int, error) {
				guest.writeOutputs(testLock(t, "surprise = true\n"))
				return 0, nil
			}
		}, ErrGuestLock},
		{"a lock of another image", func(s *launchSetup) { s.request.Lock.Release = "26.04" }, ErrGuestLock},
		{"a pool file vendor has not fetched", func(s *launchSetup) {
			s.request.Inputs = append(s.request.Inputs, "vendor/debs/git.deb")
		}, ErrMissingInput},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			setup := newLaunchSetup(t)
			testCase.arrange(setup)
			_, err := setup.build(t.Context())
			if !errors.Is(err, testCase.want) {
				t.Fatalf("Build error = %v, want %v", err, testCase.want)
			}
			setup.assertPreviousPair(t)
			if setup.backend.started {
				if _, once := setup.guest.stopped(); !once {
					t.Error("the guest was not stopped exactly once")
				}
			}
		})
	}
}

// TestLaunchRefusesALockOverItsCapBeforeReadingIt: a guest that declares
// a lock over maxLockBytes is refused from the size alone, before a byte
// of the lock is read, and nothing is placed.
func TestLaunchRefusesALockOverItsCapBeforeReadingIt(t *testing.T) {
	setup := newLaunchSetup(t)
	lockByteRead := make(chan bool, 1)
	setup.guest.fetchOutputs = func(_ context.Context, stream io.Writer) error {
		record := []byte("frostroot transfer 1\nF")
		record = binary.BigEndian.AppendUint16(record, uint16(len(testLockName)))
		record = append(record, testLockName...)
		record = binary.BigEndian.AppendUint64(record, uint64(maxLockBytes)+1)
		if _, err := stream.Write(record); err != nil {
			return err
		}
		// A pipe's write returns once the bytes were read, or fails once
		// the reader has given up.
		_, err := stream.Write([]byte("x"))
		lockByteRead <- err == nil
		return err
	}
	_, err := setup.build(t.Context())
	if !errors.Is(err, ErrGuestFiles) || !errors.Is(err, transfer.ErrTooLarge) {
		t.Fatalf("Build error = %v, want ErrGuestFiles wrapping transfer.ErrTooLarge", err)
	}
	select {
	case read := <-lockByteRead:
		if read {
			t.Error("a byte of the lock was read after its size was over the cap")
		}
	default:
		t.Error("the guest was not asked for its outputs")
	}
	setup.assertPreviousPair(t)
}

// TestLaunchRefusesADirectoryWhereTheOutputGoes before the guest starts.
func TestLaunchRefusesADirectoryWhereTheOutputGoes(t *testing.T) {
	setup := newLaunchSetup(t)
	output := filepath.Join(setup.recipeDir, filepath.FromSlash(testOutputName))
	if err := os.Remove(output); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(output, "in-the-way"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.build(t.Context()); !errors.Is(err, ErrOutputInTheWay) {
		t.Fatalf("Build error = %v, want ErrOutputInTheWay", err)
	}
	if setup.backend.started {
		t.Error("the guest started")
	}
}

// TestLaunchInterruptedBeforeTheGuestAnswers: a Ctrl-C while the guest
// boots ends the boot, and nothing is written.
func TestLaunchInterruptedBeforeTheGuestAnswers(t *testing.T) {
	setup := newLaunchSetup(t)
	setup.backend.blockStart = true
	ctx, cancel := context.WithCancel(t.Context())
	setup.request.OnStep = func(step Step) {
		if step == StepStartGuest {
			cancel()
		}
	}
	if _, err := setup.build(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Build error = %v, want context.Canceled", err)
	}
	setup.assertPreviousPair(t)
}

// TestLaunchInterruptedDuringTheBuild: a Ctrl-C during the build reaches
// the guest's frostroot, which exits 130, and its logs still come back.
func TestLaunchInterruptedDuringTheBuild(t *testing.T) {
	setup := newLaunchSetup(t)
	setup.guest.logs = map[string]string{"mmdebstrap.log": "interrupted"}
	ctx, cancel := context.WithCancel(t.Context())
	setup.guest.build = func(buildCtx context.Context, _ *fakeGuest, _ io.Writer) (int, error) {
		cancel()
		<-buildCtx.Done()
		return 130, nil
	}
	result, err := setup.build(ctx)
	var exitErr *GuestExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 130 {
		t.Fatalf("Build error = %v, want the guest's 130", err)
	}
	if _, err := os.Stat(filepath.Join(result.LogsDir, "mmdebstrap.log")); err != nil {
		t.Errorf("the logs of an interrupted build did not come back: %v", err)
	}
	setup.assertPreviousPair(t)
}

// TestLaunchInterruptedDuringTheCopyBack: a Ctrl-C while the output comes
// back leaves no part of it, and the previous pair as it was.
func TestLaunchInterruptedDuringTheCopyBack(t *testing.T) {
	setup := newLaunchSetup(t)
	ctx, cancel := context.WithCancel(t.Context())
	setup.guest.fetchOutputs = func(fetchCtx context.Context, stream io.Writer) error {
		var sent bytes.Buffer
		if _, err := transfer.Send(fetchCtx, &sent, setup.guest.recipeDir(), []string{testLockName, testOutputName}); err != nil {
			return err
		}
		half := sent.Len() - len(testOutput)/2
		if _, err := stream.Write(sent.Bytes()[:half]); err != nil {
			return err
		}
		cancel()
		<-fetchCtx.Done()
		return fetchCtx.Err()
	}
	if _, err := setup.build(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Build error = %v, want context.Canceled", err)
	}
	setup.assertPreviousPair(t)
}

// TestLaunchAbandonedEndsTheGuest: a second Ctrl-C ends the guest at once,
// and the step under way fails.
func TestLaunchAbandonedEndsTheGuest(t *testing.T) {
	setup := newLaunchSetup(t)
	abandoned := make(chan struct{})
	setup.request.Abandoned = abandoned
	setup.guest.build = func(_ context.Context, guest *fakeGuest, _ io.Writer) (int, error) {
		close(abandoned)
		<-guest.abandoned
		return -1, ErrConnectionLost
	}
	if _, err := setup.build(t.Context()); !errors.Is(err, ErrConnectionLost) {
		t.Fatalf("Build error = %v, want ErrConnectionLost", err)
	}
	setup.assertPreviousPair(t)
}

func TestLineWriterRelaysWholeLines(t *testing.T) {
	var lines []string
	writer := newLineWriter(func(line string) { lines = append(lines, line) })
	for _, piece := range []string{"frost", "root: one\r\nfrostroot: t", "wo\n", "last"} {
		if _, err := writer.Write([]byte(piece)); err != nil {
			t.Fatal(err)
		}
	}
	writer.flush()
	if want := []string{"frostroot: one", "frostroot: two", "last"}; !slices.Equal(lines, want) {
		t.Errorf("lines %q, want %q", lines, want)
	}
	lines = nil
	if _, err := writer.Write(bytes.Repeat([]byte("x"), maxGuestLineBytes+1)); err != nil {
		t.Fatal(err)
	}
	writer.flush()
	if len(lines) != 2 || len(lines[0]) != maxGuestLineBytes {
		t.Errorf("a line over the bound came as %d pieces", len(lines))
	}
}

// A guest that never answered left nothing to tell why: its console went
// with the boot's files. Now the end of it comes back, in a logs directory
// the Result names, and the failure is still the boot's.
func TestLaunchKeepsTheConsoleOfAGuestThatDidNotStart(t *testing.T) {
	setup := newLaunchSetup(t)
	console := []byte("EFI stub: Loaded initrd\n[    3.1] the last line the guest wrote\n")
	setup.backend.startErr = &BootError{Err: fmt.Errorf("%w (20m0s)", ErrNoAnswer), Console: console}
	result, err := setup.build(t.Context())
	if !errors.Is(err, ErrNoAnswer) || !strings.Contains(err.Error(), "starting the guest") {
		t.Fatalf("error = %v, want ErrNoAnswer from starting the guest", err)
	}
	if result.LogsDir == "" {
		t.Fatal("the Result names no logs directory")
	}
	kept, readErr := os.ReadFile(filepath.Join(result.LogsDir, bootConsoleName))
	if readErr != nil || !bytes.Equal(kept, console) {
		t.Errorf("the kept console is %q (%v), want %q", kept, readErr, console)
	}
	if rel, relErr := filepath.Rel(setup.request.LogRoot, result.LogsDir); relErr != nil || !filepath.IsLocal(rel) {
		t.Errorf("the logs directory %s is not under the log root %s", result.LogsDir, setup.request.LogRoot)
	}
	setup.assertPreviousPair(t)

	// A failure with no console names no directory, and makes none.
	setup = newLaunchSetup(t)
	setup.backend.startErr = fmt.Errorf("%w (20m0s)", ErrNoAnswer)
	result, err = setup.build(t.Context())
	if !errors.Is(err, ErrNoAnswer) || result.LogsDir != "" {
		t.Errorf("without a console: error %v, logs directory %q; want ErrNoAnswer and none", err, result.LogsDir)
	}
	if _, statErr := os.Stat(setup.request.LogRoot); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("without a console the log root was made: %v", statErr)
	}
}
