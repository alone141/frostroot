package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"frostroot/internal/builder"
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
	const rowsAbove = 36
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
