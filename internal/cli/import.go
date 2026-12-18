package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"frostroot/internal/builder"
	"frostroot/internal/paxstrip"
	"frostroot/internal/recipe"
	"frostroot/internal/wslapi"
)

const importUsageText = `usage: frostroot import NAME INSTALL-DIR TARBALL

Register TARBALL, a .tar.gz that frostroot build wrote, as the WSL
distribution NAME, with its file system in INSTALL-DIR, as
wsl --import NAME INSTALL-DIR TARBALL does. It is needed where there is no
wsl --import: Windows 10 before version 1903, or a machine with only WSL 1.
Elsewhere it gives what wsl --import gives: on Windows 11, with 24.04 and
26.04 images, both register a WSL 2 distribution whose default user is the
one the image's wsl.conf names, with systemd as process 1. Run it as the
Windows binary, frostroot-windows-amd64.exe, from PowerShell or cmd; on
Windows 10 before version 1903 not from a shell inside a WSL distribution,
which such a Windows starts no other distribution from. It needs no
administrator. Never prompts.

INSTALL-DIR must not exist yet, or be empty, and the directory it goes in
must exist. import writes a copy of TARBALL beside INSTALL-DIR without the
pax records SCHILY.xattr.system.posix_acl_*, the ACLs of /var/log/journal,
which WSL 1 refuses; nothing else in it changes. Windows puts the file
system beside the program that registers it, so import runs a copy of
itself from INSTALL-DIR to register that copy, and removes both afterwards.
It then makes the user the image's /etc/wsl.conf names the default, which
Windows 10 before version 1903 does not read from the file itself; with
none, root stays the default. Start the distribution with: wsl -d NAME

It says what it does as it goes: the tarball's size, how long the copy
took, and, every 15 seconds while Windows unpacks the tarball, that it
still does. At the end it says what it registered: the system, from the
image's /etc/os-release, the WSL version it runs under, the user it starts
as and that user's uid, whether /etc/wsl.conf asks for systemd, how long
it took, and how to start and remove the distribution.

A failed or interrupted import leaves nothing registered, and removes
INSTALL-DIR if it made it.

`

// windowsBinaryName is the Windows build of frostroot, which import is.
const windowsBinaryName = "frostroot-windows-amd64.exe"

// importSecondStageFlag starts import's second stage, which import runs
// from the copy of frostroot it places in the install directory. Only import
// itself runs it, so the usage text does not name it.
const importSecondStageFlag = "--from-install-dir"

// installedCopyName is the copy of frostroot in the install directory while
// import runs.
const installedCopyName = "frostroot-import.exe"

// windowsTempDirName is the directory Windows leaves in the install
// directory after a registration, refused or undone, empty.
const windowsTempDirName = "temp"

// strippedCopyPattern names the copy of the tarball import registers, beside
// the install directory.
const strippedCopyPattern = ".frostroot-import-*.tar.gz"

// launchTimeout bounds each command import runs in the new distribution.
// Each took a third of a second in the experiments, the first start of the
// distribution included.
const launchTimeout = 2 * time.Minute

// wslConfCommand is how import reads the image's own wsl.conf.
const wslConfCommand = "cat /etc/wsl.conf"

// catFailedStatus is how cat exits when it cannot read its file, a missing
// one included. Any other failure is not cat's.
const catFailedStatus = 1

// rootUserName is the user a distribution starts as until it is configured.
const rootUserName = "root"

// uidPattern is what id -u prints: a decimal number of at most ten digits,
// which a uid_t holds.
var uidPattern = regexp.MustCompile(`^[0-9]{1,10}$`)

// wslAPI is what import asks of Windows: the functions of wslapi.dll.
type wslAPI interface {
	IsRegistered(name string) (bool, error)
	Register(name, tarballPath string) error
	Unregister(name string) error
	Configure(name string, defaultUID uint32, flags wslapi.DistributionFlags) error
	Launch(ctx context.Context, name, command string) (output []byte, exitCode uint32, err error)
}

// windowsWSL is wslAPI answered by wslapi.dll.
type windowsWSL struct{}

func (windowsWSL) IsRegistered(name string) (bool, error)  { return wslapi.IsRegistered(name) }
func (windowsWSL) Register(name, tarballPath string) error { return wslapi.Register(name, tarballPath) }
func (windowsWSL) Unregister(name string) error            { return wslapi.Unregister(name) }
func (windowsWSL) Configure(name string, defaultUID uint32, flags wslapi.DistributionFlags) error {
	return wslapi.Configure(name, defaultUID, flags)
}
func (windowsWSL) Launch(ctx context.Context, name, command string) ([]byte, uint32, error) {
	return wslapi.Launch(ctx, name, command)
}

// importJob is one import: what it was asked, and what it has made so far,
// which is what it removes again.
type importJob struct {
	name        string
	installDir  string
	tarballPath string
	tarballSize int64
	// createInstallDir is true when the install directory did not exist,
	// and createdInstallDir once import made it.
	createInstallDir  bool
	createdInstallDir bool
	strippedPath      string // the copy of the tarball, once created
	installedCopyPath string // the copy of frostroot, once created
}

func (a *App) runImport(args []string) int {
	if len(args) > 0 && args[0] == importSecondStageFlag {
		return a.runImportSecondStage(args[1:])
	}
	flags := a.newFlagSet("import", importUsageText)
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitSuccess
		}
		return exitUserError
	}
	if flags.NArg() != 3 {
		a.stderrf("frostroot import: want NAME, INSTALL-DIR and TARBALL, got %d arguments\n", flags.NArg())
		flags.Usage()
		return exitUserError
	}
	if a.GOOS != "windows" {
		a.stderrf("frostroot: %v\n", errImportNeedsWindows())
		return exitUserError
	}
	ctx, stopSignalHandling := a.notifyInterrupt()
	defer stopSignalHandling()
	options := importOptions{name: flags.Arg(0), installDir: flags.Arg(1), tarball: flags.Arg(2)}
	outcome, err := a.importTarball(ctx, options, a.lines())
	exitCode := exitSuccess
	if err != nil {
		exitCode = a.reportImportFailure(err)
	}
	for _, line := range outcome.leftovers {
		a.stderrf("%s", line)
	}
	return exitCode
}

// errImportNeedsWindows is import's refusal anywhere but on Windows.
func errImportNeedsWindows() error {
	return fmt.Errorf("import registers a WSL distribution, which only Windows does: run the Windows binary, %s, on the Windows machine", windowsBinaryName)
}

// importOptions are import's arguments.
type importOptions struct {
	name, installDir, tarball string
}

// importOutcome is what an import has to say once it has said how it
// ended: what of its own it could not remove again, one line each, with
// its line break.
type importOutcome struct {
	leftovers []string
}

// importError is an import that failed: the exit code it ends with, and
// what is said of it, or nil when the second stage, run from the copy of
// frostroot, said it already.
type importError struct {
	code int
	err  error
}

func (e *importError) Error() string {
	if e.err == nil {
		return fmt.Sprintf("import's second stage exited %d", e.code)
	}
	return e.err.Error()
}

func (e *importError) Unwrap() error { return e.err }

// failImport returns an import failure that exits code.
func failImport(code int, err error) error {
	return &importError{code: code, err: err}
}

// errImportInterrupted is an import Ctrl-C stopped before it registered
// anything.
var errImportInterrupted = errors.New("import interrupted; nothing was registered")

// reportImportFailure says how an import failed and returns its exit code.
func (a *App) reportImportFailure(err error) int {
	var failure *importError
	if !errors.As(err, &failure) { // unreachable: importTarball fails with one
		a.stderrf("frostroot import: %v\n", err)
		return exitBuildFailed
	}
	switch {
	case failure.err == nil:
	case errors.Is(failure.err, errImportInterrupted):
		a.stderrf("frostroot: %v\n", failure.err)
	default:
		a.stderrf("frostroot import: %v\n", failure.err)
	}
	return failure.code
}

// importTarball registers the tarball as a WSL distribution, as import does:
// it checks everything it can first, then runs import's second stage from a
// copy of frostroot in the install directory, and removes what it made. It
// tells out what it is doing, and prints nothing; the second stage prints
// on the App's own streams. A done ctx interrupts it before the second
// stage, which sees Ctrl-C itself. Its error is an *importError.
func (a *App) importTarball(ctx context.Context, options importOptions, out sink) (importOutcome, error) {
	job, err := a.checkImport(options.name, options.installDir, options.tarball)
	if err != nil {
		return importOutcome{}, err
	}
	out.Note(fmt.Sprintf("frostroot: importing %s (%s) as the distribution %s, with its file system in %s\n", job.tarballPath, formatMegabytes(job.tarballSize), job.name, job.installDir))
	err = a.importFromInstalledCopy(ctx, &job, out)
	return importOutcome{leftovers: cleanUpImport(job, err == nil)}, err
}

// checkImport checks everything it can before import touches anything,
// and returns the job.
func (a *App) checkImport(name, installDirArg, tarballArg string) (importJob, error) {
	if err := checkImportName(name); err != nil {
		return importJob{}, err
	}
	tarballPath, err := filepath.Abs(tarballArg)
	if err != nil {
		return importJob{}, failImport(exitUserError, fmt.Errorf("TARBALL: %w", err))
	}
	if !strings.HasSuffix(strings.ToLower(tarballPath), ".tar.gz") {
		return importJob{}, failImport(exitUserError, fmt.Errorf("%s is not a .tar.gz: import takes the tarball frostroot build wrote", tarballPath))
	}
	tarballInfo, err := os.Stat(tarballPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return importJob{}, failImport(exitUserError, fmt.Errorf("%s does not exist", tarballPath))
	case err != nil:
		return importJob{}, failImport(exitUserError, fmt.Errorf("TARBALL: %w", err))
	case !tarballInfo.Mode().IsRegular():
		return importJob{}, failImport(exitUserError, fmt.Errorf("%s is not a file", tarballPath))
	}
	job := importJob{name: name, tarballPath: tarballPath, tarballSize: tarballInfo.Size()}
	if err := checkInstallDir(installDirArg, &job); err != nil {
		return importJob{}, failImport(exitUserError, err)
	}
	if err := a.checkNameUnregistered(name); err != nil {
		return importJob{}, err
	}
	return job, nil
}

// checkImportName refuses a name no distribution can have, as import
// refuses its NAME.
func checkImportName(name string) error {
	if err := recipe.CheckImageName(name); err != nil {
		return failImport(exitUserError, fmt.Errorf("NAME: %w", err))
	}
	return nil
}

// nameRegisteredError is a name a distribution already has.
type nameRegisteredError struct {
	name string
}

func (e *nameRegisteredError) Error() string {
	return fmt.Sprintf("a distribution named %s is already registered; choose another name, or unregister it first with: wslconfig /unregister %s", e.name, e.name)
}

// checkNameUnregistered asks Windows whether a distribution has the name,
// and refuses it when one has, or when Windows cannot say.
func (a *App) checkNameUnregistered(name string) error {
	registered, err := a.wsl.IsRegistered(name)
	if err != nil {
		return failImport(importExitCode(err), err)
	}
	if registered {
		return failImport(exitUserError, &nameRegisteredError{name: name})
	}
	return nil
}

// checkInstallDir checks that the install directory is absent or empty, in
// a directory that exists, and fills it into job. Absent or empty, whatever
// is in it after a failure is this import's, so the import can remove it.
func checkInstallDir(installDirArg string, job *importJob) error {
	installDir, err := filepath.Abs(installDirArg)
	if err != nil {
		return fmt.Errorf("INSTALL-DIR: %w", err)
	}
	parentDir := filepath.Dir(installDir)
	if parentDir == installDir {
		return fmt.Errorf("INSTALL-DIR cannot be %s, the top of a drive", installDir)
	}
	if parentInfo, err := os.Stat(parentDir); err != nil || !parentInfo.IsDir() {
		return fmt.Errorf("%s, the directory INSTALL-DIR goes in, does not exist", parentDir)
	}
	job.installDir = installDir
	installDirInfo, err := os.Lstat(installDir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		job.createInstallDir = true
		return nil
	case err != nil:
		return fmt.Errorf("INSTALL-DIR: %w", err)
	case !installDirInfo.IsDir():
		return fmt.Errorf("%s exists and is not a directory", installDir)
	}
	empty, err := isEmptyDirectory(installDir)
	if err != nil {
		return fmt.Errorf("INSTALL-DIR: %w", err)
	}
	if !empty {
		return fmt.Errorf("%s is not empty: import needs a new or empty directory, so that a failed import removes only what it made", installDir)
	}
	return nil
}

// isEmptyDirectory reports whether the directory at path holds nothing,
// reading at most one name of it.
func isEmptyDirectory(path string) (bool, error) {
	directory, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = directory.Close() }() // read-only: closing cannot lose data
	if _, err := directory.Readdirnames(1); errors.Is(err, io.EOF) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	return false, nil
}

// importFromInstalledCopy makes the install directory, the copy of the
// tarball and the copy of frostroot, and runs the second stage from that
// copy. cleanUpImport removes what it made.
func (a *App) importFromInstalledCopy(ctx context.Context, job *importJob, out sink) error {
	if job.createInstallDir {
		if err := os.Mkdir(job.installDir, 0o755); err != nil {
			return failImport(exitUserError, err)
		}
		job.createdInstallDir = true
	}
	copyStarted := a.now()
	if err := writeStrippedCopy(ctx, job, out); err != nil {
		return err
	}
	out.Note(fmt.Sprintf("frostroot: copied in %s\n", formatElapsed(a.now().Sub(copyStarted))))
	if ctx.Err() != nil {
		return failImport(exitInterrupted, errImportInterrupted)
	}
	executablePath, err := a.executable()
	if err != nil {
		return failImport(exitBuildFailed, fmt.Errorf("finding this program's own file: %w", err))
	}
	installedCopyPath := filepath.Join(job.installDir, installedCopyName)
	err = copyExecutable(ctx, executablePath, installedCopyPath, func() { job.installedCopyPath = installedCopyPath })
	// The second stage starts a signal handling of its own, which a Ctrl-C
	// before it does not reach.
	if ctx.Err() != nil {
		return failImport(exitInterrupted, errImportInterrupted)
	}
	if err != nil {
		return failImport(exitBuildFailed, fmt.Errorf("copying %s into %s: %w", executablePath, job.installDir, err))
	}
	// The second stage sees Ctrl-C itself, on the same console, and must
	// finish undoing a registration, so it is waited for, not stopped.
	childExitCode, err := a.runInstalledCopy(ctx, installedCopyPath, []string{"import", importSecondStageFlag, job.name, job.installDir, job.strippedPath})
	if err != nil {
		return failImport(exitBuildFailed, fmt.Errorf("running %s: %w", installedCopyPath, err))
	}
	exitCode := installedCopyExitCode(ctx.Err(), childExitCode)
	if !slices.Contains(frostrootExitCodes, childExitCode) {
		return failImport(exitCode, fmt.Errorf("%s exited %d, which is no exit code of frostroot's: Windows ended it", installedCopyPath, childExitCode))
	}
	if exitCode != exitSuccess {
		// The second stage said why.
		return failImport(exitCode, nil)
	}
	return nil
}

// frostrootExitCodes are the exit codes frostroot exits with.
var frostrootExitCodes = []int{exitSuccess, exitUserError, exitBuildFailed, exitInterrupted}

// installedCopyExitCode is import's exit code once the second stage exited
// with childExitCode. Windows ends a process with codes of its own,
// 0xC000013A when Ctrl-C or a closed console ends it, and import exits with
// none of those: once Ctrl-C ended ctxErr's context, 130, unless the second
// stage finished the import; otherwise the second stage's code when it is
// frostroot's, and 2 for any other.
func installedCopyExitCode(ctxErr error, childExitCode int) int {
	switch {
	case childExitCode == exitSuccess:
		return exitSuccess
	case ctxErr != nil:
		return exitInterrupted
	case slices.Contains(frostrootExitCodes, childExitCode):
		return childExitCode
	default:
		return exitBuildFailed
	}
}

// writeStrippedCopy writes the copy of the tarball import registers, beside
// the install directory, without the records WSL 1 refuses.
func writeStrippedCopy(ctx context.Context, job *importJob, out sink) error {
	out.Note(fmt.Sprintf("frostroot: copying %s without the pax records WSL 1 refuses (%s*)\n", job.tarballPath, paxstrip.DroppedKeyPrefix))
	source, err := os.Open(job.tarballPath)
	if err != nil {
		return failImport(exitUserError, err)
	}
	defer func() { _ = source.Close() }() // read-only: closing cannot lose data
	stripped, err := os.CreateTemp(filepath.Dir(job.installDir), strippedCopyPattern)
	if err != nil {
		return failImport(exitUserError, err)
	}
	job.strippedPath = stripped.Name()
	dropped, err := paxstrip.Copy(stripped, contextReader{ctx: ctx, reader: source})
	closeErr := stripped.Close()
	switch {
	case ctx.Err() != nil:
		return failImport(exitInterrupted, errImportInterrupted)
	case errors.Is(err, paxstrip.ErrNotTarball):
		return failImport(exitUserError, fmt.Errorf("%s: %w", job.tarballPath, err))
	case err != nil:
		return failImport(exitBuildFailed, fmt.Errorf("copying %s: %w", job.tarballPath, err))
	case closeErr != nil:
		return failImport(exitBuildFailed, fmt.Errorf("writing %s: %w", job.strippedPath, closeErr))
	}
	if dropped == 0 {
		out.Note("frostroot: the tarball holds no such record, so the copy is the same archive\n")
	} else {
		out.Note(fmt.Sprintf("frostroot: left out %d such records\n", dropped))
	}
	return nil
}

// contextReader stops reading once ctx ends, so that Ctrl-C stops the copy
// of a tarball of hundreds of megabytes, or of frostroot itself.
type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

// copyExecutable copies the running program to destination, a new file,
// and calls created once the file exists, so that a copy that fails half
// way is removed too. It stops once ctx ends.
func copyExecutable(ctx context.Context, sourcePath, destination string, created func()) error {
	source, err := os.Open(sourcePath)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }() // read-only: closing cannot lose data
	target, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	created()
	if _, err := io.Copy(target, contextReader{ctx: ctx, reader: source}); err != nil {
		_ = target.Close() // the copy failed already; that error is the one to report
		return err
	}
	return target.Close()
}

// startInstalledCopy runs the copy of frostroot in the install directory as
// a process of its own, sharing this one's console, and returns its exit
// code. It is not stopped when ctx ends: it sees Ctrl-C itself.
func (a *App) startInstalledCopy(_ context.Context, executablePath string, args []string) (int, error) {
	command := exec.Command(executablePath, args...)
	command.Stdin, command.Stdout, command.Stderr = a.Stdin, a.Stdout, a.Stderr
	err := command.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	if err != nil {
		return 0, err
	}
	return exitSuccess, nil
}

// cleanUpImport removes what import made, however it ended: the copy of the
// tarball and the copy of frostroot always, and after a failure what it can
// of the install directory. Only by names it knows and with os.Remove,
// which takes an empty directory only: Go code never deletes a root file
// system, so a rootfs Windows left keeps the directory, and the lines it
// returns, for what it could not remove, say so.
func cleanUpImport(job importJob, succeeded bool) []string {
	var leftovers []string
	for _, path := range []string{job.strippedPath, job.installedCopyPath} {
		if path == "" {
			continue
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			leftovers = append(leftovers, fmt.Sprintf("warning: could not remove %s: %v\n", path, err))
		}
	}
	if succeeded || job.installDir == "" {
		return leftovers
	}
	// The directory was empty or absent before, so a temp directory in it
	// is the one Windows left.
	if err := os.Remove(filepath.Join(job.installDir, windowsTempDirName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		leftovers = append(leftovers, fmt.Sprintf("warning: could not remove %s: %v\n", filepath.Join(job.installDir, windowsTempDirName), err))
	}
	if !job.createdInstallDir {
		return leftovers
	}
	if err := os.Remove(job.installDir); err != nil && !errors.Is(err, os.ErrNotExist) {
		leftovers = append(leftovers, fmt.Sprintf("frostroot import: %s is left in place, since it still holds files: %v\n", job.installDir, err))
	}
	return leftovers
}

// runImportSecondStage is import's second stage, run from the copy of
// frostroot in the install directory, since Windows puts the file system
// beside the program that registers it: register the copy of the tarball,
// make the image's default user the distribution's, and unregister again
// if anything fails.
func (a *App) runImportSecondStage(args []string) int {
	if len(args) != 3 || a.GOOS != "windows" {
		a.stderrf("frostroot import: %s is import's own second stage, run from the copy of frostroot it places in the install directory\n", importSecondStageFlag)
		return exitUserError
	}
	name, installDir, tarballPath := args[0], args[1], args[2]
	if err := recipe.CheckImageName(name); err != nil {
		a.stderrf("frostroot import: NAME: %v\n", err)
		return exitUserError
	}
	executablePath, err := a.executable()
	if err != nil || !sameDirectory(filepath.Dir(executablePath), installDir) {
		a.stderrf("frostroot import: %s is import's own second stage, and runs only from the copy of frostroot it places in %s\n", importSecondStageFlag, installDir)
		return exitUserError
	}
	ctx, stopSignalHandling := a.notifyInterrupt()
	defer stopSignalHandling()

	started := a.now()
	a.stderrf("frostroot: registering %s in %s; Windows unpacks the tarball, which takes a minute or so\n", name, installDir)
	if err := a.registerSayingProgress(name, tarballPath, started); err != nil {
		a.stderrf("frostroot import: %v\n", err)
		return importExitCode(err)
	}
	// Register cannot be interrupted, so an interrupt while it ran is seen
	// only now.
	if ctx.Err() != nil {
		a.stderrf("frostroot: import interrupted\n")
		return a.undoRegistration(name, exitInterrupted)
	}
	a.stderrf("frostroot: Windows unpacked it in %s; setting the default user\n", formatElapsed(a.now().Sub(started)))
	user, err := a.configureDefaultUser(ctx, name)
	if err != nil {
		if ctx.Err() != nil {
			a.stderrf("frostroot: import interrupted\n")
			return a.undoRegistration(name, exitInterrupted)
		}
		a.stderrf("frostroot import: %v\n", err)
		return a.undoRegistration(name, importExitCode(err))
	}
	a.stdoutf("%s", importSummary(name, installDir, user, a.describeDistribution(ctx, name), a.now().Sub(started)))
	return exitSuccess
}

// unpackNoteInterval is how often import says that Windows is still
// unpacking the tarball, which it does without a word for a minute or more.
const unpackNoteInterval = 15 * time.Second

// registerSayingProgress registers the tarball, and says every so often
// while Windows unpacks it that it still does, so that a minute without a
// line does not look like a hang.
func (a *App) registerSayingProgress(name, tarballPath string, started time.Time) error {
	ticks, stopTicks := a.unpackTicks()
	done := make(chan struct{})
	noted := make(chan struct{})
	go func() {
		defer close(noted)
		for {
			select {
			case <-done:
				return
			case <-ticks:
				a.stderrf("frostroot: still unpacking (%s)\n", formatElapsed(a.now().Sub(started)))
			}
		}
	}()
	err := a.wsl.Register(name, tarballPath)
	stopTicks()
	close(done)
	<-noted // nothing else writes to stderr while a note may
	return err
}

// importedUser is the user a new distribution starts as, and the wsl.conf
// that named it.
type importedUser struct {
	name    string
	uid     uint32
	wslConf []byte
}

// distributionFacts is what import says of a distribution it registered,
// each "" when the distribution did not say: its system, from
// /etc/os-release, and the WSL version it runs under, from its kernel.
type distributionFacts struct {
	system     string
	wslVersion string
}

// kernelCommand and osReleaseCommand are how import asks the new
// distribution what it is.
const (
	kernelCommand    = "uname -r"
	osReleaseCommand = "cat /etc/os-release"
)

// describeDistribution asks the registered distribution what it is. The
// import is done by then, so a question it does not answer leaves its line
// out of the summary and fails nothing.
func (a *App) describeDistribution(ctx context.Context, name string) distributionFacts {
	var facts distributionFacts
	if output, status, err := a.launchInDistribution(ctx, name, kernelCommand); err == nil && status == 0 {
		facts.wslVersion = wslVersionOfKernel(strings.TrimSpace(string(output)))
	}
	if output, status, err := a.launchInDistribution(ctx, name, osReleaseCommand); err == nil && status == 0 {
		facts.system = osReleaseName(output)
	}
	return facts
}

// wslVersionOfKernel tells WSL 1 from WSL 2 by the kernel release the
// distribution reports: WSL 1's is Windows' own, such as
// 4.4.0-17763-Microsoft, and WSL 2's Microsoft's Linux, such as
// 6.6.87.2-microsoft-standard-WSL2. Any other, a kernel of one's own, says
// nothing.
func wslVersionOfKernel(release string) string {
	switch {
	case strings.HasSuffix(release, "-Microsoft"):
		return "1"
	case strings.Contains(release, "microsoft-standard"), strings.HasSuffix(release, "WSL2"):
		return "2"
	}
	return ""
}

// osReleaseName returns what os-release calls the system: PRETTY_NAME, or
// NAME and VERSION without it. The file came out of the image, so what
// this returns is fit to print and no more.
func osReleaseName(content []byte) string {
	values := map[string]string{}
	for line := range strings.SplitSeq(string(content), "\n") {
		key, value, isAssignment := strings.Cut(strings.TrimSpace(line), "=")
		if !isAssignment {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		values[key] = value
	}
	name := values["PRETTY_NAME"]
	if name == "" {
		name = strings.TrimSpace(values["NAME"] + " " + values["VERSION"])
	}
	return printableText(name, maxPrintedNameRunes)
}

// maxPrintedNameRunes bounds what import prints of a name the image gave.
const maxPrintedNameRunes = 80

// printableText keeps of text what a terminal prints as it is: no control
// characters, escape sequences among them, and at most limit runes.
func printableText(text string, limit int) string {
	var kept []rune
	for _, character := range text {
		if unicode.IsControl(character) || !unicode.IsPrint(character) {
			continue
		}
		if len(kept) == limit {
			break
		}
		kept = append(kept, character)
	}
	return strings.TrimSpace(string(kept))
}

// importSummary is what import says once it registered a distribution:
// what it is, how it starts, and how to start and remove it.
func importSummary(name, installDir string, user importedUser, facts distributionFacts, took time.Duration) string {
	var summary strings.Builder
	fmt.Fprintf(&summary, "Registered %s, with its file system in %s.\n", name, installDir)
	row := func(label, value string) {
		if value != "" {
			fmt.Fprintf(&summary, "  %-10s %s\n", label, value)
		}
	}
	row("System", facts.system)
	if facts.wslVersion != "" {
		row("WSL", "version "+facts.wslVersion)
	}
	row("Starts as", fmt.Sprintf("%s (uid %d)", user.name, user.uid))
	row("systemd", systemdLine(user.wslConf, facts.wslVersion))
	row("Took", formatElapsed(took)+" to unpack and set up")
	fmt.Fprintf(&summary, "Start it with:\n  wsl -d %s\n", name)
	fmt.Fprintf(&summary, "Remove it with:\n  wsl --unregister %s\n  (on Windows 10 before version 1903: wslconfig /unregister %s)\n", name, name)
	return summary.String()
}

// systemdLine says whether the image's wsl.conf asks for systemd, and what
// WSL 1, which starts none, makes of that.
func systemdLine(wslConf []byte, wslVersion string) string {
	if wslConf == nil { // it could not be read, which import said already
		return ""
	}
	value, _ := wslConfValue(wslConf, "boot", "systemd")
	if !strings.EqualFold(value, "true") {
		return "off: /etc/wsl.conf does not ask for it"
	}
	if wslVersion == "1" {
		return "asked for by /etc/wsl.conf, but WSL 1 starts none: services start by hand"
	}
	return "on, as /etc/wsl.conf asks"
}

// formatElapsed says a duration in whole seconds, and in minutes and
// seconds from a minute on.
func formatElapsed(duration time.Duration) string {
	seconds := int64(duration.Round(time.Second) / time.Second)
	if seconds < 60 {
		return fmt.Sprintf("%d s", seconds)
	}
	return fmt.Sprintf("%d min %d s", seconds/60, seconds%60)
}

// sameDirectory reports whether two paths name one directory, however each
// is spelled: Windows paths differ in case and in short names.
func sameDirectory(first, second string) bool {
	firstInfo, err := os.Stat(first)
	if err != nil {
		return false
	}
	secondInfo, err := os.Stat(second)
	if err != nil {
		return false
	}
	return os.SameFile(firstInfo, secondInfo)
}

// configureDefaultUser makes the user the distribution's /etc/wsl.conf names
// in [user] default the one it starts as, and returns that user, with the
// file when it could be read. Before it, the distribution starts as root,
// which is what stays when the file names no one.
func (a *App) configureDefaultUser(ctx context.Context, name string) (importedUser, error) {
	root := importedUser{name: rootUserName, uid: 0}
	output, status, err := a.launchInDistribution(ctx, name, wslConfCommand)
	if err != nil {
		return importedUser{}, fmt.Errorf("reading /etc/wsl.conf: %w", err)
	}
	switch status {
	case 0:
	case catFailedStatus:
		a.stderrf("warning: /etc/wsl.conf could not be read (cat exited %d), so the distribution starts as root\n", status)
		return root, nil
	default:
		// Not cat's own failure: the command did not run. On Windows 10
		// 1809, import started from a shell inside one distribution
		// registered the new one, and every command in it then exited
		// 4294967295; that must not pass for a success that left root the
		// default.
		return importedUser{}, fmt.Errorf("the new distribution ran no command (cat /etc/wsl.conf exited %d); Windows 10 before version 1903 starts no distribution from inside another, so if import was started from a WSL shell, start it from PowerShell or cmd instead", status)
	}
	root.wslConf = output
	defaultUser, found := wslConfDefaultUser(output)
	if !found {
		a.stderrf("warning: /etc/wsl.conf names no default user in [user], so the distribution starts as root\n")
		return root, nil
	}
	if defaultUser == rootUserName {
		return root, nil
	}
	// The name came out of the image and goes into a command line, which
	// WslLaunch may hand to a shell, so it is held to the user-name rule and
	// quoted, as every value that reaches a shell is.
	if err := recipe.CheckAccountName(defaultUser); err != nil {
		return importedUser{}, fmt.Errorf("/etc/wsl.conf names a default user frostroot does not pass to a command: %w", err)
	}
	uidOutput, status, err := a.launchInDistribution(ctx, name, uidCommand(defaultUser))
	if err != nil {
		return importedUser{}, fmt.Errorf("asking the distribution for the uid of %s: %w", defaultUser, err)
	}
	if status != 0 {
		return importedUser{}, fmt.Errorf("the distribution has no user %s, whom /etc/wsl.conf names as the default (id -u exited %d)", defaultUser, status)
	}
	uid, err := parseUID(uidOutput)
	if err != nil {
		return importedUser{}, fmt.Errorf("the uid of %s: %w", defaultUser, err)
	}
	if err := a.wsl.Configure(name, uid, wslapi.DefaultFlags); err != nil {
		return importedUser{}, fmt.Errorf("making %s the default user: %w", defaultUser, err)
	}
	return importedUser{name: defaultUser, uid: uid, wslConf: output}, nil
}

// uidCommand is how import asks the distribution for the uid of userName,
// which has passed the user-name rule.
func uidCommand(userName string) string {
	return "id -u " + builder.ShellQuote(userName)
}

// launchInDistribution runs command in the distribution, for at most
// launchTimeout.
func (a *App) launchInDistribution(ctx context.Context, name, command string) ([]byte, uint32, error) {
	launchCtx, cancel := context.WithTimeout(ctx, launchTimeout)
	defer cancel()
	return a.wsl.Launch(launchCtx, name, command)
}

// parseUID reads what id -u printed: one decimal number and a newline.
func parseUID(output []byte) (uint32, error) {
	text := strings.TrimSuffix(string(output), "\n")
	if !uidPattern.MatchString(text) {
		return 0, fmt.Errorf("id -u printed %q, not a number", output)
	}
	uid, err := strconv.ParseUint(text, 10, 32)
	// 4294967295 is (uid_t)-1, which no user has.
	if err != nil || uid == 1<<32-1 {
		return 0, fmt.Errorf("id -u printed %q, which is no uid", output)
	}
	return uint32(uid), nil
}

// wslConfDefaultUser returns the default key of the [user] section of a
// wsl.conf, and whether there is one. An empty one names no one. The file
// came out of an image, so what this returns is checked before it is used.
func wslConfDefaultUser(content []byte) (string, bool) {
	return wslConfValue(content, "user", "default")
}

// wslConfValue returns a key of a section of a wsl.conf, and whether there
// is one: section and key names in any case, spaces around the "=", "#"
// and ";" comment lines, CRLF line ends, and a value in double quotes. The
// last one counts, and an empty one is none.
func wslConfValue(content []byte, wantSection, wantKey string) (string, bool) {
	section := ""
	value, found := "", false
	for line := range strings.SplitSeq(string(content), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			section = ""
			if end := strings.IndexByte(line, ']'); end > 0 {
				section = strings.TrimSpace(line[1:end])
			}
			continue
		}
		key, lineValue, hasValue := strings.Cut(line, "=")
		if !hasValue || !strings.EqualFold(section, wantSection) || !strings.EqualFold(strings.TrimSpace(key), wantKey) {
			continue
		}
		lineValue = strings.TrimSpace(lineValue)
		if len(lineValue) >= 2 && lineValue[0] == '"' && lineValue[len(lineValue)-1] == '"' {
			lineValue = lineValue[1 : len(lineValue)-1]
		}
		value, found = lineValue, lineValue != ""
	}
	return value, found
}

// undoRegistration unregisters the distribution after a failure, so that a
// failed import leaves nothing registered, and returns exitCode.
func (a *App) undoRegistration(name string, exitCode int) int {
	a.stderrf("frostroot: unregistering %s\n", name)
	if err := a.wsl.Unregister(name); err != nil {
		a.stderrf("frostroot import: could not unregister %s: %v; remove it with: wslconfig /unregister %s\n", name, err, name)
	}
	return exitCode
}

// importExitCode is the exit code of a failure of the WSL API: 1 for what
// the user can fix, a Windows without WSL or a name already taken, and 2
// for the rest, a tarball Windows refused among them.
func importExitCode(err error) int {
	switch {
	case errors.Is(err, wslapi.ErrNoWSL), errors.Is(err, wslapi.ErrNotWindows), errors.Is(err, wslapi.ErrAlreadyRegistered):
		return exitUserError
	default:
		return exitBuildFailed
	}
}
