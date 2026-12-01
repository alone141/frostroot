package builder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"frostroot/internal/deb"
	"frostroot/internal/deb/debtest"
	"frostroot/internal/distro"
	"frostroot/internal/pool"
	"frostroot/internal/recipe"
)

// newFakeDiskHost returns a host with every program a disk build runs.
func newFakeDiskHost() *fakeHost {
	installed := map[string]bool{}
	for _, tool := range slices.Concat(diskHostTools, unprivilegedDiskHostTools) {
		installed[tool.program] = true
	}
	return &fakeHost{installed: installed, results: map[string]fakeResult{}}
}

func (h *fakeHost) bubblewrap(uid int) *Bubblewrap {
	return &Bubblewrap{RunCommand: h.run, LookPath: h.lookPath, ReadFile: h.readFile, CurrentUID: func() int { return uid }}
}

// TestBubblewrapCommandLine: the tree's /usr and /etc read-only, the work
// directory at /work, an environment of frostroot's alone, and the
// program's arguments after "--", every path an argument of its own
// however hostile.
func TestBubblewrapCommandLine(t *testing.T) {
	requireUnix(t, "slash-separated paths, which bwrap's binds in a Linux build's tree are joined with")
	run := ToolRun{
		TreeDir:         "/var/tmp/frostroot 1000/build-1/disk-tools/tree",
		WorkDir:         "/var/tmp/frostroot 1000/build-1/it's --here",
		Tool:            "mke2fs",
		Args:            []string{"-d", "image.tar", "-E", "hash_seed=1 2", "--unshare-all"},
		SourceDateEpoch: 1758067200,
	}
	args := bubblewrapCommand(run)
	joined := strings.Join(args, "\x00")
	for _, want := range [][]string{
		{"--unshare-all"}, {"--die-with-parent"}, {"--new-session"},
		{"--ro-bind", run.TreeDir + "/usr", "/usr"},
		{"--ro-bind", run.TreeDir + "/etc", "/etc"},
		{"--symlink", "usr/bin", "/bin"}, {"--symlink", "usr/lib64", "/lib64"},
		{"--proc", "/proc"}, {"--dev", "/dev"}, {"--tmpfs", "/tmp"},
		{"--bind", run.WorkDir, "/work"},
		{"--chdir", "/work"},
		{"--clearenv"},
		{"--setenv", "PATH", "/usr/sbin:/usr/bin:/sbin:/bin"},
		{"--setenv", "LC_ALL", "C.UTF-8"},
		{"--setenv", "TZ", "UTC"},
		{"--setenv", "MTOOLS_SKIP_CHECK", "1"},
		{"--setenv", "SOURCE_DATE_EPOCH", "1758067200"},
		{"--", "mke2fs", "-d", "image.tar", "-E", "hash_seed=1 2", "--unshare-all"},
	} {
		if !strings.Contains("\x00"+joined+"\x00", "\x00"+strings.Join(want, "\x00")+"\x00") {
			t.Errorf("bwrap arguments lack %q:\n%q", want, args)
		}
	}
	// The program's own --unshare-all is its argument, not bwrap's: bwrap
	// reads nothing after "--".
	if separator := slices.Index(args, "--"); separator < 0 || args[separator+1] != "mke2fs" || slices.Index(args[:separator], "--clearenv") < 0 {
		t.Errorf("the program must follow \"--\", after bwrap's own options: %q", args)
	}
	if clearenv, setenv := slices.Index(args, "--clearenv"), slices.Index(args, "--setenv"); clearenv > setenv {
		t.Errorf("--clearenv must come before the first --setenv: %q", args)
	}
	var variables []string
	for index, arg := range args {
		if arg == "--setenv" {
			variables = append(variables, args[index+1])
		}
	}
	if want := []string{"PATH", "LC_ALL", "TZ", "MTOOLS_SKIP_CHECK", "SOURCE_DATE_EPOCH"}; !slices.Equal(variables, want) {
		t.Errorf("the environment is %q, want exactly %q", variables, want)
	}
	// Without an instant there is no SOURCE_DATE_EPOCH at all, rather than
	// a zero that every tool would read as 1970.
	run.SourceDateEpoch = 0
	if args := bubblewrapCommand(run); slices.Contains(args, "SOURCE_DATE_EPOCH") {
		t.Errorf("SOURCE_DATE_EPOCH set without an instant: %q", args)
	}
	// A program's own variables come after frostroot's, before "--".
	run.Variables = [][2]string{{"MKE2FS_CONFIG", "/work/mke2fs.conf"}}
	args = bubblewrapCommand(run)
	if index := slices.Index(args, "MKE2FS_CONFIG"); index < 0 || args[index-1] != "--setenv" || args[index+1] != "/work/mke2fs.conf" || index > slices.Index(args, "--") {
		t.Errorf("the program's variable is not set before --: %q", args)
	}
}

func TestBubblewrapRunsTheProgramAndRepeatsItsLastLineOnFailure(t *testing.T) {
	host := newFakeDiskHost()
	host.results["bwrap"] = fakeResult{stdout: "mke2fs 1.47.2 (1-Jan-2025)\n"}
	var stdout, stderr bytes.Buffer
	run := ToolRun{TreeDir: "/tree", WorkDir: "/work dir", Tool: "mke2fs", Args: []string{"-V"}, Stdout: &stdout, Stderr: &stderr}
	if err := host.bubblewrap(1000).Run(context.Background(), run); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if want := "bwrap " + strings.Join(bubblewrapCommand(run), " "); !slices.Equal(host.ran, []string{want}) {
		t.Errorf("ran %q, want %q", host.ran, want)
	}
	if stdout.String() != "mke2fs 1.47.2 (1-Jan-2025)\n" {
		t.Errorf("stdout = %q, want the program's", stdout.String())
	}

	host.results["bwrap"] = fakeResult{stderr: "mke2fs: Pathname can't be converted\nmke2fs: aborting\n", err: errors.New("exit status 1")}
	err := host.bubblewrap(1000).Run(context.Background(), ToolRun{TreeDir: "/tree", WorkDir: "/work", Tool: "mke2fs"})
	if err == nil || !strings.Contains(err.Error(), "mke2fs: exit status 1: mke2fs: aborting") {
		t.Errorf("Run = %v, want the program, the exit status and its last line", err)
	}
	// Discarded output is still read for the error.
	if err := host.bubblewrap(1000).Run(context.Background(), ToolRun{TreeDir: "/tree", WorkDir: "/work", Tool: "mke2fs", Stdout: io.Discard}); err == nil {
		t.Error("Run = nil, want the failure")
	}
}

// TestBubblewrapRunKeepsOneBufferOneWriter: a caller that collects both
// streams in one buffer, as a build does, must hand exec one writer, or the
// stdout goroutine's last read cuts the buffer back to what it held before
// stderr was written. Two buffers stay two writers, stderr's with the tail.
func TestBubblewrapRunKeepsOneBufferOneWriter(t *testing.T) {
	var gotStdout, gotStderr io.Writer
	runner := &Bubblewrap{CurrentUID: uidFunc(1000), RunCommand: func(_ context.Context, _ string, _, _ []string, stdout, stderr io.Writer) error {
		gotStdout, gotStderr = stdout, stderr
		_, _ = io.WriteString(stdout, "out\n")
		_, _ = io.WriteString(stderr, "err\n")
		return errors.New("exit status 1")
	}}
	var both bytes.Buffer
	err := runner.Run(context.Background(), ToolRun{TreeDir: "/tree", WorkDir: "/work", Tool: "mke2fs", Stdout: &both, Stderr: &both})
	if !sameWriter(gotStdout, gotStderr) {
		t.Errorf("one buffer for both streams became two writers, %T and %T", gotStdout, gotStderr)
	}
	if both.String() != "out\nerr\n" || err == nil || !strings.HasSuffix(err.Error(), ": err") {
		t.Errorf("both = %q, err = %v; want both lines, and the last of them in the error", both.String(), err)
	}

	var stdout, stderr bytes.Buffer
	err = runner.Run(context.Background(), ToolRun{TreeDir: "/tree", WorkDir: "/work", Tool: "mke2fs", Stdout: &stdout, Stderr: &stderr})
	if sameWriter(gotStdout, gotStderr) || stdout.String() != "out\n" || stderr.String() != "err\n" || err == nil || !strings.HasSuffix(err.Error(), ": err") {
		t.Errorf("two buffers: stdout = %q, stderr = %q, err = %v; want each stream in its own, the last line of stderr in the error", stdout.String(), stderr.String(), err)
	}
	if sameWriter(nil, nil) || !sameWriter(&both, &both) || sameWriter(&stdout, &stderr) || sameWriter(io.Discard, &both) {
		t.Error("sameWriter tells writers apart by identity")
	}
}

// TestBubblewrapPreflightNamesEveryMissingProgram: one error that says all
// of it, and the one apt line that fixes it. Root maps no subordinate ids,
// so it is not asked for unshare's helpers.
func TestBubblewrapPreflightNamesEveryMissingProgram(t *testing.T) {
	host := newFakeDiskHost()
	for _, program := range []string{"bwrap", "unshare", "newuidmap", "newgidmap"} {
		delete(host.installed, program)
	}
	err := host.bubblewrap(1000).Preflight(context.Background())
	if !errors.Is(err, ErrNoDiskTool) {
		t.Fatalf("Preflight = %v, want ErrNoDiskTool", err)
	}
	if want := "bwrap, unshare, newuidmap, newgidmap; install with: sudo apt install bubblewrap util-linux uidmap"; !strings.Contains(err.Error(), want) {
		t.Errorf("Preflight = %v, want it to end %q", err, want)
	}
	err = host.bubblewrap(0).Preflight(context.Background())
	if !errors.Is(err, ErrNoDiskTool) || !strings.HasSuffix(err.Error(), "bwrap; install with: sudo apt install bubblewrap") {
		t.Errorf("Preflight as root = %v, want only bwrap named", err)
	}
	host.installed["bwrap"] = true
	if err := host.bubblewrap(0).Preflight(context.Background()); err != nil {
		t.Errorf("Preflight as root with bwrap = %v, want nil", err)
	}
	if err := host.bubblewrap(1000).Preflight(context.Background()); !errors.Is(err, ErrNoDiskTool) {
		t.Errorf("Preflight unprivileged without unshare's helpers = %v, want ErrNoDiskTool", err)
	}
	if err := newFakeDiskHost().bubblewrap(1000).Preflight(context.Background()); err != nil {
		t.Errorf("Preflight on a ready host = %v, want nil", err)
	}
	if len(host.ran) != 0 {
		t.Errorf("Preflight ran %q; a host without the programs is refused before anything runs", host.ran)
	}
}

// TestShellCommandLineIsWhatAShellRuns: the line the removal's error gives
// to paste is read as the arguments it names, whatever the work root's path
// holds, and a flag is not quoted for nothing.
func TestShellCommandLineIsWhatAShellRuns(t *testing.T) {
	args := []string{"--map-root-user", "--", "rm", "-rf", "--", "/var/tmp/frostroot 1000/it's $(touch pwned) `touch pwned`/tree", ""}
	line := shellCommandLine("printf", append([]string{`%s\n`}, args...))
	if want := `printf '%s\n' --map-root-user -- rm -rf -- '/var/tmp/frostroot 1000/it'\''s $(touch pwned) `; !strings.HasPrefix(line, want) {
		t.Errorf("line = %q, want it to begin %q", line, want)
	}
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh here")
	}
	command := exec.Command(shell, "-c", line)
	command.Dir = t.TempDir()
	output, err := command.Output()
	if err != nil {
		t.Fatalf("sh -c %q: %v", line, err)
	}
	if want := strings.Join(args, "\n") + "\n"; string(output) != want {
		t.Errorf("sh read %q, want %q", output, want)
	}
	if _, err := os.Stat(filepath.Join(command.Dir, "pwned")); !errors.Is(err, os.ErrNotExist) {
		t.Error("the shell ran what the path holds")
	}
}

// TestBubblewrapPreflightChecksTheUserNamespaces:unprivileged, bwrap and
// unshare run in user namespaces of their own. A kernel that keeps them out
// of those, or an unshare without --map-auto, failed the build at its first
// bwrap, after the image was built, and left a tree of subordinate ids that
// could not be removed.
func TestBubblewrapPreflightChecksTheUserNamespaces(t *testing.T) {
	host := newFakeDiskHost()
	host.restriction = "1"
	err := host.bubblewrap(1000).Preflight(context.Background())
	if !errors.Is(err, ErrUserNamespacesRestricted) || !strings.Contains(err.Error(), "sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0") {
		t.Errorf("Preflight on a restricting kernel = %v, want ErrUserNamespacesRestricted with the way out", err)
	}
	if err := host.bubblewrap(0).Preflight(context.Background()); err != nil {
		t.Errorf("Preflight as root on a restricting kernel = %v, want nil: root makes no user namespace", err)
	}
	if len(host.ran) != 0 {
		t.Errorf("ran %q, want nothing run on a host its kernel's setting refuses, or as root", host.ran)
	}

	host = newFakeDiskHost()
	host.kernel = map[string]string{maxUserNamespacesPath: "0"}
	err = host.bubblewrap(1000).Preflight(context.Background())
	if !errors.Is(err, ErrNoUserNamespaces) || !strings.Contains(err.Error(), "sudo frostroot build") {
		t.Errorf("Preflight on a kernel that makes no user namespaces = %v, want ErrNoUserNamespaces with the way out", err)
	}
	if len(host.ran) != 0 {
		t.Errorf("ran %q, want nothing run on a kernel that makes no user namespaces", host.ran)
	}

	host = newFakeDiskHost()
	host.restriction = "0"
	host.results["unshare"] = fakeResult{stderr: "unshare: unrecognized option '--map-auto'\n", err: errors.New("exit status 1")}
	err = host.bubblewrap(1000).Preflight(context.Background())
	if !errors.Is(err, ErrNoDiskTool) || !strings.Contains(err.Error(), "unrecognized option '--map-auto'") || !strings.Contains(err.Error(), "util-linux 2.38 or newer") {
		t.Errorf("Preflight with an unshare that cannot map = %v, want ErrNoDiskTool with unshare's words and what it needs", err)
	}

	host = newFakeDiskHost()
	if err := host.bubblewrap(1000).Preflight(context.Background()); err != nil {
		t.Fatalf("Preflight on a ready host = %v, want nil", err)
	}
	if want := []string{"unshare --map-root-user --map-auto -- true"}; !slices.Equal(host.ran, want) {
		t.Errorf("ran %q, want %q", host.ran, want)
	}
}

// TestBubblewrapPreflightRefusesWSL1: unprivileged, WSL 1 makes no user
// namespace for bwrap; as root, bwrap failed all the same, after the image
// was built. Missing programs are not named, since installing them would
// not help.
func TestBubblewrapPreflightRefusesWSL1(t *testing.T) {
	for _, uid := range []int{0, 1000} {
		host := newFakeDiskHost()
		host.kernel = map[string]string{kernelReleasePath: "4.4.0-17763-Microsoft"}
		err := host.bubblewrap(uid).Preflight(context.Background())
		if !errors.Is(err, ErrWSL1) || !strings.Contains(err.Error(), "build on Linux or in a WSL 2 distribution") {
			t.Errorf("uid %d: Preflight on WSL 1 = %v, want ErrWSL1 with where to build", uid, err)
		}
		host.installed = map[string]bool{}
		if err := host.bubblewrap(uid).Preflight(context.Background()); !errors.Is(err, ErrWSL1) {
			t.Errorf("uid %d: Preflight on WSL 1 without bwrap = %v, want ErrWSL1", uid, err)
		}
		if len(host.ran) != 0 {
			t.Errorf("uid %d ran %q, want nothing run on WSL 1", uid, host.ran)
		}
	}
}

// TestBubblewrapRemovesTheTreeInTheNamespaceThatMadeIt: unprivileged, the
// tree's files belong to the subordinate ids mmdebstrap mapped, and rm
// runs in a namespace that maps them again; root's rm needs none.
func TestBubblewrapRemovesTheTreeInTheNamespaceThatMadeIt(t *testing.T) {
	requireUnix(t, "slash-separated absolute paths, which a Linux build's tree must be below the root by")
	tree := "/var/tmp/frostroot-1000/build-1/disk tools/tree"
	for _, testCase := range []struct {
		uid  int
		want string
	}{
		{0, "rm -rf -- " + tree},
		{1000, "unshare --map-root-user --map-auto -- rm -rf -- " + tree},
	} {
		host := newFakeDiskHost()
		if err := host.bubblewrap(testCase.uid).RemoveTree(context.Background(), tree); err != nil {
			t.Errorf("uid %d: RemoveTree = %v, want nil", testCase.uid, err)
		}
		if !slices.Equal(host.ran, []string{testCase.want}) {
			t.Errorf("uid %d ran %q, want %q", testCase.uid, host.ran, testCase.want)
		}
	}

	host := newFakeDiskHost()
	host.results["rm"] = fakeResult{stderr: "rm: cannot remove 'tree/usr': Permission denied\n", err: errors.New("exit status 1")}
	err := host.bubblewrap(0).RemoveTree(context.Background(), tree)
	if err == nil || !strings.Contains(err.Error(), "removing "+tree+": exit status 1: rm: cannot remove") {
		t.Errorf("RemoveTree = %v, want rm's own words", err)
	}
	// The tree belongs to ids only the namespace can remove: the error
	// says how.
	host.results["unshare"] = fakeResult{err: errors.New("exit status 1")}
	err = host.bubblewrap(1000).RemoveTree(context.Background(), tree)
	if want := "remove it with: unshare --map-root-user --map-auto -- rm -rf -- '" + tree + "'"; err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("RemoveTree = %v, want it to end %q", err, want)
	}

	// Nothing frostroot did not make under a work directory: a relative
	// path or the root is a bug, and no rm runs for it.
	for _, bad := range []string{"", "tree", "/", "//", "/../"} {
		host := newFakeDiskHost()
		if err := host.bubblewrap(0).RemoveTree(context.Background(), bad); err == nil || len(host.ran) != 0 {
			t.Errorf("RemoveTree(%q) = %v and ran %q, want a refusal and no command", bad, err, host.ran)
		}
	}
}

// sampleToolsDpkgStatus lists two packages of a disk tools tree.
const sampleToolsDpkgStatus = "Package: mtools\nStatus: install ok installed\nArchitecture: amd64\nVersion: 4.0.49-1\n\n" +
	"Package: e2fsprogs\nStatus: install ok installed\nArchitecture: amd64\nVersion: 1.47.2-3ubuntu1\n"

// Checksums the sample tree's apt index records for its packages.
const (
	sampleE2fsprogsSHA256 = "1111111111111111111111111111111111111111111111111111111111111111"
	sampleMtoolsSHA256    = "2222222222222222222222222222222222222222222222222222222222222222"
)

// sampleToolsAptLists returns the Packages index the tree's bootstrap leaves
// in /var/lib/apt/lists, named for jammy as sampleAptLists is, and renamed
// by listsForSpec to the tree's own suite.
func sampleToolsAptLists() map[string]string {
	return map[string]string{
		"archive.ubuntu.com_ubuntu_dists_jammy_main_binary-amd64_Packages": "Package: e2fsprogs\nArchitecture: amd64\nVersion: 1.47.2-3ubuntu1\n" +
			"Filename: pool/main/e/e2fsprogs/e2fsprogs_1.47.2-3ubuntu1_amd64.deb\nSize: 600000\nSHA256: " + sampleE2fsprogsSHA256 + "\n\n" +
			"Package: mtools\nArchitecture: amd64\nVersion: 4.0.49-1\n" +
			"Filename: pool/universe/m/mtools/mtools_4.0.49-1_amd64.deb\nSize: 200000\nSHA256: " + sampleMtoolsSHA256 + "\n",
	}
}

// sampleDiskRecipe is sampleRecipe as a disk recipe: no [wsl], a target.
func sampleDiskRecipe() recipe.Recipe {
	return recipe.Recipe{
		Image:    recipe.Image{Name: "cpp-lab", Release: "24.04", Arch: "amd64", Target: recipe.TargetDisk},
		User:     recipe.User{Name: "student", Sudo: true},
		Locale:   recipe.Locale{Lang: "en_US.UTF-8", Timezone: "Europe/Istanbul"},
		Packages: recipe.Packages{Include: []string{"git", "build-essential", "cmake"}},
	}
}

// fakeToolRunner records what a build asks of the runner, and removes the
// tree as rm would.
type fakeToolRunner struct {
	preflightErr error
	removeErr    error
	// failOn names a tool whose run fails, with runErr.
	failOn string
	runErr error
	// lockPath, when set, is looked for as the tree is removed: a build
	// removes the tree before it places anything.
	lockPath string

	preflighted          bool
	runs                 []ToolRun
	removed              []string
	lockPresentAtRemoval bool
	runsAtRemoval        int // how many tools had run when the tree was removed
}

func (f *fakeToolRunner) Preflight(context.Context) error {
	f.preflighted = true
	return f.preflightErr
}

func (f *fakeToolRunner) Run(_ context.Context, run ToolRun) error {
	f.runs = append(f.runs, run)
	if run.Stderr != nil {
		_, _ = io.WriteString(run.Stderr, run.Tool+"\x20ran\n")
	}
	if f.failOn != "" && run.Tool == f.failOn {
		return f.runErr
	}
	// truncate makes the file the later tools write into, sparse.
	if run.Tool == "truncate" && len(run.Args) == 3 {
		path := filepath.Join(run.WorkDir, run.Args[2])
		size, err := strconv.ParseInt(run.Args[1], 10, 64)
		if err != nil {
			return err
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			return err
		}
		return os.Truncate(path, size)
	}
	return nil
}

func (f *fakeToolRunner) RemoveTree(_ context.Context, dir string) error {
	f.removed = append(f.removed, dir)
	f.runsAtRemoval = len(f.runs)
	if _, err := os.Stat(f.lockPath); f.lockPath != "" && err == nil {
		f.lockPresentAtRemoval = true
	}
	if f.removeErr != nil {
		return f.removeErr
	}
	return os.RemoveAll(dir)
}

// buildDiskWith builds sampleDiskRecipe with bootstrapper, runner and
// options.
func buildDiskWith(bootstrapper Bootstrapper, runner ToolRunner, options Options) (Result, error) {
	return (&Builder{Bootstrapper: bootstrapper, Tools: runner}).Build(context.Background(), sampleDiskRecipe(), options)
}

func TestDiskBuildMakesTheToolsTreeAndRecordsItInTheLock(t *testing.T) {
	options, workRoot := newTestOptions(t)
	recorder := &recordingProgress{}
	options.Progress = recorder
	bootstrapper := &fakeBootstrapper{}
	runner := &fakeToolRunner{lockPath: filepath.Join(options.RecipeDir, LockFileName)}
	result, err := buildDiskWith(bootstrapper, runner, options)
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	if !bootstrapper.treeRan || bootstrapper.runCount != 1 {
		t.Fatalf("the tree ran: %v, the image ran %d times; want both once", bootstrapper.treeRan, bootstrapper.runCount)
	}

	tree := bootstrapper.treeSpec
	resolute, err := distro.Lookup("26.04", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if tree.Suite != "resolute" || !slices.Equal(tree.SourceLines, resolute.SourceLines("")) {
		t.Errorf("the tree is made from %s %q, want 26.04's three pockets", tree.Suite, tree.SourceLines)
	}
	if tree.Variant != "essential" || tree.InstallRecommends || !slices.Equal(tree.Include, DiskToolsPackages) {
		t.Errorf("the tree is variant %q, recommends %v, with %q; want essential, no recommends, the disk tools", tree.Variant, tree.InstallRecommends, tree.Include)
	}
	if tree.KeyringPath != UbuntuArchiveKeyring || tree.Trusted || tree.Arch != "amd64" {
		t.Errorf("the tree spec is %+v, want the archive keyring, untrusted, amd64", tree)
	}
	if tree.SourceDateEpoch <= 0 || tree.SourceDateEpoch != result.SourceDateEpoch {
		t.Errorf("the tree is frozen at %d, the build at %d", tree.SourceDateEpoch, result.SourceDateEpoch)
	}
	if tree.CaInfoPath != "" || tree.Insecure {
		t.Errorf("the tree's apt trusts %q, insecure %v; want the host's store alone", tree.CaInfoPath, tree.Insecure)
	}
	if want := filepath.Join(workRoot, "build-*", "disk-tools"); !matchesGlob(t, want, tree.WorkDir) || tree.TreeDir != filepath.Join(tree.WorkDir, "tree") || tree.TarballPath != "" {
		t.Errorf("the tree's work directory is %q and the tree %q, want %s and tree below it, with no tarball", tree.WorkDir, tree.TreeDir, want)
	}
	if want := diskToolsHooks(filepath.Join(tree.WorkDir, "stage"), filepath.Join(tree.WorkDir, "stage", "dpkg-status"), true); !slices.Equal(tree.CustomizeHooks, want) {
		t.Errorf("the tree's hooks are %q, want %q", tree.CustomizeHooks, want)
	}
	// The image is built as it was, after the tree, for the recipe's own
	// release.
	if image := bootstrapper.lastSpec; image.Suite != "noble" || image.TreeDir != "" || image.Variant != "" || image.TarballPath == "" {
		t.Errorf("the image spec is %+v, want noble, a tarball, the default variant", image)
	}

	lock, err := recipe.LoadLock(result.LockPath)
	if err != nil {
		t.Fatal(err)
	}
	if lock.Target != recipe.TargetDisk {
		t.Errorf("lock target = %q, want disk", lock.Target)
	}
	wantTools := []recipe.LockPackage{
		{Name: "e2fsprogs", Version: "1.47.2-3ubuntu1", Arch: "amd64", SHA256: sampleE2fsprogsSHA256, Size: 600000, Filename: "pool/main/e/e2fsprogs/e2fsprogs_1.47.2-3ubuntu1_amd64.deb"},
		{Name: "mtools", Version: "4.0.49-1", Arch: "amd64", SHA256: sampleMtoolsSHA256, Size: 200000, Filename: "pool/universe/m/mtools/mtools_4.0.49-1_amd64.deb"},
	}
	if !slices.Equal(lock.DiskTools, wantTools) {
		t.Errorf("disk_tools = %+v, want %+v", lock.DiskTools, wantTools)
	}
	if len(lock.Packages) != 2 || lock.Packages[0].Name != "git" {
		t.Errorf("packages = %+v, want the image's own", lock.Packages)
	}

	if !runner.preflighted || !slices.Equal(runner.removed, []string{tree.TreeDir}) || len(runner.runs) == 0 || runner.runsAtRemoval != len(runner.runs) {
		t.Errorf("the runner preflighted %v, removed %q, ran %d tools, %d of them before the removal; want preflighted, the tree removed once after every tool", runner.preflighted, runner.removed, len(runner.runs), runner.runsAtRemoval)
	}
	if runner.lockPresentAtRemoval {
		t.Error("the tree was removed after the lock was placed; it goes before anything lands")
	}
	if result.WorkDir != "" {
		t.Errorf("Result = %+v, want the work directory removed", result)
	}
	var started []Phase
	for _, event := range recorder.ofKind(EventPhaseStarted) {
		started = append(started, event.Phase)
	}
	if want := []Phase{PhaseMakeToolsTree, PhaseAssembleDisk, PhaseWriteLock, PhasePlaceImage}; !slices.Equal(started, want) {
		t.Errorf("phases started = %v, want %v", started, want)
	}
}

// matchesGlob reports whether path matches pattern.
func matchesGlob(t *testing.T, pattern, path string) bool {
	t.Helper()
	matched, err := filepath.Match(pattern, path)
	if err != nil {
		t.Fatal(err)
	}
	return matched
}

func TestWSLBuildMakesNoToolsTree(t *testing.T) {
	options, _ := newTestOptions(t)
	bootstrapper := &fakeBootstrapper{}
	runner := &fakeToolRunner{}
	result, err := (&Builder{Bootstrapper: bootstrapper, Tools: runner}).Build(context.Background(), sampleRecipe(), options)
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	if bootstrapper.treeRan || runner.preflighted || len(runner.removed) != 0 {
		t.Errorf("a WSL build touched the tree: ran %v, preflighted %v, removed %q", bootstrapper.treeRan, runner.preflighted, runner.removed)
	}
	lock, err := recipe.LoadLock(result.LockPath)
	if err != nil {
		t.Fatal(err)
	}
	if lock.Target != "" || lock.DiskTools != nil {
		t.Errorf("a WSL lock names target %q and disk tools %+v; want neither", lock.Target, lock.DiskTools)
	}
}

// TestDiskBuildTrustsWhatTheImageBuildTrusts: apt fetches the tree on the
// host too, so the bundle --ca-bundle and [certificates] give the image's
// apt reaches the tree's, and --insecure as well.
func TestDiskBuildTrustsWhatTheImageBuildTrusts(t *testing.T) {
	options, _ := newTestOptions(t)
	options.ExtraTrustPEM = certificatePEM(t, "Build-only Proxy CA")
	options.Insecure = true
	bootstrapper := &fakeBootstrapper{}
	if _, err := buildDiskWith(bootstrapper, &fakeToolRunner{}, options); err != nil {
		t.Fatalf("Build = %v", err)
	}
	tree := bootstrapper.treeSpec
	if tree.CaInfoPath != filepath.Join(tree.WorkDir, "apt-ca-bundle.pem") || !strings.Contains(bootstrapper.treeCaInfo, string(options.ExtraTrustPEM)) {
		t.Errorf("the tree's apt was pointed at %q holding %d bytes; want the bundle in the tree's work directory, with the extra authority", tree.CaInfoPath, len(bootstrapper.treeCaInfo))
	}
	if !tree.Insecure {
		t.Error("--insecure did not reach the tree's apt")
	}
}

func TestDiskBuildRemovesTheToolsTreeWhenTheImageFails(t *testing.T) {
	options, _ := newTestOptions(t)
	bootstrapper := &fakeBootstrapper{runErr: errors.New("mmdebstrap exploded")}
	runner := &fakeToolRunner{}
	result, err := buildDiskWith(bootstrapper, runner, options)
	if err == nil || !strings.Contains(err.Error(), "mmdebstrap exploded") {
		t.Fatalf("Build = %v, want the image's failure", err)
	}
	if !slices.Equal(runner.removed, []string{bootstrapper.treeSpec.TreeDir}) {
		t.Errorf("removed %q, want the tree", runner.removed)
	}
	if result.WorkDir == "" {
		t.Fatal("a failed build keeps its work directory")
	}
	if _, err := os.Stat(bootstrapper.treeSpec.TreeDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the tree is still there (Stat error %v); only the log stays", err)
	}
	assertNoDiskBuildOutput(t, options)
}

// assertNoDiskBuildOutput fails if a failed disk build left a lock, a
// tarball or a temporary file.
func assertNoDiskBuildOutput(t *testing.T, options Options) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(options.RecipeDir, LockFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a lock was written, or cannot be looked for: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(options.RecipeDir, "dist")); len(entries) != 0 {
		t.Errorf("dist/ holds %v, want nothing", entries)
	}
	assertNoTemporaryFiles(t, options.RecipeDir)
}

func TestDiskBuildFailsWhenTheTreeCannotBeMade(t *testing.T) {
	options, _ := newTestOptions(t)
	bootstrapper := &fakeBootstrapper{treeRunErr: &BootstrapError{Err: errors.New("exit status 1"), Tail: "E: Unable to locate package libarchive13t64"}}
	runner := &fakeToolRunner{}
	result, err := buildDiskWith(bootstrapper, runner, options)
	if err == nil || !strings.Contains(err.Error(), "making the disk tools tree: mmdebstrap failed: exit status 1") {
		t.Fatalf("Build = %v, want the tree's failure with mmdebstrap's words", err)
	}
	var bootstrapErr *BootstrapError
	if !errors.As(err, &bootstrapErr) || bootstrapErr.LogFile != filepath.Join("disk-tools", "mmdebstrap.log") || bootstrapErr.Program != "mmdebstrap" {
		t.Errorf("Build = %#v, want it to name the tree's own log", err)
	}
	if bootstrapper.runCount != 0 {
		t.Error("the image was built after the tree failed")
	}
	// The partial tree mmdebstrap left goes too; the work directory stays.
	if !slices.Equal(runner.removed, []string{bootstrapper.treeSpec.TreeDir}) || result.WorkDir == "" {
		t.Errorf("removed %q, work directory %q; want the tree removed and the directory kept", runner.removed, result.WorkDir)
	}
	assertNoDiskBuildOutput(t, options)
}

func TestDiskBuildFailsWhenTheTreeCannotBeRemoved(t *testing.T) {
	options, _ := newTestOptions(t)
	runner := &fakeToolRunner{removeErr: errors.New("rm: cannot remove 'tree/usr': Permission denied")}
	result, err := buildDiskWith(&fakeBootstrapper{}, runner, options)
	if err == nil || !strings.Contains(err.Error(), "removing the disk tools tree: rm: cannot remove") {
		t.Fatalf("Build = %v, want the removal's failure", err)
	}
	if result.WorkDir == "" {
		t.Error("a failed build keeps its work directory")
	}
	assertNoDiskBuildOutput(t, options)
}

// TestDiskBuildFailingNamesATreeItCannotRemove: a build that failed with a
// tools tree it then could not remove discarded the removal's error, and
// the kept work directory held gigabytes of subordinate ids nobody was told
// about.
func TestDiskBuildFailingNamesATreeItCannotRemove(t *testing.T) {
	options, _ := newTestOptions(t)
	runner := &fakeToolRunner{
		removeErr: errors.New("removing tree: exit status 1; remove it with: unshare --map-root-user --map-auto -- rm -rf -- 'tree'"),
		failOn:    "mke2fs",
		runErr:    errors.New("mke2fs: exit status 1: mke2fs: Could not open image.tar"),
	}
	_, err := buildDiskWith(&fakeBootstrapper{}, runner, options)
	if err == nil || !strings.Contains(err.Error(), "mke2fs: Could not open image.tar") {
		t.Fatalf("Build = %v, want the tool's failure", err)
	}
	if !strings.Contains(err.Error(), "removing the disk tools tree: removing tree: exit status 1; remove it with: unshare") {
		t.Errorf("Build = %v, want the tree it could not remove named, and how to remove it", err)
	}
}

func TestDiskBuildPreflightsTheRunnerBeforeAnyWork(t *testing.T) {
	options, workRoot := newTestOptions(t)
	bootstrapper := &fakeBootstrapper{}
	runner := &fakeToolRunner{preflightErr: fmt.Errorf("%w: bwrap; install with: sudo apt install bubblewrap", ErrNoDiskTool)}
	result, err := buildDiskWith(bootstrapper, runner, options)
	if !errors.Is(err, ErrNoDiskTool) {
		t.Fatalf("Build = %v, want ErrNoDiskTool", err)
	}
	if bootstrapper.treeRan || bootstrapper.runCount != 0 || result.WorkDir != "" {
		t.Errorf("work was done before the preflight failed: tree %v, image %d, work directory %q", bootstrapper.treeRan, bootstrapper.runCount, result.WorkDir)
	}
	assertNotCreated(t, workRoot)
}

func TestDiskBuildRefusesWhatCannotBuildItYet(t *testing.T) {
	options, _ := newTestOptions(t)
	bootstrapper := &fakeBootstrapper{}
	fedoraDisk := sampleDiskRecipe()
	fedoraDisk.Image.Distro, fedoraDisk.Image.Release = "fedora", "44"
	_, err := (&Builder{Bootstrapper: bootstrapper, Fedora: newFakeFedoraBootstrapper(), Tools: &fakeToolRunner{}}).Build(context.Background(), fedoraDisk, options)
	if !errors.Is(err, ErrFedoraOption) || !strings.Contains(err.Error(), "later version") {
		t.Errorf("a Fedora disk build = %v, want ErrFedoraOption saying it comes later", err)
	}
	_, err = (&Builder{Bootstrapper: bootstrapper}).Build(context.Background(), sampleDiskRecipe(), options)
	if err == nil || !strings.Contains(err.Error(), "disk tool runner") {
		t.Errorf("a disk build without a runner = %v, want a refusal naming it", err)
	}
	if bootstrapper.treeRan || bootstrapper.runCount != 0 {
		t.Error("a refused build reached the bootstrapper")
	}
}

func TestToolsTreeProgressRelabelsTheBootstrapsOutput(t *testing.T) {
	recorder := &recordingProgress{}
	progress := toolsTreeProgress{recorder}
	progress.Report(ProgressEvent{Phase: PhaseDownload, Kind: EventPhaseStarted})
	progress.Report(ProgressEvent{Phase: PhaseDownload, Kind: EventProgress, Done: 1, Total: 2, Unit: UnitBytes})
	progress.Report(ProgressEvent{Phase: PhaseDownload, Kind: EventLogLine, Line: "Get:1 http://archive.ubuntu.com/ubuntu resolute InRelease"})
	progress.Report(ProgressEvent{Kind: EventLogFile, Line: "/w/disk-tools/mmdebstrap.log"})
	progress.Report(ProgressEvent{Phase: PhaseDownload, Kind: EventPhaseFinished})
	want := []ProgressEvent{
		{Phase: PhaseMakeToolsTree, Kind: EventLogLine, Line: "Get:1 http://archive.ubuntu.com/ubuntu resolute InRelease"},
		{Kind: EventLogFile, Line: "/w/disk-tools/mmdebstrap.log"},
	}
	if !slices.Equal(recorder.events, want) {
		t.Errorf("events = %+v, want %+v", recorder.events, want)
	}
}

// expectedDiskImagePath is where a build of sampleDiskRecipe places its
// raw image.
func expectedDiskImagePath(options Options) string {
	return filepath.Join(options.RecipeDir, "dist", "cpp-lab-ubuntu-24.04-amd64.img")
}

// writeVendoredDiskLock builds sampleDiskRecipe online with fakes, puts a
// .deb for every package the lock names, the tree's included, into
// vendor/debs, and fixes the lock's checksums to those files.
func writeVendoredDiskLock(t *testing.T, options Options) recipe.Lockfile {
	t.Helper()
	if _, err := buildDiskWith(&fakeBootstrapper{}, &fakeToolRunner{}, options); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(options.RecipeDir, LockFileName)
	lock, err := recipe.LoadLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	poolDir := filepath.Join(options.RecipeDir, "vendor", "debs")
	if err := os.MkdirAll(poolDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, packages := range [][]recipe.LockPackage{lock.Packages, lock.DiskTools} {
		for index, locked := range packages {
			path := debtest.Build(t, poolDir, filepath.Base(locked.Filename), ".zst", debtest.Control(locked.Name, locked.Version, locked.Arch))
			size, digest, err := deb.SHA256File(path)
			if err != nil {
				t.Fatal(err)
			}
			packages[index].Size, packages[index].SHA256 = size, digest
		}
	}
	if err := recipe.SaveLock(lockPath, lock); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(expectedDiskImagePath(options)); err != nil {
		t.Fatal(err)
	}
	return lock
}

// diskOfflineFakeBootstrapper is a fakeBootstrapper that records which
// files each local repository held: the tree's and the image's apart.
type diskOfflineFakeBootstrapper struct {
	fakeBootstrapper
	treeRepositoryFiles, imageRepositoryFiles []string
}

func (f *diskOfflineFakeBootstrapper) Run(ctx context.Context, spec BootstrapSpec) error {
	if len(spec.SourceLines) == 1 {
		repositoryDir := strings.TrimSuffix(strings.TrimPrefix(spec.SourceLines[0], "deb [trusted=yes] copy://"), " ./")
		entries, err := os.ReadDir(repositoryDir)
		if err != nil {
			return err
		}
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		if spec.TreeDir != "" {
			f.treeRepositoryFiles = names
		} else {
			f.imageRepositoryFiles = names
		}
	}
	return f.fakeBootstrapper.Run(ctx, spec)
}

func TestDiskBuildOfflineMakesTheTreeFromThePool(t *testing.T) {
	options, _ := newTestOptions(t)
	lock := writeVendoredDiskLock(t, options)
	lockPath := filepath.Join(options.RecipeDir, LockFileName)
	lockBefore, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	options.Offline = true
	options.ExtraTrustPEM = certificatePEM(t, "Build-only Proxy CA")
	bootstrapper := &diskOfflineFakeBootstrapper{}
	runner := &fakeToolRunner{}
	result, err := buildDiskWith(bootstrapper, runner, options)
	if err != nil {
		t.Fatalf("Build = %v", err)
	}
	tree := bootstrapper.treeSpec
	if !tree.Trusted || tree.KeyringPath != "" || tree.CaInfoPath != "" {
		t.Errorf("an offline tree trusts its own verified repository, no keyring and no bundle: %+v", tree)
	}
	if len(tree.SourceLines) != 1 || tree.SourceLines[0] != "deb [trusted=yes] copy://"+filepath.Join(tree.WorkDir, "pool")+" ./" {
		t.Errorf("SourceLines = %q, want the tree's own local repository", tree.SourceLines)
	}
	if want := []string{"e2fsprogs", "mtools"}; !slices.Equal(tree.Include, want) {
		t.Errorf("Include = %q, want every locked tool, sorted", tree.Include)
	}
	if want := []string{"download /var/lib/dpkg/status '" + filepath.Join(tree.WorkDir, "stage", "dpkg-status") + "'"}; !slices.Equal(tree.CustomizeHooks, want) {
		t.Errorf("hooks = %q, want the status download alone: no apt lists are copied offline", tree.CustomizeHooks)
	}
	if tree.Suite != "resolute" || tree.Variant != "essential" || tree.SourceDateEpoch != lock.SourceDateEpoch {
		t.Errorf("the tree is %s %s frozen at %d, want resolute, essential, the lock's %d", tree.Suite, tree.Variant, tree.SourceDateEpoch, lock.SourceDateEpoch)
	}
	// Each repository holds its own build's files: the image's apt must
	// never see the tree's newer versions.
	slices.Sort(bootstrapper.treeRepositoryFiles)
	if want := []string{"Packages", "Release", "e2fsprogs_1.47.2-3ubuntu1_amd64.deb", "mtools_4.0.49-1_amd64.deb"}; !slices.Equal(bootstrapper.treeRepositoryFiles, want) {
		t.Errorf("the tree's repository held %q, want %q", bootstrapper.treeRepositoryFiles, want)
	}
	slices.Sort(bootstrapper.imageRepositoryFiles)
	if want := []string{"Packages", "Release", "git_1%3a2.34.1-1ubuntu1.11_amd64.deb", "libc6_2.35-0ubuntu3.8_amd64.deb"}; !slices.Equal(bootstrapper.imageRepositoryFiles, want) {
		t.Errorf("the image's repository held %q, want %q", bootstrapper.imageRepositoryFiles, want)
	}
	if !slices.Equal(runner.removed, []string{tree.TreeDir}) {
		t.Errorf("removed %q, want the tree", runner.removed)
	}
	lockAfter, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(lockAfter) != string(lockBefore) {
		t.Error("an offline build must not rewrite the lock")
	}
	if !result.Offline || !result.Reproducible || result.InstalledPackageCount != 2 {
		t.Errorf("Result = %+v, want an offline, reproducible build of the lock's 2 packages", result)
	}
	if _, err := os.Stat(expectedDiskImagePath(options)); err != nil {
		t.Errorf("image not placed: %v", err)
	}
}

// TestDiskBuildOfflineRefusesAnotherDiskSize: an offline build makes the
// lock's layout, and a disk.size the recipe asked for since was dropped
// without a word, while every other change it allows is applied.
func TestDiskBuildOfflineRefusesAnotherDiskSize(t *testing.T) {
	options, _ := newTestOptions(t)
	lock := writeVendoredDiskLock(t, options)
	if lock.Disk == nil || lock.Disk.Size == nil || *lock.Disk.Size != "" {
		t.Fatalf("the online build's lock records [disk] %+v, want size \"\" for a disk sized to fit", lock.Disk)
	}
	options.Offline = true
	imageRecipe := sampleDiskRecipe()
	imageRecipe.Disk = &recipe.Disk{Size: "32G"}
	bootstrapper := &diskOfflineFakeBootstrapper{}
	_, err := (&Builder{Bootstrapper: bootstrapper, Tools: &fakeToolRunner{}}).Build(context.Background(), imageRecipe, options)
	if !errors.Is(err, ErrLockMismatch) || !strings.Contains(err.Error(), "disk.size is 32G, the lock's disk was made sized to fit") {
		t.Fatalf("Build = %v, want ErrLockMismatch naming disk.size", err)
	}
	if bootstrapper.treeRan || bootstrapper.runCount != 0 {
		t.Error("work was done for a recipe the lock does not describe")
	}
}

func TestDiskSizeDifference(t *testing.T) {
	toFit, sixteen := "", "16G"
	const sixteenGiB = 16 << 30
	for _, testCase := range []struct {
		name     string
		recorded *string
		wanted   string
		want     string
	}{
		{"both sized to fit", &toFit, "", ""},
		{"the size asked for", &sixteen, "16G", ""},
		{"the size in other units", &sixteen, "16384M", ""},
		{"a size where it fit", &toFit, "16G", "disk.size is 16G, the lock's disk was made sized to fit"},
		{"to fit where it had a size", &sixteen, "", "disk.size is sized to fit, the lock's disk was made 16G"},
		{"another size", &sixteen, "32G", "disk.size is 32G, the lock's disk was made 16G"},
		// A lock that records nothing has its disk's size.
		{"an older lock, its size asked for", nil, "16G", ""},
		{"an older lock, to fit", nil, "", ""},
		{"an older lock, another size", nil, "32G", "disk.size is 32G, the lock's disk is 16384M"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			lock := recipe.Lockfile{Target: recipe.TargetDisk, Disk: &recipe.LockDisk{Size: testCase.recorded, DiskBytes: sixteenGiB}}
			imageRecipe := sampleDiskRecipe()
			imageRecipe.Disk = &recipe.Disk{Size: testCase.wanted}
			if got := diskSizeDifference(lock, imageRecipe); got != testCase.want {
				t.Errorf("diskSizeDifference = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestDiskBuildOfflineFailsWhenTheTreeDiffersFromTheLock(t *testing.T) {
	options, _ := newTestOptions(t)
	writeVendoredDiskLock(t, options)
	options.Offline = true
	bootstrapper := &fakeBootstrapper{treeDpkgStatus: "Package: e2fsprogs\nStatus: install ok installed\nArchitecture: amd64\nVersion: 1.47.2-3ubuntu1\n\n" +
		"Package: mtools\nStatus: install ok installed\nArchitecture: amd64\nVersion: 4.0.50-1\n"}
	runner := &fakeToolRunner{}
	result, err := buildDiskWith(bootstrapper, runner, options)
	if !errors.Is(err, ErrImageDiffersFromLock) {
		t.Fatalf("Build = %v, want ErrImageDiffersFromLock", err)
	}
	for _, want := range []string{"the disk tools tree", "mtools 4.0.49-1 amd64", "mtools 4.0.50-1 amd64"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want it to say %q", err, want)
		}
	}
	if bootstrapper.runCount != 0 {
		t.Error("the image was built with a tree that is not the lock's")
	}
	if len(runner.removed) != 1 || result.WorkDir == "" {
		t.Errorf("removed %q, work directory %q; want the tree removed and the directory kept", runner.removed, result.WorkDir)
	}
	// The lock is an offline build's input, so only dist/ is looked at.
	if _, err := os.Stat(expectedDiskImagePath(options)); !errors.Is(err, os.ErrNotExist) {
		t.Error("no image may be placed when the tree differs from the lock")
	}
	assertNoTemporaryFiles(t, options.RecipeDir)
}

func TestDiskBuildOfflineRefusesALockWithoutTheTree(t *testing.T) {
	for _, testCase := range []struct {
		name  string
		edit  func(lock *recipe.Lockfile)
		wants string
	}{
		{"no disk tools", func(lock *recipe.Lockfile) { lock.DiskTools = nil }, "records no disk tools"},
		{"a tool apt cannot be asked for", func(lock *recipe.Lockfile) { lock.DiskTools[0].Name = "--bad name" }, "disk tools"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			options, _ := newTestOptions(t)
			lock := writeVendoredDiskLock(t, options)
			testCase.edit(&lock)
			if err := recipe.SaveLock(filepath.Join(options.RecipeDir, LockFileName), lock); err != nil {
				t.Fatal(err)
			}
			options.Offline = true
			bootstrapper := &fakeBootstrapper{}
			result, err := buildDiskWith(bootstrapper, &fakeToolRunner{}, options)
			if !errors.Is(err, pool.ErrBadLock) || !strings.Contains(err.Error(), testCase.wants) {
				t.Fatalf("Build = %v, want ErrBadLock saying %q", err, testCase.wants)
			}
			if bootstrapper.treeRan || bootstrapper.runCount != 0 || result.WorkDir != "" {
				t.Error("a refused build did work")
			}
		})
	}
}
