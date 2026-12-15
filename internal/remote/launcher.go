package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"frostroot/internal/export"
	"frostroot/internal/recipe"
	"frostroot/internal/transfer"
)

// Errors of a build in the guest that the user can fix: exit 1. Compare
// with errors.Is.
var (
	// ErrNoGuest means the guest image is not where guest fetch puts it, or
	// is not the bytes this frostroot pins.
	ErrNoGuest = errors.New("the guest image is not in place")
	// ErrNoLinuxBinary means the Linux frostroot that runs in the guest is
	// not beside this one, is not the bytes this one pins, or this one
	// pins none.
	ErrNoLinuxBinary = errors.New("the Linux frostroot is not in place")
	// ErrNoRoom means the disk the guest's overlay goes on has less free
	// space than a build needs, which is found before QEMU starts: an
	// overlay on NTFS grows as the guest writes and never shrinks.
	ErrNoRoom = errors.New("not enough free disk for a build in the guest")
	// ErrOutputInTheWay means a directory is where the lock or the output
	// goes, which no rename can replace, or the recipe directory cannot be
	// written.
	ErrOutputInTheWay = errors.New("cannot write the build output")
	// ErrMissingInput means a file the build reads is not in the recipe
	// directory: offline, a file of the pool that vendor has not fetched.
	ErrMissingInput = errors.New("a file the build reads is missing")
)

// Errors of a build in the guest that the user cannot fix: exit 2.
var (
	// ErrGuestChecksum means a file came back from the guest, or went into
	// it, with other bytes than the guest named.
	ErrGuestChecksum = errors.New("a file crossed with another checksum than the guest named")
	// ErrGuestLock means the lock the guest sent is not one this build can
	// have written: it does not parse, names a field frostroot does not
	// know, or describes another image.
	ErrGuestLock = errors.New("the guest sent a lock this build cannot have written")
	// ErrGuestFiles means the guest refused or failed to take the files a
	// build reads, or did not send what a finished build leaves.
	ErrGuestFiles = errors.New("the files of the build did not cross")
)

// GuestExitError is returned when the build in the guest ran and exited
// with a status other than 0: Code is that status, which frostroot.exe
// exits with, as the Linux frostroot would have.
type GuestExitError struct {
	Code int
}

func (e *GuestExitError) Error() string {
	return fmt.Sprintf("the build in the guest exited with status %d", e.Code)
}

// The free disk a build needs where the guest's overlay goes, before the
// files it is sent, by target: the largest overlay a single online build
// of each target made, plus its output, with room for a recipe of more
// packages than the one measured. The windows-build scenario measured them
// on 2026-12-04, with a recipe of git alone and the guest pinned then,
// sampling the guest's work directory every five seconds through one
// online build in a fresh guest:
//
//   - Ubuntu 24.04 for WSL: 1,404,306,779 bytes of overlay at its largest
//     (1,392,510,170 in an earlier run), and a tarball of 143,021,352;
//   - Fedora 44 for WSL: 2,227,766,250 bytes, and a tarball of 164,937,184;
//   - Ubuntu 24.04 as a disk: 8,232,043,666 bytes, and a raw image of
//     2,552,233,984 bytes as its size says (it is sparse).
//
// So 2.4 GB for a tarball's build and 10.8 GB for a disk's. A tarball's
// floor is 4 GiB, a disk's 16 GiB, about one and a half times each; an
// overlay on NTFS grows as the guest writes and never shrinks, so what a
// build can take is what it must find. The scenario checks them still.
const (
	minFreeBytesTarball int64 = 4 << 30
	minFreeBytesDisk    int64 = 16 << 30
)

// The caps on what comes back from the guest. A lock of tens of thousands
// of packages is a few MiB; logs are mmdebstrap's and mkosi's whole output.
const (
	maxLockBytes     int64 = 64 << 20
	maxOutputBytes   int64 = 1 << 40
	maxLogFileBytes  int64 = 1 << 30
	maxLogTotalBytes int64 = 4 << 30
)

// stopTimeout bounds asking the guest to power off before QEMU is ended.
const stopTimeout = 30 * time.Second

// cleanupTimeout bounds bringing the logs back after a failed or
// interrupted build: they are megabytes, which cross in seconds.
const cleanupTimeout = 5 * time.Minute

// caBundleName is what --ca-bundle's file is called in the guest, in a
// directory beside the recipe directory and outside it; guestCABundleArg
// is how the build, run in the recipe directory, names it.
const (
	caBundleName     = "ca-bundle.pem"
	guestCABundleArg = "../trust/" + caBundleName
)

// Step is a step of a build in the guest, which the launcher reports as it
// starts it.
type Step int

// The steps, in the order a build takes them. StepFetchLogs comes only
// after a failure.
const (
	StepCheckHost Step = iota
	StepStartGuest
	StepInstallBinary
	StepSendFiles
	StepBuild
	StepFetchOutputs
	StepPlace
	StepFetchLogs
)

// GuestDir names a directory in the guest that files are sent into.
type GuestDir int

// The directories a build's files go into.
const (
	// GuestRecipeDir is the recipe directory the build runs in.
	GuestRecipeDir GuestDir = iota
	// GuestTrustDir holds --ca-bundle's file, beside the recipe directory.
	GuestTrustDir
)

// Backend is where a build's guest runs: QEMU on this machine, or in a
// test a fake. A WSL 2 backend could be another.
type Backend interface {
	// CheckHost refuses, before anything starts, a host the guest cannot
	// run on: no usable QEMU, no guest image of the pinned bytes, or less
	// than needBytes free where the guest's files go.
	CheckHost(ctx context.Context, needBytes int64) error
	// StartGuest boots a guest and returns once it answers. When it fails,
	// nothing of the guest is left running or on disk.
	StartGuest(ctx context.Context) (GuestSession, error)
}

// GuestSession is a running build guest: one method per step the launcher takes
// in it. A method's stream is the launcher's to write or read; what a step
// runs in the guest is the guest's.
type GuestSession interface {
	// InstallBinary writes binary into the guest as the frostroot it runs
	// and returns the SHA-256 of what landed, as the guest computed it, in
	// lower-case hex.
	InstallBinary(ctx context.Context, binary io.Reader) (string, error)
	// SendFiles gives stream to frostroot guest receive, into the guest
	// directory into: the names it may receive, one per line, an empty
	// line, then the set.
	SendFiles(ctx context.Context, into GuestDir, stream io.Reader) error
	// Build runs frostroot with args in the guest's recipe directory, with
	// environment added to its own, relays its standard error to stderr,
	// and returns its exit status. A done ctx interrupts it as a Ctrl-C
	// would, and its status, 130, is still returned.
	Build(ctx context.Context, args []string, environment []Variable, stderr io.Writer) (int, error)
	// FetchOutputs writes to stream what frostroot guest send sends of the
	// guest's recipe directory: the lock and the output.
	FetchOutputs(ctx context.Context, stream io.Writer) error
	// FetchLogs writes to stream what frostroot guest send --logs sends.
	FetchLogs(ctx context.Context, stream io.Writer) error
	// Abandon ends the guest at once, for a second Ctrl-C: every step under
	// way fails. Stop still removes what it leaves.
	Abandon()
	// Stop ends the guest, asking it to power off first while ctx lasts,
	// and removes its files on the host: the overlay and the keys, or with
	// options.KeepWorkspace all but the keys, whose directory it returns.
	// It may be called more than once; the calls after the first do
	// nothing.
	Stop(ctx context.Context, options StopOptions) (string, error)
}

// StopOptions say what GuestSession.Stop keeps.
type StopOptions struct {
	// KeepWorkspace keeps the overlay, for --keep-work.
	KeepWorkspace bool
	// ConsoleDir, when set, receives the guest's serial console log.
	ConsoleDir string
}

// LockIdentity is what a lock the guest sends must say of the image.
type LockIdentity struct {
	Distro, Release, Arch string
}

// Request is one build in the guest.
type Request struct {
	// RecipeDir holds frostroot.toml; the lock and dist/ go here.
	RecipeDir string
	// Inputs are the files of RecipeDir the build reads, slash-separated
	// and relative to it: builder.InputFiles.
	Inputs []string
	// CABundle is --ca-bundle's certificates, nil without it.
	CABundle []byte
	// LockName and OutputName are what a finished build leaves in the
	// recipe directory, slash-separated: frostroot.lock and the tarball or
	// image under dist/.
	LockName, OutputName string
	// OutputNoun names the output: "tarball" or "image".
	OutputNoun string
	// Disk says the output is a disk image, which needs more room.
	Disk bool
	// Lock is what the lock that comes back must describe.
	Lock LockIdentity
	// LogNames are the logs a failed build's work directory may hold,
	// slash-separated: builder.LogNames.
	LogNames []string
	// LogRoot is the directory under which a failed build's logs come back,
	// each build's in a directory of its own.
	LogRoot string
	// The build's flags, as the user gave them.
	Offline, Insecure, KeepWork bool
	MirrorURL                   string
	// Environment is what the build in the guest gets added to its own:
	// GuestEnvironment's variables.
	Environment []Variable
	// LinuxBinary is the Linux frostroot that runs in the guest;
	// LinuxBinarySHA256 its pinned checksum, in lower-case hex, "" when
	// this frostroot pins none.
	LinuxBinary, LinuxBinarySHA256 string
	// Abandoned is closed at a second Ctrl-C: the guest is ended at once.
	Abandoned <-chan struct{}
	// OnStep is told each step as it starts; nil tells nothing.
	OnStep func(Step)
	// OnGuestLine is given each line the build in the guest writes to its
	// standard error, without its line break; nil discards them.
	OnGuestLine func(line string)
}

// Result is what a build in the guest left.
type Result struct {
	// LockPath and OutputPath are where the lock and the output were
	// placed, on success. Offline, the lock is the one rebuilt from.
	LockPath, OutputPath string
	// Lock is the lock, parsed.
	Lock recipe.Lockfile
	// KeptWorkspace is the guest's overlay directory, kept by --keep-work.
	KeptWorkspace string
	// LogsDir holds what came back of a failed build: its logs and the
	// guest's console. "" when nothing did.
	LogsDir string
	// CleanupErr is set when the build succeeded but the guest's files
	// could not all be removed.
	CleanupErr error
}

// Launcher runs a build in a guest. Its zero value is not usable: Backend
// is required.
type Launcher struct {
	Backend Backend
	// FreeSpace returns the bytes free to this user on the disk that holds
	// a directory; nil means the system's answer.
	FreeSpace func(dir string) (int64, error)
	// HostCheck is what Build checks the host with at StepCheckHost; nil
	// means CheckHost. A caller that checks the host before a build too,
	// as a page that says whether the machine is ready does, passes its own
	// check, which calls CheckHost, so that the two are one check.
	HostCheck func(ctx context.Context, request Request) error
}

// CheckHost refuses, before anything starts, a host the build request asks
// for cannot run on: a Linux frostroot that is missing or not the pinned
// one, a directory where the lock or the output goes, a file the build
// reads that is missing, and what the backend refuses: no usable QEMU, no
// guest image of the pinned bytes, or less free disk than the build's
// floor, a disk's or a tarball's, and its files need. A request with only
// the Linux frostroot and its pin is a tarball's build that reads no
// files, which checks everything but a recipe directory.
func (l Launcher) CheckHost(ctx context.Context, request Request) error {
	if l.Backend == nil {
		return errors.New("no backend to build in")
	}
	if err := checkLinuxBinary(request.LinuxBinary, request.LinuxBinarySHA256); err != nil {
		return err
	}
	for _, name := range []string{request.LockName, request.OutputName} {
		// A request with neither checks nothing here: Lstat("") fails.
		target := filepath.Join(request.RecipeDir, filepath.FromSlash(name))
		if info, err := os.Lstat(target); err == nil && info.IsDir() {
			return fmt.Errorf("%w: %s is a directory", ErrOutputInTheWay, target)
		}
	}
	inputBytes, err := inputSize(request)
	if err != nil {
		return err
	}
	floor := minFreeBytesTarball
	if request.Disk {
		floor = minFreeBytesDisk
	}
	return l.Backend.CheckHost(ctx, floor+inputBytes)
}

// Build runs the build request asks for in a fresh guest and places what
// it made. In order: it checks the Linux binary against its pin and the
// host for QEMU, the guest image and free disk; starts the guest; puts the
// binary in and checks it there; sends the files the build reads; runs
// frostroot build --plain with the flags rebuilt from their values and
// relays its lines; brings the lock and the output back, each checked
// against the SHA-256 the guest named, into a directory of its own in the
// recipe directory; parses the lock as hostile input; and places both
// with export.Place. After a failure it brings the build's logs back, if
// the guest still answers. On every path it ends the guest and removes the
// overlay and the keys, and the directory things came back into.
//
// A failed or interrupted build writes no lock, no output and no temporary
// file, and leaves a previous image and its lock as they were. A build in
// the guest that exits with a status other than 0 is a *GuestExitError.
// When ctx is done the build in the guest is interrupted, as a Ctrl-C
// interrupts it on Linux, and the error is ctx's or a *GuestExitError of
// 130.
func (l Launcher) Build(ctx context.Context, request Request) (result Result, err error) {
	if l.Backend == nil {
		return Result{}, errors.New("no backend to build in")
	}
	report := func(step Step) {
		if request.OnStep != nil {
			request.OnStep(step)
		}
	}
	report(StepCheckHost)
	checkHost := l.HostCheck
	if checkHost == nil {
		checkHost = l.CheckHost
	}
	if err := checkHost(ctx, request); err != nil {
		return Result{}, err
	}
	lockPath := filepath.Join(request.RecipeDir, filepath.FromSlash(request.LockName))
	outputPath := filepath.Join(request.RecipeDir, filepath.FromSlash(request.OutputName))

	// What comes back lands in a directory of the recipe directory's own,
	// so that placing it is a rename, and a recipe directory that cannot
	// be written is found before the guest starts.
	receiveDir, err := os.MkdirTemp(request.RecipeDir, ".frostroot-guest-*.tmp")
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrOutputInTheWay, err)
	}
	defer func() {
		removeErr := os.RemoveAll(receiveDir)
		switch {
		case removeErr == nil:
		case err == nil:
			result.CleanupErr = errors.Join(result.CleanupErr, fmt.Errorf("removing %s: %w", receiveDir, removeErr))
		default:
			err = errors.Join(err, fmt.Errorf("removing %s: %w", receiveDir, removeErr))
		}
	}()

	report(StepStartGuest)
	guest, err := l.Backend.StartGuest(ctx)
	if err != nil {
		return keepBootConsole(request, err), fmt.Errorf("starting the guest: %w", err)
	}
	run := &guestRun{guest: guest, request: request}
	stopWatching := run.watchAbandoned()
	defer func() {
		stopWatching()
		kept, stopErr := run.stop(ctx, err != nil, &result)
		result.KeptWorkspace = kept
		if result.LogsDir != "" && isEmptyDir(result.LogsDir) {
			// Nothing came back: no log, and no console.
			_ = os.Remove(result.LogsDir) // an empty directory; nothing is lost
			result.LogsDir = ""
		}
		if stopErr == nil {
			return
		}
		if err == nil {
			result.CleanupErr = stopErr
			return
		}
		err = errors.Join(err, stopErr)
	}()

	report(StepInstallBinary)
	if err := run.installBinary(ctx); err != nil {
		return result, err
	}
	report(StepSendFiles)
	if err := run.sendFiles(ctx, receiveDir); err != nil {
		return result, err
	}
	report(StepBuild)
	stderr := newLineWriter(request.OnGuestLine)
	status, err := guest.Build(ctx, guestBuildArgs(request), request.Environment, stderr)
	stderr.flush()
	if err != nil {
		return result, fmt.Errorf("building in the guest: %w", err)
	}
	if status != 0 {
		run.fetchLogs(ctx, &result)
		return result, &GuestExitError{Code: status}
	}
	if err := ctx.Err(); err != nil {
		// The build finished as the Ctrl-C came: nothing is brought back.
		return result, err
	}

	report(StepFetchOutputs)
	if err := run.fetchOutputs(ctx, receiveDir, l.freeSpace()); err != nil {
		return result, err
	}
	receivedLock := filepath.Join(receiveDir, filepath.FromSlash(request.LockName))
	lock, err := checkGuestLock(receivedLock, request.Lock)
	if err != nil {
		return result, err
	}
	newLockPath := receivedLock
	if request.Offline {
		// An offline build reads the lock and writes none: the guest sends
		// back the one it was sent, which must not have changed.
		if err := checkLockUnchanged(receivedLock, lockPath); err != nil {
			return result, err
		}
		newLockPath = ""
	}
	// The guest has done its work; it ends before anything lands in dist/,
	// so that a second Ctrl-C from here has no QEMU left to end.
	if _, err := run.stop(ctx, false, &result); err != nil {
		result.CleanupErr = err
	}

	report(StepPlace)
	placement := export.Placement{
		BuiltPath:   filepath.Join(receiveDir, filepath.FromSlash(request.OutputName)),
		OutputPath:  outputPath,
		OutputNoun:  request.OutputNoun,
		NewLockPath: newLockPath,
		LockPath:    lockPath,
	}
	if err := export.Place(ctx, placement, nil); err != nil {
		return result, err
	}
	result.LockPath, result.OutputPath, result.Lock = lockPath, outputPath, lock
	return result, nil
}

// freeSpace returns l's way of reading free disk.
func (l Launcher) freeSpace() func(string) (int64, error) {
	if l.FreeSpace != nil {
		return l.FreeSpace
	}
	return diskFreeBytes
}

// guestRun is one guest, from its start to its end.
type guestRun struct {
	guest   GuestSession
	request Request

	stopOnce sync.Once
	kept     string
	stopErr  error
	// logsDir is where the logs and the console of a failed build come
	// back, made when the first of them is fetched.
	logsDir string
}

// watchAbandoned ends the guest at once when the request is abandoned, and
// returns the function that stops watching.
func (r *guestRun) watchAbandoned() func() {
	if r.request.Abandoned == nil {
		return func() {}
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		select {
		case <-r.request.Abandoned:
			r.guest.Abandon()
		case <-done:
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}

// stop ends the guest once. After a failure it keeps the guest's console
// with the logs.
func (r *guestRun) stop(ctx context.Context, failed bool, result *Result) (string, error) {
	r.stopOnce.Do(func() {
		options := StopOptions{KeepWorkspace: r.request.KeepWork}
		if failed {
			if logsDir, err := r.ensureLogsDir(); err == nil {
				options.ConsoleDir = logsDir
				result.LogsDir = logsDir
			}
		}
		stopCtx, cancel := r.cleanupContext(ctx, stopTimeout)
		defer cancel()
		r.kept, r.stopErr = r.guest.Stop(stopCtx, options)
	})
	return r.kept, r.stopErr
}

// cleanupContext returns a context for what still has to be done once ctx
// may be done: it lasts timeout, or until the request is abandoned.
func (r *guestRun) cleanupContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	if r.request.Abandoned != nil {
		go func() {
			select {
			case <-r.request.Abandoned:
				cancel()
			case <-cleanupCtx.Done():
			}
		}()
	}
	return cleanupCtx, cancel
}

// bootConsoleName is the file a guest that did not start leaves its
// console in, in the failed build's logs directory.
const bootConsoleName = "guest-console.log"

// keepBootConsole writes the console a BootError carries into a logs
// directory of its own, and returns the Result that names it; a Result
// naming nothing when err carries no console or it cannot be written.
func keepBootConsole(request Request, err error) Result {
	var boot *BootError
	if !errors.As(err, &boot) || len(boot.Console) == 0 {
		return Result{}
	}
	run := &guestRun{request: request}
	logsDir, dirErr := run.ensureLogsDir()
	if dirErr != nil {
		return Result{}
	}
	consolePath := filepath.Join(logsDir, bootConsoleName)
	if writeErr := os.WriteFile(consolePath, boot.Console, 0o644); writeErr != nil {
		// Best effort: only what was just made, and the failure to start is
		// what is reported.
		_ = os.Remove(consolePath)
		_ = os.Remove(logsDir)
		return Result{}
	}
	return Result{LogsDir: logsDir}
}

// ensureLogsDir makes the directory a failed build's logs come back into.
func (r *guestRun) ensureLogsDir() (string, error) {
	if r.logsDir != "" {
		return r.logsDir, nil
	}
	if r.request.LogRoot == "" {
		return "", errors.New("no directory to bring the logs back into")
	}
	if err := os.MkdirAll(r.request.LogRoot, 0o755); err != nil {
		return "", err
	}
	logsDir, err := os.MkdirTemp(r.request.LogRoot, "build-*")
	if err != nil {
		return "", err
	}
	r.logsDir = logsDir
	return logsDir, nil
}

// installBinary puts the Linux frostroot into the guest and checks what
// landed against its pin.
func (r *guestRun) installBinary(ctx context.Context) error {
	binary, err := os.Open(r.request.LinuxBinary)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoLinuxBinary, err)
	}
	defer func() { _ = binary.Close() }() // read only; nothing is lost
	landed, err := r.guest.InstallBinary(ctx, binary)
	if err != nil {
		return fmt.Errorf("putting the Linux frostroot into the guest: %w", err)
	}
	if landed != r.request.LinuxBinarySHA256 {
		return fmt.Errorf("%w: the Linux frostroot's SHA-256 in the guest is %q, and it is pinned as %s", ErrGuestChecksum, landed, r.request.LinuxBinarySHA256)
	}
	return nil
}

// sendFiles sends the build's files into the guest: the recipe
// directory's, and --ca-bundle's file, which is staged in stagingDir to be
// sent from there.
func (r *guestRun) sendFiles(ctx context.Context, stagingDir string) error {
	if err := r.send(ctx, GuestRecipeDir, r.request.RecipeDir, r.request.Inputs); err != nil {
		return err
	}
	if r.request.CABundle == nil {
		return nil
	}
	trustDir := filepath.Join(stagingDir, "trust")
	if err := os.Mkdir(trustDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(trustDir, caBundleName), r.request.CABundle, 0o644); err != nil {
		return err
	}
	return r.send(ctx, GuestTrustDir, trustDir, []string{caBundleName})
}

// send sends names, relative to directory, into the guest directory into.
func (r *guestRun) send(ctx context.Context, into GuestDir, directory string, names []string) error {
	reader, writer := io.Pipe()
	sendCtx, cancelSend := context.WithCancel(ctx)
	defer cancelSend()
	sent := make(chan error, 1)
	go func() {
		err := writeFileSet(sendCtx, writer, directory, names)
		_ = writer.CloseWithError(err) // a nil error closes it as an end
		sent <- err
	}()
	guestErr := r.guest.SendFiles(ctx, into, reader)
	// The guest has stopped reading, whether it took everything or not.
	_ = reader.CloseWithError(io.ErrClosedPipe) // the writer sees it; nothing else reads
	cancelSend()
	sendErr := <-sent
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case guestErr != nil:
		return fmt.Errorf("%w: sending the build's files into the guest: %w", ErrGuestFiles, guestErr)
	case sendErr != nil:
		return fmt.Errorf("sending the build's files into the guest: %w", sendErr)
	}
	return nil
}

// writeFileSet writes what guest receive reads: the names, one per line,
// an empty line, then the set.
func writeFileSet(ctx context.Context, output io.Writer, directory string, names []string) error {
	var header bytes.Buffer
	for _, name := range names {
		header.WriteString(name + "\n")
	}
	header.WriteString("\n")
	if _, err := output.Write(header.Bytes()); err != nil {
		return err
	}
	_, err := transfer.Send(ctx, output, directory, names)
	return err
}

// fetchOutputs brings the lock and the output back into receiveDir,
// each checked against the SHA-256 the guest named, the output bounded by
// the free space where it lands and the lock by maxLockBytes, both from
// the size the guest declares, before any of the file is read.
func (r *guestRun) fetchOutputs(ctx context.Context, receiveDir string, freeSpace func(string) (int64, error)) error {
	outputCap := maxOutputBytes
	if free, err := freeSpace(receiveDir); err == nil && free < outputCap {
		outputCap = max(free, 0)
	}
	options := transfer.ReceiveOptions{
		Directory:    receiveDir,
		Names:        []string{r.request.LockName, r.request.OutputName},
		MaxFileSize:  outputCap,
		MaxSizes:     map[string]int64{r.request.LockName: maxLockBytes},
		MaxTotalSize: outputCap + maxLockBytes,
	}
	landed, err := r.receive(ctx, r.guest.FetchOutputs, options)
	if err != nil {
		return err
	}
	for _, name := range options.Names {
		if !landedHas(landed, name) {
			return fmt.Errorf("%w: the guest sent no %s", ErrGuestFiles, name)
		}
	}
	return nil
}

// fetchLogs brings a failed build's logs back into the logs directory, as
// far as the guest still answers. It reports nothing of its own failure:
// the build has failed already, and that is the error the caller returns.
func (r *guestRun) fetchLogs(ctx context.Context, result *Result) {
	if r.request.OnStep != nil {
		r.request.OnStep(StepFetchLogs)
	}
	logsDir, err := r.ensureLogsDir()
	if err != nil {
		return
	}
	result.LogsDir = logsDir
	fetchCtx, cancel := r.cleanupContext(ctx, cleanupTimeout)
	defer cancel()
	_, _ = r.receive(fetchCtx, r.guest.FetchLogs, transfer.ReceiveOptions{
		Directory:    logsDir,
		Names:        r.request.LogNames,
		MaxFileSize:  maxLogFileBytes,
		MaxTotalSize: maxLogTotalBytes,
	})
}

// receive runs fetch, which writes a stream, and receives that stream with
// options. When receiving fails, the guest is ended at once: its sender
// blocks on a stream nobody reads, and nothing more of it is wanted.
func (r *guestRun) receive(ctx context.Context, fetch func(context.Context, io.Writer) error, options transfer.ReceiveOptions) ([]transfer.File, error) {
	reader, writer := io.Pipe()
	fetched := make(chan error, 1)
	go func() {
		err := fetch(ctx, writer)
		if err == nil {
			err = io.EOF
		}
		_ = writer.CloseWithError(err) // io.EOF ends the stream as it should
		fetched <- err
	}()
	landed, receiveErr := transfer.Receive(ctx, reader, options)
	if receiveErr != nil {
		_ = reader.CloseWithError(receiveErr) // the sender's next write fails
		r.guest.Abandon()
	}
	fetchErr := <-fetched
	if errors.Is(fetchErr, io.EOF) {
		fetchErr = nil
	}
	switch {
	case ctx.Err() != nil:
		return landed, ctx.Err()
	case errors.Is(receiveErr, transfer.ErrChecksumMismatch):
		return landed, fmt.Errorf("%w: %w", ErrGuestChecksum, receiveErr)
	case receiveErr != nil && fetchErr != nil:
		// The guest's side says why the stream broke.
		return landed, fmt.Errorf("%w: %w", ErrGuestFiles, fetchErr)
	case receiveErr != nil:
		return landed, fmt.Errorf("%w: %w", ErrGuestFiles, receiveErr)
	case fetchErr != nil:
		return landed, fmt.Errorf("%w: %w", ErrGuestFiles, fetchErr)
	}
	return landed, nil
}

// isEmptyDir reports whether dir is a directory with nothing in it.
func isEmptyDir(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) == 0
}

// landedHas reports whether name is among landed.
func landedHas(landed []transfer.File, name string) bool {
	for _, file := range landed {
		if file.Name == name {
			return true
		}
	}
	return false
}

// guestBuildArgs returns the arguments of frostroot in the guest: guest
// build, which is build that also tells a failure's kind in a line of its
// standard error, with the flags the user gave, each rebuilt from its
// parsed value. The build always prints lines: nothing in the guest is a
// terminal.
func guestBuildArgs(request Request) []string {
	args := []string{"guest", "build", "--plain"}
	if request.Offline {
		args = append(args, "--offline")
	}
	if request.MirrorURL != "" {
		args = append(args, "--mirror", request.MirrorURL)
	}
	if request.CABundle != nil {
		args = append(args, "--ca-bundle", guestCABundleArg)
	}
	if request.Insecure {
		args = append(args, "--insecure")
	}
	if request.KeepWork {
		args = append(args, "--keep-work")
	}
	return args
}

// checkLinuxBinary refuses a Linux frostroot that is missing or not the
// pinned bytes, or a pin that pins nothing.
func checkLinuxBinary(binaryPath, pinnedSHA256 string) error {
	if !validSHA256.MatchString(pinnedSHA256) {
		return fmt.Errorf("%w: this frostroot was built without the Linux frostroot's SHA-256, which the release sets with -ldflags -X", ErrNoLinuxBinary)
	}
	binary, err := os.Open(binaryPath)
	if err != nil {
		return fmt.Errorf("%w: %w; it comes in the same zip as this one, and goes beside it", ErrNoLinuxBinary, err)
	}
	defer func() { _ = binary.Close() }() // read only; nothing is lost
	digest := sha256.New()
	if _, err := io.Copy(digest, binary); err != nil {
		return fmt.Errorf("%w: reading %s: %w", ErrNoLinuxBinary, binaryPath, err)
	}
	if got := hex.EncodeToString(digest.Sum(nil)); got != pinnedSHA256 {
		return fmt.Errorf("%w: %s has SHA-256 %s, and this frostroot pins %s; take both from one release", ErrNoLinuxBinary, binaryPath, got, pinnedSHA256)
	}
	return nil
}

// inputSize returns the bytes the build's files take, which the guest's
// overlay holds too.
func inputSize(request Request) (int64, error) {
	total := int64(len(request.CABundle))
	for _, name := range request.Inputs {
		info, err := os.Stat(filepath.Join(request.RecipeDir, filepath.FromSlash(path.Clean(name))))
		if errors.Is(err, os.ErrNotExist) && strings.HasPrefix(name, "vendor/") {
			return 0, fmt.Errorf("%w: %s; run frostroot vendor", ErrMissingInput, name)
		}
		if err != nil {
			return 0, fmt.Errorf("%w: %w", ErrMissingInput, err)
		}
		total += info.Size()
	}
	return total, nil
}

// checkGuestLock parses the lock the guest sent as the hostile input it is,
// and refuses one that does not describe the image built.
func checkGuestLock(lockPath string, want LockIdentity) (recipe.Lockfile, error) {
	lock, err := recipe.LoadLock(lockPath)
	if err != nil {
		return recipe.Lockfile{}, fmt.Errorf("%w: %w", ErrGuestLock, err)
	}
	var problems []string
	if lock.Version != 1 {
		problems = append(problems, fmt.Sprintf("version %d, where frostroot writes 1", lock.Version))
	}
	if lock.Distro != want.Distro || lock.Release != want.Release || lock.Arch != want.Arch {
		problems = append(problems, fmt.Sprintf("an image of %s %s %s, where the recipe asks for %s %s %s", lock.Distro, lock.Release, lock.Arch, want.Distro, want.Release, want.Arch))
	}
	if len(problems) > 0 {
		return recipe.Lockfile{}, fmt.Errorf("%w: it says %s", ErrGuestLock, strings.Join(problems, "; "))
	}
	return lock, nil
}

// checkLockUnchanged refuses a lock an offline build sent back that is not
// the bytes it was sent.
func checkLockUnchanged(receivedPath, lockPath string) error {
	received, err := os.ReadFile(receivedPath)
	if err != nil {
		return err
	}
	sent, err := os.ReadFile(lockPath)
	if err != nil {
		return fmt.Errorf("reading %s again: %w", lockPath, err)
	}
	if !bytes.Equal(received, sent) {
		return fmt.Errorf("%w: an offline build sent back another lock than it was given", ErrGuestLock)
	}
	return nil
}

// maxGuestLineBytes bounds a line of the guest's output held before it is
// relayed: a longer one is relayed in pieces.
const maxGuestLineBytes = 64 << 10

// lineWriter relays what is written to it a whole line at a time, so that
// the guest's lines are not cut by the launcher's own.
type lineWriter struct {
	onLine  func(string)
	pending []byte
}

func newLineWriter(onLine func(string)) *lineWriter {
	return &lineWriter{onLine: onLine}
}

func (w *lineWriter) Write(data []byte) (int, error) {
	w.pending = append(w.pending, data...)
	for {
		end := bytes.IndexByte(w.pending, '\n')
		if end < 0 {
			break
		}
		w.emit(w.pending[:end])
		w.pending = w.pending[end+1:]
	}
	for len(w.pending) >= maxGuestLineBytes {
		w.emit(w.pending[:maxGuestLineBytes])
		w.pending = w.pending[maxGuestLineBytes:]
	}
	w.pending = append([]byte(nil), w.pending...)
	return len(data), nil
}

// flush relays what is left of a last line without its line break.
func (w *lineWriter) flush() {
	if len(w.pending) > 0 {
		w.emit(w.pending)
		w.pending = nil
	}
}

func (w *lineWriter) emit(line []byte) {
	if w.onLine != nil {
		w.onLine(strings.TrimSuffix(string(line), "\r"))
	}
}
