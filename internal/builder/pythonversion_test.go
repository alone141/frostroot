package builder

import (
	"errors"
	"strings"
	"testing"

	"frostroot/internal/recipe"
)

func TestNormalizePythonVersion(t *testing.T) {
	tests := []struct {
		version string
		want    string
	}{
		{"1.0", "1.0"},
		{"2.5.3", "2.5.3"},
		{"2023.06.15", "2023.6.15"},
		{"01.000.7", "1.0.7"},
		{"1.0RC1", "1.0rc1"},
		{"v1.0", "1.0"},
		{"V1.0", "1.0"},
		{" 1.0 ", "1.0"},
		{"0!1.0", "1.0"},
		{"01!1.0", "1!1.0"},
		{"1.0alpha", "1.0a0"},
		{"1.0.beta.2", "1.0b2"},
		{"1.0c1", "1.0rc1"},
		{"1.0-preview-3", "1.0rc3"},
		{"1.0pre4", "1.0rc4"},
		{"1.0-1", "1.0.post1"},
		{"1.0.post", "1.0.post0"},
		{"1.0-rev2", "1.0.post2"},
		{"1.0r", "1.0.post0"},
		{"1.0.POST_05", "1.0.post5"},
		{"1.0.DEV", "1.0.dev0"},
		{"1.0-dev_4", "1.0.dev4"},
		{"1.0a1.post2.dev3", "1.0a1.post2.dev3"},
		{"1.0+UBUNTU-1", "1.0+ubuntu.1"},
		{"1.0+abc_007", "1.0+abc.7"},
		{"not a version", "not a version"},
		{"2.0-Beta-x", "2.0-Beta-x"},
	}
	for _, test := range tests {
		t.Run(test.version, func(t *testing.T) {
			if got := normalizePythonVersion(test.version); got != test.want {
				t.Errorf("normalizePythonVersion(%q) = %q, want %q", test.version, got, test.want)
			}
		})
	}
}

// TestComparePythonWithLockComparesNormalizedVersions: the lock keeps the
// spelling of the wheel's METADATA, pip list prints PEP 440's normal form,
// and the two are one version.
func TestComparePythonWithLockComparesNormalizedVersions(t *testing.T) {
	tests := []struct {
		name        string
		locked      string
		installed   string
		wantDiffers bool
	}{
		{"leading zeros", "2023.06.15", "2023.6.15", false},
		{"a pre-release in capitals", "1.0RC1", "1.0rc1", false},
		{"an implicit post-release", "1.0-1", "1.0.post1", false},
		{"a local version", "1.0+CPU", "1.0+cpu", false},
		{"another pre-release", "1.0RC1", "1.0rc2", true},
		{"another release", "2023.06.15", "2023.6.16", true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			lock := recipe.Lockfile{PyPI: []recipe.LockPyPI{{Name: "tzdata", Version: test.locked}}}
			installed := []PythonInstalled{{Name: "tzdata", Version: test.installed}}
			err := ComparePythonWithLock(lock, installed)
			if !test.wantDiffers {
				if err != nil {
					t.Errorf("ComparePythonWithLock(%s locked, %s installed) = %v, want no difference", test.locked, test.installed, err)
				}
				return
			}
			if !errors.Is(err, ErrImageDiffersFromLock) {
				t.Fatalf("ComparePythonWithLock(%s locked, %s installed) = %v, want %v", test.locked, test.installed, err, ErrImageDiffersFromLock)
			}
			// The difference is said in each side's own spelling.
			if want := "tzdata is " + test.installed + " in the environment and " + test.locked + " in the lock"; !strings.Contains(err.Error(), want) {
				t.Errorf("ComparePythonWithLock = %q, want it to say %q", err, want)
			}
		})
	}
}
