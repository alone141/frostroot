package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"frostroot/internal/builder"
	"frostroot/internal/distro"
	"frostroot/internal/pool"
	"frostroot/internal/recipe"
	"frostroot/internal/remote"
	"frostroot/internal/tui"
	"frostroot/internal/vm"
)

// archiveUnreachableMessages are apt and mmdebstrap messages meaning the
// archive could not be reached, as opposed to, say, a package that does not
// exist.
var archiveUnreachableMessages = []string{
	"Failed to fetch", "Temporary failure resolving", "Could not resolve",
	"Could not connect", "Connection failed", "Connection timed out",
	"Unable to connect", "No route to host", "404  Not Found",
}

const buildUsageText = `usage: frostroot build [--mirror URL | --offline] [--ca-bundle FILE] [--insecure] [--keep-work] [--plain]

Build frostroot.lock and dist/<name>-<distro>-<release>-amd64.tar.gz from frostroot.toml.
Needs Linux, network, and user namespaces or root: mmdebstrap for Ubuntu, and
for Fedora mkosi 20.2, dnf, rpm, createrepo_c and bubblewrap, which make a
Fedora tools tree that then makes the image. Never prompts.
WSL 1 cannot build an image, even as root: build on Linux or in a WSL 2
distribution, and bring the image here.

On Windows, as frostroot.exe, build runs the Linux build in a guest under
QEMU, which it never downloads: QEMU 11.1.0 for Windows, found where
FROSTROOT_QEMU names, on PATH or in %ProgramFiles%\qemu; the guest image,
which frostroot guest fetch puts in place; and frostroot-linux-amd64 beside
frostroot.exe, as the release's zip holds them. Only the files the build
reads cross into the guest, and the lock and the output come back, each
checked against the SHA-256 the guest named. Progress is printed as lines.
The guest gets 2048 MiB and up to 4 processors, which FROSTROOT_VM_MEMORY (in
MiB) and FROSTROOT_VM_CPUS change, and 10 minutes to answer, which
FROSTROOT_VM_BOOT_TIMEOUT changes. Of the environment only SOURCE_DATE_EPOCH
and the proxy variables reach the build, and a proxy at 127.0.0.1 or
localhost is given to the guest at 10.0.2.2, which says so without the
proxy's credentials. A disk with less free space than a build needs is
refused (exit 1) before QEMU starts, and so, with --offline, is a pool file
missing or changed since vendor fetched it. A failed build's logs and the
guest's console come back to a directory the message names; --keep-work
keeps the guest's overlay too. The first Ctrl-C interrupts the build in the
guest and waits for it; a second ends the guest at once. An offline build
in the guest of an Ubuntu WSL image or an Ubuntu disk is the same bytes as
one of the same lock on Linux. A Fedora one holds the same files, with the
same contents, owners and times, but is not promised the same bytes: the
order of its members and which name of a hardlink group is stored as the
file follow the file system it was assembled on.
mmdebstrap mounts /proc, /sys and /dev in the image as it installs, which takes
mount and, as root, CAP_SYS_ADMIN: a container has it only when started with
it. A host where it cannot is refused (exit 1) rather than given an incomplete
image.
The image is frozen at the instant the build starts, or at SOURCE_DATE_EPOCH
when that is set: no file in it is dated later, and the lock records the instant.

A disk recipe (target = "disk") builds dist/<name>-<distro>-<release>-amd64.img
instead: a raw GPT image that boots a PC or a VM with Secure Boot on, which
asks for its user's password at the first boot. The disk is assembled by a
tree of tools the build makes first, which needs bubblewrap, and uidmap
unless run as root; the lock records the tree and the disk's layout. The
build holds about three times the image's size in its work directory.

On a network that inspects TLS, --ca-bundle names a PEM file of certificate
authorities to trust while fetching. It is not installed in the image and not
recorded in the lock, so a build with it produces the same bytes as a build
without it. To have the image trust them too, name the file in [certificates]
in the recipe instead.

--insecure skips certificate verification on every fetch instead, for a
network whose authority you do not have: apt's on the build host and pip's in
the image being built. The packages apt installs are still verified against
their signatures. The Python packages are not: whoever is on the network path
decides what is resolved, and the lock records that it was resolved
unverified. Nothing of the flag reaches the image; apt inside it verifies as
before.

With [archive] in the recipe, build installs from the mirror of Ubuntu's
archive it names, which is yours to trust: no signature on it is checked, in
the build or by apt in the image, and the host needs no ubuntu-keyring. It
asks the mirror first which of the release's pockets it has and enables
those, the release's own always among them; a mirror that does not answer,
or lacks the release, is refused (exit 1) before anything is built. It says
on stderr that the mirror is used unverified, and that it has no -security
when it has none; neither changes the exit code. The lock records
mirror_unverified. --mirror replaces the recipe's mirror for one build, on
the same terms; without [archive], --mirror names a faithful copy of
Ubuntu's archive, checked with Ubuntu's keyring, with its three pockets.
A package no repository has is named after apt's output (exit 1).

With --offline, rebuild the image from frostroot.lock and vendor/debs, or
vendor/rpms for Fedora (see frostroot vendor), without the network: the same
packages at the same versions, verified against the lock, frozen at the lock's
instant, so that every offline build of one lock produces the same bytes. A
Fedora rebuild makes its tools tree from the lock too, and a disk recipe's
rebuild its disk tools tree and the same disk, byte for byte. The lock is
read, not written.

`

// progressEventBuffer is how many progress events may wait for the progress
// screen before the work has to pause for it.
const progressEventBuffer = 256

// vendorDebsDisplayName is how the offline source is shown.
const vendorDebsDisplayName = "vendor/debs"

// fedoraMirrorsDisplayName is how a Fedora build's online source is shown:
// its metalinks choose the mirrors.
const fedoraMirrorsDisplayName = "Fedora's mirrors"

func (a *App) runBuild(args []string) int {
	flags := a.newFlagSet("build", buildUsageText)
	mirrorURL := flags.String("mirror", "", "archive base `URL` to use for this build instead of http://archive.ubuntu.com/ubuntu, or of the recipe's [archive] url")
	offline := flags.Bool("offline", false, "rebuild from frostroot.lock and vendor/, without the network")
	caBundlePath := flags.String("ca-bundle", "", "PEM `FILE` of certificate authorities to trust while fetching, for a network that inspects TLS")
	insecure := flags.Bool("insecure", false, insecureFlagUsage)
	keepWork := flags.Bool("keep-work", false, "keep the work directory after a successful build, and on Windows the guest's overlay")
	plain := flags.Bool("plain", false, "print progress as lines instead of showing the full-screen build screen")
	if exitCode, stop := a.parseFlags(flags, args); stop {
		return exitCode
	}
	if *mirrorURL != "" && *offline {
		a.stderrf("frostroot: --mirror and --offline exclude each other: an offline build installs from what frostroot vendor fetched\n")
		return exitUserError
	}
	if *insecure && *offline {
		// Not an error: a script that always passes the flag should still
		// rebuild offline. There is simply no fetch to skip verifying.
		a.stderrf("note: an offline build fetches nothing, so --insecure changes nothing\n")
		*insecure = false
	}
	if *mirrorURL != "" {
		if err := validateMirrorURL(*mirrorURL); err != nil {
			a.stderrf("frostroot: %v\n", err)
			return exitUserError
		}
	}
	if a.GOOS == "windows" {
		return a.runBuildInGuest(guestBuildFlags{
			mirrorURL: *mirrorURL, caBundlePath: *caBundlePath,
			offline: *offline, keepWork: *keepWork, insecure: *insecure,
		})
	}
	if a.GOOS != "linux" {
		a.stderrf("frostroot: build requires Linux, or Windows with QEMU\n")
		return exitUserError
	}
	imageRecipe, ok := a.loadRecipe()
	if !ok {
		return exitUserError
	}
	family, err := distro.FamilyOf(imageRecipe.Image.Distro)
	if err != nil { // unreachable after validation, but never ignore an error
		a.stderrf("frostroot: %v\n", err)
		return exitUserError
	}
	if family == distro.Fedora {
		return a.runFedoraBuild(imageRecipe, fedoraBuildFlags{
			mirrorURL: *mirrorURL, offline: *offline, keepWork: *keepWork, plain: *plain,
			insecure: *insecure, caBundlePath: *caBundlePath,
		})
	}
	release, err := distro.Lookup(imageRecipe.Image.Release, imageRecipe.Image.Arch)
	if err != nil { // unreachable after validation, but never ignore an error
		a.stderrf("frostroot: %v\n", err)
		return exitUserError
	}
	// The mirror the recipe names, which --mirror replaces for this build.
	archiveURL := release.ArchiveURL
	if recipeMirror := imageRecipe.ArchiveURL(); recipeMirror != "" {
		archiveURL = recipeMirror
	}
	if *mirrorURL != "" {
		archiveURL = *mirrorURL
	}
	if imageRecipe.Archive != nil {
		// Information, every time, offline too: the lock says the same.
		mirrorUsed := archiveURL
		if *offline {
			mirrorUsed = imageRecipe.ArchiveURL()
		}
		a.stderrf("frostroot: archive: %s, used unverified (%s names no key for it)\n", mirrorUsed, recipeFileName)
	}
	if *offline {
		archiveURL = vendorDebsDisplayName
	}
	if release.EndOfLife {
		a.stderrf("warning: Ubuntu %s is past the end of standard support. The image will contain packages\n"+
			"with known, unfixed security vulnerabilities: security fixes are only published to Ubuntu Pro.\n"+
			"Prefer %s unless you specifically need %s.\n", imageRecipe.Image.Release, orList(distro.VersionsInStandardSupport(distro.Ubuntu)), imageRecipe.Image.Release)
	}
	hasPython := len(imageRecipe.PythonPackages()) > 0
	switch {
	case *insecure && hasPython:
		a.warnInsecure(insecureBuildDetail, insecurePythonDetail)
	case *insecure:
		a.warnInsecure(insecureBuildDetail)
	case *offline:
		// The lock is about to be rebuilt from; what it says about how it
		// was resolved is worth reading before the minutes the build takes.
		a.warnIfLockUnverified()
	}

	// SIGHUP too: mmdebstrap runs in its own process group, so a closed
	// terminal no longer reaches it directly and frostroot must pass the
	// interrupt on instead of leaving an orphan bootstrapping for minutes.
	ctx, stopSignalHandling := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stopSignalHandling()
	extraTrust, ok := a.readCABundle(*caBundlePath)
	if !ok {
		return exitUserError
	}
	// The mirror the recipe names is asked which pockets it has before any
	// work is done; Ubuntu's archive and --mirror's copy of it are not.
	var pockets []string
	if imageRecipe.Archive != nil && !*offline {
		var exitCode int
		if pockets, exitCode = a.askMirror(ctx, imageRecipe, release, archiveURL, *mirrorURL != "", extraTrust, *insecure); exitCode != exitSuccess {
			return exitCode
		}
	}
	options := builder.Options{
		RecipeDir:      a.RecipeDir,
		MirrorURL:      *mirrorURL,
		ArchivePockets: pockets,
		KeepWork:       *keepWork,
		GOOS:           a.GOOS,
		Getenv:         a.Getenv,
		HoldRoot:       a.holdRoot,
		Offline:        *offline,
		ExtraTrustPEM:  extraTrust,
		Insecure:       *insecure,
	}
	phases := builder.Phases(hasPython)
	if *offline {
		phases = builder.OfflinePhases(hasPython)
	}
	if imageRecipe.Target() == recipe.TargetDisk {
		phases = builder.DiskPhases(hasPython, *offline)
	}
	screen := tui.BuildScreen(imageRecipe.Image.Name, imageRecipe.Image.Release, release.Suite, imageRecipe.Image.Arch, archiveURL, phases)
	if a.useFullScreen(*plain) {
		return a.runBuildFullScreen(ctx, imageRecipe, options, screen, archiveURL)
	}
	return a.runBuildPlain(ctx, stopSignalHandling, imageRecipe, options, screen, archiveURL)
}

// fedoraBuildFlags are the build command's flags a Fedora build reads.
type fedoraBuildFlags struct {
	mirrorURL, caBundlePath string
	offline, keepWork       bool
	plain, insecure         bool
}

// runFedoraBuild builds a Fedora recipe: mkosi instead of mmdebstrap, and
// Fedora's mirrors, found through its metalinks, instead of an archive URL;
// or offline, vendor/rpms.
func (a *App) runFedoraBuild(imageRecipe recipe.Recipe, flags fedoraBuildFlags) int {
	if flags.mirrorURL != "" {
		a.stderrf("frostroot: --mirror replaces Ubuntu's archive; a Fedora build finds Fedora's mirrors through its metalinks\n")
		return exitUserError
	}
	if flags.insecure {
		a.warnInsecure(insecureFedoraBuildDetail)
	}
	ctx, stopSignalHandling := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stopSignalHandling()
	extraTrust, ok := a.readCABundle(flags.caBundlePath)
	if !ok {
		return exitUserError
	}
	options := builder.Options{
		RecipeDir:     a.RecipeDir,
		KeepWork:      flags.keepWork,
		GOOS:          a.GOOS,
		Getenv:        a.Getenv,
		HoldRoot:      a.holdRoot,
		Offline:       flags.offline,
		ExtraTrustPEM: extraTrust,
		Insecure:      flags.insecure,
	}
	source := fedoraMirrorsDisplayName
	if flags.offline {
		source = pool.RPMsDirName
	}
	screen := tui.FedoraBuildScreen(imageRecipe.Image.Name, imageRecipe.Image.Release, imageRecipe.Image.Arch, source, builder.FedoraPhases(flags.offline))
	// No archive URL: the hint about an unreachable archive and --mirror is
	// Ubuntu's.
	if a.useFullScreen(flags.plain) {
		return a.runBuildFullScreen(ctx, imageRecipe, options, screen, "")
	}
	return a.runBuildPlain(ctx, stopSignalHandling, imageRecipe, options, screen, "")
}

// runBuildPlain runs the build with progress as lines on standard error.
func (a *App) runBuildPlain(ctx context.Context, stopSignalHandling func(), imageRecipe recipe.Recipe, options builder.Options, screen tui.Screen, archiveURL string) int {
	a.stderrf("frostroot: building %s\n", screen.Subtitle)
	var buildFinished atomic.Bool
	go func() {
		<-ctx.Done()
		if buildFinished.Load() {
			return
		}
		// Restore default signal handling, so that a second Ctrl-C ends
		// frostroot at once. mmdebstrap runs in its own process group and
		// finishes its cleanup either way; it must never be killed in the
		// middle of it.
		stopSignalHandling()
		a.stderrf("\nfrostroot: interrupted; waiting for mmdebstrap to clean up (Ctrl-C again to stop waiting)\n")
	}()
	options.Progress = newPlainProgress(a.Stderr)
	result, err := a.Builder.Build(ctx, imageRecipe, options)
	interrupted := ctx.Err() != nil
	buildFinished.Store(true)

	if err != nil {
		return a.reportBuildFailure(err, interrupted, imageRecipe, archiveURL, result.WorkDir)
	}
	a.reportBuildSuccess(imageRecipe, result)
	return exitSuccess
}

// runBuildFullScreen runs the build behind the progress screen. In the raw
// terminal Ctrl-C is a key, not a signal: the screen cancels the build on the
// first press and stays up until mmdebstrap has cleaned up; a second press
// closes the screen and leaves mmdebstrap to finish on its own. SIGTERM and
// SIGHUP still cancel the build through ctx.
func (a *App) runBuildFullScreen(ctx context.Context, imageRecipe recipe.Recipe, options builder.Options, screen tui.Screen, archiveURL string) int {
	buildCtx, cancelBuild := context.WithCancel(ctx)
	defer cancelBuild()
	events := make(chan builder.ProgressEvent, progressEventBuffer)
	options.Progress = builder.ProgressFunc(func(event builder.ProgressEvent) { events <- event })
	done := make(chan error, 1)
	var result builder.Result
	var buildErr error
	go func() {
		result, buildErr = a.Builder.Build(buildCtx, imageRecipe, options)
		// Closing events is what publishes result and buildErr to whoever
		// drains the channel; done is the screen's.
		close(events)
		done <- buildErr
	}()

	outcome, err := tui.RunProgress(screen, events, done, cancelBuild, a.Stdin, a.Stdout)
	if err != nil {
		// The screen failed; the build did not. Follow it as the plain
		// interface would, and report as it would. Not by reading done: a
		// screen that failed leaves its own goroutine waiting on done,
		// which takes the one result the build sends.
		a.stderrf("frostroot: %v; waiting for the build without it\n", err)
		a.followWithoutScreen(events)
		outcome = tui.Outcome{Err: buildErr, Interrupted: ctx.Err() != nil}
	}
	if outcome.Abandoned {
		a.stderrf("frostroot: build interrupted; mmdebstrap is finishing its cleanup on its own, and the work directory is kept\n")
		return exitInterrupted
	}
	// done has delivered, so result is complete and no longer written to.
	if outcome.Err != nil {
		return a.reportBuildFailure(outcome.Err, outcome.Interrupted || ctx.Err() != nil, imageRecipe, archiveURL, result.WorkDir)
	}
	a.reportBuildSuccess(imageRecipe, result)
	return exitSuccess
}

// followWithoutScreen stands in for a progress screen that failed: it
// prints the events the work goes on sending as plain lines, the way
// --plain would, until the work closes the channel, which it does once its
// result is written. Waiting for the result alone hung frostroot for good:
// the work filled the channel's buffer, blocked in its progress callback,
// never reached its result, and never saw a signal, so only SIGKILL ended
// it, with mmdebstrap still running.
func (a *App) followWithoutScreen(events <-chan builder.ProgressEvent) {
	plain := newPlainProgress(a.Stderr)
	for event := range events {
		plain.Report(event)
	}
}

// reportBuildFailure explains a failed build of imageRecipe, which installed
// from archiveURL, and returns its exit code.
func (a *App) reportBuildFailure(err error, interrupted bool, imageRecipe recipe.Recipe, archiveURL, keptWorkDir string) int {
	switch {
	case errors.Is(err, context.Canceled) || interrupted:
		a.stderrf("frostroot: build interrupted; no lock or tarball was written\n")
		a.reportKeptWorkDir(keptWorkDir)
		return exitInterrupted
	case errors.Is(err, builder.ErrCannotMount), errors.Is(err, builder.ErrDiskTooSmall), errors.Is(err, builder.ErrPackageCacheConflict):
		// Something the user can fix, found once the bootstrap had run, so
		// there is a work directory, with its log and gigabytes of image,
		// to point at.
		a.stderrf("frostroot: %v\n", err)
		a.reportKeptWorkDir(keptWorkDir)
		return exitUserError
	case errors.Is(err, builder.ErrNotLinux), errors.Is(err, builder.ErrNoMmdebstrap),
		errors.Is(err, builder.ErrNoMount), errors.Is(err, builder.ErrNoFedoraTool), errors.Is(err, builder.ErrMkosiVersion),
		errors.Is(err, builder.ErrFedoraOption), errors.Is(err, builder.ErrUserNamespacesRestricted),
		errors.Is(err, builder.ErrNoUserNamespaces), errors.Is(err, builder.ErrWSL1), errors.Is(err, builder.ErrNoDiskTool),
		errors.Is(err, builder.ErrNoKeyring), errors.Is(err, builder.ErrBadWorkRoot),
		errors.Is(err, builder.ErrUnwritableOutput), errors.Is(err, builder.ErrNoLock), errors.Is(err, builder.ErrRecipeDirBusy),
		errors.Is(err, builder.ErrLockMismatch), errors.Is(err, builder.ErrPoolIncomplete),
		errors.Is(err, builder.ErrSourceKey), errors.Is(err, builder.ErrCertificate), errors.Is(err, builder.ErrBadSourceDateEpoch),
		errors.Is(err, pool.ErrNoChecksums), errors.Is(err, pool.ErrBadLock), errors.Is(err, pool.ErrPoolRead),
		// On Windows, what the host lacks for a build in the guest.
		errors.Is(err, vm.ErrNoQEMU), errors.Is(err, vm.ErrQEMUVersion), errors.Is(err, remote.ErrNoGuest),
		errors.Is(err, remote.ErrNoLinuxBinary), errors.Is(err, remote.ErrNoRoom), errors.Is(err, remote.ErrVMSetting),
		errors.Is(err, remote.ErrProxyValue), errors.Is(err, remote.ErrOutputInTheWay), errors.Is(err, remote.ErrMissingInput):
		a.stderrf("frostroot: %v\n", err)
		return exitUserError
	default:
		a.reportBuildError(err, keptWorkDir)
		// apt's words for what the person can fix, said after apt's own
		// output rather than in place of it: the words are the build host's
		// apt's, and one that says them otherwise leaves apt's to read.
		fromArchive := archiveURL != "" && archiveURL != vendorDebsDisplayName
		if missing := unlocatedPackages(err, keptWorkDir); fromArchive && len(missing) > 0 {
			a.stderrf("frostroot: %s\n", describeUnlocated(imageRecipe, archiveURL, missing))
			a.reportKeptWorkDir(keptWorkDir)
			return exitUserError
		}
		// A mirror the recipe names was asked before the build, and a hint
		// to name one would send the person in a circle.
		if fromArchive && imageRecipe.Archive == nil && containsAny(err.Error(), archiveUnreachableMessages) {
			if imageRecipe.Target() == recipe.TargetDisk {
				// A disk image is not built from the recipe's mirror yet.
				a.stderrf("frostroot: could not fetch from %s; check the network, or retry with --mirror URL\n", archiveURL)
			} else {
				a.stderrf("frostroot: could not fetch from %s. If this network has its own mirror of Ubuntu, name it once: frostroot edit --mirror URL\n", archiveURL)
			}
		}
		a.reportKeptWorkDir(keptWorkDir)
		return exitBuildFailed
	}
}

// unlocatedPackages returns the packages apt said no repository has, from
// mmdebstrap's whole log in the kept work directory, or from the end of its
// output the error carries when there is no log to read.
func unlocatedPackages(err error, keptWorkDir string) []string {
	var bootstrapErr *builder.BootstrapError
	if !errors.As(err, &bootstrapErr) || bootstrapErr.Program != "" {
		return nil
	}
	if keptWorkDir != "" {
		if logFile, openErr := os.Open(filepath.Join(keptWorkDir, builder.LogFileName)); openErr == nil {
			defer func() { _ = logFile.Close() }() // read-only: closing cannot lose data
			return builder.UnlocatedPackages(logFile)
		}
	}
	return builder.UnlocatedPackages(strings.NewReader(bootstrapErr.Tail))
}

// describeUnlocated says which repositories lack the packages: the mirror
// the recipe names, or the archive's URL, and the recipe's sources when it
// adds any.
func describeUnlocated(imageRecipe recipe.Recipe, archiveURL string, missing []string) string {
	archive := archiveURL
	if imageRecipe.Archive != nil {
		archive = "the mirror"
	}
	if len(imageRecipe.Sources) > 0 {
		return fmt.Sprintf("neither %s nor the recipe's sources have: %s", archive, strings.Join(missing, ", "))
	}
	return fmt.Sprintf("%s does not have: %s", archive, strings.Join(missing, ", "))
}

// megabyte is the unit tarball sizes are reported in.
const megabyte = 1 << 20

// reportBuildSuccess prints what was written and how to use it: a tarball
// is imported into WSL, a disk image written to a disk or attached to a VM.
func (a *App) reportBuildSuccess(imageRecipe recipe.Recipe, result builder.Result) {
	imageName := imageRecipe.Image.Name
	outputPath, noun := result.TarballPath, "tarball"
	if result.ImagePath != "" {
		outputPath, noun = result.ImagePath, "image"
	}
	relativeOutputPath := filepath.ToSlash(outputPath)
	if relative, err := filepath.Rel(a.RecipeDir, outputPath); err == nil {
		relativeOutputPath = filepath.ToSlash(relative)
	}
	sizeSuffix := ""
	if outputInfo, err := os.Stat(outputPath); err == nil {
		sizeSuffix = " (" + formatMegabytes(outputInfo.Size()) + ")"
		if result.ImagePath != "" {
			// Mostly holes: what it takes on disk is what the image holds.
			sizeSuffix = " (" + formatMegabytes(outputInfo.Size()) + ", sparse)"
		}
	}
	frozenAt := formatInstant(result.SourceDateEpoch)
	switch {
	case result.Offline && result.Reproducible:
		a.stdoutf("\nWrote %s%s, rebuilt from frostroot.lock: %s, every one as locked.\n", relativeOutputPath, sizeSuffix, packageCount(result.InstalledPackageCount))
		a.stdoutf("Frozen at %s: every offline build of this lock produces this %s, byte for byte.\n", frozenAt, noun)
	case result.Offline:
		a.stdoutf("\nWrote %s%s, rebuilt from frostroot.lock: %s, every one as locked.\n", relativeOutputPath, sizeSuffix, packageCount(result.InstalledPackageCount))
		a.stderrf("warning: frostroot.lock was written before frostroot 0.6 and records no instant to freeze at, so this %s\n"+
			"is not byte-identical with other builds. Run frostroot build online once more, then frostroot vendor, and it will be.\n", noun)
	default:
		a.stdoutf("\nWrote %s%s\nWrote frostroot.lock (%s), frozen at %s\n", relativeOutputPath, sizeSuffix, packageCount(result.InstalledPackageCount), frozenAt)
	}
	if result.PythonPackageCount > 0 {
		a.stdoutf("The image's virtual environment holds %s, on PATH for every login shell: %s\n",
			packageCount(result.PythonPackageCount), builder.PythonVenvPath)
	}
	if result.Offline && a.Getenv(builder.SourceDateEpochVariable) != "" {
		a.stderrf("note: %s is set, but an offline build freezes at the lock's instant and ignores it\n", builder.SourceDateEpochVariable)
	}
	if result.ImagePath != "" {
		a.stdoutf("\nWrite it to a disk, or attach it to a VM, and boot with Secure Boot on:\n  sudo dd if=%s of=/dev/sdX bs=4M conv=fsync status=progress\n", relativeOutputPath)
		a.stdoutf("The first boot asks for the password of %s on the screen, then grows the root to fill the disk.\n", imageRecipe.User.Name)
	} else {
		a.stdoutf("\nImport it on Windows:\n  wsl --import %s <install-dir> %s\n", imageName, relativeOutputPath)
		windowsPath, err := a.WSLPath(outputPath)
		if a.GOOS == "windows" {
			// Built on Windows, the path is a Windows path already.
			windowsPath, err = filepath.Abs(outputPath)
		}
		if err == nil && windowsPath != "" {
			// PowerShell single quotes are literal; an embedded quote is doubled.
			a.stdoutf("or from any directory in PowerShell:\n  wsl --import %s <install-dir> '%s'\n",
				imageName, strings.ReplaceAll(windowsPath, "'", "''"))
		}
		a.stdoutf("or on a Windows without wsl --import (Windows 10 before version 1903, or a machine with only WSL 1):\n  %s import %s <install-dir> %s\n",
			windowsBinaryName, imageName, relativeOutputPath)
	}
	if !result.Offline {
		a.stdoutf("\nTo be able to rebuild this exact image later, offline:\n  frostroot vendor\n")
	} else {
		// An offline build read vendor/, so the pools are there to trip a Go
		// module in the same directory.
		a.stdoutf("%s", goModuleVendorNote(a.RecipeDir))
	}
	if result.CleanupErr != nil {
		a.stderrf("warning: could not remove the work directory: %v\n", result.CleanupErr)
	}
	a.reportKeptWorkDir(result.WorkDir)
}

// formatMegabytes formats a size in bytes as whole megabytes, rounded.
func formatMegabytes(sizeInBytes int64) string {
	return fmt.Sprintf("%d MB", (sizeInBytes+megabyte/2)/megabyte)
}

// formatInstant formats seconds since 1970 as a UTC date and time, the way
// the reproducible-builds convention reads.
func formatInstant(epoch int64) string {
	return time.Unix(epoch, 0).UTC().Format("2006-01-02 15:04:05 UTC")
}

// reportBuildError prints why the build failed. When mmdebstrap failed, the
// line of its log that explains it comes first — the whole log is searched,
// because the explanation is often followed by more output than the tail
// holds, pip's traceback or apt's cleanup — and the tail of its output
// after, as before. Any other error is printed as it is.
func (a *App) reportBuildError(err error, keptWorkDir string) {
	var bootstrapErr *builder.BootstrapError
	if !errors.As(err, &bootstrapErr) {
		a.stderrf("frostroot: build failed: %v\n", err)
		return
	}
	program, logFile := bootstrapErr.Program, bootstrapErr.LogFile
	if program == "" {
		program, logFile = "mmdebstrap", builder.LogFileName
	}
	a.stderrf("frostroot: build failed: %s failed: %v\n", program, bootstrapErr.Err)
	if keptWorkDir != "" {
		if line, found := builder.FirstErrorLine(filepath.Join(keptWorkDir, logFile)); found {
			a.stderrf("frostroot: the first error in %s, line %d:\n  %s\n", logFile, line.Number, line.Text)
		}
	}
	a.stderrf("--- last lines of %s output ---\n%s\n", program, bootstrapErr.Tail)
}

// reportKeptWorkDir tells the user where a kept work directory and its
// bootstrap log are, if any: mmdebstrap's for Ubuntu, mkosi's for Fedora.
func (a *App) reportKeptWorkDir(workDir string) {
	if workDir == "" {
		return
	}
	program, logFile := "mmdebstrap", builder.LogFileName
	if _, err := os.Stat(filepath.Join(workDir, builder.MkosiLogFileName)); err == nil {
		program, logFile = "mkosi", builder.MkosiLogFileName
	}
	a.stderrf("frostroot: work directory kept at %s (%s output in %s)\n", workDir, program, logFile)
}

// validateMirrorURL applies the recipe's source URL rule to --mirror. The
// URL becomes part of the deb lines the image keeps, where a space splits
// the line, a bracket is read as an option, "#" comments out the suite and
// the components, and credentials ship in the image. One rule, in one
// place: a copy of it here once drifted to refusing whitespace alone.
func validateMirrorURL(mirrorURL string) error {
	if err := recipe.CheckSourceURL(mirrorURL); err != nil {
		return fmt.Errorf("--mirror: %w", err)
	}
	return nil
}

// orList renders choices the way a sentence offers them: "24.04", "24.04 or
// 26.04", "22.04, 24.04 or 26.04".
func orList(choices []string) string {
	switch len(choices) {
	case 0:
		return ""
	case 1:
		return choices[0]
	}
	return strings.Join(choices[:len(choices)-1], ", ") + " or " + choices[len(choices)-1]
}

// containsAny reports whether text contains any of substrings.
func containsAny(text string, substrings []string) bool {
	for _, substring := range substrings {
		if strings.Contains(text, substring) {
			return true
		}
	}
	return false
}

// windowsPathOf returns the Windows form of a Linux path when running under
// WSL, using wslpath.
func windowsPathOf(linuxPath string) (string, error) {
	if _, err := exec.LookPath("wslpath"); err != nil {
		return "", err
	}
	output, err := exec.Command("wslpath", "-w", linuxPath).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(output)), nil
}
