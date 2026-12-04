package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"frostroot/internal/builder"
	"frostroot/internal/deb"
	"frostroot/internal/deb/debtest"
	"frostroot/internal/pool"
	"frostroot/internal/recipe"
)

// fakeDpkgStatus is the dpkg status file fakeBootstrapper "downloads".
const fakeDpkgStatus = "Package: git\nStatus: install ok installed\nArchitecture: amd64\nVersion: 1:1\n"

// fakeAptIndex is the Packages index fakeBootstrapper leaves in the copied
// apt lists, so that the lock gets a checksum for git.
const fakeAptIndex = "Package: git\nArchitecture: amd64\nVersion: 1:1\nFilename: pool/main/g/git/git_1%3a1_amd64.deb\nSize: 3\nSHA256: 2a8f4e0a1c3c4b0f37dc8b4e0d5a1c23f3c1b6d2a7a5e6e7f8091a2b3c4d5e6f\n"

// fakeBootstrapper writes the files a real bootstrap produces, without
// running mmdebstrap.
type fakeBootstrapper struct {
	runErr       error
	preflightErr error
	dpkgStatus   string                // defaults to fakeDpkgStatus
	pipReport    string                // written where the Python step's download hook says; "" writes none
	logLines     int                   // log events to report besides the measured phase, as mmdebstrap's output would
	lastSpec     builder.BootstrapSpec // zero until Run is called
}

func (f *fakeBootstrapper) Preflight(builder.BootstrapSpec) error {
	return f.preflightErr
}

func (f *fakeBootstrapper) Run(_ context.Context, spec builder.BootstrapSpec) error {
	f.lastSpec = spec
	if f.runErr != nil {
		return f.runErr
	}
	// Report one measured phase the way the real bootstrapper would.
	spec.Progress.Report(builder.ProgressEvent{Phase: builder.PhaseDownload, Kind: builder.EventPhaseStarted})
	spec.Progress.Report(builder.ProgressEvent{Phase: builder.PhaseDownload, Kind: builder.EventProgress, Done: 14_050_000, Total: 28_100_000, Unit: builder.UnitBytes})
	for line := range f.logLines {
		spec.Progress.Report(builder.ProgressEvent{Phase: builder.PhaseDownload, Kind: builder.EventLogLine, Line: fmt.Sprintf("Get:%d http://archive.ubuntu.com/ubuntu jammy/main amd64 package%d", line+1, line)})
	}
	spec.Progress.Report(builder.ProgressEvent{Phase: builder.PhaseDownload, Kind: builder.EventPhaseFinished})
	if spec.TreeDir != "" {
		// The disk tools tree: a directory, whose records the hooks below
		// ask for as the image's.
		if err := os.MkdirAll(filepath.Join(spec.TreeDir, "usr"), 0o755); err != nil {
			return err
		}
	} else if err := os.WriteFile(spec.TarballPath, []byte("tar"), 0o644); err != nil {
		return err
	}
	dpkgStatus := f.dpkgStatus
	if dpkgStatus == "" {
		dpkgStatus = fakeDpkgStatus
	}
	statusWritten := false
	for _, hook := range spec.CustomizeHooks {
		if listsParent, isCopyOut := strings.CutPrefix(hook, "copy-out /var/lib/apt/lists "); isCopyOut {
			listsDir := filepath.Join(strings.Trim(listsParent, "'"), "lists")
			if err := os.MkdirAll(listsDir, 0o755); err != nil {
				return err
			}
			// Named for the archive and suite of this build, as apt would.
			fields := strings.Fields(spec.SourceLines[0])
			if strings.HasPrefix(fields[1], "[") {
				fields = fields[1:] // a mirror the recipe names, unverified
			}
			_, archive, _ := strings.Cut(fields[1], "://")
			indexName := strings.ReplaceAll(archive, "/", "_") + "_dists_" + fields[2] + "_main_binary-amd64_Packages"
			if err := os.WriteFile(filepath.Join(listsDir, indexName), []byte(fakeAptIndex), 0o644); err != nil {
				return err
			}
		}
		if statesDestination, isDownload := strings.CutPrefix(hook, "download /var/lib/apt/extended_states "); isDownload {
			// git was asked for, so apt marked nothing: an empty file.
			if err := os.WriteFile(strings.Trim(statesDestination, "'"), nil, 0o644); err != nil {
				return err
			}
		}
		if statusDestination, isDownload := strings.CutPrefix(hook, "download /var/lib/dpkg/status "); isDownload {
			if err := os.WriteFile(strings.Trim(statusDestination, "'"), []byte(dpkgStatus), 0o644); err != nil {
				return err
			}
			statusWritten = true
		}
		if reportDestination, isDownload := strings.CutPrefix(hook, "download "+builder.PythonReportPath+" "); isDownload && f.pipReport != "" {
			if err := os.WriteFile(strings.Trim(reportDestination, "'"), []byte(f.pipReport), 0o644); err != nil {
				return err
			}
		}
	}
	if !statusWritten {
		return errors.New("no download hook for the dpkg status file")
	}
	return nil
}

// bootstrapRan reports whether the build reached the bootstrapper's Run.
func (f *fakeBootstrapper) bootstrapRan() bool {
	return f.lastSpec.Suite != ""
}

// fakeToolRunner stands in for bubblewrap: it makes the files truncate
// would, so that a disk build has an image to place, and removes the tree.
type fakeToolRunner struct {
	runs []builder.ToolRun
}

func (f *fakeToolRunner) Preflight(context.Context) error { return nil }

func (f *fakeToolRunner) Run(_ context.Context, run builder.ToolRun) error {
	f.runs = append(f.runs, run)
	if run.Tool != "truncate" || len(run.Args) != 3 {
		return nil
	}
	path := filepath.Join(run.WorkDir, run.Args[2])
	size, err := strconv.ParseInt(run.Args[1], 10, 64)
	if err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := makeSparse(file); err != nil {
		_ = file.Close() // already failed; that error is the one returned
		return err
	}
	if err := file.Truncate(size); err != nil {
		_ = file.Close() // already failed; that error is the one returned
		return err
	}
	return file.Close()
}

func (f *fakeToolRunner) RemoveTree(_ context.Context, dir string) error { return os.RemoveAll(dir) }

// newBuildApp returns an App that builds the recipe in recipeDir with
// bootstrapper, on Linux, outside WSL, with its work root and its hold root
// in temporary directories.
func newBuildApp(t *testing.T, recipeDir string, bootstrapper builder.Bootstrapper, stdout, stderr *bytes.Buffer) *App {
	t.Helper()
	cacheDir := t.TempDir()
	return &App{
		Stdout:    stdout,
		Stderr:    stderr,
		RecipeDir: recipeDir,
		GOOS:      "linux",
		Getenv: func(name string) string {
			if name == "XDG_CACHE_HOME" {
				return cacheDir
			}
			return ""
		},
		WSLPath:  func(string) (string, error) { return "", errors.New("not running under WSL") },
		Builder:  &builder.Builder{Bootstrapper: bootstrapper, Tools: &fakeToolRunner{}},
		holdRoot: t.TempDir(),
	}
}

// fakeFedoraBootstrapper writes what a Fedora build's mkosi and scripts
// would, for one package: the records, the file dnf kept, and the tarball.
type fakeFedoraBootstrapper struct {
	ran          bool
	preflightErr error
}

func (f *fakeFedoraBootstrapper) Preflight(context.Context, builder.FedoraSpec) error {
	return f.preflightErr
}

func (f *fakeFedoraBootstrapper) Run(_ context.Context, spec builder.FedoraSpec) error {
	f.ran = true
	files := map[string]string{
		filepath.Join(spec.ImageOutputDir, "image.installed"): "git-0:2.55.0-1.fc44.x86_64|User|updates|git-2.55.0-1.fc44.src.rpm\n",
		filepath.Join(spec.ImageOutputDir, "image.locations"): "git-0:2.55.0-1.fc44.x86_64|updates|https://m.example/Packages/g/git-2.55.0-1.fc44.x86_64.rpm\n",
		spec.ToolsRecordPath: "dnf5|0|5.4.6.0|1.fc44|x86_64|dnf5-5.4.6.0-1.fc44.src.rpm\n",
		filepath.Join(spec.CacheDir, "cache", "libdnf5", "updates-1", "packages", "git-2.55.0-1.fc44.x86_64.rpm"): "git",
		filepath.Join(spec.CacheDir, "cache", "dnf", "updates-1", "packages", "dnf5-5.4.6.0-1.fc44.x86_64.rpm"):   "dnf5",
		spec.TarballPath: "fedora image",
	}
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func TestBuildFedoraRecipe(t *testing.T) {
	var stdout, stderr bytes.Buffer
	recipeDir := newRecipeDir(t, "fedora.toml")
	app := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &stdout, &stderr)
	fedora := &fakeFedoraBootstrapper{}
	app.Builder = &builder.Builder{Bootstrapper: &fakeBootstrapper{}, Fedora: fedora}
	if exitCode := app.Run([]string{"build", "--plain"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Wrote dist/fedora-lab-fedora-44-amd64.tar.gz") {
		t.Errorf("stdout does not name the Fedora tarball:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "Fedora 44 (amd64)") {
		t.Errorf("progress does not say what it builds:\n%s", stderr.String())
	}
	lock, err := recipe.LoadLock(filepath.Join(recipeDir, "frostroot.lock"))
	if err != nil || lock.Distro != "fedora" || len(lock.Packages) != 1 || len(lock.Tools) != 1 {
		t.Errorf("lock = %+v, %v", lock, err)
	}
}

// newFedoraOfflineRecipeDir builds the Fedora fixture online with the fake,
// in C.UTF-8, which needs no langpack, then vendors what the lock names, as
// frostroot vendor would.
func newFedoraOfflineRecipeDir(t *testing.T) string {
	t.Helper()
	recipeDir := newRecipeDir(t, "fedora.toml")
	recipePath := filepath.Join(recipeDir, "frostroot.toml")
	recipeText, err := os.ReadFile(recipePath)
	if err != nil {
		t.Fatal(err)
	}
	updatedText := strings.Replace(string(recipeText), `lang = "tr_TR.UTF-8"`, `lang = "C.UTF-8"`, 1)
	if updatedText == string(recipeText) {
		t.Fatal("fixture has no locale line to replace")
	}
	if err := os.WriteFile(recipePath, []byte(updatedText), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &stdout, &stderr)
	app.Builder = &builder.Builder{Fedora: &fakeFedoraBootstrapper{}}
	if exitCode := app.Run([]string{"build", "--plain"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr.String())
	}
	vendorDir := filepath.Join(recipeDir, "vendor", "rpms")
	if err := os.MkdirAll(vendorDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"git-2.55.0-1.fc44.x86_64.rpm": "git", "dnf5-5.4.6.0-1.fc44.x86_64.rpm": "dnf5"} {
		if err := os.WriteFile(filepath.Join(vendorDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return recipeDir
}

func TestBuildFedoraRecipeOffline(t *testing.T) {
	recipeDir := newFedoraOfflineRecipeDir(t)
	lockBefore, err := os.ReadFile(filepath.Join(recipeDir, "frostroot.lock"))
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &stdout, &stderr)
	fedora := &fakeFedoraBootstrapper{}
	app.Builder = &builder.Builder{Fedora: fedora}
	if exitCode := app.Run([]string{"build", "--plain", "--offline"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Wrote dist/fedora-lab-fedora-44-amd64.tar.gz (0 MB), rebuilt from frostroot.lock: 1 package, every one as locked.") {
		t.Errorf("stdout does not say what was rebuilt:\n%s", stdout.String())
	}
	for _, wantLine := range []string{"frostroot: building fedora-lab · Fedora 44 (amd64) · vendor/rpms\n", "frostroot: Check the vendored files against frostroot.lock\n", "frostroot: Prepare the local package repository\n", "frostroot: Check the image against frostroot.lock\n"} {
		if !strings.Contains(stderr.String(), wantLine) {
			t.Errorf("stderr lacks %q:\n%s", wantLine, stderr.String())
		}
	}
	if strings.Contains(stderr.String(), "Write frostroot.lock") || strings.Contains(stderr.String(), "Download packages") {
		t.Errorf("an offline build neither downloads nor writes the lock:\n%s", stderr.String())
	}
	if lockAfter, err := os.ReadFile(filepath.Join(recipeDir, "frostroot.lock")); err != nil || string(lockAfter) != string(lockBefore) {
		t.Errorf("the lock must not change: %v", err)
	}
}

func TestBuildFedoraRecipeOfflineNeedsItsVendoredFiles(t *testing.T) {
	recipeDir := newFedoraOfflineRecipeDir(t)
	if err := os.Remove(filepath.Join(recipeDir, "vendor", "rpms", "dnf5-5.4.6.0-1.fc44.x86_64.rpm")); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &stdout, &stderr)
	fedora := &fakeFedoraBootstrapper{}
	app.Builder = &builder.Builder{Fedora: fedora}
	if exitCode := app.Run([]string{"build", "--plain", "--offline"}); exitCode != exitUserError {
		t.Fatalf("exit code = %d, want %d; stderr:\n%s", exitCode, exitUserError, stderr.String())
	}
	if fedora.ran || !strings.Contains(stderr.String(), "the vendored files are incomplete: dnf5-5.4.6.0-1.fc44.x86_64.rpm (missing) in vendor/rpms; run frostroot vendor") {
		t.Errorf("ran = %v; stderr:\n%s", fedora.ran, stderr.String())
	}
}

// TestBuildFedoraRecipeOnAHostThatKeepsMkosiOutIsTheUsersToFix: a kernel
// that keeps mkosi out of its user namespace is fixed with sudo or sysctl.
func TestBuildFedoraRecipeOnAHostThatKeepsMkosiOutIsTheUsersToFix(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, newRecipeDir(t, "fedora.toml"), &fakeBootstrapper{}, &stdout, &stderr)
	fedora := &fakeFedoraBootstrapper{preflightErr: fmt.Errorf("%w: build as root", builder.ErrUserNamespacesRestricted)}
	app.Builder = &builder.Builder{Fedora: fedora}
	if exitCode := app.Run([]string{"build", "--plain"}); exitCode != exitUserError {
		t.Fatalf("exit code = %d, want %d; stderr:\n%s", exitCode, exitUserError, stderr.String())
	}
	if fedora.ran || !strings.Contains(stderr.String(), "keeps mkosi out of its user namespace: build as root") {
		t.Errorf("ran = %v; stderr:\n%s", fedora.ran, stderr.String())
	}
}

// TestBuildFedoraRecipeInsecureSaysWhatStillHolds: what --insecure leaves
// checked is Fedora's key, not Ubuntu's signatures.
func TestBuildFedoraRecipeInsecureSaysWhatStillHolds(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, newRecipeDir(t, "fedora.toml"), &fakeBootstrapper{}, &stdout, &stderr)
	app.Builder = &builder.Builder{Fedora: &fakeFedoraBootstrapper{}}
	if exitCode := app.Run([]string{"build", "--plain", "--insecure"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr.String())
	}
	if !strings.Contains(stderr.String(), "warning: --insecure") || !strings.Contains(stderr.String(), "the Fedora release's own signing key") || strings.Contains(stderr.String(), ".deb") {
		t.Errorf("stderr does not say what --insecure leaves checked on Fedora:\n%s", stderr.String())
	}
}

func TestBuildFedoraRecipeRefusesMirror(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, newRecipeDir(t, "fedora.toml"), &fakeBootstrapper{}, &stdout, &stderr)
	fedora := &fakeFedoraBootstrapper{}
	app.Builder = &builder.Builder{Fedora: fedora}
	if exitCode := app.Run([]string{"build", "--plain", "--mirror", "http://mirror.example/ubuntu"}); exitCode != exitUserError {
		t.Fatalf("exit code = %d, want %d; stderr:\n%s", exitCode, exitUserError, stderr.String())
	}
	if fedora.ran || !strings.Contains(stderr.String(), "--mirror replaces Ubuntu's archive") {
		t.Errorf("ran = %v; stderr:\n%s", fedora.ran, stderr.String())
	}
}

// setRelease replaces the release in a copy of valid.toml.
func setRelease(t *testing.T, recipePath, release string) {
	t.Helper()
	recipeText, err := os.ReadFile(recipePath)
	if err != nil {
		t.Fatal(err)
	}
	updatedText := strings.Replace(string(recipeText), `release = "22.04"`, fmt.Sprintf("release = %q", release), 1)
	if updatedText == string(recipeText) {
		t.Fatal("fixture has no release line to replace")
	}
	if err := os.WriteFile(recipePath, []byte(updatedText), 0o644); err != nil {
		t.Fatal(err)
	}
}

// assertNoLock fails the test if a build left frostroot.lock in recipeDir.
func assertNoLock(t *testing.T, recipeDir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(recipeDir, "frostroot.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed build must not leave frostroot.lock (stat error: %v)", err)
	}
}

// withEnvironment makes app's environment answer name with value, on top of
// what newBuildApp set up.
func withEnvironment(app *App, name, value string) {
	previous := app.Getenv
	app.Getenv = func(variable string) string {
		if variable == name {
			return value
		}
		return previous(variable)
	}
}

func TestBuildSuccess(t *testing.T) {
	recipeDir := newRecipeDir(t, "valid.toml")
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &stdout, &stderr)
	withEnvironment(app, "SOURCE_DATE_EPOCH", "1758067200")
	if exitCode := app.Run([]string{"build"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d, stderr %s", exitCode, stderr.String())
	}
	for _, wantFile := range []string{"frostroot.lock", filepath.Join("dist", "cpp-lab-ubuntu-22.04-amd64.tar.gz")} {
		if _, err := os.Stat(filepath.Join(recipeDir, wantFile)); err != nil {
			t.Error(err)
		}
	}
	for _, wantText := range []string{
		"wsl --import cpp-lab <install-dir> dist/cpp-lab-ubuntu-22.04-amd64.tar.gz",
		"or on a Windows without wsl --import (Windows 10 before version 1903, or a machine with only WSL 1):\n" +
			"  frostroot-windows-amd64.exe import cpp-lab <install-dir> dist/cpp-lab-ubuntu-22.04-amd64.tar.gz\n",
		"frostroot.lock (1 package), frozen at 2025-09-17 00:00:00 UTC\n",
		"frostroot vendor",
	} {
		if !strings.Contains(stdout.String(), wantText) {
			t.Errorf("stdout lacks %q:\n%s", wantText, stdout.String())
		}
	}
	if strings.Contains(stdout.String(), "PowerShell") {
		t.Errorf("no Windows path should be printed without wslpath:\n%s", stdout.String())
	}
	// Without a terminal, progress is plain lines: the phase, then tenths.
	for _, wantLine := range []string{"frostroot: building cpp-lab · Ubuntu 22.04 (jammy, amd64) · http://archive.ubuntu.com/ubuntu\n", "frostroot: Download packages\n", "frostroot:    50%  14.1 MB / 28.1 MB\n", "frostroot: Write frostroot.lock\n", "frostroot: Place tarball\n"} {
		if !strings.Contains(stderr.String(), wantLine) {
			t.Errorf("stderr lacks progress line %q:\n%s", wantLine, stderr.String())
		}
	}
	lock, err := recipe.LoadLock(filepath.Join(recipeDir, "frostroot.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if !lock.HasChecksums() {
		t.Errorf("the lock must record checksums for vendoring: %+v", lock.Packages)
	}
	if lock.SourceDateEpoch != 1758067200 {
		t.Errorf("the lock records source_date_epoch %d, want the environment's", lock.SourceDateEpoch)
	}
	if strings.Contains(stderr.String(), "SOURCE_DATE_EPOCH") {
		t.Errorf("an online build honors the variable and has nothing to note:\n%s", stderr.String())
	}
}

func TestBuildRefusesUnusableSourceDateEpoch(t *testing.T) {
	var stdout, stderr bytes.Buffer
	bootstrapper := &fakeBootstrapper{}
	app := newBuildApp(t, newRecipeDir(t, "valid.toml"), bootstrapper, &stdout, &stderr)
	withEnvironment(app, "SOURCE_DATE_EPOCH", "yesterday")
	if exitCode := app.Run([]string{"build"}); exitCode != exitUserError {
		t.Fatalf("exit code = %d, want %d; stderr %s", exitCode, exitUserError, stderr.String())
	}
	if !strings.Contains(stderr.String(), `"yesterday"`) || !strings.Contains(stderr.String(), "offline build ignores it") {
		t.Errorf("stderr should name the value and say offline builds ignore it:\n%s", stderr.String())
	}
	if bootstrapper.bootstrapRan() {
		t.Error("the bootstrap must not run")
	}
}

// vendorFakePool fills vendor/debs in recipeDir with a real .deb for every
// package of the lock and rewrites the lock's checksums to match, the way a
// vendor run after a build would leave things.
func vendorFakePool(t *testing.T, recipeDir string) recipe.Lockfile {
	t.Helper()
	lockPath := filepath.Join(recipeDir, "frostroot.lock")
	lock, err := recipe.LoadLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	poolDir := filepath.Join(recipeDir, "vendor", "debs")
	if err := os.MkdirAll(poolDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for index, locked := range lock.Packages {
		path := debtest.Build(t, poolDir, filepath.Base(locked.Filename), ".zst", debtest.Control(locked.Name, locked.Version, locked.Arch))
		size, digest, err := deb.SHA256File(path)
		if err != nil {
			t.Fatal(err)
		}
		lock.Packages[index].Size, lock.Packages[index].SHA256 = size, digest
	}
	if err := recipe.SaveLock(lockPath, lock); err != nil {
		t.Fatal(err)
	}
	return lock
}

func TestBuildOffline(t *testing.T) {
	recipeDir := newRecipeDir(t, "valid.toml")
	var stdout, stderr bytes.Buffer
	if exitCode := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &stdout, &stderr).Run([]string{"build"}); exitCode != exitSuccess {
		t.Fatalf("online build: exit code = %d, stderr %s", exitCode, stderr.String())
	}
	vendorFakePool(t, recipeDir)
	lockBefore, err := os.ReadFile(filepath.Join(recipeDir, "frostroot.lock"))
	if err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	bootstrapper := &fakeBootstrapper{}
	app := newBuildApp(t, recipeDir, bootstrapper, &stdout, &stderr)
	withEnvironment(app, "SOURCE_DATE_EPOCH", "1700000000") // ignored: the lock's instant is the input
	if exitCode := app.Run([]string{"build", "--offline"}); exitCode != exitSuccess {
		t.Fatalf("offline build: exit code = %d, stderr %s", exitCode, stderr.String())
	}
	if !bootstrapper.lastSpec.Trusted || len(bootstrapper.lastSpec.SourceLines) != 1 || !strings.HasPrefix(bootstrapper.lastSpec.SourceLines[0], "deb [trusted=yes] copy://") {
		t.Errorf("spec = %+v, want a trusted local repository", bootstrapper.lastSpec)
	}
	lock, err := recipe.LoadLock(filepath.Join(recipeDir, "frostroot.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if bootstrapper.lastSpec.SourceDateEpoch != lock.SourceDateEpoch {
		t.Errorf("mmdebstrap got epoch %d, want the lock's %d", bootstrapper.lastSpec.SourceDateEpoch, lock.SourceDateEpoch)
	}
	for _, wantText := range []string{
		"rebuilt from frostroot.lock: 1 package, every one as locked",
		"Frozen at " + formatInstant(lock.SourceDateEpoch) + ": every offline build of this lock produces this tarball, byte for byte.\n",
		"wsl --import cpp-lab",
	} {
		if !strings.Contains(stdout.String(), wantText) {
			t.Errorf("stdout lacks %q:\n%s", wantText, stdout.String())
		}
	}
	if strings.Contains(stdout.String(), "Wrote frostroot.lock") || strings.Contains(stdout.String(), "frostroot vendor\n") {
		t.Errorf("an offline build writes no lock and needs no vendoring hint:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "note: SOURCE_DATE_EPOCH is set, but an offline build freezes at the lock's instant and ignores it\n") {
		t.Errorf("stderr should note the ignored variable:\n%s", stderr.String())
	}
	if strings.Contains(stderr.String(), "warning") {
		t.Errorf("a lock with an instant deserves no warning:\n%s", stderr.String())
	}
	for _, wantLine := range []string{"frostroot: building cpp-lab · Ubuntu 22.04 (jammy, amd64) · vendor/debs\n", "frostroot: Check the vendored files against frostroot.lock\n", "frostroot: Prepare the local package repository\n", "frostroot: Check the image against frostroot.lock\n"} {
		if !strings.Contains(stderr.String(), wantLine) {
			t.Errorf("stderr lacks %q:\n%s", wantLine, stderr.String())
		}
	}
	if strings.Contains(stderr.String(), "Write frostroot.lock") {
		t.Errorf("an offline build has no lock-writing phase:\n%s", stderr.String())
	}
	lockAfter, err := os.ReadFile(filepath.Join(recipeDir, "frostroot.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if string(lockAfter) != string(lockBefore) {
		t.Error("the lock must not change")
	}
}

func TestBuildOfflineFromAnOldLockWarns(t *testing.T) {
	recipeDir := newRecipeDir(t, "valid.toml")
	var stdout, stderr bytes.Buffer
	if exitCode := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &stdout, &stderr).Run([]string{"build"}); exitCode != exitSuccess {
		t.Fatalf("online build: exit code = %d, stderr %s", exitCode, stderr.String())
	}
	lock := vendorFakePool(t, recipeDir)
	lock.FrostrootVersion = "0.5.0" // a lock from before 0.6 records no instant
	lock.SourceDateEpoch = 0
	if err := recipe.SaveLock(filepath.Join(recipeDir, "frostroot.lock"), lock); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	if exitCode := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &stdout, &stderr).Run([]string{"build", "--offline"}); exitCode != exitSuccess {
		t.Fatalf("offline build: exit code = %d, stderr %s", exitCode, stderr.String())
	}
	if !strings.Contains(stdout.String(), "every one as locked") || strings.Contains(stdout.String(), "byte for byte") {
		t.Errorf("stdout should report the rebuild and promise no byte identity:\n%s", stdout.String())
	}
	for _, wantText := range []string{"warning: frostroot.lock was written before frostroot 0.6", "not byte-identical", "frostroot build online once more, then frostroot vendor"} {
		if !strings.Contains(stderr.String(), wantText) {
			t.Errorf("stderr lacks %q:\n%s", wantText, stderr.String())
		}
	}
}

// TestReportBuildFailureExitCodes: two errors a person can fix exited
// wrong. A certificate that could not be read was missing from the list
// and exited 2, as a failed build; a disk.size too small for the image
// exited 1 but, found after the whole bootstrap, did not say the work
// directory with gigabytes in it was kept.
func TestReportBuildFailureExitCodes(t *testing.T) {
	tests := map[string]struct {
		err          error
		wantExit     int
		wantWorkDir  bool
		wantInStderr string
	}{
		"a certificate that cannot be read": {fmt.Errorf("%w: open certs/corp.pem: permission denied", builder.ErrCertificate), exitUserError, false, "certs/corp.pem"},
		"a disk too small for the image":    {fmt.Errorf("%w: 2G holds less than the image needs", builder.ErrDiskTooSmall), exitUserError, true, "2G holds less"},
		"a host that cannot mount":          {fmt.Errorf("%w: mount: permission denied", builder.ErrCannotMount), exitUserError, true, "mount"},
		"a package cached twice":            {fmt.Errorf("%w: git.rpm from updates is in it twice; remove /c and build again", builder.ErrPackageCacheConflict), exitUserError, true, "remove /c"},
		"a lock that does not parse":        {fmt.Errorf("%w: toml: strict mode: fields in the document are missing in the target struct", pool.ErrBadLock), exitUserError, false, "unusable"},
		"WSL 1":                             {fmt.Errorf("%w; build on Linux or in a WSL 2 distribution", builder.ErrWSL1), exitUserError, false, "frostroot: WSL 1 cannot build an image; build on Linux"},
		"a pool file that cannot be read":   {fmt.Errorf("checking vendor/debs: %w: open vendor/debs/curl_1_amd64.deb: permission denied", pool.ErrPoolRead), exitUserError, false, "cannot read the pool"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			var stderr bytes.Buffer
			app := &App{Stdout: &bytes.Buffer{}, Stderr: &stderr}
			if exitCode := app.reportBuildFailure(test.err, false, recipe.Recipe{}, "", "/var/tmp/frostroot-1000/build-1"); exitCode != test.wantExit {
				t.Errorf("exit code = %d, want %d", exitCode, test.wantExit)
			}
			if got := strings.Contains(stderr.String(), "/var/tmp/frostroot-1000/build-1"); got != test.wantWorkDir {
				t.Errorf("stderr names the kept work directory: %v, want %v:\n%s", got, test.wantWorkDir, stderr.String())
			}
			if !strings.Contains(stderr.String(), test.wantInStderr) {
				t.Errorf("stderr = %q, want it to say %q", stderr.String(), test.wantInStderr)
			}
		})
	}
}

func TestBuildOfflineRefusals(t *testing.T) {
	testCases := []struct {
		name         string
		prepare      func(t *testing.T, recipeDir string)
		args         []string
		wantExit     int
		wantInStderr string
	}{
		{
			name:         "with --mirror",
			prepare:      func(*testing.T, string) {},
			args:         []string{"build", "--offline", "--mirror", "http://mirror.example/ubuntu"},
			wantExit:     exitUserError,
			wantInStderr: "exclude each other",
		},
		{
			name:         "no lock",
			prepare:      func(*testing.T, string) {},
			args:         []string{"build", "--offline"},
			wantExit:     exitUserError,
			wantInStderr: "no frostroot.lock",
		},
		{
			// A lock written by a newer frostroot, or edited by hand: vendor
			// says the person can fix it, and build said the build failed.
			name: "a lock that does not parse",
			prepare: func(t *testing.T, recipeDir string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(recipeDir, "frostroot.lock"), []byte("version = 1\nfield_from_the_future = true\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			args:         []string{"build", "--offline"},
			wantExit:     exitUserError,
			wantInStderr: "unusable frostroot.lock",
		},
		{
			name: "pool missing",
			prepare: func(t *testing.T, recipeDir string) {
				t.Helper()
				var output bytes.Buffer
				if exitCode := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &output, &output).Run([]string{"build"}); exitCode != exitSuccess {
					t.Fatalf("online build failed: %s", output.String())
				}
			},
			args:         []string{"build", "--offline"},
			wantExit:     exitUserError,
			wantInStderr: "run frostroot vendor",
		},
		{
			name: "image differs from the lock",
			prepare: func(t *testing.T, recipeDir string) {
				t.Helper()
				var output bytes.Buffer
				if exitCode := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &output, &output).Run([]string{"build"}); exitCode != exitSuccess {
					t.Fatalf("online build failed: %s", output.String())
				}
				vendorFakePool(t, recipeDir)
			},
			args:         []string{"build", "--offline"},
			wantExit:     exitBuildFailed,
			wantInStderr: "differs from frostroot.lock",
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			recipeDir := newRecipeDir(t, "valid.toml")
			testCase.prepare(t, recipeDir)
			var stdout, stderr bytes.Buffer
			bootstrapper := &fakeBootstrapper{}
			if testCase.wantExit == exitBuildFailed {
				bootstrapper.dpkgStatus = "Package: git\nStatus: install ok installed\nArchitecture: amd64\nVersion: 1:2\n"
			}
			if exitCode := newBuildApp(t, recipeDir, bootstrapper, &stdout, &stderr).Run(testCase.args); exitCode != testCase.wantExit {
				t.Fatalf("exit code = %d, want %d; stderr %s", exitCode, testCase.wantExit, stderr.String())
			}
			if !strings.Contains(stderr.String(), testCase.wantInStderr) {
				t.Errorf("stderr lacks %q:\n%s", testCase.wantInStderr, stderr.String())
			}
			if testCase.wantExit == exitUserError && bootstrapper.bootstrapRan() {
				t.Error("a refused build must not reach the bootstrapper")
			}
		})
	}
}

func TestBuildPrintsWindowsPathUnderWSL(t *testing.T) {
	recipeDir := newRecipeDir(t, "valid.toml")
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &stdout, &stderr)
	var convertedPath string
	app.WSLPath = func(linuxPath string) (string, error) {
		convertedPath = linuxPath
		return `\\wsl.localhost\Ubuntu\home\o'neil\lab\dist\cpp-lab-ubuntu-22.04-amd64.tar.gz`, nil
	}
	if exitCode := app.Run([]string{"build"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d, stderr %s", exitCode, stderr.String())
	}
	if wantPath := filepath.Join(recipeDir, "dist", "cpp-lab-ubuntu-22.04-amd64.tar.gz"); convertedPath != wantPath {
		t.Errorf("WSLPath converted %q, want %q", convertedPath, wantPath)
	}
	// Single-quoted for PowerShell, with the embedded quote doubled.
	wantCommand := `wsl --import cpp-lab <install-dir> '\\wsl.localhost\Ubuntu\home\o''neil\lab\dist\cpp-lab-ubuntu-22.04-amd64.tar.gz'`
	if !strings.Contains(stdout.String(), wantCommand) {
		t.Errorf("stdout lacks %q:\n%s", wantCommand, stdout.String())
	}
	if wantImport := "\n  frostroot-windows-amd64.exe import cpp-lab <install-dir> dist/cpp-lab-ubuntu-22.04-amd64.tar.gz\n"; !strings.Contains(stdout.String(), wantImport) {
		t.Errorf("stdout lacks %q:\n%s", wantImport, stdout.String())
	}
}

func TestBuildWarnsOnEndOfLifeRelease(t *testing.T) {
	recipeDir := newRecipeDir(t, "valid.toml")
	setRelease(t, filepath.Join(recipeDir, "frostroot.toml"), "20.04")
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &stdout, &stderr)
	if exitCode := app.Run([]string{"build"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d, stderr %s", exitCode, stderr.String())
	}
	lowercaseStderr := strings.ToLower(stderr.String())
	for _, wantText := range []string{"20.04", "security", "ubuntu pro"} {
		if !strings.Contains(lowercaseStderr, wantText) {
			t.Errorf("end-of-life warning should mention %q:\n%s", wantText, stderr.String())
		}
	}
	// The advice names every release still in standard support, from the
	// table, so that a new release is offered without editing this text.
	if wantAdvice := "Prefer 22.04, 24.04 or 26.04 unless you specifically need 20.04."; !strings.Contains(stderr.String(), wantAdvice) {
		t.Errorf("end-of-life warning should advise %q:\n%s", wantAdvice, stderr.String())
	}
}

func TestOrList(t *testing.T) {
	testCases := []struct {
		choices []string
		want    string
	}{
		{choices: nil, want: ""},
		{choices: []string{"24.04"}, want: "24.04"},
		{choices: []string{"24.04", "26.04"}, want: "24.04 or 26.04"},
		{choices: []string{"22.04", "24.04", "26.04"}, want: "22.04, 24.04 or 26.04"},
	}
	for _, testCase := range testCases {
		if got := orList(testCase.choices); got != testCase.want {
			t.Errorf("orList(%q) = %q, want %q", testCase.choices, got, testCase.want)
		}
	}
}

func TestBuildDoesNotWarnOnSupportedRelease(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, newRecipeDir(t, "valid.toml"), &fakeBootstrapper{}, &stdout, &stderr)
	if exitCode := app.Run([]string{"build"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d, stderr %s", exitCode, stderr.String())
	}
	if strings.Contains(strings.ToLower(stderr.String()), "warning") {
		t.Errorf("no warning expected for 22.04:\n%s", stderr.String())
	}
}

// TestBuildOutsideLinuxAndWindowsIsRefused: Windows builds in a guest
// (guestbuild_test.go); any other system is refused.
func TestBuildOutsideLinuxAndWindowsIsRefused(t *testing.T) {
	var stdout, stderr bytes.Buffer
	bootstrapper := &fakeBootstrapper{}
	app := newBuildApp(t, newRecipeDir(t, "valid.toml"), bootstrapper, &stdout, &stderr)
	app.GOOS = "darwin"
	if exitCode := app.Run([]string{"build"}); exitCode != exitUserError {
		t.Fatalf("exit code = %d, want %d", exitCode, exitUserError)
	}
	if !strings.Contains(stderr.String(), "requires Linux, or Windows") {
		t.Errorf("message should say where build runs:\n%s", stderr.String())
	}
	if bootstrapper.bootstrapRan() {
		t.Error("the bootstrap must not run")
	}
}

func TestBuildUnwritableOutputIsUserError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write anywhere")
	}
	if runtime.GOOS == "windows" {
		t.Skip("a directory without write permission keeps its owner out on Unix only: Windows lets a file be made in a read-only directory")
	}
	recipeDir := newRecipeDir(t, "valid.toml")
	distDir := filepath.Join(recipeDir, "dist")
	if err := os.Mkdir(distDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(distDir, 0o755); err != nil {
			t.Error(err)
		}
	})
	var stdout, stderr bytes.Buffer
	bootstrapper := &fakeBootstrapper{}
	app := newBuildApp(t, recipeDir, bootstrapper, &stdout, &stderr)
	if exitCode := app.Run([]string{"build"}); exitCode != exitUserError {
		t.Fatalf("exit code = %d, want %d; stderr %s", exitCode, exitUserError, stderr.String())
	}
	if !strings.Contains(stderr.String(), "sudo") {
		t.Errorf("stderr should explain the ownership problem:\n%s", stderr.String())
	}
	if bootstrapper.bootstrapRan() {
		t.Error("the problem must be reported before bootstrapping")
	}
}

func TestBuildPreflightFailuresAreUserErrors(t *testing.T) {
	preflightErrors := []error{
		fmt.Errorf("%w; install it with: sudo apt install mmdebstrap", builder.ErrNoMmdebstrap),
		fmt.Errorf("%w; install it with: sudo apt install mount", builder.ErrNoMount),
		fmt.Errorf("%w at /usr/share/keyrings/ubuntu-archive-keyring.gpg", builder.ErrNoKeyring),
		fmt.Errorf("%w: mkosi, createrepo_c; install with: sudo apt install mkosi createrepo-c", builder.ErrNoFedoraTool),
		fmt.Errorf("%w: this host has mkosi %q, and frostroot builds Fedora with 20.2", builder.ErrMkosiVersion, "25.3"),
		fmt.Errorf("%w: bwrap; install with: sudo apt install bubblewrap", builder.ErrNoDiskTool),
		fmt.Errorf("%w: user.max_user_namespaces is 0", builder.ErrNoUserNamespaces),
		fmt.Errorf("%w; build on Linux or in a WSL 2 distribution", builder.ErrWSL1),
	}
	for _, preflightErr := range preflightErrors {
		t.Run(preflightErr.Error(), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			app := newBuildApp(t, newRecipeDir(t, "valid.toml"), &fakeBootstrapper{preflightErr: preflightErr}, &stdout, &stderr)
			if exitCode := app.Run([]string{"build"}); exitCode != exitUserError {
				t.Fatalf("exit code = %d, want %d", exitCode, exitUserError)
			}
			if !strings.Contains(stderr.String(), preflightErr.Error()) {
				t.Errorf("stderr should carry the explanation:\n%s", stderr.String())
			}
		})
	}
}

// TestBuildOnWSL1SaysSoFirst: on WSL 1 the build exits 1 at once, and after
// its heading the first and only thing it says is that WSL 1 cannot build.
func TestBuildOnWSL1SaysSoFirst(t *testing.T) {
	recipeDir := newRecipeDir(t, "valid.toml")
	var stdout, stderr bytes.Buffer
	refusal := fmt.Errorf("%w; build on Linux or in a WSL 2 distribution and bring the image here", builder.ErrWSL1)
	bootstrapper := &fakeBootstrapper{preflightErr: refusal}
	if exitCode := newBuildApp(t, recipeDir, bootstrapper, &stdout, &stderr).Run([]string{"build"}); exitCode != exitUserError {
		t.Fatalf("exit code = %d, want %d; stderr %s", exitCode, exitUserError, stderr.String())
	}
	heading, said, _ := strings.Cut(stderr.String(), "\n")
	if !strings.HasPrefix(heading, "frostroot: building ") {
		t.Errorf("first line on stderr = %q, want the build's heading", heading)
	}
	if want := "frostroot: " + refusal.Error() + "\n"; said != want {
		t.Errorf("stderr after the heading = %q, want only %q", said, want)
	}
	if bootstrapper.bootstrapRan() {
		t.Error("the build bootstrapped on WSL 1")
	}
	assertNoLock(t, recipeDir)
}

func TestBuildWorkRootUnderMntIsUserError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("/mnt/c/cache is a Windows drive as WSL mounts it, and an absolute path only on Linux: on Windows it is no work root at all, and the build went on under \\var\\tmp")
	}
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, newRecipeDir(t, "valid.toml"), &fakeBootstrapper{}, &stdout, &stderr)
	app.Getenv = func(name string) string {
		if name == "XDG_CACHE_HOME" {
			return "/mnt/c/cache"
		}
		return ""
	}
	if exitCode := app.Run([]string{"build"}); exitCode != exitUserError {
		t.Fatalf("exit code = %d, want %d; stderr %s", exitCode, exitUserError, stderr.String())
	}
}

func TestBuildBootstrapFailure(t *testing.T) {
	recipeDir := newRecipeDir(t, "valid.toml")
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, recipeDir, &fakeBootstrapper{runErr: errors.New("mmdebstrap exploded")}, &stdout, &stderr)
	if exitCode := app.Run([]string{"build"}); exitCode != exitBuildFailed {
		t.Fatalf("exit code = %d, want %d; stderr %s", exitCode, exitBuildFailed, stderr.String())
	}
	for _, wantText := range []string{"mmdebstrap exploded", "work directory kept"} {
		if !strings.Contains(stderr.String(), wantText) {
			t.Errorf("stderr lacks %q:\n%s", wantText, stderr.String())
		}
	}
	assertNoLock(t, recipeDir)
}

func TestBuildThatCannotMountIsUserError(t *testing.T) {
	recipeDir := newRecipeDir(t, "valid.toml")
	var stdout, stderr bytes.Buffer
	cannotMount := fmt.Errorf("%w: it said %q", builder.ErrCannotMount, "W: cannot mount because unshare --mount failed")
	app := newBuildApp(t, recipeDir, &fakeBootstrapper{runErr: cannotMount}, &stdout, &stderr)
	if exitCode := app.Run([]string{"build"}); exitCode != exitUserError {
		t.Fatalf("exit code = %d, want %d; stderr %s", exitCode, exitUserError, stderr.String())
	}
	for _, wantText := range []string{cannotMount.Error(), "work directory kept"} {
		if !strings.Contains(stderr.String(), wantText) {
			t.Errorf("stderr lacks %q:\n%s", wantText, stderr.String())
		}
	}
	assertNoLock(t, recipeDir)
}

func TestBuildArchiveTroubleSuggestsMirrorFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	bootstrapper := &fakeBootstrapper{runErr: errors.New("mmdebstrap failed: exit status 1\n" +
		"E: Failed to fetch http://archive.ubuntu.com/ubuntu/dists/jammy/InRelease  Temporary failure resolving 'archive.ubuntu.com'")}
	app := newBuildApp(t, newRecipeDir(t, "valid.toml"), bootstrapper, &stdout, &stderr)
	if exitCode := app.Run([]string{"build"}); exitCode != exitBuildFailed {
		t.Fatalf("exit code = %d, want %d", exitCode, exitBuildFailed)
	}
	for _, wantText := range []string{"--mirror", "http://archive.ubuntu.com/ubuntu"} {
		if !strings.Contains(stderr.String(), wantText) {
			t.Errorf("stderr should name the archive and suggest --mirror, lacks %q:\n%s", wantText, stderr.String())
		}
	}
}

func TestBuildInterrupted(t *testing.T) {
	recipeDir := newRecipeDir(t, "valid.toml")
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, recipeDir, &fakeBootstrapper{runErr: fmt.Errorf("mmdebstrap: %w", context.Canceled)}, &stdout, &stderr)
	if exitCode := app.Run([]string{"build"}); exitCode != exitInterrupted {
		t.Fatalf("exit code = %d, want %d", exitCode, exitInterrupted)
	}
	assertNoLock(t, recipeDir)
	if !strings.Contains(stderr.String(), "work directory kept") {
		t.Errorf("an interrupt keeps the work directory like any failure:\n%s", stderr.String())
	}
}

func TestBuildInvalidRecipeNeverBootstraps(t *testing.T) {
	var stdout, stderr bytes.Buffer
	bootstrapper := &fakeBootstrapper{}
	app := newBuildApp(t, newRecipeDir(t, "bad-user.toml"), bootstrapper, &stdout, &stderr)
	if exitCode := app.Run([]string{"build"}); exitCode != exitUserError {
		t.Fatalf("exit code = %d, want %d", exitCode, exitUserError)
	}
	if bootstrapper.bootstrapRan() {
		t.Error("an invalid recipe must never reach the bootstrapper")
	}
}

func TestBuildWithoutRecipe(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, t.TempDir(), &fakeBootstrapper{}, &stdout, &stderr)
	if exitCode := app.Run([]string{"build"}); exitCode != exitUserError {
		t.Fatalf("exit code = %d, want %d", exitCode, exitUserError)
	}
}

func TestBuildMirrorFlagReachesBuilder(t *testing.T) {
	argumentLists := [][]string{
		{"build", "--mirror", "http://mirror.example/ubuntu"},
		{"build", "--mirror=https://mirror.example/ubuntu"},
	}
	for _, args := range argumentLists {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			bootstrapper := &fakeBootstrapper{}
			var stdout, stderr bytes.Buffer
			app := newBuildApp(t, newRecipeDir(t, "valid.toml"), bootstrapper, &stdout, &stderr)
			if exitCode := app.Run(args); exitCode != exitSuccess {
				t.Fatalf("exit code = %d, stderr %s", exitCode, stderr.String())
			}
			sourceLines := bootstrapper.lastSpec.SourceLines
			if len(sourceLines) != 3 {
				t.Fatalf("source lines = %#v, want 3", sourceLines)
			}
			for _, sourceLine := range sourceLines {
				if !strings.Contains(sourceLine, "mirror.example") {
					t.Errorf("mirror not applied to %q", sourceLine)
				}
			}
		})
	}
}

func TestBuildRejectsInvalidMirror(t *testing.T) {
	// The same rule as a source URL, since the mirror lands in the same deb
	// lines: apt comments out everything after a "#", so a URL ending in one
	// once produced a line with no suite and no components, and brackets
	// would be read as options. Credentials would ship in the image.
	invalidMirrorURLs := []string{
		"ftp://mirror.example/ubuntu", "mirror.example/ubuntu", "http://", "http://mirror.example/ubu ntu",
		"http://mirror.example/ubuntu#", "http://mirror.example/[ubuntu]", "http://user:secret-token@mirror.example/ubuntu",
		// Credentials in a URL that is wrong in another way as well were
		// refused for the other reason, and quoted whole.
		"ftp://user:secret-token@mirror.example/ubuntu", "http://user:secret-token%zz@mirror.example/ubuntu",
	}
	for _, mirrorURL := range invalidMirrorURLs {
		t.Run(mirrorURL, func(t *testing.T) {
			bootstrapper := &fakeBootstrapper{}
			var stdout, stderr bytes.Buffer
			app := newBuildApp(t, newRecipeDir(t, "valid.toml"), bootstrapper, &stdout, &stderr)
			if exitCode := app.Run([]string{"build", "--mirror", mirrorURL}); exitCode != exitUserError {
				t.Fatalf("exit code = %d, want %d", exitCode, exitUserError)
			}
			if bootstrapper.bootstrapRan() {
				t.Error("the bootstrap must not run")
			}
			// The message validate gives a source, so that the flag and the
			// recipe field are refused in the same words.
			if !strings.Contains(stderr.String(), "--mirror") || !strings.Contains(stderr.String(), "invalid source url") {
				t.Errorf("stderr should refuse the mirror as validate refuses a source URL:\n%s", stderr.String())
			}
			if strings.Contains(stderr.String(), "secret-token") {
				t.Errorf("stderr quotes the credentials:\n%s", stderr.String())
			}
		})
	}
}

func TestBuildKeepWorkPrintsWorkDir(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, newRecipeDir(t, "valid.toml"), &fakeBootstrapper{}, &stdout, &stderr)
	if exitCode := app.Run([]string{"build", "--keep-work"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d, stderr %s", exitCode, stderr.String())
	}
	if !strings.Contains(stdout.String()+stderr.String(), "work directory kept") {
		t.Errorf("--keep-work should say where the work directory is:\n%s%s", stdout.String(), stderr.String())
	}
}

func TestBuildRejectsInvalidArguments(t *testing.T) {
	for _, args := range [][]string{{"build", "--bogus"}, {"build", "extra"}} {
		var stdout, stderr bytes.Buffer
		app := newBuildApp(t, newRecipeDir(t, "valid.toml"), &fakeBootstrapper{}, &stdout, &stderr)
		if exitCode := app.Run(args); exitCode != exitUserError {
			t.Errorf("Run(%q) = %d, want %d", args, exitCode, exitUserError)
		}
	}
}

// blockedReader never delivers input, like a terminal nobody types on.
type blockedReader struct{}

func (blockedReader) Read([]byte) (int, error) { select {} }

func TestBuildFullScreenThenPlainSummary(t *testing.T) {
	recipeDir := newRecipeDir(t, "valid.toml")
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &stdout, &stderr)
	app.Stdin = blockedReader{}
	app.IsTerminal = terminalChecker(true)
	app.Getenv = func(name string) string {
		switch name {
		case "XDG_CACHE_HOME":
			return t.TempDir()
		case "TERM":
			return "xterm-256color"
		}
		return ""
	}
	if exitCode := app.Run([]string{"build"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d, stderr %s", exitCode, stderr.String())
	}
	output := stdout.String()
	// The screen ran (alternate screen on, phases drawn) and the plain
	// summary followed it.
	for _, wantText := range []string{"\x1b[?1049h", "Download packages", "Write frostroot.lock", "Wrote frostroot.lock (1 package)", "wsl --import cpp-lab"} {
		if !strings.Contains(output, wantText) {
			t.Errorf("stdout lacks %q", wantText)
		}
	}
	if strings.Contains(stderr.String(), "frostroot: Download packages") {
		t.Error("the full-screen build must not also print plain progress lines")
	}
}

func TestFormatMegabytes(t *testing.T) {
	testCases := []struct {
		sizeInBytes int64
		want        string
	}{
		{sizeInBytes: 0, want: "0 MB"},
		{sizeInBytes: megabyte/2 - 1, want: "0 MB"},
		{sizeInBytes: megabyte / 2, want: "1 MB"},
		{sizeInBytes: 368 * megabyte, want: "368 MB"},
	}
	for _, testCase := range testCases {
		if got := formatMegabytes(testCase.sizeInBytes); got != testCase.want {
			t.Errorf("formatMegabytes(%d) = %q, want %q", testCase.sizeInBytes, got, testCase.want)
		}
	}
}

// failingReader is a terminal whose input cannot be read: the progress
// screen then fails as soon as it starts, and the command has to go on
// without it.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("the terminal's input cannot be read")
}

// TestBuildGoesOnWhenTheScreenFails: a failed screen used to hang frostroot
// for good. The build kept sending progress events into a buffer of 256
// that nothing read any more, blocked in its progress callback once it was
// full, never reached its result, and never saw a signal. The fallback now
// follows the build as --plain would, until it finishes.
func TestBuildGoesOnWhenTheScreenFails(t *testing.T) {
	recipeDir := newRecipeDir(t, "valid.toml")
	var stdout, stderr bytes.Buffer
	// Many more events than the buffer holds, so a fallback that only waited
	// for the result would wait for ever.
	bootstrapper := &fakeBootstrapper{logLines: 1000}
	app := newBuildApp(t, recipeDir, bootstrapper, &stdout, &stderr)
	app.Stdin = failingReader{}
	app.IsTerminal = terminalChecker(true)
	app.Getenv = func(name string) string {
		switch name {
		case "XDG_CACHE_HOME":
			return t.TempDir()
		case "TERM":
			return "xterm-256color"
		}
		return ""
	}

	exitCode := make(chan int, 1)
	go func() { exitCode <- app.Run([]string{"build"}) }()
	select {
	case code := <-exitCode:
		if code != exitSuccess {
			t.Fatalf("exit code = %d, stderr %s", code, stderr.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("build did not return within 30 s after its screen failed: the fallback hung")
	}
	if !strings.Contains(stderr.String(), "waiting for the build without it") {
		t.Fatalf("the screen did not fail, so the fallback was never exercised:\n%s", stderr.String())
	}
	// The build's phases were followed the way --plain follows them.
	if !strings.Contains(stderr.String(), "frostroot: Write frostroot.lock") {
		t.Errorf("stderr lacks the plain progress the fallback prints:\n%s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "Wrote frostroot.lock (1 package)") {
		t.Errorf("stdout lacks the summary:\n%s", stdout.String())
	}
}
