// Package builder turns a recipe into a lockfile and an image tarball. The
// bootstrap itself sits behind the Bootstrapper interface: the real one runs
// mmdebstrap, and tests use fakes that produce the same files.
package builder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"frostroot/internal/deb"
	"frostroot/internal/distro"
	"frostroot/internal/export"
	"frostroot/internal/pool"
	"frostroot/internal/recipe"
)

// Version is the frostroot version recorded in every lockfile.
const Version = "0.16.0"

// UbuntuArchiveKeyring is the keyring that verifies the Ubuntu archive's
// Release files.
const UbuntuArchiveKeyring = "/usr/share/keyrings/ubuntu-archive-keyring.gpg"

// Errors for host and configuration problems a user can fix. Every other build
// error is a failure of the build itself. Compare with errors.Is.
var (
	// ErrNotLinux means the build was started on another operating system.
	ErrNotLinux = errors.New("frostroot build requires Linux")
	// ErrNoMmdebstrap means mmdebstrap is not installed.
	ErrNoMmdebstrap = errors.New("mmdebstrap not found on PATH")
	// ErrNoMount means mount is not installed, which mmdebstrap needs to
	// mount /proc, /sys and /dev in the image while it installs.
	ErrNoMount = errors.New("mount not found on PATH")
	// ErrCannotMount means mmdebstrap said it would install with nothing
	// mounted at /proc, /sys and /dev, and the build was stopped.
	ErrCannotMount = errors.New("mmdebstrap cannot mount /proc, /sys and /dev in the image")
	// ErrNoKeyring means the Ubuntu archive keyring is not installed.
	ErrNoKeyring = errors.New("keyring for the Ubuntu archive not found")
	// ErrBadWorkRoot means the directory builds work in cannot be used.
	ErrBadWorkRoot = errors.New("unusable work directory")
	// ErrUnwritableOutput means the lock or the tarball could not be written.
	ErrUnwritableOutput = errors.New("cannot write the build output")
)

// BootstrapSpec is everything a Bootstrapper needs to build one image.
type BootstrapSpec struct {
	Suite          string   // apt code name, such as "noble"
	SourceLines    []string // "deb ..." lines: the three pockets, or offline the one local repository
	Include        []string // packages to install on top of the base system
	CustomizeHooks []string // mmdebstrap --customize-hook arguments, in order
	TarballPath    string   // where the bootstrapper writes the image
	// TreeDir, when set, is the directory the bootstrapper writes the root
	// filesystem to instead of a tarball at TarballPath: the disk tools
	// tree, which a build runs programs from rather than ships.
	TreeDir string
	// Variant is mmdebstrap's: the package set the root filesystem starts
	// from. "" is "important", what every image is built from; the disk
	// tools tree is "essential".
	Variant string
	// SkipReproducibleCleanup keeps mmdebstrap from its cleanup/reproducible
	// step, which runs after the last hook and empties /etc/machine-id: a
	// disk image writes its own and removes the step's files itself.
	SkipReproducibleCleanup bool
	WorkDir                 string // scratch space; during Preflight, the work root instead
	Arch                    string // CPU architecture, such as "amd64"
	InstallRecommends       bool   // install Recommends, as apt does by default
	KeyringPath             string // keyring that verifies the archive; unused when Trusted
	// Trusted means the archive's source lines carry [trusted=yes] and no
	// keyring is involved: an offline build's local repository, whose files
	// frostroot verified against the lock itself, or a mirror the recipe's
	// [archive] names without a key, which is the user's to trust.
	Trusted bool
	// SourceDateEpoch is the instant, in seconds since 1970, that every
	// timestamp in the image is clamped to, passed to mmdebstrap as
	// SOURCE_DATE_EPOCH; 0 leaves its environment alone.
	SourceDateEpoch int64
	// CaInfoPath is a PEM bundle apt verifies HTTPS sources against, for a
	// network that inspects TLS; "" leaves apt with the host's own store.
	// apt fetches a recipe's extra sources on the build host, so this is
	// where a PPA over HTTPS needs the organization's authority.
	CaInfoPath string
	// Insecure makes apt verify no certificate at all while it fetches, from
	// --insecure, for a network whose authority nobody has. The archive's
	// and every source's signatures are still checked, so what arrives is
	// authenticated; only who served it is not. Like CaInfoPath, it lasts as
	// long as the bootstrap and never reaches the image.
	Insecure bool
	Progress Progress // receives phases and output lines; nil discards them
}

// Bootstrapper builds an image tarball. Implementations write the tarball to
// spec.TarballPath and run spec.CustomizeHooks, which download the image's dpkg
// status file into the work directory.
type Bootstrapper interface {
	Run(ctx context.Context, spec BootstrapSpec) error
}

// Preflighter is implemented by bootstrappers that can check host
// requirements, such as tools and keyrings, before any work directory exists.
type Preflighter interface {
	Preflight(spec BootstrapSpec) error
}

// Options are the settings of one build.
type Options struct {
	RecipeDir string              // directory holding frostroot.toml; the lock and dist/ go here
	MirrorURL string              // replaces the archive URL, or the recipe's [archive] url, for this build when set
	KeepWork  bool                // keep the work directory after a successful build
	GOOS      string              // operating system; defaults to runtime.GOOS
	Getenv    func(string) string // environment lookup; defaults to os.Getenv
	// ArchivePockets are the pockets of the recipe's [archive] mirror to
	// enable, the release's own among them: the ones the mirror answered
	// for when it was asked before the build. nil enables all three. Only
	// a recipe with [archive] reads it; Ubuntu's archive, and --mirror's
	// faithful copy of it, always have their three.
	ArchivePockets []string
	// HoldRoot is the directory whose holds directory keeps a second run
	// out of the recipe directory; "" means DefaultWorkRoot, whatever
	// XDG_CACHE_HOME says (see HoldRecipeDir). Tests name their own.
	HoldRoot string
	Progress Progress // receives the build's phases and output; nil discards them
	// Offline rebuilds the lock's exact package set from vendor/debs, with no
	// archive, no network and no keyring, and leaves the lock unchanged.
	Offline bool
	// ExtraTrustPEM is certificate authorities this build trusts while it
	// fetches, from --ca-bundle. They never reach the image or the lock, so
	// a build with them and a build without them produce the same bytes.
	ExtraTrustPEM []byte
	// Insecure skips TLS certificate verification on every fetch the build
	// makes: apt's on the host and pip's in the chroot, from --insecure. The
	// packages apt installs are still verified against their signatures. The
	// Python packages are not: the resolve trusts whatever the network
	// answers, and the lock says so in its [python] table. The image is not
	// touched by it, so a build with the flag and a build without it produce
	// the same bytes when the network was honest.
	Insecure bool
}

// Result describes a finished or failed build.
type Result struct {
	LockPath string // the lock written, or offline the lock rebuilt from
	// TarballPath is the tarball placed, for a WSL recipe; ImagePath the
	// raw disk image placed, for a disk recipe, whose tarball was a work
	// file. One of the two is set.
	TarballPath           string
	ImagePath             string
	InstalledPackageCount int    // packages recorded in the lock
	WorkDir               string // set when the work directory was kept: KeepWork, a failure, or a failed cleanup
	CleanupErr            error  // the build succeeded but the work directory could not be removed
	Offline               bool   // the image was rebuilt from the lock, which was checked and left as it was
	// PythonPackageCount is how many packages the image's virtual
	// environment holds, and 0 when the recipe asked for none.
	PythonPackageCount int
	// SourceDateEpoch is the instant the image is frozen at, in seconds
	// since 1970: no file in the tarball is dated later. Online it is
	// recorded in the lock; offline it is the lock's.
	SourceDateEpoch int64
	// Reproducible means the tarball is byte-identical with any other
	// offline build of this lock, because the instant came from the lock.
	// An online build is never reproducible in this sense (it installs in
	// another order than the offline rebuild), and neither is an offline
	// build of a lock from before frostroot 0.6, which records no instant.
	Reproducible bool
}

// Builder runs builds: an Ubuntu recipe's with its Bootstrapper, a Fedora
// recipe's with its Fedora bootstrapper, and a disk recipe's with the
// Bootstrapper making the disk tools tree and Tools running what is in it.
type Builder struct {
	Bootstrapper Bootstrapper
	Fedora       FedoraBootstrapper
	Tools        ToolRunner
}

// Build builds imageRecipe, which the caller has already checked with
// recipe.Validate. It resolves the family and the release, bootstraps the
// image and, only if everything succeeded, places the tarball and then the
// lock. A failed build writes no lock, no tarball and no temporary file, and
// keeps its work directory for debugging.
//
// With Options.Offline the image is rebuilt from frostroot.lock and
// vendor/debs instead: the lock must still describe the recipe, the pool must
// hold every locked file intact, mmdebstrap installs from a local repository
// of exactly those files, and the result must list exactly the lock's
// packages. The lock is read, never written.
//
// What depends on the family is asked of a familyBuild. What every family
// shares stays here: the frozen instant, the work directory, and placing
// the tarball and the lock so that a failed build leaves neither.
func (b *Builder) Build(ctx context.Context, imageRecipe recipe.Recipe, options Options) (Result, error) {
	operatingSystem := options.GOOS
	if operatingSystem == "" {
		operatingSystem = runtime.GOOS
	}
	if operatingSystem != "linux" {
		return Result{}, ErrNotLinux
	}
	getenv := options.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	progress := progressOrDiscard(options.Progress)
	family, err := distro.FamilyOf(imageRecipe.Image.Distro)
	if err != nil {
		return Result{}, err
	}
	if err := checkFamilyTarget(family, imageRecipe); err != nil {
		return Result{}, err
	}
	disk := imageRecipe.Target() == recipe.TargetDisk
	image, offline, err := b.newFamilyBuild(family, imageRecipe, options, progress)
	if err != nil {
		return Result{}, err
	}
	instant, err := chooseFrozenInstant(getenv, offline, time.Now())
	if err != nil {
		return Result{}, err
	}
	// The tree a disk build makes the disk with, and the layout of the
	// disk, nil for a tarball: what every family shares, as the instant is.
	// Online the layout's seed is drawn here; offline it is the lock's,
	// read as hostile input before any work is done.
	var tools *diskToolsTree
	var layout *diskLayout
	if disk {
		if b.Tools == nil {
			return Result{}, errors.New("this frostroot was built without a disk tool runner")
		}
		if tools, err = newDiskToolsTree(b.Bootstrapper, b.Tools, options, image.buildTrustPEM(), instant.epoch, offline, progress); err != nil {
			return Result{}, err
		}
		if layout, err = chooseDiskLayout(offline); err != nil {
			return Result{}, err
		}
	}
	currentUID := os.Getuid()
	workRoot, err := WorkRoot(getenv, currentUID)
	if err != nil {
		return Result{}, err
	}
	if err := image.preflight(ctx, workRoot, instant, layout); err != nil {
		return Result{}, err
	}
	if tools != nil {
		if err := tools.preflight(ctx); err != nil {
			return Result{}, err
		}
	}
	if err := checkOutputWritable(options.RecipeDir); err != nil {
		return Result{}, err
	}
	placePhase, outputNoun := PhasePlaceTarball, "tarball"
	tarballPath := filepath.Join(options.RecipeDir, export.TarballRelPath(imageRecipe.Image.Name, string(family), imageRecipe.Image.Release, imageRecipe.Image.Arch))
	imagePath := filepath.Join(options.RecipeDir, export.ImageRelPath(imageRecipe.Image.Name, string(family), imageRecipe.Image.Release, imageRecipe.Image.Arch))
	outputPath := tarballPath
	if disk {
		placePhase, outputNoun, outputPath = PhasePlaceImage, "image", imagePath
	}
	lockPath := filepath.Join(options.RecipeDir, LockFileName)
	// What the build renames into place: the output, and online the lock.
	renameTargets := []string{outputPath}
	if offline == nil {
		renameTargets = append(renameTargets, lockPath)
	}
	if err := checkNoDirectoryInTheWay(renameTargets...); err != nil {
		return Result{}, err
	}
	if err := prepareWorkRoot(workRoot, currentUID); err != nil {
		return Result{}, err
	}
	// From here until the build has placed its files or failed, no other
	// build or vendor of this user runs in the recipe directory: two would
	// place and read one lock. An offline build read the lock before it
	// held the directory, so that a recipe a build cannot use is refused
	// without touching the work root; it checks that no other run replaced
	// the lock meanwhile.
	hold, err := HoldRecipeDir(getenv, options.HoldRoot, options.RecipeDir, "build")
	if err != nil {
		return Result{}, err
	}
	defer hold.Release()
	removeLeftovers(options.RecipeDir, currentUID, tarballPath, imagePath)
	if offline != nil {
		if err := offline.checkLockUnchanged(); err != nil {
			return Result{}, err
		}
		if err := verifyPool(ctx, offline, progress); err != nil {
			return Result{}, err
		}
	}
	workDir, err := createBuildDir(workRoot)
	if err != nil {
		return Result{}, err
	}

	// From here on every failure keeps the work directory: it is the only
	// debugging evidence. Nothing in dist/ or the lock is touched until the
	// bootstrap has fully succeeded.
	result := Result{WorkDir: workDir, Offline: offline != nil, SourceDateEpoch: instant.epoch, Reproducible: instant.fromLock}
	// The output is the tarball, or for a disk recipe the raw image made
	// from it, which is then a work file.
	var builtTarballPath, builtOutputPath, temporaryLockPath, stagedOutputPath string
	failBuild := func(err error) (Result, error) {
		// Best effort throughout: the build has already failed, and that
		// error is the one returned.
		if tools != nil {
			// The tree is no evidence of the failure; its log is, and stays.
			// A tree that cannot be removed is gigabytes the person has to
			// remove by hand, possibly owned by ids only one command can.
			if removeErr := tools.remove(ctx); removeErr != nil {
				err = errors.Join(err, removeErr)
			}
		}
		if temporaryLockPath != "" {
			_ = os.Remove(temporaryLockPath)
		}
		if stagedOutputPath != "" {
			// The output is beside its destination under a temporary name,
			// waiting for the lock to land. It goes back to the work
			// directory, which a failed build keeps, and dist/ is as it was.
			export.Unstage(stagedOutputPath, builtOutputPath)
		}
		return result, err
	}

	// The tree first: it takes a minute where the image takes several, and
	// a host that cannot make it fails before the long step.
	if tools != nil {
		if err := tools.make(ctx, workDir); err != nil {
			return failBuild(err)
		}
	}
	builtTarballPath, err = image.bootstrap(ctx, workDir)
	if err != nil {
		return failBuild(err)
	}
	// An online disk build sizes the disk by the tarball it will hold;
	// offline the lock said.
	if layout != nil && !layout.fromLock {
		tarballInfo, err := os.Stat(builtTarballPath)
		if err != nil {
			return failBuild(fmt.Errorf("sizing the disk: %w", err))
		}
		if err := layout.size(tarballInfo.Size(), imageRecipe.DiskSize()); err != nil {
			return failBuild(err)
		}
	}
	// mmdebstrap creates its output file before it starts, so existence alone
	// proves nothing.
	if builtTarball, err := os.Stat(builtTarballPath); err != nil || builtTarball.Size() == 0 {
		return failBuild(fmt.Errorf("bootstrap reported success but left no tarball at %s", builtTarballPath))
	}
	builtOutputPath = builtTarballPath
	if layout != nil {
		assembly := &diskAssembly{runner: b.Tools, treeDir: tools.dir, workDir: workDir, tarball: filepath.Base(builtTarballPath), layout: *layout, epoch: instant.epoch, progress: progress}
		if builtOutputPath, err = assembly.assemble(ctx); err != nil {
			return failBuild(err)
		}
	}
	var counts packageCounts
	if offline != nil {
		progress.Report(ProgressEvent{Phase: PhaseCheckLock, Kind: EventPhaseStarted})
		if counts, err = image.checkAgainstLock(); err != nil {
			return failBuild(err)
		}
		result.PythonPackageCount = counts.python
		progress.Report(ProgressEvent{Phase: PhaseCheckLock, Kind: EventPhaseFinished})
	} else {
		progress.Report(ProgressEvent{Phase: PhaseWriteLock, Kind: EventPhaseStarted})
		var lock recipe.Lockfile
		if lock, counts, err = image.composeLock(); err != nil {
			return failBuild(err)
		}
		if tools != nil {
			// A lock for WSL names no target, as every lock written before
			// there was a second target does.
			lock.Target = recipe.TargetDisk
			lock.DiskTools = tools.packages
			locked := layout.lock()
			requestedSize := imageRecipe.DiskSize()
			locked.Size = &requestedSize
			lock.Disk = &locked
		}
		result.PythonPackageCount = counts.python
		temporaryLockPath, err = writeTemporaryLock(options.RecipeDir, lock)
		if err != nil {
			return failBuild(err)
		}
		progress.Report(ProgressEvent{Phase: PhaseWriteLock, Kind: EventPhaseFinished})
	}

	// The tree has done its work, and goes before anything lands in dist/:
	// a tree that cannot be removed is a failed build, not a placed image
	// with a warning, as it is for mkosi's.
	if tools != nil {
		if err := tools.remove(ctx); err != nil {
			return failBuild(err)
		}
	}
	progress.Report(ProgressEvent{Phase: placePhase, Kind: EventPhaseStarted})
	reportCopied := func(copiedBytes, totalBytes int64) {
		progress.Report(ProgressEvent{Phase: placePhase, Kind: EventProgress, Done: copiedBytes, Total: totalBytes, Unit: UnitBytes})
	}
	// Three steps, so that dist/ holds one image and its lock whatever
	// fails: the tarball is staged beside its destination, the slow step
	// and the one that runs out of disk; then the lock is renamed into
	// place; then the tarball. The lock's rename is the one that fails in
	// practice, on a directory in its way or a file another program holds
	// open on a Windows drive, and it fails while the previous tarball is
	// still whole, where it used to fail after the tarball had replaced it.
	// For the instant between the two renames the lock describes an image
	// that is beside it under a temporary name, and should the tarball's
	// rename fail then, the previous lock is put back.
	stagedOutputPath, err = export.Stage(ctx, builtOutputPath, outputPath, reportCopied)
	if err != nil {
		return failBuild(fmt.Errorf("placing %s: %w", outputNoun, err))
	}
	// The last moment a Ctrl-C can still mean that nothing was written: the
	// renames that follow are instant, and the second puts back what the
	// first replaced only when it fails.
	if err := ctx.Err(); err != nil {
		return failBuild(err)
	}
	var previousLock []byte
	lockPlaced, hadPreviousLock := false, false
	if temporaryLockPath != "" {
		previousLock, err = os.ReadFile(lockPath)
		hadPreviousLock = err == nil
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return failBuild(fmt.Errorf("placing lock: reading the previous one: %w", err))
		}
		if err := os.Rename(temporaryLockPath, lockPath); err != nil {
			return failBuild(fmt.Errorf("placing lock: %w", err))
		}
		temporaryLockPath, lockPlaced = "", true
	}
	if err := os.Rename(stagedOutputPath, outputPath); err != nil {
		placingErr := fmt.Errorf("placing %s: %w", outputNoun, err)
		if lockPlaced {
			if restoreErr := restoreLock(lockPath, previousLock, hadPreviousLock); restoreErr != nil {
				// The lock in dist/'s place now describes an image that is
				// not there, which is what the order of the renames is
				// for; the person has to know it, or vendor and an offline
				// build would work from it.
				return failBuild(errors.Join(placingErr, fmt.Errorf("putting the previous %s back: %w; %s now describes an image that was not placed: build again, or restore %s from version control", LockFileName, restoreErr, LockFileName, LockFileName)))
			}
		}
		return failBuild(placingErr)
	}
	stagedOutputPath = ""
	// A copy across filesystems left the source in the work directory, a
	// rename left nothing; tidying either way, not part of placing.
	_ = os.Remove(builtOutputPath)
	progress.Report(ProgressEvent{Phase: placePhase, Kind: EventPhaseFinished})

	result.LockPath = lockPath
	if layout != nil {
		result.ImagePath = outputPath
	} else {
		result.TarballPath = outputPath
	}
	result.InstalledPackageCount = counts.installed
	if options.KeepWork {
		return result, nil
	}
	if err := os.RemoveAll(workDir); err != nil {
		result.CleanupErr = err
		return result, nil
	}
	result.WorkDir = ""
	return result, nil
}

// checkFamilyTarget refuses a target imageRecipe's family cannot be built
// for yet: a Fedora disk image.
func checkFamilyTarget(family distro.Family, imageRecipe recipe.Recipe) error {
	if imageRecipe.Target() == recipe.TargetDisk && family == distro.Fedora {
		return fmt.Errorf("%w: a Fedora disk image comes in a later version", ErrFedoraOption)
	}
	return nil
}

// chooseDiskLayout returns a disk build's layout: the lock's offline, a
// seed of its own online.
func chooseDiskLayout(offline *offlinePlan) (*diskLayout, error) {
	if offline != nil {
		layout, err := diskLayoutFromLock(offline.lock)
		if err != nil {
			return nil, err
		}
		return &layout, nil
	}
	layout, err := newDiskLayout()
	if err != nil {
		return nil, err
	}
	return &layout, nil
}

// verifyPool checks vendor/debs, or a Fedora lock's vendor/rpms, and
// vendor/wheels against the lock, as a phase with a files bar, before any
// work directory exists. A canceled ctx stops it between two files.
func verifyPool(ctx context.Context, offline *offlinePlan, progress Progress) error {
	progress.Report(ProgressEvent{Phase: PhaseVerifyVendored, Kind: EventPhaseStarted})
	status, err := pool.Verify(ctx, offline.poolDir, offline.entries, func(checked, total int) {
		progress.Report(ProgressEvent{Phase: PhaseVerifyVendored, Kind: EventProgress, Done: int64(checked), Total: int64(total), Unit: UnitFiles})
	})
	if err != nil {
		return fmt.Errorf("checking %s: %w", offline.poolDir, err)
	}
	if !status.Complete() {
		return fmt.Errorf("%w: %s in %s; run frostroot vendor", ErrPoolIncomplete, status.Describe(maxNamedPoolProblems), pool.DirName(offline.lock))
	}
	if len(offline.wheelEntries) > 0 {
		wheelStatus, err := pool.Verify(ctx, offline.wheelPoolDir, offline.wheelEntries, nil)
		if err != nil {
			return fmt.Errorf("checking %s: %w", offline.wheelPoolDir, err)
		}
		if !wheelStatus.Complete() {
			return fmt.Errorf("%w: %s in %s; run frostroot vendor", ErrPoolIncomplete, wheelStatus.Describe(maxNamedPoolProblems), pool.WheelsDirName)
		}
	}
	progress.Report(ProgressEvent{Phase: PhaseVerifyVendored, Kind: EventPhaseFinished})
	return nil
}

// readPipReport reads the installation report an online build downloaded out
// of the image.
func readPipReport(path string, requested []string) (PythonResult, error) {
	file, err := os.Open(path)
	if err != nil {
		return PythonResult{}, fmt.Errorf("bootstrap did not produce pip's installation report: %w", err)
	}
	defer func() { _ = file.Close() }() // read-only: closing cannot lose data
	return ParsePipReport(file, requested)
}

// readPinReport reads the report of the pinned resolver's own install.
func readPinReport(path string) (recipe.LockPyPI, error) {
	file, err := os.Open(path)
	if err != nil {
		return recipe.LockPyPI{}, fmt.Errorf("bootstrap did not produce pip's report for the pinned resolver: %w", err)
	}
	defer func() { _ = file.Close() }() // read-only: closing cannot lose data
	return ParsePinReport(file)
}

// readPipList reads the package list an offline build downloaded out of the
// image's virtual environment.
func readPipList(path string) ([]PythonInstalled, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("bootstrap did not produce the image's Python package list: %w", err)
	}
	defer func() { _ = file.Close() }() // read-only: closing cannot lose data
	return ParsePipList(file)
}

// maxNamedPoolProblems bounds how many missing or corrupt files an error
// names.
const maxNamedPoolProblems = 10

// stageRepository builds the local flat repository an offline build installs
// from, as a phase with a bytes bar.
func stageRepository(offline *offlinePlan, repositoryDir string, progress Progress) error {
	progress.Report(ProgressEvent{Phase: PhasePrepareRepository, Kind: EventPhaseStarted})
	release := deb.FlatRelease{Suite: offline.lock.Suite, Arch: offline.lock.Arch, Date: time.Now()}
	err := pool.Stage(offline.poolDir, offline.entriesFor(offline.lock.Packages), repositoryDir, release, func(doneBytes, totalBytes int64) {
		progress.Report(ProgressEvent{Phase: PhasePrepareRepository, Kind: EventProgress, Done: doneBytes, Total: totalBytes, Unit: UnitBytes})
	})
	if err != nil {
		return fmt.Errorf("preparing the local repository: %w", stagingError(err, offline))
	}
	progress.Report(ProgressEvent{Phase: PhasePrepareRepository, Kind: EventPhaseFinished})
	return nil
}

// stagingError is err, from staging the pool into a local repository, as
// a pool problem the person can fix when a file was replaced or removed
// after the pool was checked. One that cannot be read already says so with
// pool.ErrPoolRead.
func stagingError(err error, offline *offlinePlan) error {
	if errors.Is(err, deb.ErrDigestMismatch) {
		return fmt.Errorf("%w: %w; a file in %s changed while the build ran, run frostroot vendor", ErrPoolIncomplete, err, pool.DirName(offline.lock))
	}
	if errors.Is(err, pool.ErrPoolRead) && errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %w; a file in %s was removed while the build ran, run frostroot vendor", ErrPoolIncomplete, err, pool.DirName(offline.lock))
	}
	return err
}

// createBuildDir creates a new, uniquely named build directory under workRoot.
// Its mode is 0755 whatever the umask: in unshare mode mmdebstrap's root is
// "other" to this directory and must be able to enter it.
func createBuildDir(workRoot string) (string, error) {
	buildDir, err := os.MkdirTemp(workRoot, BuildDirPattern)
	if err != nil {
		return "", fmt.Errorf("%w: creating a build directory under %s: %w; set XDG_CACHE_HOME to use another location", ErrBadWorkRoot, workRoot, err)
	}
	if err := os.Chmod(buildDir, 0o755); err != nil {
		// Best effort: the directory is empty, and the chmod error is returned.
		_ = os.Remove(buildDir)
		return "", fmt.Errorf("%w: %w", ErrBadWorkRoot, err)
	}
	return buildDir, nil
}

// writeTemporaryLock writes lock to a uniquely named temporary file in
// directory and returns its path. A unique name means two builds in one
// directory cannot delete or overwrite each other's temporary lock.
func writeTemporaryLock(directory string, lock recipe.Lockfile) (string, error) {
	temporary, err := export.CreateTemp(directory, ".frostroot.lock.*.tmp")
	if err != nil {
		return "", fmt.Errorf("writing the lock: %w", err)
	}
	path := temporary.Name()
	err = temporary.Close()
	if err == nil {
		err = recipe.SaveLock(path, lock)
	}
	if err != nil {
		// Best effort: the write failed, and that error is the one returned.
		_ = os.Remove(path)
		return "", fmt.Errorf("writing the lock: %w", err)
	}
	return path, nil
}

// restoreLock undoes the lock's rename after the tarball it describes did
// not land: the previous lock's bytes go back through a temporary file, or
// the new lock is removed when there was none. Its error is the caller's to
// report beside the failed placement: a lock left in place then describes
// an image that is not there.
func restoreLock(lockPath string, previous []byte, hadPrevious bool) error {
	if !hadPrevious {
		return os.Remove(lockPath)
	}
	temporary, err := export.CreateTemp(filepath.Dir(lockPath), ".frostroot.lock.*.tmp")
	if err != nil {
		return err
	}
	path := temporary.Name()
	_, err = temporary.Write(previous)
	if closeErr := temporary.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(path, lockPath)
	}
	if err != nil {
		_ = os.Remove(path) // the restore failed already, and says so
	}
	return err
}

// makeDirectoriesWithMode is os.MkdirAll, except that every directory it
// creates gets exactly mode instead of mode minus the umask. Existing
// directories are left alone.
func makeDirectoriesWithMode(path string, mode os.FileMode) error {
	if existing, err := os.Stat(path); err == nil {
		if !existing.IsDir() {
			return fmt.Errorf("%s exists and is not a directory", path)
		}
		return nil
	}
	if parentPath := filepath.Dir(path); parentPath != path {
		if err := makeDirectoriesWithMode(parentPath, mode); err != nil {
			return err
		}
	}
	if err := os.Mkdir(path, mode); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil // created concurrently
		}
		return err
	}
	return os.Chmod(path, mode)
}

// readDpkgStatus parses the dpkg status file the bootstrap downloaded.
func readDpkgStatus(path string) ([]recipe.LockPackage, error) {
	statusContent, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("bootstrap did not produce the image's dpkg status: %w", err)
	}
	return ParseDpkgStatus(bytes.NewReader(statusContent))
}
