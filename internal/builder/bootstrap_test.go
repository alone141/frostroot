package builder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// createKeyringFile creates a stand-in keyring so that these tests need no
// ubuntu-keyring package on the host.
func createKeyringFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keyring.gpg")
	if err := os.WriteFile(path, []byte("keys"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// createReachableDir returns a temporary directory that mmdebstrap's user
// namespace could enter. t.TempDir makes its parent 0700, so the parents under
// the system temporary directory are opened up.
func createReachableDir(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	systemTempDir := filepath.Clean(os.TempDir())
	for ancestor := directory; strings.HasPrefix(ancestor, systemTempDir+string(filepath.Separator)); ancestor = filepath.Dir(ancestor) {
		if err := os.Chmod(ancestor, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

// createUnreachableDir returns a directory that mmdebstrap's user namespace
// cannot enter, like a 0750 home directory.
func createUnreachableDir(t *testing.T) string {
	t.Helper()
	requireUnix(t, "POSIX permission bits, which make a directory others cannot enter")
	directory := filepath.Join(createReachableDir(t), "closed")
	if err := os.Mkdir(directory, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(directory, 0o750); err != nil {
		t.Fatal(err)
	}
	return directory
}

// runnableSpec returns a spec that Mmdebstrap.Run accepts: a reachable work
// directory and an existing keyring.
func runnableSpec(t *testing.T) BootstrapSpec {
	t.Helper()
	workDir := createReachableDir(t)
	return BootstrapSpec{
		Suite:       "noble",
		TarballPath: filepath.Join(workDir, "image.tar.gz"),
		WorkDir:     workDir,
		Arch:        "amd64",
		KeyringPath: createKeyringFile(t),
	}
}

// commandRecord captures what a recordingRunner was asked to run.
type commandRecord struct {
	runCount    int
	program     string
	args        []string
	environment []string
}

// recordingRunner returns a CommandRunner that records its arguments into
// record instead of running anything.
func recordingRunner(record *commandRecord) CommandRunner {
	return func(_ context.Context, program string, args, environment []string, _, _ io.Writer) error {
		record.runCount++
		record.program = program
		record.args = slices.Clone(args)
		record.environment = slices.Clone(environment)
		return nil
	}
}

// uidFunc returns a CurrentUID function that always reports uid.
func uidFunc(uid int) func() int { return func() int { return uid } }

// kernelFiles returns a ReadFile that reads files, by path, in place of the
// host's /proc/sys, so that a preflight's result does not depend on the
// kernel the tests run on; a path files lacks does not exist.
func kernelFiles(files map[string]string) func(string) ([]byte, error) {
	return func(path string) ([]byte, error) {
		if content, ok := files[path]; ok {
			return []byte(content + "\n"), nil
		}
		return nil, os.ErrNotExist
	}
}

func TestMmdebstrapCommandLine(t *testing.T) {
	bootstrapper := Mmdebstrap{CurrentUID: uidFunc(1000)}
	args, environment := bootstrapper.commandLine(BootstrapSpec{
		Suite:             "jammy",
		SourceLines:       []string{"deb http://a jammy main universe", "deb http://a jammy-updates main universe", "deb http://a jammy-security main universe"},
		Include:           []string{"git", "systemd"},
		CustomizeHooks:    []string{"upload '/w/wsl.conf' /etc/wsl.conf", "download /var/lib/dpkg/status '/w/dpkg-status'"},
		TarballPath:       "/w/image.tar.gz",
		WorkDir:           "/w",
		Arch:              "amd64",
		InstallRecommends: true,
		KeyringPath:       "/k.gpg",
		SourceDateEpoch:   1758067200,
	})
	wantArgs := []string{
		"--verbose",
		"--mode=unshare",
		"--variant=important",
		"--architectures=amd64",
		"--keyring=/k.gpg",
		`--aptopt=Apt::Install-Recommends "true"`,
		"--include=git,systemd",
		"--customize-hook=upload '/w/wsl.conf' /etc/wsl.conf",
		"--customize-hook=download /var/lib/dpkg/status '/w/dpkg-status'",
		// Positional order matters: suite, target, then every source line.
		"jammy",
		"/w/image.tar.gz",
		"deb http://a jammy main universe",
		"deb http://a jammy-updates main universe",
		"deb http://a jammy-security main universe",
	}
	if !slices.Equal(args, wantArgs) {
		t.Errorf("args =\n%s\nwant\n%s", strings.Join(args, "\n"), strings.Join(wantArgs, "\n"))
	}
	requireUnix(t, "slash-separated paths, which TMPDIR in a Linux build's work directory is joined with")
	if wantEnvironment := []string{"TMPDIR=/w/tmp", "SOURCE_DATE_EPOCH=1758067200"}; !slices.Equal(environment, wantEnvironment) {
		t.Errorf("environment = %q, want TMPDIR inside the work directory and the epoch", environment)
	}
}

// TestMmdebstrapCommandLineForATree: the disk tools tree is a directory of
// the essential variant, with its own TMPDIR beside it.
func TestMmdebstrapCommandLineForATree(t *testing.T) {
	args, environment := (&Mmdebstrap{CurrentUID: uidFunc(0)}).commandLine(BootstrapSpec{
		Suite:       "resolute",
		SourceLines: []string{"deb http://a resolute main"},
		Include:     []string{"e2fsprogs", "mtools"},
		Variant:     "essential",
		TreeDir:     "/w/disk-tools/tree",
		WorkDir:     "/w/disk-tools",
		Arch:        "amd64",
		KeyringPath: "/k.gpg",
	})
	wantArgs := []string{
		"--verbose", "--mode=root", "--variant=essential", "--architectures=amd64", "--keyring=/k.gpg",
		"--include=e2fsprogs,mtools",
		"resolute", "/w/disk-tools/tree", "deb http://a resolute main",
	}
	if !slices.Equal(args, wantArgs) {
		t.Errorf("args =\n%s\nwant\n%s", strings.Join(args, "\n"), strings.Join(wantArgs, "\n"))
	}
	requireUnix(t, "slash-separated paths, which TMPDIR in a Linux build's work directory is joined with")
	if want := []string{"TMPDIR=/w/disk-tools/tmp"}; !slices.Equal(environment, want) {
		t.Errorf("environment = %q, want %q", environment, want)
	}
}

// TestMmdebstrapCommandLineSkipsTheReproducibleCleanupForADisk: the step
// that empties machine-id after the last hook is skipped only when asked.
func TestMmdebstrapCommandLineSkipsTheReproducibleCleanupForADisk(t *testing.T) {
	spec := BootstrapSpec{Suite: "resolute", TarballPath: "/w/image.tar", WorkDir: "/w", Arch: "amd64", SkipReproducibleCleanup: true}
	args, _ := (&Mmdebstrap{CurrentUID: uidFunc(1000)}).commandLine(spec)
	if !slices.Contains(args, "--skip=cleanup/reproducible") {
		t.Errorf("args = %q, want the cleanup skipped", args)
	}
	spec.SkipReproducibleCleanup = false
	if args, _ := (&Mmdebstrap{CurrentUID: uidFunc(1000)}).commandLine(spec); slices.Contains(args, "--skip=cleanup/reproducible") {
		t.Errorf("args = %q, want no skip for a WSL image", args)
	}
}

func TestMmdebstrapCommandLineDefaultsAndOptionalFlags(t *testing.T) {
	minimalSpec := BootstrapSpec{Suite: "noble", TarballPath: "/t", WorkDir: "/w", Arch: "amd64"}
	args, environment := (&Mmdebstrap{CurrentUID: uidFunc(1000)}).commandLine(minimalSpec)
	if !slices.Contains(args, "--keyring=/usr/share/keyrings/ubuntu-archive-keyring.gpg") {
		t.Errorf("args = %q, want the Ubuntu archive keyring by default", args)
	}
	joinedArgs := strings.Join(args, " ")
	if strings.Contains(joinedArgs, "Install-Recommends") {
		t.Errorf("args = %q, want no Recommends option when it is off", joinedArgs)
	}
	if strings.Contains(joinedArgs, "--include") {
		t.Errorf("args = %q, want no --include when there is nothing to include", joinedArgs)
	}
	requireUnix(t, "slash-separated paths, which TMPDIR in a Linux build's work directory is joined with")
	if wantEnvironment := []string{"TMPDIR=/w/tmp"}; !slices.Equal(environment, wantEnvironment) {
		t.Errorf("environment = %q, want no SOURCE_DATE_EPOCH when the spec sets none", environment)
	}
}

func TestMmdebstrapPassesHooksInOrder(t *testing.T) {
	spec := BootstrapSpec{Suite: "noble", TarballPath: "/t", WorkDir: "/w", Arch: "amd64", CustomizeHooks: []string{"first", "second", "third"}}
	args, _ := (&Mmdebstrap{CurrentUID: uidFunc(1000)}).commandLine(spec)
	var passedHooks []string
	for _, arg := range args {
		if hook, isHook := strings.CutPrefix(arg, "--customize-hook="); isHook {
			passedHooks = append(passedHooks, hook)
		}
	}
	if !slices.Equal(passedHooks, spec.CustomizeHooks) {
		t.Fatalf("hooks passed = %q, want %q", passedHooks, spec.CustomizeHooks)
	}
}

// TestMmdebstrapKeepsTheBuildsCaInfoOutOfTheImage: mmdebstrap writes every
// --aptopt into the chroot's /etc/apt/apt.conf.d/99mmdebstrap and ships it,
// and CaInfo is a path in this build's work directory. As an --aptopt it put
// the host's scratch path and uid in the image, broke apt there for every
// https source, and made two online builds differ. It goes in by a setup
// hook and comes out again in the last customize hook.
func TestMmdebstrapKeepsTheBuildsCaInfoOutOfTheImage(t *testing.T) {
	spec := BootstrapSpec{
		Suite: "noble", TarballPath: "/t", WorkDir: "/w", Arch: "amd64", InstallRecommends: true,
		CaInfoPath:     "/var/tmp/frostroot-1000/build-3f9a2b/apt-ca-bundle.pem",
		CustomizeHooks: []string{"first", "second"},
	}
	args, _ := (&Mmdebstrap{CurrentUID: uidFunc(1000)}).commandLine(spec)
	var setupHooks, customizeHooks []string
	for _, arg := range args {
		if strings.HasPrefix(arg, "--aptopt=") && strings.Contains(arg, spec.CaInfoPath) {
			t.Errorf("%q is an --aptopt, which mmdebstrap ships in the image", arg)
		}
		if hook, isHook := strings.CutPrefix(arg, "--setup-hook="); isHook {
			setupHooks = append(setupHooks, hook)
		}
		if hook, isHook := strings.CutPrefix(arg, "--customize-hook="); isHook {
			customizeHooks = append(customizeHooks, hook)
		}
	}
	wantSetupHook := `mkdir -p "$1/etc/apt/apt.conf.d" && printf '%s\n' 'Acquire::https::CaInfo "/var/tmp/frostroot-1000/build-3f9a2b/apt-ca-bundle.pem";' > "$1/etc/apt/apt.conf.d/99frostroot-build-ca"`
	if !slices.Equal(setupHooks, []string{wantSetupHook}) {
		t.Errorf("setup hooks =\n%q\nwant\n%q", setupHooks, wantSetupHook)
	}
	// Last, so that whatever a hook does over the network is done by then.
	if wantHooks := []string{"first", "second", `rm -f "$1/etc/apt/apt.conf.d/99frostroot-build-ca"`}; !slices.Equal(customizeHooks, wantHooks) {
		t.Errorf("customize hooks = %q, want %q", customizeHooks, wantHooks)
	}

	// A build that trusts nothing beyond the host's store gets neither hook:
	// its command line is what it was before certificates existed.
	spec.CaInfoPath = ""
	args, _ = (&Mmdebstrap{CurrentUID: uidFunc(1000)}).commandLine(spec)
	if joined := strings.Join(args, "\n"); strings.Contains(joined, "--setup-hook") || strings.Contains(joined, "frostroot-build-ca") {
		t.Errorf("args without a CA bundle =\n%s", joined)
	}
}

// TestAptCaInfoHooksWriteAndRemoveOneFile runs the two hooks the way
// mmdebstrap does, sh -c HOOK exec ROOTDIR, against a directory standing in
// for the chroot. The work directory is not frostroot's to choose, so the
// path is as hostile as a shell allows; Build refuses the characters an apt
// source line cannot carry, and an apostrophe is not one of them.
func TestAptCaInfoHooksWriteAndRemoveOneFile(t *testing.T) {
	for _, caInfoPath := range []string{
		"/var/tmp/frostroot-1000/build-3f9a2b/apt-ca-bundle.pem",
		"/var/tmp/o'brien/$(touch pwned)/`touch pwned`/apt-ca-bundle.pem",
	} {
		root := t.TempDir()
		runHook := func(hook string) {
			t.Helper()
			command := exec.Command("sh", "-c", hook, "exec", root)
			command.Dir = root
			if output, err := command.CombinedOutput(); err != nil {
				t.Fatalf("running %q: %v: %s", hook, err, output)
			}
		}
		// A setup hook runs before anything is installed; the directory is
		// mmdebstrap's to have made, and the hook does not depend on that.
		runHook(aptTrustSetupHook(aptTrustSettings(caInfoPath, false)))
		confPath := filepath.Join(root, filepath.FromSlash(aptBuildTrustConfPath))
		written, err := os.ReadFile(confPath)
		if err != nil {
			t.Fatal(err)
		}
		if want := `Acquire::https::CaInfo "` + caInfoPath + `";` + "\n"; string(written) != want {
			t.Errorf("the setup hook wrote %q, want %q", written, want)
		}
		runHook(aptTrustCleanupHook)
		if _, err := os.Stat(confPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("after the cleanup hook, Stat(%s) = %v, want it gone", confPath, err)
		}
		// Twice is not an error: a hook that fails fails the build.
		runHook(aptTrustCleanupHook)
		if _, err := os.Stat(filepath.Join(root, "pwned")); err == nil {
			t.Error("part of the path was executed as shell")
		}
	}
}

func TestMmdebstrapMode(t *testing.T) {
	testCases := []struct {
		configuredMode string
		currentUID     int
		wantModeArg    string
	}{
		{configuredMode: "", currentUID: 1000, wantModeArg: "--mode=unshare"},
		{configuredMode: "", currentUID: 0, wantModeArg: "--mode=root"},
		{configuredMode: "unshare", currentUID: 0, wantModeArg: "--mode=unshare"},
		{configuredMode: "root", currentUID: 1000, wantModeArg: "--mode=root"},
	}
	for _, testCase := range testCases {
		bootstrapper := Mmdebstrap{Mode: testCase.configuredMode, CurrentUID: uidFunc(testCase.currentUID)}
		args, _ := bootstrapper.commandLine(BootstrapSpec{Suite: "noble", TarballPath: "/t", WorkDir: "/w", Arch: "amd64"})
		if !slices.Contains(args, testCase.wantModeArg) {
			t.Errorf("Mode %q, uid %d: arguments %q lack %q", testCase.configuredMode, testCase.currentUID, args, testCase.wantModeArg)
		}
	}
}

func TestMmdebstrapRunPreparesTMPDIR(t *testing.T) {
	// mmdebstrap(1): in unshare mode TMPDIR must be world-writable and all its
	// ancestors world-executable, because the namespace's root is a
	// subordinate uid and "other" to the user's files.
	var record commandRecord
	spec := runnableSpec(t)
	bootstrapper := Mmdebstrap{CurrentUID: uidFunc(1000), RunCommand: recordingRunner(&record)}
	if err := bootstrapper.Run(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if record.program != "mmdebstrap" || record.runCount != 1 {
		t.Fatalf("recorded %+v, want mmdebstrap to run once", record)
	}
	temporaryDir := filepath.Join(spec.WorkDir, "tmp")
	if !slices.Contains(record.environment, "TMPDIR="+temporaryDir) {
		t.Errorf("environment = %q, want TMPDIR=%s", record.environment, temporaryDir)
	}
	temporaryDirInfo, err := os.Stat(temporaryDir)
	if err != nil {
		t.Fatal(err)
	}
	requireUnix(t, "POSIX permission bits and the sticky bit")
	if mode := temporaryDirInfo.Mode(); mode.Perm() != 0o777 || mode&os.ModeSticky == 0 {
		t.Errorf("TMPDIR mode = %v, want sticky and world-writable", mode)
	}
}

func TestMmdebstrapRunRefusesUnreachableWorkDir(t *testing.T) {
	spec := runnableSpec(t)
	spec.WorkDir = filepath.Join(createUnreachableDir(t), "work")
	if err := os.Mkdir(spec.WorkDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var record commandRecord
	unprivileged := Mmdebstrap{CurrentUID: uidFunc(1000), RunCommand: recordingRunner(&record)}
	err := unprivileged.Run(context.Background(), spec)
	if !errors.Is(err, ErrBadWorkRoot) || !strings.Contains(err.Error(), "XDG_CACHE_HOME") {
		t.Fatalf("Run error = %v, want ErrBadWorkRoot saying how to fix it", err)
	}
	if record.runCount != 0 {
		t.Fatal("mmdebstrap must not run")
	}

	// Root mode has no user namespace, so there is nothing to reach.
	asRoot := Mmdebstrap{CurrentUID: uidFunc(0), RunCommand: recordingRunner(&record)}
	if err := asRoot.Run(context.Background(), spec); err != nil {
		t.Fatalf("Run in root mode: %v", err)
	}
}

func TestCheckReachableFromUserNamespace(t *testing.T) {
	notCreatedYet := filepath.Join(createReachableDir(t), "not", "created", "yet")
	if err := checkReachableFromUserNamespace("mmdebstrap", notCreatedYet); err != nil {
		t.Errorf("missing components are created 0755 later, so they are fine: %v", err)
	}
	unreachableDir := createUnreachableDir(t)
	err := checkReachableFromUserNamespace("mmdebstrap", filepath.Join(unreachableDir, "frostroot"))
	if !errors.Is(err, ErrBadWorkRoot) || !strings.Contains(err.Error(), unreachableDir) {
		t.Errorf("error = %v, want ErrBadWorkRoot naming %s", err, unreachableDir)
	}
}

func TestMmdebstrapRunLogsParsesAndKeepsTail(t *testing.T) {
	recorder := &recordingProgress{}
	bootstrapper := Mmdebstrap{
		CurrentUID: uidFunc(1000),
		RunCommand: func(_ context.Context, _ string, _, _ []string, _, stderr io.Writer) error {
			_, _ = fmt.Fprintln(stderr, "I: running apt-get update...")
			for lineNumber := range 400 {
				_, _ = fmt.Fprintf(stderr, "I: line %03d of chatter that fills the buffer\n", lineNumber)
			}
			_, _ = fmt.Fprintln(stderr, "E: Unable to locate package nosuchpkg")
			return errors.New("exit status 1")
		},
	}
	spec := runnableSpec(t)
	spec.Progress = recorder
	err := bootstrapper.Run(context.Background(), spec)
	if err == nil {
		t.Fatal("Run succeeded, want the command's failure")
	}
	logContent, readErr := os.ReadFile(filepath.Join(spec.WorkDir, LogFileName))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !strings.HasPrefix(string(logContent), "I: running apt-get update...\n") || !strings.HasSuffix(string(logContent), "nosuchpkg\n") {
		t.Errorf("the log file must hold the whole output; got %d bytes starting %q", len(logContent), logContent[:min(40, len(logContent))])
	}
	if started := recorder.ofKind(EventPhaseStarted); len(started) != 1 || started[0].Phase != PhaseUpdateIndex {
		t.Errorf("progress events = %+v, want the update phase started", started)
	}
	if lines := recorder.ofKind(EventLogLine); len(lines) != 402 {
		t.Errorf("log line events = %d, want every line (402)", len(lines))
	}
	message := err.Error()
	if !strings.Contains(message, "nosuchpkg") || !strings.Contains(message, "exit status 1") {
		t.Errorf("error must carry the exit status and the end of the output: %v", err)
	}
	if len(message) > errorTailBytes+200 {
		t.Errorf("error is %d bytes, want the tail bounded to about %d", len(message), errorTailBytes)
	}
	if strings.Contains(message, "line 000") {
		t.Error("the tail should drop the oldest output")
	}
}

func TestMmdebstrapRunInterruptedReportsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	bootstrapper := Mmdebstrap{
		CurrentUID: uidFunc(1000),
		RunCommand: func(context.Context, string, []string, []string, io.Writer, io.Writer) error {
			cancel()
			return errors.New("signal: interrupt")
		},
	}
	if err := bootstrapper.Run(ctx, runnableSpec(t)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want context.Canceled", err)
	}
}

func TestMmdebstrapRunStopsWhenItCannotMount(t *testing.T) {
	testCases := []struct {
		warning     string
		wantInError string // the remedy
	}{
		{"W: cannot execute mount", "sudo apt install --reinstall mount"},
		{"W: cannot mount because CAP_SYS_ADMIN is not in the effective set", "docker run --privileged"},
		{"W: cannot mount because CAP_SYS_ADMIN is not in the bounding set", "build as a normal user"},
		{"W: cannot mount because unshare --mount failed", "CAP_SYS_ADMIN"},
		{"W: skipping mount sysfs", "the lines before it in " + LogFileName},
	}
	for _, testCase := range testCases {
		t.Run(testCase.warning, func(t *testing.T) {
			stopped := false
			bootstrapper := Mmdebstrap{
				CurrentUID: uidFunc(0),
				RunCommand: func(ctx context.Context, _ string, _, _ []string, _, stderr io.Writer) error {
					_, _ = fmt.Fprintln(stderr, testCase.warning)
					select {
					case <-ctx.Done():
						stopped = true
						return errors.New("signal: interrupt")
					case <-time.After(5 * time.Second):
						return nil // gone on to build an image without mounts
					}
				},
			}
			err := bootstrapper.Run(context.Background(), runnableSpec(t))
			if !stopped {
				t.Error("mmdebstrap was not stopped when it said it could not mount")
			}
			if !errors.Is(err, ErrCannotMount) || errors.Is(err, context.Canceled) {
				t.Fatalf("Run error = %v, want ErrCannotMount, which is not an interrupt", err)
			}
			for _, want := range []string{testCase.warning, testCase.wantInError} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Run error = %v, want it to mention %q", err, want)
				}
			}
		})
	}
}

func TestMmdebstrapRunRefusesAnImageInstalledWithoutMounts(t *testing.T) {
	// The stop can land after mmdebstrap has finished, and the image is no
	// better for it.
	bootstrapper := Mmdebstrap{
		CurrentUID: uidFunc(1000),
		RunCommand: func(_ context.Context, _ string, _, _ []string, _, stderr io.Writer) error {
			_, _ = fmt.Fprintln(stderr, "W: skipping mount proc")
			return nil
		},
	}
	if err := bootstrapper.Run(context.Background(), runnableSpec(t)); !errors.Is(err, ErrCannotMount) {
		t.Fatalf("Run error = %v, want ErrCannotMount", err)
	}
}

func TestMmdebstrapTrustedSpecNeedsNoKeyring(t *testing.T) {
	// An offline build's local repository carries [trusted=yes]; frostroot
	// verified its files against the lock, and no keyring is involved.
	var record commandRecord
	bootstrapper := Mmdebstrap{CurrentUID: uidFunc(1000), RunCommand: recordingRunner(&record), LookPath: func(string) (string, error) { return "/usr/bin/mmdebstrap", nil }, ReadFile: kernelFiles(nil)}
	spec := runnableSpec(t)
	spec.Trusted = true
	spec.KeyringPath = ""
	spec.SourceLines = []string{"deb [trusted=yes] copy:///w/pool ./"}
	if err := bootstrapper.Preflight(spec); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if err := bootstrapper.Run(context.Background(), spec); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, arg := range record.args {
		if strings.HasPrefix(arg, "--keyring") {
			t.Errorf("args = %q, want no --keyring for a trusted source", record.args)
		}
	}
	if !slices.Contains(record.args, "deb [trusted=yes] copy:///w/pool ./") {
		t.Errorf("args = %q, want the local repository line", record.args)
	}
}

func TestMmdebstrapRunWithoutKeyring(t *testing.T) {
	var record commandRecord
	bootstrapper := Mmdebstrap{CurrentUID: uidFunc(1000), RunCommand: recordingRunner(&record)}
	spec := runnableSpec(t)
	spec.KeyringPath = filepath.Join(t.TempDir(), "absent.gpg")
	err := bootstrapper.Run(context.Background(), spec)
	if !errors.Is(err, ErrNoKeyring) || !strings.Contains(err.Error(), "ubuntu-keyring") {
		t.Fatalf("Run error = %v, want ErrNoKeyring with an install hint", err)
	}
	if record.runCount != 0 {
		t.Fatal("mmdebstrap must not run without a keyring")
	}
}

func TestMmdebstrapPreflight(t *testing.T) {
	mmdebstrapFound := func(string) (string, error) { return "/usr/bin/mmdebstrap", nil }
	mmdebstrapMissing := func(string) (string, error) { return "", errors.New("not found") }
	mountMissing := func(program string) (string, error) {
		if program == "mount" {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + program, nil
	}
	reachableWorkRoot := filepath.Join(createReachableDir(t), "frostroot") // not created yet

	testCases := []struct {
		name        string
		mode        string // mmdebstrap's --mode; unshare when empty, as for uid 1000
		lookPath    func(string) (string, error)
		kernel      map[string]string // the files under /proc/sys it reads; nil has none
		spec        BootstrapSpec
		unreachable bool // the spec's work directory is made one the namespace cannot enter
		wantError   error
		wantInError string
	}{
		{
			// mmdebstrap failed at once, in its own words, with exit 2.
			name:        "WSL 1",
			lookPath:    mmdebstrapFound,
			kernel:      map[string]string{kernelReleasePath: "4.4.0-17763-Microsoft"},
			spec:        BootstrapSpec{KeyringPath: createKeyringFile(t), WorkDir: reachableWorkRoot},
			wantError:   ErrWSL1,
			wantInError: "build on Linux or in a WSL 2 distribution",
		},
		{
			name:     "WSL 2",
			lookPath: mmdebstrapFound,
			kernel:   map[string]string{kernelReleasePath: "6.6.87.2-microsoft-standard-WSL2", maxUserNamespacesPath: "63353"},
			spec:     BootstrapSpec{KeyringPath: createKeyringFile(t), WorkDir: reachableWorkRoot},
		},
		{
			// Root passed, and the build failed minutes later in systemd's
			// maintainer script: Failed to take /etc/passwd lock.
			name:        "WSL 1 as root",
			mode:        "root",
			lookPath:    mmdebstrapFound,
			kernel:      map[string]string{kernelReleasePath: "4.4.0-17763-Microsoft"},
			spec:        BootstrapSpec{KeyringPath: createKeyringFile(t), WorkDir: reachableWorkRoot},
			wantError:   ErrWSL1,
			wantInError: "wsl --set-version DISTRIBUTION 2",
		},
		{
			// Installing mmdebstrap would not help: WSL 1 is refused first.
			name:      "WSL 1 without mmdebstrap",
			lookPath:  mmdebstrapMissing,
			kernel:    map[string]string{kernelReleasePath: "4.4.0-17763-Microsoft"},
			spec:      BootstrapSpec{KeyringPath: createKeyringFile(t), WorkDir: reachableWorkRoot},
			wantError: ErrWSL1,
		},
		{
			name:        "user namespaces switched off",
			lookPath:    mmdebstrapFound,
			kernel:      map[string]string{kernelReleasePath: "6.8.0-48-generic", maxUserNamespacesPath: "0"},
			spec:        BootstrapSpec{KeyringPath: createKeyringFile(t), WorkDir: reachableWorkRoot},
			wantError:   ErrNoUserNamespaces,
			wantInError: "sudo frostroot build",
		},
		{
			name:        "Debian's switch off",
			lookPath:    mmdebstrapFound,
			kernel:      map[string]string{unprivilegedCloneSwitchPath: "0"},
			spec:        BootstrapSpec{KeyringPath: createKeyringFile(t), WorkDir: reachableWorkRoot},
			wantError:   ErrNoUserNamespaces,
			wantInError: "kernel.unprivileged_userns_clone=1",
		},
		{
			name:        "mmdebstrap missing",
			lookPath:    mmdebstrapMissing,
			spec:        BootstrapSpec{KeyringPath: createKeyringFile(t), WorkDir: reachableWorkRoot},
			wantError:   ErrNoMmdebstrap,
			wantInError: "sudo apt install mmdebstrap",
		},
		{
			// mmdebstrap mounts with mount(8) in a user namespace too.
			name:        "mount missing",
			lookPath:    mountMissing,
			spec:        BootstrapSpec{KeyringPath: createKeyringFile(t), WorkDir: reachableWorkRoot},
			wantError:   ErrNoMount,
			wantInError: "sudo apt install mount",
		},
		{
			name:        "mount missing as root",
			mode:        "root",
			lookPath:    mountMissing,
			spec:        BootstrapSpec{KeyringPath: createKeyringFile(t), WorkDir: reachableWorkRoot},
			wantError:   ErrNoMount,
			wantInError: "sudo apt install mount",
		},
		{
			name:      "keyring missing",
			lookPath:  mmdebstrapFound,
			spec:      BootstrapSpec{KeyringPath: filepath.Join(t.TempDir(), "absent.gpg"), WorkDir: reachableWorkRoot},
			wantError: ErrNoKeyring,
		},
		{
			name:        "work root unreachable",
			lookPath:    mmdebstrapFound,
			spec:        BootstrapSpec{KeyringPath: createKeyringFile(t)},
			unreachable: true,
			wantError:   ErrBadWorkRoot,
		},
		{
			name:     "all fine",
			lookPath: mmdebstrapFound,
			spec:     BootstrapSpec{KeyringPath: createKeyringFile(t), WorkDir: reachableWorkRoot},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			if testCase.unreachable {
				testCase.spec.WorkDir = filepath.Join(createUnreachableDir(t), "frostroot")
			}
			bootstrapper := Mmdebstrap{LookPath: testCase.lookPath, ReadFile: kernelFiles(testCase.kernel), CurrentUID: uidFunc(1000), Mode: testCase.mode}
			err := bootstrapper.Preflight(testCase.spec)
			if testCase.wantError == nil {
				if err != nil {
					t.Fatalf("Preflight error = %v, want none", err)
				}
				return
			}
			if !errors.Is(err, testCase.wantError) {
				t.Fatalf("Preflight error = %v, want %v", err, testCase.wantError)
			}
			if !strings.Contains(err.Error(), testCase.wantInError) {
				t.Errorf("Preflight error = %v, want it to mention %q", err, testCase.wantInError)
			}
		})
	}
}

// synchronizedBuffer lets a test read output while a child process is still
// writing it.
type synchronizedBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (b *synchronizedBuffer) Write(data []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.Write(data)
}

func (b *synchronizedBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.buffer.String()
}

func TestRunInterruptiblySignalsTheWholeProcessGroup(t *testing.T) {
	requireUnix(t, "process groups and SIGINT")
	// mmdebstrap's main process reacts to SIGINT by waiting for its worker,
	// relying on a terminal to deliver Ctrl-C to the whole process group. So
	// canceling must signal the group, or a build stopped with kill, timeout
	// or a service manager runs to the end anyway. And never SIGKILL: in root
	// mode mmdebstrap has proc, sys and dev mounted inside the chroot.
	// TestHelperProcess has the same shape: a main process that notes the
	// signal and waits, and a worker that cleans up. (It is not a shell
	// script: sh starts background jobs with SIGINT ignored, which no trap can
	// undo.)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var output synchronizedBuffer
	runFinished := make(chan error, 1)
	go func() {
		runFinished <- runInterruptibly(ctx, os.Args[0], []string{"-test.run=^TestHelperProcess$"}, []string{"FROSTROOT_HELPER=main"}, &output, &output)
	}()

	startDeadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(output.String(), "ready") {
		if time.Now().After(startDeadline) {
			t.Fatal("the worker never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-runFinished:
		if err == nil {
			t.Fatal("the helper exited 0, want a non-zero exit")
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("still running 10s after cancel, so only the main process was signaled: %q", output.String())
	}
	for _, wantLine := range []string{"main got INT", "worker cleaned up", "main done"} {
		if !strings.Contains(output.String(), wantLine) {
			t.Errorf("output lacks %q; every process must get a catchable SIGINT: %q", wantLine, output.String())
		}
	}
}

// TestHelperProcess is not a real test. TestRunInterruptiblySignalsTheWholeProcessGroup
// runs the test binary as these two processes, selected by FROSTROOT_HELPER.
func TestHelperProcess(*testing.T) {
	interrupts := make(chan os.Signal, 1)
	switch os.Getenv("FROSTROOT_HELPER") {
	case "main":
		signal.Notify(interrupts, os.Interrupt)
		worker := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
		worker.Env = append(os.Environ(), "FROSTROOT_HELPER=worker")
		worker.Stdout, worker.Stderr = os.Stdout, os.Stderr
		if err := worker.Start(); err != nil {
			os.Exit(10)
		}
		workerExited := make(chan struct{})
		go func() {
			_ = worker.Wait() // its exit status is not what the parent test checks
			close(workerExited)
		}()
		for {
			select {
			case <-interrupts:
				fmt.Println("main got INT, waiting for worker")
			case <-workerExited:
				fmt.Println("main done")
				os.Exit(1)
			}
		}
	case "worker":
		signal.Notify(interrupts, os.Interrupt)
		fmt.Println("ready")
		<-interrupts
		time.Sleep(200 * time.Millisecond)
		fmt.Println("worker cleaned up")
		os.Exit(3)
	}
}

func TestRunInterruptiblyPassesEnvironment(t *testing.T) {
	var output bytes.Buffer
	err := runInterruptibly(context.Background(), "sh", []string{"-c", `printf %s "$TMPDIR"`}, []string{"TMPDIR=/work/dir"}, &output, &output)
	if err != nil {
		t.Fatal(err)
	}
	if output.String() != "/work/dir" {
		t.Fatalf("the child saw TMPDIR=%q, want /work/dir", output.String())
	}
}

func TestTailBuffer(t *testing.T) {
	testCases := []struct {
		name     string
		capacity int
		writes   []string
		want     string
	}{
		{name: "keeps the last bytes", capacity: 10, writes: []string{"abc", "defgh", "ijklmnop", "q"}, want: "hijklmnopq"},
		{name: "truncated output starts at a line boundary", capacity: 8, writes: []string{"one\ntwo\nthree\n"}, want: "three\n"},
		{name: "short output is kept whole", capacity: 100, writes: []string{"a\nb\n"}, want: "a\nb\n"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			tail := newTailBuffer(testCase.capacity)
			for _, data := range testCase.writes {
				if _, err := tail.Write([]byte(data)); err != nil {
					t.Fatal(err)
				}
			}
			if got := tail.String(); got != testCase.want {
				t.Fatalf("String() = %q, want %q", got, testCase.want)
			}
		})
	}
}

// TestRunInterruptiblyDropsTheHostsPythonEnvironment: mmdebstrap passes its
// environment on to dpkg's maintainer scripts, and py3compile is Python. A
// PYTHONPYCACHEPREFIX on the build host put 930 caches under a directory
// named after the host into a real image, and the hook's own sweep could do
// nothing about caches the packages wrote.
func TestRunInterruptiblyDropsTheHostsPythonEnvironment(t *testing.T) {
	t.Setenv("PYTHONPYCACHEPREFIX", "/home/builder/.cache/host-bytecode")
	t.Setenv("PYTHONDONTWRITEBYTECODE", "1")
	t.Setenv("PIP_INDEX_URL", "https://nexus.invalid/simple")
	var output bytes.Buffer
	err := runInterruptibly(context.Background(), "sh", []string{"-c", `printf %s "${PYTHONPYCACHEPREFIX-unset}:${PYTHONDONTWRITEBYTECODE-unset}:${PIP_INDEX_URL-unset}:$TMPDIR:$PATH"`}, []string{"TMPDIR=/work/dir"}, &output, &output)
	if err != nil {
		t.Fatal(err)
	}
	// PATH as sh shows the host's, which Git Bash's sh on Windows rewrites
	// into its own form.
	hostPath, err := exec.Command("sh", "-c", `printf %s "$PATH"`).Output()
	if err != nil {
		t.Fatal(err)
	}
	if want := "unset:unset:unset:/work/dir:" + string(hostPath); output.String() != want {
		t.Fatalf("the child saw %q, want %q: nothing of the host's Python, and the rest as it was", output.String(), want)
	}
}
