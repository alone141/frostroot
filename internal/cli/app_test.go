package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"frostroot/internal/builder"
)

// testdataPath returns the path of a fixture in the repository's testdata
// directory.
func testdataPath(name string) string { return filepath.Join("..", "..", "testdata", name) }

// newRecipeDir returns a new temporary directory holding a copy of a fixture
// as frostroot.toml.
func newRecipeDir(t *testing.T, fixtureName string) string {
	t.Helper()
	fixture, err := os.ReadFile(testdataPath(fixtureName))
	if err != nil {
		t.Fatal(err)
	}
	recipeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(recipeDir, "frostroot.toml"), fixture, 0o644); err != nil {
		t.Fatal(err)
	}
	return recipeDir
}

func TestRunRejectsMissingOrUnknownCommand(t *testing.T) {
	for _, args := range [][]string{{}, {"frobnicate"}, {"--bogus"}} {
		var stderr bytes.Buffer
		app := App{Stdout: io.Discard, Stderr: &stderr, RecipeDir: t.TempDir()}
		if exitCode := app.Run(args); exitCode != exitUserError {
			t.Errorf("Run(%q) = %d, want %d", args, exitCode, exitUserError)
		}
		if !strings.Contains(stderr.String(), "usage") {
			t.Errorf("Run(%q) should print usage to stderr, got %q", args, stderr.String())
		}
	}
}

func TestRunHelp(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}} {
		var stdout bytes.Buffer
		app := App{Stdout: &stdout, Stderr: io.Discard, RecipeDir: t.TempDir()}
		if exitCode := app.Run(args); exitCode != exitSuccess {
			t.Errorf("Run(%q) = %d, want %d", args, exitCode, exitSuccess)
		}
		for _, command := range []string{"init", "edit", "capture", "validate", "build", "vendor", "import", "gui", "version"} {
			if !strings.Contains(stdout.String(), command) {
				t.Errorf("Run(%q): usage should list %s: %q", args, command, stdout.String())
			}
		}
		// import is offered on every Windows, not only one without
		// wsl --import.
		if !strings.Contains(stdout.String(), "as wsl --import does") || strings.Contains(stdout.String(), "on a Windows without") {
			t.Errorf("Run(%q): usage should offer import as wsl --import does, on every Windows: %q", args, stdout.String())
		}
		// What build writes and vendor fills, for every family and target:
		// the usage once named Ubuntu's tarball and vendor/debs alone.
		for _, output := range []string{"<distro>", ".img", "vendor/debs", "vendor/rpms", "vendor/wheels"} {
			if !strings.Contains(stdout.String(), output) {
				t.Errorf("Run(%q): usage should name %s: %q", args, output, stdout.String())
			}
		}
	}
}

func TestNewUsesRealMmdebstrap(t *testing.T) {
	app := New()
	if app.Builder == nil {
		t.Fatal("New().Builder is nil")
	}
	if _, isMmdebstrap := app.Builder.Bootstrapper.(*builder.Mmdebstrap); !isMmdebstrap {
		t.Errorf("New must build with mmdebstrap, got %T", app.Builder.Bootstrapper)
	}
	if app.Prompt == nil || app.WSLPath == nil || app.Getenv == nil || app.RecipeDir == "" || app.GOOS == "" {
		t.Errorf("New left defaults unset: %+v", app)
	}
	if _, isWindowsWSL := app.wsl.(windowsWSL); !isWindowsWSL || app.executable == nil || app.runInstalledCopy == nil {
		t.Errorf("New must import through wslapi.dll from a copy of the running program: %+v", app)
	}
}
