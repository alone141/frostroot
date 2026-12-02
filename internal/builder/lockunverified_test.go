package builder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"frostroot/internal/distro"
	"frostroot/internal/pool"
	"frostroot/internal/recipe"
)

// unverifiedLock returns a lock of 22.04 with the lines and the
// repositories a build of sampleSources from the recipe's mirror at
// mirrorURL, unverified, with pockets, writes.
func unverifiedLock(t *testing.T, mirrorURL string, pockets []string) (recipe.Lockfile, distro.Release) {
	t.Helper()
	release, err := distro.Lookup("22.04", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	return recipe.Lockfile{
		Mirror:           mirrorURL,
		MirrorUnverified: true,
		Sources:          UnverifiedSourceLines(release, mirrorURL, pockets, sampleSources(), ImageKeyringDir),
		Repositories:     lockRepositories(release, sampleSources(), nil),
	}, release
}

// TestCheckLockSourceLinesOfAnUnverifiedMirror: a lock that says
// mirror_unverified may carry [trusted=yes] on its mirror's lines, and
// must on every one of them, with the pockets the mirror had; nothing else
// may carry it, and a lock without the field is held to today's rules.
func TestCheckLockSourceLinesOfAnUnverifiedMirror(t *testing.T) {
	const mirrorURL = "http://mirror.corp.example/ubuntu"
	dockerLine := "deb [signed-by=/etc/apt/keyrings/frostroot-docker.gpg] https://download.docker.com/linux/ubuntu jammy stable"
	release, err := distro.Lookup("22.04", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	testCases := []struct {
		name     string
		lock     func() recipe.Lockfile
		wantText string // "" when the lock must pass
	}{
		{name: "three pockets", lock: func() recipe.Lockfile {
			lock, _ := unverifiedLock(t, mirrorURL, release.Pockets())
			return lock
		}},
		{name: "the release's own pocket only", lock: func() recipe.Lockfile {
			lock, _ := unverifiedLock(t, mirrorURL, []string{"jammy"})
			return lock
		}},
		{name: "no -updates", lock: func() recipe.Lockfile {
			lock, _ := unverifiedLock(t, mirrorURL, []string{"jammy", "jammy-security"})
			return lock
		}},
		{name: "a mirror with a trailing slash", lock: func() recipe.Lockfile {
			lock, _ := unverifiedLock(t, mirrorURL+"/", []string{"jammy"})
			return lock
		}},
		{name: "the release's own pocket missing", lock: func() recipe.Lockfile {
			lock, _ := unverifiedLock(t, mirrorURL, []string{"jammy-updates", "jammy-security"})
			return lock
		}, wantText: "no source line for the archive's jammy pocket"},
		{name: "the field without a mirror", lock: func() recipe.Lockfile {
			lock, _ := unverifiedLock(t, mirrorURL, []string{"jammy"})
			lock.Mirror = ""
			return lock
		}, wantText: "it says mirror_unverified and names no mirror"},
		{name: "a line of the mirror without the option", lock: func() recipe.Lockfile {
			lock, _ := unverifiedLock(t, mirrorURL, release.Pockets())
			lock.Sources[1] = strings.Replace(lock.Sources[1], "[trusted=yes] ", "", 1)
			return lock
		}, wantText: "does not say [trusted=yes]"},
		{name: "the option with no field", lock: func() recipe.Lockfile {
			lock, _ := unverifiedLock(t, mirrorURL, release.Pockets())
			lock.MirrorUnverified = false
			return lock
		}, wantText: "not a deb line frostroot writes"},
		{name: "the option on Ubuntu's archive with no field", lock: func() recipe.Lockfile {
			lock, _ := sourceLinesLock(t, "")
			lock.Sources[0] = "deb [trusted=yes] http://archive.ubuntu.com/ubuntu jammy main"
			return lock
		}, wantText: "not a deb line frostroot writes"},
		{name: "the option on a source's line", lock: func() recipe.Lockfile {
			lock, _ := unverifiedLock(t, mirrorURL, release.Pockets())
			lock.Sources[3] = strings.Replace(dockerLine, "[signed-by=/etc/apt/keyrings/frostroot-docker.gpg]", "[trusted=yes]", 1)
			return lock
		}, wantText: "the archive is " + mirrorURL + " in the lock, not https://download.docker.com/linux/ubuntu"},
		{name: "the option on a line at another host", lock: func() recipe.Lockfile {
			lock, _ := unverifiedLock(t, mirrorURL, []string{"jammy"})
			lock.Sources = append(lock.Sources, "deb [trusted=yes] http://evil.example/ubuntu jammy-updates main")
			return lock
		}, wantText: "the archive is " + mirrorURL + " in the lock, not http://evil.example/ubuntu"},
		{name: "fewer pockets and no mirror", lock: func() recipe.Lockfile {
			lock, _ := sourceLinesLock(t, "")
			lock.Sources = slices.Delete(lock.Sources, 1, 3)
			return lock
		}, wantText: "no source line for the archive's jammy-updates pocket"},
		{name: "fewer pockets, a mirror and neither field, as build --mirror writes", lock: func() recipe.Lockfile {
			lock, _ := sourceLinesLock(t, mirrorURL)
			lock.Sources = slices.Delete(lock.Sources, 2, 3)
			return lock
		}, wantText: "no source line for the archive's jammy-security pocket"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			lock := testCase.lock()
			err := checkUbuntuLockEntries(lock)
			if err == nil {
				err = checkLockSourceLines(lock, release)
			}
			if testCase.wantText == "" {
				if err != nil {
					t.Errorf("checking %q = %v, want nil", lock.Sources, err)
				}
				return
			}
			if !errors.Is(err, pool.ErrBadLock) || !strings.Contains(err.Error(), testCase.wantText) {
				t.Errorf("checking %q = %v, want %v saying %q", lock.Sources, err, pool.ErrBadLock, testCase.wantText)
			}
		})
	}
}

// writeVendoredArchiveLock builds sampleArchiveRecipe online with the
// mirror answering for pockets, vendors what its lock names, and returns
// the lock, as writeVendoredLock does for sampleRecipe.
func writeVendoredArchiveLock(t *testing.T, options Options, pockets []string) recipe.Lockfile {
	t.Helper()
	options.ArchivePockets = pockets
	lock := writeVendoredLockOf(t, sampleArchiveRecipe(), options)
	if !lock.MirrorUnverified {
		t.Fatalf("the lock does not say mirror_unverified: %+v", lock)
	}
	return lock
}

// TestBuildOfflineFromAnUnverifiedMirrorsLock: a lock of the recipe's
// mirror, with the pockets it had, rebuilds offline, and the image keeps
// the lock's lines, [trusted=yes] and all.
func TestBuildOfflineFromAnUnverifiedMirrorsLock(t *testing.T) {
	options, _ := newTestOptions(t)
	lock := writeVendoredArchiveLock(t, options, []string{"jammy"})
	if len(lock.Sources) != 1 || !strings.HasPrefix(lock.Sources[0], "deb [trusted=yes] "+sampleMirrorURL+" jammy ") {
		t.Fatalf("Sources = %q, want the one pocket the mirror had", lock.Sources)
	}
	options.Offline = true
	bootstrapper := &offlineFakeBootstrapper{}
	if _, err := buildRecipeWith(sampleArchiveRecipe(), bootstrapper, options); err != nil {
		t.Fatalf("an offline build of the mirror's lock: %v", err)
	}
	if want := strings.Join(lock.Sources, "\n") + "\n"; bootstrapper.stagedSourcesList != want {
		t.Errorf("the image's sources.list = %q, want the lock's %q", bootstrapper.stagedSourcesList, want)
	}
}

// TestBuildOfflineRefusesAnotherArchiveThanTheLocks: a recipe that names no
// mirror does not rebuild a lock of one, and a recipe that names one does
// not rebuild a lock of the same URL checked with Ubuntu's keyring.
func TestBuildOfflineRefusesAnotherArchiveThanTheLocks(t *testing.T) {
	t.Run("the recipe names no mirror", func(t *testing.T) {
		options, _ := newTestOptions(t)
		writeVendoredArchiveLock(t, options, nil)
		options.Offline = true
		_, err := buildRecipeWith(sampleRecipe(), &offlineFakeBootstrapper{}, options)
		if !errors.Is(err, ErrLockMismatch) || !strings.Contains(err.Error(), "the recipe names no [archive], the lock was built from the mirror "+sampleMirrorURL+", unverified") {
			t.Errorf("Build error = %v, want ErrLockMismatch naming the lock's mirror", err)
		}
	})
	t.Run("the lock was built with --mirror", func(t *testing.T) {
		options, _ := newTestOptions(t)
		options.MirrorURL = sampleMirrorURL
		writeVendoredLock(t, options)
		options.MirrorURL = ""
		options.Offline = true
		_, err := buildRecipeWith(sampleArchiveRecipe(), &offlineFakeBootstrapper{}, options)
		if !errors.Is(err, ErrLockMismatch) || !strings.Contains(err.Error(), "[archive] names "+sampleMirrorURL+", to be used unverified, and the lock was built from it checked with Ubuntu's keyring") {
			t.Errorf("Build error = %v, want ErrLockMismatch saying how the trust differs", err)
		}
	})
}

// TestALockWithoutTheFieldRebuildsAsBefore: a lock written before there
// was an [archive], loaded from its bytes, rebuilds offline.
func TestALockWithoutTheFieldRebuildsAsBefore(t *testing.T) {
	options, _ := newTestOptions(t)
	writeVendoredLock(t, options)
	lockBytes, err := os.ReadFile(filepath.Join(options.RecipeDir, LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(lockBytes), "mirror_unverified") {
		t.Fatalf("a lock of a recipe without [archive] says mirror_unverified:\n%s", lockBytes)
	}
	options.Offline = true
	if _, err := (&Builder{Bootstrapper: &offlineFakeBootstrapper{}}).Build(context.Background(), sampleRecipe(), options); err != nil {
		t.Errorf("an offline build of a lock without the field: %v", err)
	}
}
