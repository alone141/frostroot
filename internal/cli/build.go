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
QEMU, which it never downloads: QEMU 11.1.0 for Windows, which the
release's zip carries in a qemu folder beside frostroot.exe, found where
FROSTROOT_QEMU names, else in that qemu folder, on PATH or in
%ProgramFiles%\qemu, in that order; the guest image, which frostroot guest
fetch puts in place; and frostroot-linux-amd64 beside frostroot.exe, as
the release's zip holds them. Only the files the build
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
in the recipe instead. On Windows, the guest also trusts the authorities in
this PC's certificate store while it fetches, as frostroot.exe does, so a
network whose authority Windows already trusts needs no file at all.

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

An online build that replaces a lock compares the two: a package file or a
wheel the old lock names, at the same name, version and source, that came
with another SHA-256 is refused (exit 1) with both checksums, since neither
the archive nor PyPI publishes two files under one name. The old lock and
image stay as they were; delete frostroot.lock to take the new files.

Ubuntu republishes -updates and -security every day, and apt takes a signed
index of any age, so an index older than a week is a replay: from Ubuntu's
archive it is refused (exit 1) before a lock is written, and from a mirror,
which may lag on purpose, it is a warning on stderr with its date.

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
	return a.runBuildCommand(args, false)
}

// runBuildCommand is build with args. inGuest is guest build, the build the
// Windows launcher runs in its guest, which after a failure tells the
// launcher its kind in one more line (reportGuestFailureKind).
func (a *App) runBuildCommand(args []string, inGuest bool) int {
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
	options := buildOptions{
		mirrorURL: *mirrorURL, caBundlePath: *caBundlePath,
		offline: *offline, keepWork: *keepWork, insecure: *insecure,
		reportKind: inGuest,
	}
	if a.GOOS == "windows" {
		return a.runBuildInGuest(options)
	}
	// SIGHUP too: mmdebstrap runs in its own process group, so a closed
	// terminal no longer reaches it directly and frostroot must pass the
	// interrupt on instead of leaving an orphan bootstrapping for minutes.
	ctx, stopSignalHandling := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stopSignalHandling()
	if a.useFullScreen(*plain) {
		return a.runBuildFullScreen(ctx, options)
	}
	return a.runBuildPlain(ctx, stopSignalHandling, options)
}

// buildOptions are build's flags, parsed.
type buildOptions struct {
	mirrorURL, caBundlePath     string
	offline, keepWork, insecure bool
	// abandoned is closed at a second Ctrl-C on Windows, which ends the
	// guest at once; nil for none.
	abandoned <-chan struct{}
	// reportKind is guest build's: a failure's kind is told to the
	// launcher too.
	reportKind bool
}

// buildOutcome is what a build did, finished or not: what reports it
// reads.
type buildOutcome struct {
	imageRecipe recipe.Recipe
	// started is true once the build itself began, after the checks that
	// come before it: an interrupt from then on interrupts the build.
	started bool
	// result is what the build made; its WorkDir is kept after a failure.
	result builder.Result
	// archiveURL is where a build on Linux installs from, as its screen
	// shows it: vendorDebsDisplayName offline, and "" for Fedora.
	archiveURL string
	// inGuest is a build on Windows, in the guest; outputNoun, guest and
	// guestSaidInterrupted are its.
	inGuest    bool
	outputNoun string
	guest      remote.Result
	// guestSaidInterrupted is true when the guest's own frostroot said the
	// build was interrupted, which this one then does not say again.
	guestSaidInterrupted bool
}

// build builds the recipe in a.RecipeDir and returns what it did: on
// Linux with mmdebstrap, or mkosi for Fedora, and on Windows in a Linux
// guest under QEMU. It tells out what it is doing, and prints nothing. A
// done ctx interrupts it.
func (a *App) build(ctx context.Context, options buildOptions, out sink) (buildOutcome, error) {
	switch a.GOOS {
	case "windows":
		return a.buildInGuest(ctx, options, out)
	case "linux":
		return a.buildOnLinux(ctx, options, out)
	}
	return buildOutcome{}, fixable(errBuildNeedsLinux)
}

// buildOnLinux is build on Linux.
func (a *App) buildOnLinux(ctx context.Context, options buildOptions, out sink) (buildOutcome, error) {
	imageRecipe, err := a.readRecipe(true)
	if err != nil {
		return buildOutcome{}, err
	}
	outcome := buildOutcome{imageRecipe: imageRecipe}
	family, err := distro.FamilyOf(imageRecipe.Image.Distro)
	if err != nil { // unreachable after validation, but never ignore an error
		return outcome, fixable(err)
	}
	if family == distro.Fedora {
		return a.buildFedora(ctx, outcome, options, out)
	}
	release, err := distro.Lookup(imageRecipe.Image.Release, imageRecipe.Image.Arch)
	if err != nil { // unreachable after validation, but never ignore an error
		return outcome, fixable(err)
	}
	// The mirror the recipe names, which --mirror replaces for this build.
	archiveURL := release.ArchiveURL
	if recipeMirror := imageRecipe.ArchiveURL(); recipeMirror != "" {
		archiveURL = recipeMirror
	}
	if options.mirrorURL != "" {
		archiveURL = options.mirrorURL
	}
	if imageRecipe.Archive != nil {
		// Information, every time, offline too: the lock says the same.
		mirrorUsed := archiveURL
		if options.offline {
			mirrorUsed = imageRecipe.ArchiveURL()
		}
		out.Note(fmt.Sprintf("frostroot: archive: %s, used unverified (%s names no key for it)\n", mirrorUsed, recipeFileName))
	}
	if options.offline {
		archiveURL = vendorDebsDisplayName
	}
	outcome.archiveURL = archiveURL
	if release.EndOfLife {
		out.Note(fmt.Sprintf("warning: Ubuntu %s is past the end of standard support. The image will contain packages\n"+
			"with known, unfixed security vulnerabilities: security fixes are only published to Ubuntu Pro.\n"+
			"Prefer %s unless you specifically need %s.\n", imageRecipe.Image.Release, orList(distro.VersionsInStandardSupport(distro.Ubuntu)), imageRecipe.Image.Release))
	}
	hasPython := len(imageRecipe.PythonPackages()) > 0
	switch {
	case options.insecure && hasPython:
		warnInsecure(out, insecureBuildDetail, insecurePythonDetail)
	case options.insecure:
		warnInsecure(out, insecureBuildDetail)
	case options.offline:
		// The lock is about to be rebuilt from; what it says about how it
		// was resolved is worth reading before the minutes the build takes.
		a.warnIfLockUnverified(out)
	}

	extraTrust, err := readCABundle(options.caBundlePath)
	if err != nil {
		return outcome, err
	}
	// The mirror the recipe names is asked which pockets it has before any
	// work is done; Ubuntu's archive and --mirror's copy of it are not.
	var pockets []string
	if imageRecipe.Archive != nil && !options.offline {
		if pockets, err = a.askMirror(ctx, out, imageRecipe, release, archiveURL, options.mirrorURL != "", extraTrust, options.insecure); err != nil {
			return outcome, err
		}
	}
	builderOptions := builder.Options{
		RecipeDir:      a.RecipeDir,
		MirrorURL:      options.mirrorURL,
		ArchivePockets: pockets,
		KeepWork:       options.keepWork,
		GOOS:           a.GOOS,
		Getenv:         a.Getenv,
		HoldRoot:       a.holdRoot,
		Offline:        options.offline,
		ExtraTrustPEM:  extraTrust,
		Insecure:       options.insecure,
	}
	phases := builder.Phases(hasPython)
	if options.offline {
		phases = builder.OfflinePhases(hasPython)
	}
	if imageRecipe.Target() == recipe.TargetDisk {
		phases = builder.DiskPhases(hasPython, options.offline)
	}
	screen := tui.BuildScreen(imageRecipe.Image.Name, imageRecipe.Image.Release, release.Suite, imageRecipe.Image.Arch, archiveURL, phases)
	return a.runBuilder(ctx, outcome, builderOptions, screen, out)
}

// buildFedora builds a Fedora recipe: mkosi instead of mmdebstrap, and
// Fedora's mirrors, found through its metalinks, instead of an archive URL;
// or offline, vendor/rpms. It has no archive URL: the hint about an
// unreachable archive and --mirror is Ubuntu's.
func (a *App) buildFedora(ctx context.Context, outcome buildOutcome, options buildOptions, out sink) (buildOutcome, error) {
	if options.mirrorURL != "" {
		return outcome, fixable(errFedoraMirror)
	}
	if options.insecure {
		warnInsecure(out, insecureFedoraBuildDetail)
	}
	extraTrust, err := readCABundle(options.caBundlePath)
	if err != nil {
		return outcome, err
	}
	builderOptions := builder.Options{
		RecipeDir:     a.RecipeDir,
		KeepWork:      options.keepWork,
		GOOS:          a.GOOS,
		Getenv:        a.Getenv,
		HoldRoot:      a.holdRoot,
		Offline:       options.offline,
		ExtraTrustPEM: extraTrust,
		Insecure:      options.insecure,
	}
	source := fedoraMirrorsDisplayName
	if options.offline {
		source = pool.RPMsDirName
	}
	imageRecipe := outcome.imageRecipe
	screen := tui.FedoraBuildScreen(imageRecipe.Image.Name, imageRecipe.Image.Release, imageRecipe.Image.Arch, source, builder.FedoraPhases(options.offline))
	return a.runBuilder(ctx, outcome, builderOptions, screen, out)
}

// runBuilder starts the build that screen shows and runs it to its end.
func (a *App) runBuilder(ctx context.Context, outcome buildOutcome, options builder.Options, screen tui.Screen, out sink) (buildOutcome, error) {
	out.Start(workStart{screen: screen, line: "frostroot: building " + screen.Subtitle + "\n"})
	outcome.started = true
	options.Progress = out
	result, err := a.Builder.Build(ctx, outcome.imageRecipe, options)
	outcome.result = result
	if err != nil {
		return outcome, explainBuildFailure(err, outcome)
	}
	// Information, never the exit code: a mirror may lag on purpose.
	for _, stale := range result.StaleMirrorPockets {
		out.Note(staleMirrorNote(stale))
	}
	return outcome, nil
}

// staleMirrorNote says that a pocket of the mirror is older than Ubuntu's
// archive ever is.
func staleMirrorNote(stale builder.StalePocket) string {
	if stale.Date.IsZero() {
		return fmt.Sprintf("warning: the mirror's %s gives no date, so this image may hold its packages as of any day\n", stale.Suite)
	}
	return fmt.Sprintf("warning: the mirror's %s is dated %s, and Ubuntu's archive republishes it every day: this image and its lock hold its packages as of then\n",
		stale.Suite, stale.Date.UTC().Format(time.DateOnly))
}

// explainBuildFailure returns err, the failure of a build from an archive,
// as an *aptError when apt's words in it say what the person can fix:
// packages no repository has, or an archive it could not reach.
func explainBuildFailure(err error, outcome buildOutcome) error {
	imageRecipe, archiveURL := outcome.imageRecipe, outcome.archiveURL
	if archiveURL == "" || archiveURL == vendorDebsDisplayName {
		return err
	}
	if missing := unlocatedPackages(err, outcome.result.WorkDir); len(missing) > 0 {
		return &aptError{err: err, missing: missing, explanation: describeUnlocated(imageRecipe, archiveURL, missing)}
	}
	// A mirror the recipe names was asked before the build, and a hint to
	// name one would send the person in a circle.
	if imageRecipe.Archive != nil || !containsAny(err.Error(), archiveUnreachableMessages) {
		return err
	}
	if imageRecipe.Target() == recipe.TargetDisk {
		// A disk image is not built from the recipe's mirror yet.
		return &aptError{err: err, explanation: fmt.Sprintf("could not fetch from %s; check the network, or retry with --mirror URL", archiveURL)}
	}
	return &aptError{err: err, explanation: fmt.Sprintf("could not fetch from %s. If this network has its own mirror of Ubuntu, name it once: frostroot edit --mirror URL", archiveURL)}
}

// runBuildPlain runs the build with progress as lines on standard error.
func (a *App) runBuildPlain(ctx context.Context, stopSignalHandling func(), options buildOptions) int {
	var buildFinished atomic.Bool
	out := a.lines()
	out.started = func() {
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
	}
	outcome, err := a.build(ctx, options, out)
	interrupted := outcome.started && ctx.Err() != nil
	buildFinished.Store(true)

	if err != nil {
		exitCode := a.reportBuildFailure(err, interrupted, outcome.result.WorkDir)
		if options.reportKind {
			a.reportGuestFailureKind(err, interrupted)
		}
		return exitCode
	}
	a.reportBuildSuccess(outcome.imageRecipe, outcome.result)
	return exitSuccess
}

// runBuildFullScreen runs the build behind the progress screen; see
// runBehindScreen for how Ctrl-C works there.
func (a *App) runBuildFullScreen(ctx context.Context, options buildOptions) int {
	var outcome buildOutcome
	screenOutcome, shown := a.runBehindScreen(ctx, func(ctx context.Context, out sink) error {
		var err error
		outcome, err = a.build(ctx, options, out)
		return err
	}, "waiting for the build without it")
	if screenOutcome.Abandoned {
		a.stderrf("frostroot: build interrupted; mmdebstrap is finishing its cleanup on its own, and the work directory is kept\n")
		return exitInterrupted
	}
	// The build has returned, so outcome is complete and no longer written
	// to.
	if screenOutcome.Err != nil {
		interrupted := shown && (screenOutcome.Interrupted || ctx.Err() != nil)
		exitCode := a.reportBuildFailure(screenOutcome.Err, interrupted, outcome.result.WorkDir)
		if options.reportKind {
			a.reportGuestFailureKind(screenOutcome.Err, interrupted)
		}
		return exitCode
	}
	a.reportBuildSuccess(outcome.imageRecipe, outcome.result)
	return exitSuccess
}

// reportBuildFailure explains a failed build, which kept its work directory
// at keptWorkDir unless that is "", and returns its exit code, which the
// kind of the failure decides.
func (a *App) reportBuildFailure(err error, interrupted bool, keptWorkDir string) int {
	kind := classifyFailure(err)
	if interrupted {
		kind = failureInterrupted
	}
	switch kind {
	case failureInterrupted:
		a.stderrf("frostroot: build interrupted; no lock or tarball was written\n")
		a.reportKeptWorkDir(keptWorkDir)
	case failureRecipe:
		a.reportRecipeError(err)
	case failureMirrorUnreachable:
		a.stderrf("frostroot: %v.\n", err)
	case failureBuildFailed, failurePackageMissing, failureArchiveUnreachable:
		a.reportBuildError(err, keptWorkDir)
		// apt's words for what the person can fix, said after apt's own
		// output rather than in place of it: the words are the build host's
		// apt's, and one that says them otherwise leaves apt's to read.
		var explained *aptError
		if kind != failureBuildFailed && errors.As(err, &explained) {
			a.stderrf("frostroot: %s\n", explained.explanation)
		}
		a.reportKeptWorkDir(keptWorkDir)
	default:
		a.stderrf("frostroot: %v\n", err)
		if kind.keepsWorkDir() {
			// Something the user can fix, found once the bootstrap had run,
			// so there is a work directory, with its log and gigabytes of
			// image, to point at.
			a.reportKeptWorkDir(keptWorkDir)
		}
	}
	return kind.exitCode()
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
