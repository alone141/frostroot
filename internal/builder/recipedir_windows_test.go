//go:build windows

package builder

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// vendor runs on Windows, and two of it in one recipe directory must not
// interleave: the second is refused while the first holds the directory,
// naming it, and holds it once the first has let go. With no hold root
// named, the hold is under %LOCALAPPDATA%\frostroot.
func TestHoldRecipeDirHoldsUnderLocalAppData(t *testing.T) {
	localAppData := t.TempDir()
	getenv := fakeEnvironment(map[string]string{"LOCALAPPDATA": localAppData})
	recipeDir := t.TempDir()
	first, err := HoldRecipeDir(getenv, "", recipeDir, "vendor")
	if err != nil {
		t.Fatal(err)
	}
	holdFiles, err := filepath.Glob(filepath.Join(localAppData, "frostroot", "holds", "*.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if len(holdFiles) != 2 {
		t.Errorf("hold files under LOCALAPPDATA = %q, want a path's and an identity's", holdFiles)
	}
	_, err = HoldRecipeDir(getenv, "", recipeDir, "vendor")
	if !errors.Is(err, ErrRecipeDirBusy) || !strings.Contains(err.Error(), "frostroot vendor, process") {
		t.Errorf("a second HoldRecipeDir while the first is open = %v, want ErrRecipeDirBusy naming the first", err)
	}
	first.Release()
	second, err := HoldRecipeDir(getenv, "", recipeDir, "vendor")
	if err != nil {
		t.Fatalf("HoldRecipeDir after the first closed: %v", err)
	}
	second.Release()
}

func TestHoldRecipeDirRefusesWithoutLocalAppData(t *testing.T) {
	for _, localAppData := range []string{"", `relative\dir`} {
		getenv := fakeEnvironment(map[string]string{"LOCALAPPDATA": localAppData})
		if _, err := HoldRecipeDir(getenv, "", t.TempDir(), "vendor"); !errors.Is(err, ErrBadWorkRoot) || !strings.Contains(err.Error(), "LOCALAPPDATA") {
			t.Errorf("HoldRecipeDir with LOCALAPPDATA=%q = %v, want ErrBadWorkRoot naming LOCALAPPDATA", localAppData, err)
		}
	}
}

// A Windows drive is case-insensitive: two spellings of one directory are
// one directory, and share its identity, while another directory does not.
func TestDirectoryIdentityIgnoresCase(t *testing.T) {
	parent := t.TempDir()
	recipeDir := filepath.Join(parent, "Proj")
	if err := os.Mkdir(recipeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	upper, upperKnown := directoryIdentity(filepath.Join(parent, "PROJ"))
	lower, lowerKnown := directoryIdentity(filepath.Join(parent, "proj"))
	if !upperKnown || !lowerKnown || upper != lower {
		t.Errorf("identities of PROJ and proj = %q (%v), %q (%v), want one known identity", upper, upperKnown, lower, lowerKnown)
	}
	if other, known := directoryIdentity(parent); !known || other == upper {
		t.Errorf("identity of another directory = %q (%v), want a different known one", other, known)
	}
}
