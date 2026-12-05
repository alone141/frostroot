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
	"strconv"
	"strings"
)

// CommandRunner runs a program to completion, streaming its output. Tests
// replace it to record the command line instead of running mmdebstrap.
type CommandRunner func(ctx context.Context, program string, args, environment []string, stdout, stderr io.Writer) error

// Mmdebstrap is the real Bootstrapper. mmdebstrap writes the tarball itself,
// from inside its user namespace, which is what keeps ownership, symlink
// targets, hardlinks and file capabilities correct.
type Mmdebstrap struct {
	RunCommand CommandRunner                // defaults to runInterruptibly
	Mode       string                       // "unshare", "root", or "" to choose from the current uid
	CurrentUID func() int                   // defaults to os.Getuid
	LookPath   func(string) (string, error) // defaults to exec.LookPath
	ReadFile   func(string) ([]byte, error) // defaults to os.ReadFile; reads the kernel's release and whether it makes user namespaces
}

// errorTailBytes is how much of mmdebstrap's output is repeated in a build
// error.
const errorTailBytes = 4 << 10

// LogFileName is the file in the work directory that receives mmdebstrap's
// complete output.
const LogFileName = "mmdebstrap.log"

// Installed returns the mmdebstrap on PATH, or an error wrapping
// ErrNoMmdebstrap that says how to install it.
func (m *Mmdebstrap) Installed() (string, error) {
	path, err := m.lookPath()("mmdebstrap")
	if err != nil {
		return "", fmt.Errorf("%w; install it with: sudo apt install mmdebstrap", ErrNoMmdebstrap)
	}
	return path, nil
}

// lookPath returns m.LookPath, or exec.LookPath when it is unset.
func (m *Mmdebstrap) lookPath() func(string) (string, error) {
	if m.LookPath == nil {
		return exec.LookPath
	}
	return m.LookPath
}

// Preflight checks the host before any work is done. spec.WorkDir is the work
// root the build directory will be created in; it need not exist yet.
func (m *Mmdebstrap) Preflight(spec BootstrapSpec) error {
	readFile := m.ReadFile
	if readFile == nil {
		readFile = os.ReadFile
	}
	if err := checkNotWSL1(readFile); err != nil {
		return err
	}
	if _, err := m.Installed(); err != nil {
		return err
	}
	lookPath := m.lookPath()
	// In root and unshare mode alike, mmdebstrap without mount only warns
	// and installs with nothing mounted at /proc, /sys and /dev. The
	// maintainer scripts that need them then fail without failing the
	// build, and the image lacks what they would have made: a 26.04 image
	// built that way had a stub hwdb.bin, no systemd catalog and none of
	// systemd-tmpfiles' directories.
	if _, err := lookPath("mount"); err != nil {
		return fmt.Errorf("%w; mmdebstrap needs it to mount /proc, /sys and /dev in the image; install it with: sudo apt install mount", ErrNoMount)
	}
	if err := checkKeyring(spec); err != nil {
		return err
	}
	if m.bootstrapMode() != "unshare" {
		return nil
	}
	if err := checkUserNamespaces(readFile); err != nil {
		return err
	}
	if spec.WorkDir != "" {
		return checkReachableFromUserNamespace("mmdebstrap", spec.WorkDir)
	}
	return nil
}

// Run bootstraps the image described by spec. mmdebstrap's output goes four
// ways as it happens: parsed into phases and progress for spec.Progress,
// written whole to LogFileName in the work directory, kept in a tail that
// is repeated in the error, because mmdebstrap's own messages are the best
// explanation of a failure such as a missing user namespace or an unknown
// package, and read by a mountWatch, which stops the run at once when
// mmdebstrap says it will install with nothing mounted.
func (m *Mmdebstrap) Run(ctx context.Context, spec BootstrapSpec) error {
	if err := checkKeyring(spec); err != nil {
		return err
	}
	if m.bootstrapMode() == "unshare" {
		if err := checkReachableFromUserNamespace("mmdebstrap", spec.WorkDir); err != nil {
			return err
		}
	}
	// mmdebstrap(1): in unshare mode TMPDIR must be world-writable. Sticky,
	// like /tmp, so other users cannot remove what the build puts there.
	temporaryDir := temporaryDirFor(spec)
	if err := os.Mkdir(temporaryDir, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := os.Chmod(temporaryDir, os.ModeSticky|0o777); err != nil {
		return err
	}

	runCommand := m.RunCommand
	if runCommand == nil {
		runCommand = runInterruptibly
	}
	logPath := filepath.Join(spec.WorkDir, LogFileName)
	logFile, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("creating the mmdebstrap log: %w", err)
	}
	progressOrDiscard(spec.Progress).Report(ProgressEvent{Kind: EventLogFile, Line: logPath})
	parser := newProgressParser(spec.Progress)
	outputTail := newTailBuffer(errorTailBytes)
	// Canceling runCtx interrupts mmdebstrap as Ctrl-C would, and only ctx
	// is a request to stop: the watch's cancel is a failure of the build.
	runCtx, stopRun := context.WithCancel(ctx)
	defer stopRun()
	mounts := newMountWatch(stopRun)
	combinedOutput := io.MultiWriter(logFile, parser, outputTail, mounts)
	args, environment := m.commandLine(spec)
	runErr := runCommand(runCtx, "mmdebstrap", args, environment, combinedOutput, combinedOutput)
	parser.flush()
	mounts.flush()
	if err := logFile.Close(); err != nil && runErr == nil {
		return fmt.Errorf("writing the mmdebstrap log: %w", err)
	}
	if runErr != nil && ctx.Err() != nil {
		return fmt.Errorf("mmdebstrap interrupted: %w", ctx.Err())
	}
	if mounts.refusal != "" {
		// Whether the watch stopped mmdebstrap or it finished first, the
		// image was installed without mounts.
		return mountRefusalError(mounts.refusal)
	}
	if runErr != nil {
		return &BootstrapError{Err: runErr, Tail: strings.TrimRight(outputTail.String(), "\n")}
	}
	return nil
}

// BootstrapError is how a run of mmdebstrap fails: the process error, and
// the last of its output, which is the best explanation there is of a
// missing user namespace or an unknown package. It is a type so that the
// command line can print the line that explains the failure before the
// tail rather than after it; Error renders both, for everyone else.
type BootstrapError struct {
	Err     error
	Tail    string // the last errorTailBytes of output, from a line boundary
	Program string // what produced the output; "" is mmdebstrap
	LogFile string // the log in the work directory holding all of it; "" is LogFileName
}

func (e *BootstrapError) Error() string {
	program := e.Program
	if program == "" {
		program = "mmdebstrap"
	}
	return fmt.Sprintf("%s failed: %v\n--- last lines of %s output ---\n%s", program, e.Err, program, e.Tail)
}

func (e *BootstrapError) Unwrap() error { return e.Err }

// bootstrapMode returns the value for mmdebstrap's --mode: as configured,
// otherwise root for uid 0 and unshare for everyone else.
func (m *Mmdebstrap) bootstrapMode() string {
	if m.Mode != "" {
		return m.Mode
	}
	currentUID := os.Getuid
	if m.CurrentUID != nil {
		currentUID = m.CurrentUID
	}
	if currentUID() == 0 {
		return "root"
	}
	return "unshare"
}

// commandLine returns the mmdebstrap arguments for spec and the variables to
// add to its environment.
func (m *Mmdebstrap) commandLine(spec BootstrapSpec) (args, environment []string) {
	variant := spec.Variant
	if variant == "" {
		variant = "important"
	}
	args = []string{
		// Without a terminal mmdebstrap prints only its phase messages;
		// --verbose adds apt's and dpkg's output, which is what the progress
		// parser measures.
		"--verbose",
		"--mode=" + m.bootstrapMode(),
		"--variant=" + variant,
		"--architectures=" + spec.Arch,
	}
	if !spec.Trusted {
		args = append(args, "--keyring="+keyringPath(spec))
	}
	if spec.InstallRecommends {
		args = append(args, `--aptopt=Apt::Install-Recommends "true"`)
	}
	if spec.SkipReproducibleCleanup {
		args = append(args, "--skip=cleanup/reproducible")
	}
	trustSettings := aptTrustSettings(spec.CaInfoPath, spec.Insecure)
	if len(trustSettings) > 0 {
		args = append(args, "--setup-hook="+aptTrustSetupHook(trustSettings))
	}
	if len(spec.Include) > 0 {
		args = append(args, "--include="+strings.Join(spec.Include, ","))
	}
	for _, hook := range spec.CustomizeHooks {
		args = append(args, "--customize-hook="+hook)
	}
	if len(trustSettings) > 0 {
		// After every other hook: whatever needs the network has run by now.
		args = append(args, "--customize-hook="+aptTrustCleanupHook)
	}
	// The source lines carry the components, so --components is not needed.
	target := spec.TarballPath
	if spec.TreeDir != "" {
		// mmdebstrap writes a directory to a path that does not exist and
		// has no tarball suffix.
		target = spec.TreeDir
	}
	args = append(args, spec.Suite, target)
	args = append(args, spec.SourceLines...)
	// mmdebstrap assembles the root filesystem in TMPDIR before packing it,
	// and /tmp may be small or a tmpfs.
	environment = []string{"TMPDIR=" + temporaryDirFor(spec)}
	if spec.SourceDateEpoch > 0 {
		// The reproducible-builds convention. mmdebstrap dates no tarball
		// entry later than this, sorts the entries, writes a gzip header
		// without a timestamp and removes the files that would carry the
		// build time; shadow dates /etc/shadow by it too.
		environment = append(environment, "SOURCE_DATE_EPOCH="+strconv.FormatInt(spec.SourceDateEpoch, 10))
	}
	return args, environment
}

// aptBuildTrustConfPath is where, inside the chroot, the build keeps apt's
// TLS trust settings for as long as mmdebstrap runs and no longer.
const aptBuildTrustConfPath = "/etc/apt/apt.conf.d/99frostroot-build-ca"

// aptTrustCleanupHook removes what aptTrustSetupHook wrote.
const aptTrustCleanupHook = `rm -f "$1` + aptBuildTrustConfPath + `"`

// aptTrustSettings returns the apt.conf lines that say what the build's apt
// verifies HTTPS against: caInfoPath when there is one, and with insecure
// nothing at all. CaInfo replaces apt's certificate store rather than adding
// to it, which is why the file frostroot writes there holds the host's
// certificates as well. Verify-Peer off is apt's whole verification off;
// Verify-Host goes with it so that no version of apt is left checking the
// name on a certificate nobody vouched for.
func aptTrustSettings(caInfoPath string, insecure bool) []string {
	var settings []string
	if caInfoPath != "" {
		settings = append(settings, `Acquire::https::CaInfo "`+caInfoPath+`";`)
	}
	if insecure {
		settings = append(settings, `Acquire::https::Verify-Peer "false";`, `Acquire::https::Verify-Host "false";`)
	}
	return settings
}

// aptTrustSetupHook returns the --setup-hook that writes settings, one per
// line, where the build's apt reads them.
//
// --aptopt would be the obvious way to say this, and it is the wrong one:
// mmdebstrap writes every --aptopt into /etc/apt/apt.conf.d/99mmdebstrap
// inside the chroot and ships it; its manual says so, and says to "use hooks
// for temporary configuration options". A CaInfo path is a file in this
// build's work directory, so the image then carried the build host's scratch
// path and uid, apt in the imported image failed every https source for want
// of a bundle that was never there, and, the work directory's name being
// random, two online builds of one recipe differed in bytes; and an image
// shipped with Verify-Peer off would never verify a mirror again. A setup
// hook runs after mmdebstrap has configured apt and before anything is
// fetched, apt reads the chroot's apt.conf.d from the first download on, and
// aptTrustCleanupHook takes the file out again before the tarball is packed.
func aptTrustSetupHook(settings []string) string {
	quoted := make([]string, 0, len(settings))
	for _, setting := range settings {
		quoted = append(quoted, shellQuote(setting))
	}
	// printf repeats its format for every argument: one line per setting.
	return `mkdir -p "$1/etc/apt/apt.conf.d" && printf '%s\n' ` + strings.Join(quoted, " ") + ` > "$1` + aptBuildTrustConfPath + `"`
}

// temporaryDirFor returns the TMPDIR mmdebstrap uses for spec.
func temporaryDirFor(spec BootstrapSpec) string {
	return filepath.Join(spec.WorkDir, "tmp")
}

// checkReachableFromUserNamespace reports whether the user namespace program
// (mmdebstrap or mkosi) builds in can reach dir. Unprivileged, the
// namespace's root is a subordinate uid, so it is "other" to the user's own
// files: every existing ancestor must be world-executable. Components that
// do not exist yet are created 0755 by the builder. Home directories are
// 0750 on current Ubuntu, which is why the default work root is under
// /var/tmp and not ~/.cache.
func checkReachableFromUserNamespace(program, dir string) error {
	for ancestor := filepath.Clean(dir); ; ancestor = filepath.Dir(ancestor) {
		ancestorInfo, err := os.Stat(ancestor)
		switch {
		case err == nil && ancestorInfo.Mode().Perm()&0o001 == 0:
			return fmt.Errorf("%w: %s runs in a user namespace that cannot enter %s (mode %04o), so it cannot use %s; set XDG_CACHE_HOME to a directory whose parents are all world-executable, or unset it to use the default under /var/tmp",
				ErrBadWorkRoot, program, ancestor, ancestorInfo.Mode().Perm(), dir)
		case err != nil && !errors.Is(err, os.ErrNotExist):
			return err
		}
		if ancestor == filepath.Dir(ancestor) {
			return nil
		}
	}
}

// keyringPath returns the keyring for spec, defaulting to the Ubuntu archive
// keyring.
func keyringPath(spec BootstrapSpec) string {
	if spec.KeyringPath != "" {
		return spec.KeyringPath
	}
	return UbuntuArchiveKeyring
}

// checkKeyring returns ErrNoKeyring, with an install hint, when the spec
// needs a keyring that does not exist. A trusted source needs none.
func checkKeyring(spec BootstrapSpec) error {
	if spec.Trusted {
		return nil
	}
	path := keyringPath(spec)
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("%w at %s; install it with: sudo apt install ubuntu-keyring", ErrNoKeyring, path)
	}
	return nil
}

// runInterruptibly runs a program. Canceling ctx interrupts it the way Ctrl-C
// in a terminal does (see interruptOnCancel) and then waits for it to exit,
// however long that takes. mmdebstrap is never sent SIGKILL: in root mode it
// has proc, sys and dev mounted inside the chroot and must unmount them. That
// is also why WaitDelay stays unset, since Go kills the child when it expires.
func runInterruptibly(ctx context.Context, program string, args, environment []string, stdout, stderr io.Writer) error {
	command := exec.CommandContext(ctx, program, args...)
	command.Env = append(hostEnvironment(os.Environ()), environment...)
	command.Stdout = stdout
	command.Stderr = stderr
	interruptOnCancel(command)
	return command.Run()
}

// hostEnvironment returns the build host's environment without what would
// reach the image through it. mmdebstrap hands its own environment to every
// command it runs in the chroot, dpkg's maintainer scripts included, and
// unsets only TMPDIR and APT_CONFIG. Python reads a dozen variables out of
// it: with PYTHONPYCACHEPREFIX set on the host, py3compile wrote every
// package's caches under <prefix>/usr/lib/python3/ inside the image, a
// directory named after the host, and PYTHONDONTWRITEBYTECODE would have
// written none. pip's PIP_ variables go with them. The Python hook drops
// both again for itself, then sets the few it wants.
func hostEnvironment(environ []string) []string {
	kept := make([]string, 0, len(environ))
	for _, entry := range environ {
		if strings.HasPrefix(entry, "PYTHON") || strings.HasPrefix(entry, "PIP_") {
			continue
		}
		kept = append(kept, entry)
	}
	return kept
}

// tailBuffer is an io.Writer that keeps only the last capacity bytes written
// to it.
type tailBuffer struct {
	capacity  int
	kept      []byte
	truncated bool // older output has been dropped
}

func newTailBuffer(capacity int) *tailBuffer { return &tailBuffer{capacity: capacity} }

// Write keeps the end of data and never fails.
func (b *tailBuffer) Write(data []byte) (int, error) {
	b.kept = append(b.kept, data...)
	if excess := len(b.kept) - b.capacity; excess > 0 {
		b.kept = append([]byte(nil), b.kept[excess:]...)
		b.truncated = true
	}
	return len(data), nil
}

// String returns the kept output, starting at a line boundary once older
// output has been dropped.
func (b *tailBuffer) String() string {
	kept := b.kept
	if b.truncated {
		if newline := bytes.IndexByte(kept, '\n'); newline >= 0 {
			kept = kept[newline+1:]
		}
	}
	return string(kept)
}
