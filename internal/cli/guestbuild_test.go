package cli

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"frostroot/internal/distro"
	"frostroot/internal/recipe"
	"frostroot/internal/remote"
	"frostroot/internal/transfer"
	"frostroot/internal/vm"
)

// fakeGuestBackend stands in for QEMU on a Windows machine.
type fakeGuestBackend struct {
	checkErr error
	startErr error
	// blockStart makes StartGuest wait for its context, as a guest that
	// has not answered yet does.
	blockStart bool
	guest      *fakeBuildGuest
	started    bool
}

func (b *fakeGuestBackend) CheckHost(context.Context, int64) error { return b.checkErr }

func (b *fakeGuestBackend) StartGuest(ctx context.Context) (remote.GuestSession, error) {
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

// fakeBuildGuest is a build guest whose file system is a temporary
// directory and whose build writes what a finished build of the recipe
// leaves, or exits with status.
type fakeBuildGuest struct {
	t   *testing.T
	dir string
	// lockName, outputName and lock are what a finished build leaves.
	lockName, outputName string
	lock                 recipe.Lockfile
	// status is the build's exit status; lines what it writes to stderr.
	status int
	lines  []string

	args        []string
	environment []remote.Variable
	stops       []remote.StopOptions
	// received is every file sent into the guest, as it was named.
	received []string
}

func (g *fakeBuildGuest) recipeDir() string { return filepath.Join(g.dir, "recipe") }

func (g *fakeBuildGuest) InstallBinary(_ context.Context, binary io.Reader) (string, error) {
	content, err := io.ReadAll(binary)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:]), nil
}

func (g *fakeBuildGuest) SendFiles(ctx context.Context, into remote.GuestDir, stream io.Reader) error {
	directory := g.recipeDir()
	if into == remote.GuestTrustDir {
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
		g.received = append(g.received, file.Name)
	}
	return err
}

func (g *fakeBuildGuest) Build(_ context.Context, args []string, environment []remote.Variable, stderr io.Writer) (int, error) {
	g.args, g.environment = args, environment
	for _, line := range g.lines {
		_, _ = io.WriteString(stderr, line+"\n")
	}
	if g.status != 0 {
		return g.status, nil
	}
	// An offline build reads the lock it was sent and writes none.
	if !slices.Contains(args, "--offline") {
		if err := recipe.SaveLock(filepath.Join(g.recipeDir(), g.lockName), g.lock); err != nil {
			return -1, err
		}
	}
	output := filepath.Join(g.recipeDir(), filepath.FromSlash(g.outputName))
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		return -1, err
	}
	return 0, os.WriteFile(output, []byte("the image the guest built"), 0o644)
}

func (g *fakeBuildGuest) FetchOutputs(ctx context.Context, stream io.Writer) error {
	_, err := transfer.Send(ctx, stream, g.recipeDir(), []string{g.lockName, g.outputName})
	return err
}

func (g *fakeBuildGuest) FetchLogs(ctx context.Context, stream io.Writer) error {
	logDir := filepath.Join(g.dir, "work")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(logDir, "mmdebstrap.log"), []byte("E: failed"), 0o644); err != nil {
		return err
	}
	_, err := transfer.Send(ctx, stream, logDir, []string{"mmdebstrap.log"})
	return err
}

func (g *fakeBuildGuest) Abandon() {}

func (g *fakeBuildGuest) Stop(_ context.Context, options remote.StopOptions) (string, error) {
	g.stops = append(g.stops, options)
	if options.KeepWorkspace {
		return filepath.Join(g.dir, "workspace"), nil
	}
	return "", nil
}

// windowsBuild is an App that builds the recipe of a fixture as on
// Windows, in a fake guest.
type windowsBuild struct {
	app            *App
	backend        *fakeGuestBackend
	guest          *fakeBuildGuest
	recipeDir      string
	stdout, stderr bytes.Buffer
}

// newWindowsBuild returns a build of fixture as frostroot.exe would run
// it, with the Linux frostroot beside it and its pin, and a guest that
// builds it.
func newWindowsBuild(t *testing.T, fixture string) *windowsBuild {
	t.Helper()
	recipeDir := newRecipeDir(t, fixture)
	imageRecipe, err := recipe.Load(filepath.Join(recipeDir, "frostroot.toml"))
	if err != nil {
		t.Fatal(err)
	}
	names, err := guestOutputNames(imageRecipe)
	if err != nil {
		t.Fatal(err)
	}
	family, err := distro.FamilyOf(imageRecipe.Image.Distro)
	if err != nil {
		t.Fatal(err)
	}
	installDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(installDir, linuxBinaryName), []byte("the Linux frostroot"), 0o755); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("the Linux frostroot"))
	guest := &fakeBuildGuest{
		t: t, dir: t.TempDir(), lockName: names[0], outputName: names[1],
		lock: recipe.Lockfile{
			Version: 1, Distro: string(family), Release: imageRecipe.Image.Release, Arch: imageRecipe.Image.Arch,
			FrostrootVersion: "0.16.0", Requested: []string{"git"}, SourceDateEpoch: 1758067200,
			Packages: []recipe.LockPackage{{Name: "git", Version: "1:2.43.0", Arch: "amd64"}},
		},
		lines: []string{"frostroot: building in the guest's words"},
	}
	build := &windowsBuild{backend: &fakeGuestBackend{guest: guest}, guest: guest, recipeDir: recipeDir}
	cacheDir := t.TempDir()
	build.app = &App{
		Stdout:    &build.stdout,
		Stderr:    &build.stderr,
		RecipeDir: recipeDir,
		GOOS:      "windows",
		Getenv: func(name string) string {
			if name == "XDG_CACHE_HOME" {
				return cacheDir
			}
			return ""
		},
		WSLPath:        func(string) (string, error) { return "", errors.New("not running under WSL") },
		executable:     func() (string, error) { return filepath.Join(installDir, "frostroot.exe"), nil },
		linuxBinaryPin: hex.EncodeToString(digest[:]),
		guestBackend:   build.backend,
		holdRoot:       t.TempDir(),

		// An empty store: what the guest trusts is the test's to say.
		windowsRoots: func() ([]*x509.Certificate, error) { return nil, nil },
	}
	return build
}

// output returns everything the build printed.
func (b *windowsBuild) output() string { return b.stdout.String() + b.stderr.String() }

func TestBuildOnWindowsRunsInTheGuest(t *testing.T) {
	build := newWindowsBuild(t, "valid.toml")
	if exitCode := build.app.Run([]string{"build"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d, stderr:\n%s", exitCode, build.stderr.String())
	}
	tarball := filepath.Join(build.recipeDir, "dist", "cpp-lab-ubuntu-22.04-amd64.tar.gz")
	if content, err := os.ReadFile(tarball); err != nil || string(content) != "the image the guest built" {
		t.Errorf("the tarball holds %q, %v", content, err)
	}
	if _, err := recipe.LoadLock(filepath.Join(build.recipeDir, "frostroot.lock")); err != nil {
		t.Errorf("the lock: %v", err)
	}
	for _, want := range []string{
		"Wrote dist/cpp-lab-ubuntu-22.04-amd64.tar.gz",
		"Wrote frostroot.lock (1 package), frozen at 2025-09-17 00:00:00 UTC",
		"wsl --import cpp-lab <install-dir> dist/cpp-lab-ubuntu-22.04-amd64.tar.gz",
		// The Windows path it already has, with no wslpath to ask.
		"or from any directory in PowerShell:\n  wsl --import cpp-lab <install-dir> '" + tarball + "'",
	} {
		if !strings.Contains(build.stdout.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, build.stdout.String())
		}
	}
	for _, want := range []string{
		"frostroot: building cpp-lab in a Linux guest under QEMU\n",
		"frostroot: starting the guest",
		"frostroot: sending the build's 1 file into the guest\n",
		"frostroot: building in the guest's words\n",
		"frostroot: placing the tarball\n",
	} {
		if !strings.Contains(build.stderr.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, build.stderr.String())
		}
	}
	if want := []string{"guest", "build", "--plain"}; !slices.Equal(build.guest.args, want) {
		t.Errorf("the guest ran frostroot %q, want %q", build.guest.args, want)
	}
}

// TestBuildOnWindowsTakesFedoraAndDiskRecipes: every target spike 5 built
// in the guest goes through, Fedora too, which the owner allowed on
// 2026-12-05 with the gap in its bytes stated.
func TestBuildOnWindowsTakesFedoraAndDiskRecipes(t *testing.T) {
	for fixture, wantOutput := range map[string]string{
		"fedora.toml": filepath.Join("dist", "fedora-lab-fedora-44-amd64.tar.gz"),
		"disk.toml":   filepath.Join("dist", "pc-lab-ubuntu-26.04-amd64.img"),
	} {
		build := newWindowsBuild(t, fixture)
		if exitCode := build.app.Run([]string{"build"}); exitCode != exitSuccess {
			t.Fatalf("%s: exit code = %d, stderr:\n%s", fixture, exitCode, build.stderr.String())
		}
		if _, err := os.Stat(filepath.Join(build.recipeDir, wantOutput)); err != nil {
			t.Errorf("%s: %v", fixture, err)
		}
	}
}

// TestBuildUsageStatesWhatAGuestBuildPromises: build's usage says which
// offline builds in the guest are Linux's bytes, and that a Fedora one is
// promised its files but not its bytes, as the README does.
func TestBuildUsageStatesWhatAGuestBuildPromises(t *testing.T) {
	var usage bytes.Buffer
	app := App{Stdout: io.Discard, Stderr: &usage, RecipeDir: t.TempDir(), ReadFile: noHostFile}
	if exitCode := app.Run([]string{"build", "--help"}); exitCode != exitSuccess {
		t.Fatalf("build --help: exit %d", exitCode)
	}
	for _, wantText := range []string{
		"of an Ubuntu WSL image or an Ubuntu disk is the same bytes",
		"A Fedora one holds the same files",
		"is not promised the same bytes",
	} {
		if !strings.Contains(usage.String(), wantText) {
			t.Errorf("build --help lacks %q:\n%s", wantText, usage.String())
		}
	}
}

// TestBuildOnWindowsPassesTheGuestsExitCode: the guest's build exits as it
// would on Linux, and frostroot.exe with it; its logs come back.
func TestBuildOnWindowsPassesTheGuestsExitCode(t *testing.T) {
	for status, want := range map[int]int{1: exitUserError, 2: exitBuildFailed, 130: exitInterrupted, 255: exitBuildFailed} {
		build := newWindowsBuild(t, "valid.toml")
		build.guest.status = status
		build.guest.lines = []string{"frostroot: the guest says why"}
		if exitCode := build.app.Run([]string{"build"}); exitCode != want {
			t.Errorf("a guest build that exited %d: exit code = %d, want %d; stderr:\n%s", status, exitCode, want, build.stderr.String())
		}
		if !strings.Contains(build.stderr.String(), "frostroot: the guest says why\n") {
			t.Errorf("exit %d: the guest's own words were not relayed:\n%s", status, build.stderr.String())
		}
		if !strings.Contains(build.stderr.String(), "the build's logs and the guest's console are in ") {
			t.Errorf("exit %d: where the logs are was not said:\n%s", status, build.stderr.String())
		}
		assertNoLock(t, build.recipeDir)
	}
}

// TestBuildOnWindowsLauncherFailures: each failure of the spec's table
// exits with its code, before or after the guest starts, and writes no
// lock.
func TestBuildOnWindowsLauncherFailures(t *testing.T) {
	cases := []struct {
		name    string
		arrange func(build *windowsBuild)
		want    int
	}{
		{"no QEMU", func(b *windowsBuild) { b.backend.checkErr = fmt.Errorf("%w: test", vm.ErrNoQEMU) }, exitUserError},
		{"another QEMU", func(b *windowsBuild) { b.backend.checkErr = fmt.Errorf("%w: test", vm.ErrQEMUVersion) }, exitUserError},
		{"no guest image", func(b *windowsBuild) { b.backend.checkErr = fmt.Errorf("%w: test", remote.ErrNoGuest) }, exitUserError},
		{"too little free disk", func(b *windowsBuild) { b.backend.checkErr = fmt.Errorf("%w: test", remote.ErrNoRoom) }, exitUserError},
		{"no Linux frostroot", func(b *windowsBuild) {
			b.app.executable = func() (string, error) { return filepath.Join(t.TempDir(), "frostroot.exe"), nil }
		}, exitUserError},
		{"another Linux frostroot", func(b *windowsBuild) { b.app.linuxBinaryPin = strings.Repeat("0", 64) }, exitUserError},
		{"an unusable memory size", func(b *windowsBuild) { withEnvironment(b.app, remote.MemoryVariable, "lots") }, exitUserError},
		{"no answer", func(b *windowsBuild) { b.backend.startErr = fmt.Errorf("%w (10m0s)", remote.ErrNoAnswer) }, exitBuildFailed},
		{"QEMU ended", func(b *windowsBuild) { b.backend.startErr = fmt.Errorf("%w: exit status 1", vm.ErrQEMUExited) }, exitBuildFailed},
		{"the connection lost", func(b *windowsBuild) {
			b.backend.startErr = fmt.Errorf("%w: EOF", remote.ErrConnectionLost)
		}, exitBuildFailed},
		{"a lock of another image", func(b *windowsBuild) { b.guest.lock.Release = "24.04" }, exitBuildFailed},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			build := newWindowsBuild(t, "valid.toml")
			testCase.arrange(build)
			if exitCode := build.app.Run([]string{"build"}); exitCode != testCase.want {
				t.Fatalf("exit code = %d, want %d; stderr:\n%s", exitCode, testCase.want, build.stderr.String())
			}
			assertNoLock(t, build.recipeDir)
		})
	}
}

// TestBuildOnWindowsRewritesALoopbackProxyAndNeverQuotesItsPassword: a
// proxy at the host's loopback reaches the guest at 10.0.2.2, which is
// said; its password goes to the guest's build and is printed nowhere,
// whether the build succeeds or fails.
func TestBuildOnWindowsRewritesALoopbackProxyAndNeverQuotesItsPassword(t *testing.T) {
	for _, status := range []int{0, 2} {
		build := newWindowsBuild(t, "valid.toml")
		build.guest.status = status
		withEnvironment(build.app, "https_proxy", "http://student:s3cret@127.0.0.1:3128")
		build.app.Run([]string{"build"})
		if !strings.Contains(build.stderr.String(), "https_proxy names this machine's loopback, which the guest reaches at 10.0.2.2:3128") {
			t.Errorf("the rewrite was not said:\n%s", build.stderr.String())
		}
		if strings.Contains(build.output(), "s3cret") || strings.Contains(build.output(), "student:") {
			t.Errorf("the proxy's credentials were printed:\n%s", build.output())
		}
		want := []remote.Variable{{Name: "https_proxy", Value: "http://student:s3cret@10.0.2.2:3128"}}
		if !slices.Equal(build.guest.environment, want) {
			t.Errorf("the guest's build got %v, want %v", build.guest.environment, want)
		}
	}
}

// TestBuildOnWindowsInterruptedBeforeTheGuestAnswers: a Ctrl-C during the
// boot exits 130 and writes nothing.
func TestBuildOnWindowsInterruptedBeforeTheGuestAnswers(t *testing.T) {
	build := newWindowsBuild(t, "valid.toml")
	build.backend.blockStart = true
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	build.app.interruptContext = func() (context.Context, context.CancelFunc) { return ctx, cancel }
	if exitCode := build.app.Run([]string{"build"}); exitCode != exitInterrupted {
		t.Fatalf("exit code = %d, want %d; stderr:\n%s", exitCode, exitInterrupted, build.stderr.String())
	}
	if !strings.Contains(build.stderr.String(), "build interrupted; no lock or tarball was written") {
		t.Errorf("stderr:\n%s", build.stderr.String())
	}
	assertNoLock(t, build.recipeDir)
}

func TestBuildOnWindowsKeepWorkSaysWhereTheOverlayIs(t *testing.T) {
	build := newWindowsBuild(t, "valid.toml")
	if exitCode := build.app.Run([]string{"build", "--keep-work"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d, stderr:\n%s", exitCode, build.stderr.String())
	}
	if !strings.Contains(build.stderr.String(), "the guest's overlay is kept at "+filepath.Join(build.guest.dir, "workspace")) {
		t.Errorf("stderr:\n%s", build.stderr.String())
	}
	if !slices.Contains(build.guest.args, "--keep-work") {
		t.Errorf("the guest's build was not given --keep-work: %q", build.guest.args)
	}
}

// TestBuildOnWindowsRefusesWhatTheLinuxBuildRefuses before a guest
// starts: a Fedora recipe with --mirror, and a recipe whose key is
// missing.
func TestBuildOnWindowsRefusesWhatTheLinuxBuildRefuses(t *testing.T) {
	build := newWindowsBuild(t, "fedora.toml")
	if exitCode := build.app.Run([]string{"build", "--mirror", "http://mirror.example/ubuntu"}); exitCode != exitUserError {
		t.Errorf("a Fedora build with --mirror: exit code = %d, want %d", exitCode, exitUserError)
	}
	build = newWindowsBuild(t, "sources.toml")
	if exitCode := build.app.Run([]string{"build"}); exitCode != exitUserError {
		t.Errorf("a recipe without its key: exit code = %d, want %d", exitCode, exitUserError)
	}
	if build.backend.started {
		t.Error("a guest started for a recipe the build refuses")
	}
}

// TestBuildOnWindowsSaysInterruptedOnce: the guest's frostroot says the
// build was interrupted, and frostroot.exe, which relays that line, does
// not say it again; when the guest said nothing, frostroot.exe says it.
func TestBuildOnWindowsSaysInterruptedOnce(t *testing.T) {
	for name, lines := range map[string][]string{
		"the guest says it":                     {"frostroot: build interrupted; no lock or tarball was written"},
		"the guest says mmdebstrap cleans up":   {"frostroot: build interrupted; mmdebstrap is finishing its cleanup on its own, and the work directory is kept"},
		"the guest says nothing of it":          nil,
		"the guest says something else instead": {"frostroot: waiting for mmdebstrap to clean up"},
	} {
		t.Run(name, func(t *testing.T) {
			build := newWindowsBuild(t, "valid.toml")
			build.guest.status = exitInterrupted
			build.guest.lines = lines
			if exitCode := build.app.Run([]string{"build"}); exitCode != exitInterrupted {
				t.Fatalf("exit code = %d, want %d; stderr:\n%s", exitCode, exitInterrupted, build.stderr.String())
			}
			if count := strings.Count(build.stderr.String(), "build interrupted"); count != 1 {
				t.Errorf("\"build interrupted\" said %d times, want once:\n%s", count, build.stderr.String())
			}
			if !strings.Contains(build.stderr.String(), "the build's logs and the guest's console are in ") {
				t.Errorf("where the logs are was not said:\n%s", build.stderr.String())
			}
			assertNoLock(t, build.recipeDir)
		})
	}
}

// newOfflineWindowsBuild returns a Windows build of valid.toml whose
// recipe directory holds a lock, written by an online build on Linux, and
// the pool vendor would leave for it.
func newOfflineWindowsBuild(t *testing.T) *windowsBuild {
	t.Helper()
	build := newWindowsBuild(t, "valid.toml")
	var stdout, stderr bytes.Buffer
	if exitCode := newBuildApp(t, build.recipeDir, &fakeBootstrapper{}, &stdout, &stderr).Run([]string{"build"}); exitCode != exitSuccess {
		t.Fatalf("online build: exit code = %d, stderr %s", exitCode, stderr.String())
	}
	vendorFakePool(t, build.recipeDir)
	if err := os.RemoveAll(filepath.Join(build.recipeDir, "dist")); err != nil {
		t.Fatal(err)
	}
	return build
}

// poolFiles returns the files of build's pool, slash-separated and
// relative to its recipe directory.
func (b *windowsBuild) poolFiles(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(b.recipeDir, "vendor", "debs"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, "vendor/debs/"+entry.Name())
	}
	if len(names) == 0 {
		t.Fatal("the pool is empty")
	}
	return names
}

// TestBuildOnWindowsOfflineSendsThePool: an offline build sends the lock
// and every file of the pool it names into the guest, which builds with
// --offline, and the lock stays as it was.
func TestBuildOnWindowsOfflineSendsThePool(t *testing.T) {
	build := newOfflineWindowsBuild(t)
	lockBefore, err := os.ReadFile(filepath.Join(build.recipeDir, "frostroot.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if exitCode := build.app.Run([]string{"build", "--offline"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d, stderr:\n%s", exitCode, build.stderr.String())
	}
	for _, want := range append([]string{"frostroot.toml", "frostroot.lock"}, build.poolFiles(t)...) {
		if !slices.Contains(build.guest.received, want) {
			t.Errorf("the guest was not sent %s; it got %q", want, build.guest.received)
		}
	}
	if !slices.Contains(build.guest.args, "--offline") {
		t.Errorf("the guest's build was not given --offline: %q", build.guest.args)
	}
	if !strings.Contains(build.stderr.String(), "frostroot: checking the vendored files against frostroot.lock\n") {
		t.Errorf("stderr:\n%s", build.stderr.String())
	}
	lockAfter, err := os.ReadFile(filepath.Join(build.recipeDir, "frostroot.lock"))
	if err != nil || !bytes.Equal(lockAfter, lockBefore) {
		t.Errorf("the lock changed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(build.recipeDir, "dist", "cpp-lab-ubuntu-22.04-amd64.tar.gz")); err != nil {
		t.Error(err)
	}
}

// TestBuildOnWindowsOfflineRefusesAPoolFileChangedOrMissing before the
// guest starts: exit 1, naming the file and frostroot vendor, and nothing
// written. The guest's build would refuse it too, but only after the boot
// and the pool's journey into it.
func TestBuildOnWindowsOfflineRefusesAPoolFileChangedOrMissing(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, poolFile string){
		"changed": func(t *testing.T, poolFile string) {
			t.Helper()
			content, err := os.ReadFile(poolFile)
			if err != nil {
				t.Fatal(err)
			}
			content[len(content)-1] ^= 0xff
			if err := os.WriteFile(poolFile, content, 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"missing": func(t *testing.T, poolFile string) {
			t.Helper()
			if err := os.Remove(poolFile); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			build := newOfflineWindowsBuild(t)
			poolFile := build.poolFiles(t)[0]
			spoil(t, filepath.Join(build.recipeDir, filepath.FromSlash(poolFile)))
			if exitCode := build.app.Run([]string{"build", "--offline"}); exitCode != exitUserError {
				t.Fatalf("exit code = %d, want %d; stderr:\n%s", exitCode, exitUserError, build.stderr.String())
			}
			if build.backend.started {
				t.Error("a guest started for a pool the build refuses")
			}
			for _, want := range []string{path.Base(poolFile), "run frostroot vendor"} {
				if !strings.Contains(build.stderr.String(), want) {
					t.Errorf("stderr lacks %q:\n%s", want, build.stderr.String())
				}
			}
			if _, err := os.Stat(filepath.Join(build.recipeDir, "dist")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("dist/ is there: %v", err)
			}
		})
	}
}

// TestGuestBuildLooksForQEMUBesideTheBinary: the QEMU build on Windows
// runs is looked for in the qemu directory beside this binary too, where
// a release zip puts it, as the App's executable says where that is; a
// program that cannot say looks beside no binary.
func TestGuestBuildLooksForQEMUBesideTheBinary(t *testing.T) {
	binaryDir := filepath.Join(t.TempDir(), "frostroot")
	for name, test := range map[string]struct {
		executable func() (string, error)
		want       string
	}{
		"known":   {func() (string, error) { return filepath.Join(binaryDir, "frostroot.exe"), nil }, binaryDir},
		"unknown": {func() (string, error) { return "", errors.New("no path") }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			app := &App{GOOS: "windows", Getenv: environmentWith(nil), executable: test.executable}
			backend, isQEMU := app.guestBuildBackend(remote.Resources{}).(*remote.QEMUBackend)
			if !isQEMU {
				t.Fatalf("guestBuildBackend = %T, want *remote.QEMUBackend", backend)
			}
			if backend.Finder.BinaryDir != test.want {
				t.Errorf("Finder.BinaryDir = %q, want %q", backend.Finder.BinaryDir, test.want)
			}
		})
	}
}
