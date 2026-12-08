package cli

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"frostroot/internal/gui"
	"frostroot/internal/remote"
)

// TestParseGuestFailureReport holds the launcher's reading of the line the
// guest writes to what it takes: a report within its bounds, of a kind the
// guest can fail with, that exits as the guest did. Everything else is
// refused, and the failure stays of no known kind.
func TestParseGuestFailureReport(t *testing.T) {
	tooManyNames := `"a0"` + strings.Repeat(`,"a0"`, maxReportedPackages)
	tests := []struct {
		name     string
		line     string
		exitCode int
		wantKind failureKind // when wantOK
		wantOK   bool
	}{
		{"a package no repository has", guestFailurePrefix + `{"kind":"package-missing","missing":["ninja-buld","g++"],"explanation":"http://archive.ubuntu.com/ubuntu does not have: ninja-buld, g++"}`, exitUserError, failurePackageMissing, true},
		{"an archive apt could not reach", guestFailurePrefix + `{"kind":"archive-unreachable","explanation":"could not fetch from http://archive.ubuntu.com/ubuntu"}`, exitBuildFailed, failureArchiveUnreachable, true},
		{"a failed build", guestFailurePrefix + `{"kind":"failed"}`, exitBuildFailed, failureBuildFailed, true},
		{"a keyring the guest lacks", guestFailurePrefix + `{"kind":"no-keyring"}`, exitUserError, failureNoKeyring, true},
		{"a mirror that does not answer", guestFailurePrefix + `{"kind":"mirror-unreachable"}`, exitUserError, failureMirrorUnreachable, true},
		{"trailing white space", guestFailurePrefix + `{"kind":"fixable"}  `, exitUserError, failureFixable, true},

		{"an empty line", "", exitUserError, 0, false},
		{"no prefix", `{"kind":"fixable"}`, exitUserError, 0, false},
		{"the guest's own words", "frostroot: build failed: mmdebstrap failed", exitUserError, 0, false},
		{"not JSON", guestFailurePrefix + "fixable", exitUserError, 0, false},
		{"JSON cut short", guestFailurePrefix + `{"kind":"fix`, exitUserError, 0, false},
		{"null", guestFailurePrefix + "null", exitUserError, 0, false},
		{"an array", guestFailurePrefix + `["fixable"]`, exitUserError, 0, false},
		{"two objects", guestFailurePrefix + `{"kind":"fixable"}{"kind":"fixable"}`, exitUserError, 0, false},
		{"something after the object", guestFailurePrefix + `{"kind":"fixable"} and more`, exitUserError, 0, false},
		{"an unknown field", guestFailurePrefix + `{"kind":"fixable","command":"rm -rf /"}`, exitUserError, 0, false},
		{"a field in another case", guestFailurePrefix + `{"Kind":"fixable"}`, exitUserError, 0, false},
		{"a kind of another type", guestFailurePrefix + `{"kind":7}`, exitUserError, 0, false},
		{"no kind", guestFailurePrefix + `{}`, exitUserError, 0, false},
		{"an unknown kind", guestFailurePrefix + `{"kind":"format-the-disk"}`, exitUserError, 0, false},
		{"the in-guest kind itself", guestFailurePrefix + `{"kind":"in-guest"}`, exitUserError, 0, false},
		{"an interrupt", guestFailurePrefix + `{"kind":"interrupted"}`, exitInterrupted, 0, false},
		{"a kind only the host has", guestFailurePrefix + `{"kind":"no-qemu"}`, exitUserError, 0, false},
		{"a kind that exits 1 from a guest that exited 2", guestFailurePrefix + `{"kind":"fixable"}`, exitBuildFailed, 0, false},
		{"a kind that exits 2 from a guest that exited 1", guestFailurePrefix + `{"kind":"failed"}`, exitUserError, 0, false},
		{"names for a kind without any", guestFailurePrefix + `{"kind":"fixable","missing":["git"]}`, exitUserError, 0, false},
		{"an explanation for a kind without one", guestFailurePrefix + `{"kind":"fixable","explanation":"read this"}`, exitUserError, 0, false},
		{"names for an archive not reached", guestFailurePrefix + `{"kind":"archive-unreachable","missing":["git"],"explanation":"could not fetch"}`, exitBuildFailed, 0, false},
		{"a missing package without its name", guestFailurePrefix + `{"kind":"package-missing","explanation":"does not have"}`, exitUserError, 0, false},
		{"a missing package with no names", guestFailurePrefix + `{"kind":"package-missing","missing":[],"explanation":"does not have"}`, exitUserError, 0, false},
		{"a name that is no package's", guestFailurePrefix + `{"kind":"package-missing","missing":["git; rm -rf /"],"explanation":"does not have"}`, exitUserError, 0, false},
		{"too many names", guestFailurePrefix + `{"kind":"package-missing","missing":[` + tooManyNames + `],"explanation":"does not have"}`, exitUserError, 0, false},
		{"no explanation", guestFailurePrefix + `{"kind":"package-missing","missing":["git"]}`, exitUserError, 0, false},
		{"an explanation with a terminal escape", guestFailurePrefix + `{"kind":"package-missing","missing":["git"],"explanation":"\u001b[2Jdoes not have: git"}`, exitUserError, 0, false},
		{"an explanation of two lines", guestFailurePrefix + `{"kind":"archive-unreachable","explanation":"could not fetch\nfrostroot: build succeeded"}`, exitBuildFailed, 0, false},
		{"an explanation over its bound", guestFailurePrefix + `{"kind":"archive-unreachable","explanation":"` + strings.Repeat("x", maxReportedExplanationLen+1) + `"}`, exitBuildFailed, 0, false},
		{"a line over its bound", guestFailurePrefix + `{"kind":"fixable"}` + strings.Repeat(" ", maxGuestFailureLineBytes), exitUserError, 0, false},
		{"a line that is not UTF-8", guestFailurePrefix + "{\"kind\":\"fixable\xff\"}", exitUserError, 0, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, kind, ok := parseGuestFailureReport(test.line, test.exitCode)
			if ok != test.wantOK || (ok && kind != test.wantKind) {
				t.Errorf("parseGuestFailureReport(%.80q, %d) = %d, %t, want %d, %t", test.line, test.exitCode, kind, ok, test.wantKind, test.wantOK)
			}
			// Whatever the line, a refused report leaves the launcher's error
			// of no known kind, and a taken one gives it the kind.
			err := withGuestFailureKind(&remote.GuestExitError{Code: test.exitCode}, test.line)
			var reported *guestFailureError
			if errors.As(err, &reported) != test.wantOK || (test.wantOK && reported.kind != test.wantKind) {
				t.Errorf("withGuestFailureKind(%.80q) = %#v, want a kind told: %t", test.line, err, test.wantOK)
			}
		})
	}
}

// TestGuestBuildTellsTheLauncherItsKind: guest build says what build says,
// then the one line the launcher reads, which it takes; build does not
// write that line.
func TestGuestBuildTellsTheLauncherItsKind(t *testing.T) {
	bootstrapper := &explainingBootstrapper{
		logLines: []string{"I: running apt-get update...", "E: Unable to locate package ninja-buld"},
		tail:     "E: Unable to locate package ninja-buld",
	}
	var buildStderr bytes.Buffer
	buildApp := newBuildApp(t, newRecipeDir(t, "valid.toml"), bootstrapper, &bytes.Buffer{}, &buildStderr)
	if exitCode := buildApp.Run([]string{"build", "--plain"}); exitCode != exitUserError {
		t.Fatalf("build: exit code = %d, want %d", exitCode, exitUserError)
	}
	if strings.Contains(buildStderr.String(), guestFailurePrefix) {
		t.Errorf("build wrote the launcher's line:\n%s", buildStderr.String())
	}

	var stderr bytes.Buffer
	app := newBuildApp(t, newRecipeDir(t, "valid.toml"), bootstrapper, &bytes.Buffer{}, &stderr)
	exitCode := app.Run([]string{"guest", "build", "--plain"})
	if exitCode != exitUserError {
		t.Fatalf("guest build: exit code = %d, want %d; stderr:\n%s", exitCode, exitUserError, stderr.String())
	}
	lines := strings.Split(strings.TrimSuffix(stderr.String(), "\n"), "\n")
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, guestFailurePrefix) {
		t.Fatalf("guest build's last line is %q, want the launcher's", last)
	}
	before := strings.Join(lines[:len(lines)-1], "\n") + "\n"
	if !strings.Contains(before, "does not have: ninja-buld\n") {
		t.Errorf("guest build did not say what build says:\n%s", before)
	}
	report, kind, ok := parseGuestFailureReport(last, exitCode)
	if !ok || kind != failurePackageMissing || !slices.Equal(report.Missing, []string{"ninja-buld"}) || !strings.HasSuffix(report.Explanation, "does not have: ninja-buld") {
		t.Errorf("the launcher read %q as %+v, %d, %t; want the missing ninja-buld", last, report, kind, ok)
	}
}

// TestGuestBuildRefusesOffLinux: guest build is the guest's, as receive
// and send are.
func TestGuestBuildRefusesOffLinux(t *testing.T) {
	var stderr bytes.Buffer
	app := &App{Stdout: &bytes.Buffer{}, Stderr: &stderr, RecipeDir: t.TempDir(), GOOS: "windows"}
	if exitCode := app.Run([]string{"guest", "build", "--plain"}); exitCode != exitUserError {
		t.Errorf("guest build on Windows: exit code = %d, want %d", exitCode, exitUserError)
	}
	if !strings.Contains(stderr.String(), "runs inside the Linux build guest") {
		t.Errorf("guest build on Windows said %q", stderr.String())
	}
}

// TestBuildOnWindowsTakesTheGuestsKind: a build in the guest that told its
// kind is that kind, to the classifier and to a page, while the command
// line says and exits what it did before; a line that cannot be taken
// leaves the kind unknown, as before, and is never relayed.
func TestBuildOnWindowsTakesTheGuestsKind(t *testing.T) {
	missingLine := guestFailurePrefix + `{"kind":"package-missing","missing":["ninja-buld"],"explanation":"http://archive.ubuntu.com/ubuntu does not have: ninja-buld"}`
	tests := []struct {
		name     string
		status   int
		line     string
		wantKind failureKind
		wantPage gui.FailureKind
	}{
		{"a package no repository has", exitUserError, missingLine, failurePackageMissing, gui.FailurePackageMissing},
		{"an archive apt could not reach", exitBuildFailed, guestFailurePrefix + `{"kind":"archive-unreachable","explanation":"could not fetch from http://archive.ubuntu.com/ubuntu"}`, failureArchiveUnreachable, gui.FailureArchiveUnreachable},
		{"a keyring the guest lacks", exitUserError, guestFailurePrefix + `{"kind":"no-keyring"}`, failureNoKeyring, gui.FailureNoKeyring},
		{"a failed build", exitBuildFailed, guestFailurePrefix + `{"kind":"failed"}`, failureBuildFailed, gui.FailureFailed},
		{"no line", exitUserError, "", failureBuildFailed, gui.FailureInGuest},
		{"a malformed line", exitUserError, guestFailurePrefix + `{"kind":`, failureBuildFailed, gui.FailureInGuest},
		{"an unknown kind", exitUserError, guestFailurePrefix + `{"kind":"no-such-kind"}`, failureBuildFailed, gui.FailureInGuest},
		{"a kind of another exit code", exitBuildFailed, missingLine, failureBuildFailed, gui.FailureFailed},
		{"an oversized line", exitUserError, guestFailurePrefix + `{"kind":"no-keyring"}` + strings.Repeat(" ", maxGuestFailureLineBytes), failureBuildFailed, gui.FailureInGuest},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			build := newWindowsBuild(t, "valid.toml")
			build.guest.status = test.status
			build.guest.lines = []string{"frostroot: the guest says why"}
			if test.line != "" {
				build.guest.lines = append(build.guest.lines, test.line)
			}
			if exitCode := build.app.Run([]string{"build"}); exitCode != test.status {
				t.Errorf("exit code = %d, want the guest's %d", exitCode, test.status)
			}
			said := build.stderr.String()
			if strings.Contains(said, guestFailurePrefix) {
				t.Errorf("the launcher's line was relayed:\n%s", said)
			}
			for _, want := range []string{"frostroot: the guest says why\n", "frostroot: no lock or tarball was written\n"} {
				if !strings.Contains(said, want) {
					t.Errorf("stderr lacks %q:\n%s", want, said)
				}
			}

			again := newWindowsBuild(t, "valid.toml")
			again.guest.status = test.status
			again.guest.lines = build.guest.lines
			outcome, err := again.app.build(context.Background(), buildOptions{}, again.app.lines())
			var exitErr *remote.GuestExitError
			if !errors.As(err, &exitErr) || exitErr.Code != test.status || err.Error() != exitErr.Error() {
				t.Fatalf("build = %v, want the guest's exit %d, said as before", err, test.status)
			}
			if got := classifyFailure(err); got != test.wantKind {
				t.Errorf("classifyFailure = %d, want %d", got, test.wantKind)
			}
			failure := buildFailure(err, outcome, false)
			if failure.Kind != test.wantPage || failure.ExitCode != test.status {
				t.Errorf("buildFailure = %s exit %d, want %s exit %d", failure.Kind, failure.ExitCode, test.wantPage, test.status)
			}
			if test.wantKind == failurePackageMissing && (!slices.Equal(failure.Missing, []string{"ninja-buld"}) || !strings.HasSuffix(failure.Explanation, "does not have: ninja-buld")) {
				t.Errorf("buildFailure = %+v, want the missing ninja-buld and the guest's explanation", failure)
			}
		})
	}
}
