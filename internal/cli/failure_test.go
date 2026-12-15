package cli

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"frostroot/internal/builder"
	"frostroot/internal/gui"
	"frostroot/internal/pool"
	"frostroot/internal/remote"
	"frostroot/internal/vm"
)

// TestClassifyFailureKeepsEveryExitCode holds the classifier to the exit
// codes reportBuildFailure returned before it, one row per error of its
// errors.Is list, one per word of apt's it reads, and one for each refusal
// the build used to print itself.
func TestClassifyFailureKeepsEveryExitCode(t *testing.T) {
	bootstrapFailure := &builder.BootstrapError{Err: errors.New("exit status 1"), Tail: "E: Failed to fetch http://archive.ubuntu.com/ubuntu"}
	tests := []struct {
		name     string
		err      error
		wantKind failureKind
		wantExit int
	}{
		{"interrupted", fmt.Errorf("bootstrapping: %w", context.Canceled), failureInterrupted, exitInterrupted},
		{"a build that failed", bootstrapFailure, failureBuildFailed, exitBuildFailed},
		{"an error of no kind", errors.New("tar: short write"), failureBuildFailed, exitBuildFailed},
		{"a package no repository has", &aptError{err: bootstrapFailure, missing: []string{"ninja-buld"}}, failurePackageMissing, exitUserError},
		{"an archive apt could not reach", &aptError{err: bootstrapFailure}, failureArchiveUnreachable, exitBuildFailed},
		{"a mirror that does not answer", &mirrorError{err: errors.New("cannot reach the mirror")}, failureMirrorUnreachable, exitUserError},
		{"a recipe with problems", &recipeError{problems: []string{"image.name is empty"}}, failureRecipe, exitUserError},
		{"no recipe", &recipeError{err: os.ErrNotExist}, failureRecipe, exitUserError},
		{"a flag the recipe cannot take", fixable(errFedoraMirror), failureFixable, exitUserError},
		{"a system that cannot build", fixable(errBuildNeedsLinux), failureFixable, exitUserError},
		{"a --ca-bundle that is not one", fmt.Errorf("%w: no certificate in this file", errCABundle), failureCertificate, exitUserError},
		{"ErrCannotMount", fmt.Errorf("%w: detail", builder.ErrCannotMount), failureCannotMount, exitUserError},
		{"ErrDiskTooSmall", fmt.Errorf("%w: detail", builder.ErrDiskTooSmall), failureDiskTooSmall, exitUserError},
		{"ErrPackageCacheConflict", fmt.Errorf("%w: detail", builder.ErrPackageCacheConflict), failurePackageCacheConflict, exitUserError},
		{"ErrNotLinux", fmt.Errorf("%w: detail", builder.ErrNotLinux), failureNotLinux, exitUserError},
		{"ErrNoMmdebstrap", fmt.Errorf("%w: detail", builder.ErrNoMmdebstrap), failureNoMmdebstrap, exitUserError},
		{"ErrNoMount", fmt.Errorf("%w: detail", builder.ErrNoMount), failureNoMount, exitUserError},
		{"ErrNoFedoraTool", fmt.Errorf("%w: detail", builder.ErrNoFedoraTool), failureNoFedoraTool, exitUserError},
		{"ErrMkosiVersion", fmt.Errorf("%w: detail", builder.ErrMkosiVersion), failureMkosiVersion, exitUserError},
		{"ErrFedoraOption", fmt.Errorf("%w: detail", builder.ErrFedoraOption), failureFedoraOption, exitUserError},
		{"ErrUserNamespacesRestricted", fmt.Errorf("%w: detail", builder.ErrUserNamespacesRestricted), failureUserNamespacesRestricted, exitUserError},
		{"ErrNoUserNamespaces", fmt.Errorf("%w: detail", builder.ErrNoUserNamespaces), failureNoUserNamespaces, exitUserError},
		{"ErrWSL1", fmt.Errorf("%w: detail", builder.ErrWSL1), failureWSL1, exitUserError},
		{"ErrNoDiskTool", fmt.Errorf("%w: detail", builder.ErrNoDiskTool), failureNoDiskTool, exitUserError},
		{"ErrNoKeyring", fmt.Errorf("%w: detail", builder.ErrNoKeyring), failureNoKeyring, exitUserError},
		{"ErrBadWorkRoot", fmt.Errorf("%w: detail", builder.ErrBadWorkRoot), failureBadWorkRoot, exitUserError},
		{"ErrUnwritableOutput", fmt.Errorf("%w: detail", builder.ErrUnwritableOutput), failureUnwritableOutput, exitUserError},
		{"ErrNoLock", fmt.Errorf("%w: detail", builder.ErrNoLock), failureNoLock, exitUserError},
		{"ErrRecipeDirBusy", fmt.Errorf("%w: detail", builder.ErrRecipeDirBusy), failureRecipeDirBusy, exitUserError},
		{"ErrLockMismatch", fmt.Errorf("%w: detail", builder.ErrLockMismatch), failureLockMismatch, exitUserError},
		{"ErrPoolIncomplete", fmt.Errorf("%w: detail", builder.ErrPoolIncomplete), failurePoolIncomplete, exitUserError},
		{"ErrSourceKey", fmt.Errorf("%w: detail", builder.ErrSourceKey), failureSourceKey, exitUserError},
		{"ErrCertificate", fmt.Errorf("%w: detail", builder.ErrCertificate), failureCertificate, exitUserError},
		{"ErrBadSourceDateEpoch", fmt.Errorf("%w: detail", builder.ErrBadSourceDateEpoch), failureBadSourceDateEpoch, exitUserError},
		{"ErrLockedFileChanged", fmt.Errorf("%w: detail", builder.ErrLockedFileChanged), failureFixable, exitUserError},
		{"ErrStaleArchive", fmt.Errorf("%w: detail", builder.ErrStaleArchive), failureFixable, exitUserError},
		{"ErrNoHostTrust", fmt.Errorf("%w: detail", builder.ErrNoHostTrust), failureFixable, exitUserError},
		{"ErrNoChecksums", fmt.Errorf("%w: detail", pool.ErrNoChecksums), failureNoChecksums, exitUserError},
		{"ErrBadLock", fmt.Errorf("%w: detail", pool.ErrBadLock), failureBadLock, exitUserError},
		{"ErrPoolRead", fmt.Errorf("%w: detail", pool.ErrPoolRead), failurePoolRead, exitUserError},
		{"ErrNoQEMU", fmt.Errorf("%w: detail", vm.ErrNoQEMU), failureNoQEMU, exitUserError},
		{"ErrQEMUVersion", fmt.Errorf("%w: detail", vm.ErrQEMUVersion), failureQEMUVersion, exitUserError},
		{"ErrNoGuest", fmt.Errorf("%w: detail", remote.ErrNoGuest), failureNoGuest, exitUserError},
		{"ErrNoLinuxBinary", fmt.Errorf("%w: detail", remote.ErrNoLinuxBinary), failureNoLinuxBinary, exitUserError},
		{"ErrNoRoom", fmt.Errorf("%w: detail", remote.ErrNoRoom), failureNoRoom, exitUserError},
		{"ErrVMSetting", fmt.Errorf("%w: detail", remote.ErrVMSetting), failureVMSetting, exitUserError},
		{"ErrProxyValue", fmt.Errorf("%w: detail", remote.ErrProxyValue), failureProxyValue, exitUserError},
		{"ErrOutputInTheWay", fmt.Errorf("%w: detail", remote.ErrOutputInTheWay), failureOutputInTheWay, exitUserError},
		{"ErrMissingInput", fmt.Errorf("%w: detail", remote.ErrMissingInput), failureMissingInput, exitUserError},
		{"a sentinel in apt's words", &aptError{err: fmt.Errorf("%w: Could not resolve", builder.ErrSourceKey)}, failureSourceKey, exitUserError},
		{"a guest build that told a package no repository has", &aptError{err: &guestFailureError{err: &remote.GuestExitError{Code: exitUserError}, kind: failurePackageMissing}, missing: []string{"ninja-buld"}}, failurePackageMissing, exitUserError},
		{"a guest build that told an archive not reached", &aptError{err: &guestFailureError{err: &remote.GuestExitError{Code: exitBuildFailed}, kind: failureArchiveUnreachable}}, failureArchiveUnreachable, exitBuildFailed},
		{"a guest build that told a kind the person can fix", &guestFailureError{err: &remote.GuestExitError{Code: exitUserError}, kind: failureNoKeyring}, failureNoKeyring, exitUserError},
		{"a guest build that told it failed", &guestFailureError{err: &remote.GuestExitError{Code: exitBuildFailed}, kind: failureBuildFailed}, failureBuildFailed, exitBuildFailed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := classifyFailure(test.err); got != test.wantKind {
				t.Errorf("classifyFailure(%v) = %d, want %d", test.err, got, test.wantKind)
			}
			app := &App{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
			if got := app.reportBuildFailure(test.err, false, ""); got != test.wantExit {
				t.Errorf("reportBuildFailure(%v) = %d, want %d", test.err, got, test.wantExit)
			}
		})
	}
}

// TestEverySentinelIsClassified keeps failureSentinels whole: each
// sentinel, wrapped, is its own kind, and the table above has a row for
// each of them.
func TestEverySentinelIsClassified(t *testing.T) {
	for _, sentinel := range failureSentinels {
		if got := classifyFailure(fmt.Errorf("context: %w", sentinel.err)); got != sentinel.kind {
			t.Errorf("classifyFailure(%v) = %d, want %d", sentinel.err, got, sentinel.kind)
		}
	}
	const rowsAbove = 39
	if len(failureSentinels) != rowsAbove {
		t.Errorf("failureSentinels has %d errors, and TestClassifyFailureKeepsEveryExitCode a row for %d: add the row", len(failureSentinels), rowsAbove)
	}
}

// explainingBootstrapper fails the way a real mmdebstrap does: it writes a
// log whose explaining line is far above the tail the error carries.
type explainingBootstrapper struct {
	fakeBootstrapper
	logLines []string
	tail     string
}

func (b *explainingBootstrapper) Run(_ context.Context, spec builder.BootstrapSpec) error {
	b.lastSpec = spec
	logPath := filepath.Join(spec.WorkDir, builder.LogFileName)
	if err := os.WriteFile(logPath, []byte(strings.Join(b.logLines, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	return &builder.BootstrapError{Err: errors.New("exit status 1"), Tail: b.tail}
}

func TestBuildFailurePrintsTheLineThatExplainsItFirst(t *testing.T) {
	// 300 lines of dpkg cleanup after apt's E: line, more than the 4 KiB
	// tail holds, which is what a real failure looks like once mmdebstrap
	// has torn the chroot down.
	cleanup := make([]string, 300)
	for index := range cleanup {
		cleanup[index] = "Removing libfoo" + strings.Repeat("o", 40)
	}
	logLines := append([]string{"I: running apt-get update...", "E: Unable to locate package ninja-buld"}, cleanup...)
	tail := strings.Join(cleanup[len(cleanup)-20:], "\n")
	bootstrapper := &explainingBootstrapper{logLines: logLines, tail: tail}

	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, newRecipeDir(t, "valid.toml"), bootstrapper, &stdout, &stderr)
	// A package no repository has is the person's to fix, and is named after
	// apt's output, from the whole log: the tail does not hold its line.
	if exitCode := app.Run([]string{"build"}); exitCode != exitUserError {
		t.Fatalf("exit code = %d, want %d; stderr %s", exitCode, exitUserError, stderr.String())
	}
	output := stderr.String()
	inOrder := []string{
		"frostroot: build failed: mmdebstrap failed: exit status 1",
		"the first error in mmdebstrap.log, line 2:",
		"E: Unable to locate package ninja-buld",
		"--- last lines of mmdebstrap output ---",
		"Removing libfoo",
		"frostroot: http://archive.ubuntu.com/ubuntu does not have: ninja-buld\n",
		"work directory kept",
	}
	position := 0
	for _, wantText := range inOrder {
		index := strings.Index(output[position:], wantText)
		if index < 0 {
			t.Fatalf("stderr lacks %q after position %d:\n%s", wantText, position, output)
		}
		position += index + len(wantText)
	}
	if strings.Count(output, "E: Unable to locate") != 1 {
		t.Errorf("the explaining line is not in the tail, so it should appear exactly once:\n%s", output)
	}
}

func TestBuildFailureWithoutAnExplainingLineStillPrintsTheTail(t *testing.T) {
	bootstrapper := &explainingBootstrapper{logLines: []string{"I: running apt-get update...", "I: done"}, tail: "I: done"}
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, newRecipeDir(t, "valid.toml"), bootstrapper, &stdout, &stderr)
	if exitCode := app.Run([]string{"build"}); exitCode != exitBuildFailed {
		t.Fatalf("exit code = %d, want %d", exitCode, exitBuildFailed)
	}
	output := stderr.String()
	if strings.Contains(output, "the first error in") {
		t.Errorf("no line explains this failure, yet one was claimed:\n%s", output)
	}
	for _, wantText := range []string{"--- last lines of mmdebstrap output ---", "I: done", "work directory kept"} {
		if !strings.Contains(output, wantText) {
			t.Errorf("stderr lacks %q:\n%s", wantText, output)
		}
	}
}

// TestClassifyVendorFailureKeepsEveryExitCode holds vendor's command line
// and a page to one classification: one row for each error vendor returns,
// with the exit code the command line gave it before the two shared one
// classifier, and the kind a page reads.
func TestClassifyVendorFailureKeepsEveryExitCode(t *testing.T) {
	unknownAuthority := fmt.Errorf("fetching curl: %w", x509.UnknownAuthorityError{})
	tests := []struct {
		name        string
		err         error
		started     bool
		interrupted bool
		wantKind    failureKind
		wantExit    int
		wantPage    gui.FailureKind
		wantWords   string
	}{
		{"no lock", fmt.Errorf("%w in /r; run frostroot build first", builder.ErrNoLock), false, false, failureNoLock, exitUserError, gui.FailureNoLock, "frostroot: no frostroot.lock in /r; run frostroot build first\n"},
		{"a build holds the directory", fmt.Errorf("%w: build", builder.ErrRecipeDirBusy), false, false, failureRecipeDirBusy, exitUserError, gui.FailureRecipeDirBusy, "frostroot: "},
		{"a lock that does not load", errors.New("frostroot.lock: unknown field"), false, false, failureFixable, exitUserError, gui.FailureFixable, "frostroot: frostroot.lock"},
		{"a lock without checksums", errors.New("frostroot.lock was written by frostroot 0.3.0 and records no checksums"), false, false, failureFixable, exitUserError, gui.FailureFixable, "frostroot: "},
		{"an unusable lock", fmt.Errorf("%w: detail", pool.ErrBadLock), false, false, failureBadLock, exitUserError, gui.FailureBadLock, "frostroot: "},
		{"--mirror for a Fedora lock", errors.New("--mirror replaces Ubuntu's archive"), false, false, failureFixable, exitUserError, gui.FailureFixable, "frostroot: --mirror"},
		{"a lock certificate that cannot be read", fmt.Errorf("%w: certs/a.crt", builder.ErrCertificate), false, false, failureCertificate, exitUserError, gui.FailureCertificate, "frostroot: "},
		{"a --ca-bundle that is not one", fmt.Errorf("%w: no certificate in this file", errCABundle), false, false, failureCertificate, exitUserError, gui.FailureCertificate, "frostroot: --ca-bundle"},
		{"a refusal while interrupted", context.Canceled, false, true, failureFixable, exitUserError, gui.FailureFixable, "frostroot: context canceled\n"},
		{"interrupted while fetching", fmt.Errorf("fetching: %w", context.Canceled), true, false, failureInterrupted, exitInterrupted, gui.FailureInterrupted, "vendor interrupted"},
		{"interrupted as the fetch finished", nil, true, true, failureInterrupted, exitInterrupted, gui.FailureInterrupted, "vendor interrupted"},
		{"interrupted with a download's error", errors.New("connection reset"), true, true, failureInterrupted, exitInterrupted, gui.FailureInterrupted, "vendor interrupted"},
		{"a pool that cannot be created", fmt.Errorf("%w: permission denied", errVendorFiles), true, false, failureFixable, exitUserError, gui.FailureFixable, "frostroot vendor: cannot write"},
		{"a download that cannot be written", fmt.Errorf("%w: curl: no space", pool.ErrPoolWrite), true, false, failureFixable, exitUserError, gui.FailureFixable, "frostroot vendor: "},
		{"a pool that cannot be read", fmt.Errorf("%w: curl: permission denied", pool.ErrPoolRead), true, false, failurePoolRead, exitUserError, gui.FailurePoolRead, "frostroot vendor: "},
		{"a file the archive dropped", fmt.Errorf("curl: %w", pool.ErrNotFound), true, false, failureBuildFailed, exitBuildFailed, gui.FailureFailed, "frostroot: the archive drops superseded packages"},
		{"a file that is not the lock's", fmt.Errorf("curl: %w", pool.ErrMismatch), true, false, failureBuildFailed, exitBuildFailed, gui.FailureFailed, "frostroot vendor: "},
		{"a download that stalled", fmt.Errorf("curl: %w", pool.ErrStalled), true, false, failureBuildFailed, exitBuildFailed, gui.FailureFailed, "frostroot vendor: "},
		{"a certificate a download met", unknownAuthority, true, false, failureBuildFailed, exitBuildFailed, gui.FailureCertificate, "frostroot vendor: "},
		{"a sentinel after the fetch began", fmt.Errorf("%w: detail", builder.ErrCertificate), true, false, failureBuildFailed, exitBuildFailed, gui.FailureFailed, "frostroot vendor: "},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := classifyVendorFailure(test.err, test.started, test.interrupted); got != test.wantKind {
				t.Errorf("classifyVendorFailure(%v, %t, %t) = %d, want %d", test.err, test.started, test.interrupted, got, test.wantKind)
			}
			var outcome vendorOutcome
			if test.started {
				outcome.run = &vendorRun{poolName: pool.DebsDirName}
			}
			var stderr bytes.Buffer
			app := &App{Stdout: &bytes.Buffer{}, Stderr: &stderr}
			if got := app.reportVendorFailure(test.err, outcome, test.interrupted); got != test.wantExit {
				t.Errorf("reportVendorFailure(%v) = %d, want %d", test.err, got, test.wantExit)
			}
			if !strings.Contains(stderr.String(), test.wantWords) {
				t.Errorf("reportVendorFailure(%v) said %q, want it to say %q", test.err, stderr.String(), test.wantWords)
			}
			if test.err == nil {
				return // a page's run that returned no error succeeded
			}
			failure := vendorFailure(test.err, outcome, test.interrupted)
			if failure.Kind != test.wantPage || failure.ExitCode != test.wantExit {
				t.Errorf("vendorFailure(%v) = %s exit %d, want %s exit %d", test.err, failure.Kind, failure.ExitCode, test.wantPage, test.wantExit)
			}
		})
	}
}

// TestClassifyGuestFetchFailureKeepsEveryExitCode is the same for guest
// fetch: one row for each error it returns.
func TestClassifyGuestFetchFailureKeepsEveryExitCode(t *testing.T) {
	unknownAuthority := fmt.Errorf("fetching the guest image: %w", x509.UnknownAuthorityError{})
	tests := []struct {
		name        string
		err         error
		fetching    bool
		fromFile    bool
		interrupted bool
		wantKind    failureKind
		wantExit    int
		wantPage    gui.FailureKind
		wantWords   string
		wantFromSay bool
	}{
		{"a binary without a pin", fmt.Errorf("%w, so there is nothing to fetch", remote.ErrGuestUnpinned), false, false, false, failureFixable, exitUserError, gui.FailureFixable, "frostroot guest fetch: this frostroot names no guest image", false},
		{"--from with --insecure", errors.New("--from reads a file and fetches nothing"), false, true, false, failureFixable, exitUserError, gui.FailureFixable, "frostroot guest fetch: --from", false},
		{"no cache directory", errors.New("neither XDG_CACHE_HOME nor HOME is an absolute path"), false, false, false, failureFixable, exitUserError, gui.FailureFixable, "frostroot guest fetch: neither", false},
		{"a --ca-bundle that is not one", fmt.Errorf("%w: no certificate", errCABundle), false, false, false, failureCertificate, exitUserError, gui.FailureCertificate, "frostroot: --ca-bundle", false},
		{"a host store that does not load", fixable(errors.New("no system roots")), false, false, false, failureFixable, exitUserError, gui.FailureFixable, "frostroot: no system roots", false},
		{"a refusal while interrupted", context.Canceled, false, false, true, failureFixable, exitUserError, gui.FailureFixable, "frostroot guest fetch: context canceled", false},
		{"interrupted", fmt.Errorf("downloading: %w", context.Canceled), true, false, false, failureInterrupted, exitInterrupted, gui.FailureInterrupted, "frostroot guest fetch: interrupted; nothing was written", false},
		{"interrupted with another error", errors.New("connection reset"), true, false, true, failureInterrupted, exitInterrupted, gui.FailureInterrupted, "frostroot guest fetch: interrupted; nothing was written", false},
		{"a disk without room", fmt.Errorf("%w: 1 GB free", remote.ErrGuestNoSpace), true, false, false, failureNoRoom, exitUserError, gui.FailureNoRoom, "frostroot guest fetch: not enough", false},
		{"a disk without room for --from", fmt.Errorf("%w: 1 GB free", remote.ErrGuestNoSpace), true, true, false, failureNoRoom, exitUserError, gui.FailureNoRoom, "frostroot guest fetch: not enough", false},
		{"a directory it cannot write", fmt.Errorf("%w: permission denied", remote.ErrGuestWrite), true, false, false, failureFixable, exitUserError, gui.FailureFixable, "frostroot guest fetch: cannot write", false},
		{"a directory it cannot write for --from", fmt.Errorf("%w: permission denied", remote.ErrGuestWrite), true, true, false, failureFixable, exitUserError, gui.FailureFixable, "frostroot guest fetch: cannot write", false},
		{"a --from file that is not the image", fmt.Errorf("%w: size", remote.ErrGuestMismatch), true, true, false, failureFixable, exitUserError, gui.FailureFixable, "frostroot guest fetch: not the pinned", true},
		{"a --from file that cannot be read", errors.New("open x.img.gz: no such file"), true, true, false, failureFixable, exitUserError, gui.FailureFixable, "frostroot guest fetch: open", true},
		{"a download that is not the image", fmt.Errorf("%w: sha256", remote.ErrGuestMismatch), true, false, false, failureBuildFailed, exitBuildFailed, gui.FailureFailed, "frostroot guest fetch: not the pinned", false},
		{"a download that stalled", remote.ErrGuestStalled, true, false, false, failureBuildFailed, exitBuildFailed, gui.FailureFailed, "frostroot guest fetch: the download stalled", false},
		{"a download that took too long", remote.ErrGuestTimedOut, true, false, false, failureBuildFailed, exitBuildFailed, gui.FailureFailed, "frostroot guest fetch: the download did not", false},
		{"a server that answers 404", errors.New("404 Not Found"), true, false, false, failureBuildFailed, exitBuildFailed, gui.FailureFailed, "frostroot guest fetch: 404", false},
		{"a certificate the download met", unknownAuthority, true, false, false, failureBuildFailed, exitBuildFailed, gui.FailureCertificate, "frostroot guest fetch: fetching", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := classifyGuestFetchFailure(test.err, test.fetching, test.fromFile, test.interrupted); got != test.wantKind {
				t.Errorf("classifyGuestFetchFailure(%v) = %d, want %d", test.err, got, test.wantKind)
			}
			outcome := guestFetchOutcome{fetching: test.fetching}
			var stderr bytes.Buffer
			app := &App{Stdout: &bytes.Buffer{}, Stderr: &stderr}
			if got := app.reportGuestFetchFailure(test.err, outcome, test.fromFile, test.interrupted); got != test.wantExit {
				t.Errorf("reportGuestFetchFailure(%v) = %d, want %d", test.err, got, test.wantExit)
			}
			said := stderr.String()
			if !strings.Contains(said, test.wantWords) {
				t.Errorf("reportGuestFetchFailure(%v) said %q, want it to say %q", test.err, said, test.wantWords)
			}
			if got := strings.Contains(said, fromFileExplanation); got != test.wantFromSay {
				t.Errorf("reportGuestFetchFailure(%v) said %q; explains --from: %t, want %t", test.err, said, got, test.wantFromSay)
			}
			failure := guestFetchFailure(test.err, outcome, test.interrupted, test.fromFile)
			if failure.Kind != test.wantPage || failure.ExitCode != test.wantExit {
				t.Errorf("guestFetchFailure(%v) = %s exit %d, want %s exit %d", test.err, failure.Kind, failure.ExitCode, test.wantPage, test.wantExit)
			}
			if got := failure.Explanation == fromFileExplanation; got != test.wantFromSay {
				t.Errorf("guestFetchFailure(%v) explanation %q; explains --from: %t, want %t", test.err, failure.Explanation, got, test.wantFromSay)
			}
		})
	}
}
