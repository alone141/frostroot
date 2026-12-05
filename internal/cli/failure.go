package cli

import (
	"context"
	"errors"

	"frostroot/internal/builder"
	"frostroot/internal/pool"
	"frostroot/internal/remote"
	"frostroot/internal/vm"
)

// failureKind is what ended a build: what decides its exit code and how
// it is said. A new failure the person can fix gets a kind of its own, or
// a sentinel in failureSentinels; otherwise it exits 2, as a failed build.
type failureKind int

// The kinds of failure. failureBuildFailed is the zero value: the build
// itself failed.
const (
	failureBuildFailed failureKind = iota
	failureInterrupted
	// failurePackageMissing is a package no repository has, in apt's words,
	// and failureArchiveUnreachable an archive apt could not reach.
	failurePackageMissing
	failureArchiveUnreachable
	// failureMirrorUnreachable is the mirror the recipe names, which did
	// not answer the question build asks it first, or lacks the release.
	failureMirrorUnreachable
	failureRecipe
	// failureFixable is something else the person can fix, said as it is.
	failureFixable
	failureCertificate
	// Found once the bootstrap had run, so a work directory is kept.
	failureCannotMount
	failureDiskTooSmall
	failurePackageCacheConflict
	// What the host lacks, or what the recipe directory holds that a build
	// cannot take.
	failureNotLinux
	failureNoMmdebstrap
	failureNoMount
	failureNoFedoraTool
	failureMkosiVersion
	failureFedoraOption
	failureUserNamespacesRestricted
	failureNoUserNamespaces
	failureWSL1
	failureNoDiskTool
	failureNoKeyring
	failureBadWorkRoot
	failureUnwritableOutput
	failureNoLock
	failureRecipeDirBusy
	failureLockMismatch
	failurePoolIncomplete
	failureSourceKey
	failureBadSourceDateEpoch
	failureNoChecksums
	failureBadLock
	failurePoolRead
	// On Windows, what the host lacks for a build in the guest.
	failureNoQEMU
	failureQEMUVersion
	failureNoGuest
	failureNoLinuxBinary
	failureNoRoom
	failureVMSetting
	failureProxyValue
	failureOutputInTheWay
	failureMissingInput
)

// failureSentinels are the errors a build returns that the person can
// fix, each with its kind.
var failureSentinels = []struct {
	err  error
	kind failureKind
}{
	{builder.ErrCannotMount, failureCannotMount},
	{builder.ErrDiskTooSmall, failureDiskTooSmall},
	{builder.ErrPackageCacheConflict, failurePackageCacheConflict},
	{builder.ErrNotLinux, failureNotLinux},
	{builder.ErrNoMmdebstrap, failureNoMmdebstrap},
	{builder.ErrNoMount, failureNoMount},
	{builder.ErrNoFedoraTool, failureNoFedoraTool},
	{builder.ErrMkosiVersion, failureMkosiVersion},
	{builder.ErrFedoraOption, failureFedoraOption},
	{builder.ErrUserNamespacesRestricted, failureUserNamespacesRestricted},
	{builder.ErrNoUserNamespaces, failureNoUserNamespaces},
	{builder.ErrWSL1, failureWSL1},
	{builder.ErrNoDiskTool, failureNoDiskTool},
	{builder.ErrNoKeyring, failureNoKeyring},
	{builder.ErrBadWorkRoot, failureBadWorkRoot},
	{builder.ErrUnwritableOutput, failureUnwritableOutput},
	{builder.ErrNoLock, failureNoLock},
	{builder.ErrRecipeDirBusy, failureRecipeDirBusy},
	{builder.ErrLockMismatch, failureLockMismatch},
	{builder.ErrPoolIncomplete, failurePoolIncomplete},
	{builder.ErrSourceKey, failureSourceKey},
	{builder.ErrCertificate, failureCertificate},
	{builder.ErrBadSourceDateEpoch, failureBadSourceDateEpoch},
	{pool.ErrNoChecksums, failureNoChecksums},
	{pool.ErrBadLock, failureBadLock},
	{pool.ErrPoolRead, failurePoolRead},
	{vm.ErrNoQEMU, failureNoQEMU},
	{vm.ErrQEMUVersion, failureQEMUVersion},
	{remote.ErrNoGuest, failureNoGuest},
	{remote.ErrNoLinuxBinary, failureNoLinuxBinary},
	{remote.ErrNoRoom, failureNoRoom},
	{remote.ErrVMSetting, failureVMSetting},
	{remote.ErrProxyValue, failureProxyValue},
	{remote.ErrOutputInTheWay, failureOutputInTheWay},
	{remote.ErrMissingInput, failureMissingInput},
	{errCABundle, failureCertificate},
}

// classifyFailure returns the kind of the failure err is.
func classifyFailure(err error) failureKind {
	if errors.Is(err, context.Canceled) {
		return failureInterrupted
	}
	for _, sentinel := range failureSentinels {
		if errors.Is(err, sentinel.err) {
			return sentinel.kind
		}
	}
	var explained *aptError
	var recipeErr *recipeError
	var mirrorErr *mirrorError
	var fixableErr *fixableError
	switch {
	case errors.As(err, &explained) && len(explained.missing) > 0:
		return failurePackageMissing
	case errors.As(err, &explained):
		return failureArchiveUnreachable
	case errors.As(err, &recipeErr):
		return failureRecipe
	case errors.As(err, &mirrorErr):
		return failureMirrorUnreachable
	case errors.As(err, &fixableErr):
		return failureFixable
	}
	return failureBuildFailed
}

// exitCode is the exit code of a failure of kind k: 130 interrupted, 2 for
// a build that failed, and 1 for what the person can fix.
func (k failureKind) exitCode() int {
	switch k {
	case failureInterrupted:
		return exitInterrupted
	case failureBuildFailed, failureArchiveUnreachable:
		return exitBuildFailed
	}
	return exitUserError
}

// keepsWorkDir reports whether a failure of kind k comes after the
// bootstrap ran, with a work directory, its log and gigabytes of image, to
// point at.
func (k failureKind) keepsWorkDir() bool {
	return k == failureCannotMount || k == failureDiskTooSmall || k == failurePackageCacheConflict
}

// fixableError is a failure the person can fix that no sentinel of its own
// names: a flag the recipe cannot take, a certificate file that is not one.
// It says what its error says.
type fixableError struct {
	err error
}

func (e *fixableError) Error() string { return e.err.Error() }

func (e *fixableError) Unwrap() error { return e.err }

// fixable marks err as the person's to fix.
func fixable(err error) error {
	return &fixableError{err: err}
}

// errCABundle is wrapped by a --ca-bundle file that cannot be read or holds
// no certificate.
var errCABundle = errors.New("--ca-bundle")

// errFedoraMirror is --mirror given for a Fedora recipe.
var errFedoraMirror = errors.New("--mirror replaces Ubuntu's archive; a Fedora build finds Fedora's mirrors through its metalinks")

// errBuildNeedsLinux is build on a system that cannot build.
var errBuildNeedsLinux = errors.New("build requires Linux, or Windows with QEMU")

// mirrorError is the mirror a recipe names, which did not answer the
// question build asks it first, or lacks the release.
type mirrorError struct {
	err error
}

func (e *mirrorError) Error() string { return e.err.Error() }

func (e *mirrorError) Unwrap() error { return e.err }

// aptError is a failed build that apt's words explain: packages no
// repository has, or an archive apt could not reach. It says what err
// says; explanation is what the command line says after it.
type aptError struct {
	err         error
	missing     []string // the packages no repository has; none for an archive not reached
	explanation string
}

func (e *aptError) Error() string { return e.err.Error() }

func (e *aptError) Unwrap() error { return e.err }
