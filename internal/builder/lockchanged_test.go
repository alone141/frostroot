package builder

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"frostroot/internal/recipe"
)

// editPlacedLock rewrites the lock a build placed in options' recipe
// directory, as if an earlier build had recorded what edit makes of it.
func editPlacedLock(t *testing.T, options Options, edit func(lock *recipe.Lockfile)) []byte {
	t.Helper()
	lockPath := filepath.Join(options.RecipeDir, LockFileName)
	lock, err := recipe.LoadLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	edit(&lock)
	if err := recipe.SaveLock(lockPath, lock); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

// TestBuildRefusesAPackageServedWithOtherBytes: the archive never publishes
// two files under one name and version, so a rebuild that was served git
// 1:2.34.1-1ubuntu1.11 with another SHA-256 than the lock recorded was
// served something else, and says so instead of writing the new hash over
// the old one. The previous lock and image stay as they were.
func TestBuildRefusesAPackageServedWithOtherBytes(t *testing.T) {
	options, _ := newTestOptions(t)
	if _, err := buildWith(&fakeBootstrapper{}, options); err != nil {
		t.Fatal(err)
	}
	const recorded = "1111111111111111111111111111111111111111111111111111111111111111"
	previousLock := editPlacedLock(t, options, func(lock *recipe.Lockfile) {
		for i := range lock.Packages {
			if lock.Packages[i].Name == "git" {
				lock.Packages[i].SHA256 = recorded
			}
		}
	})
	previousImage, err := os.ReadFile(expectedTarballPath(options))
	if err != nil {
		t.Fatal(err)
	}

	result, err := buildWith(&fakeBootstrapper{}, options)
	if !errors.Is(err, ErrLockedFileChanged) {
		t.Fatalf("Build = %v, want ErrLockedFileChanged", err)
	}
	for _, want := range []string{"git_1%3a2.34.1-1ubuntu1.11_amd64.deb", recorded, sampleGitSHA256, "delete frostroot.lock"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), sampleLibc6SHA256) {
		t.Errorf("the refusal names libc6, whose bytes did not change: %v", err)
	}
	if lock, readErr := os.ReadFile(filepath.Join(options.RecipeDir, LockFileName)); readErr != nil || !bytes.Equal(lock, previousLock) {
		t.Errorf("the previous lock was not left as it was: %v", readErr)
	}
	if image, readErr := os.ReadFile(expectedTarballPath(options)); readErr != nil || !bytes.Equal(image, previousImage) {
		t.Errorf("the previous image was not left as it was: %v", readErr)
	}
	assertNoTemporaryFiles(t, options.RecipeDir)
	if result.WorkDir == "" {
		t.Error("the refused build kept no work directory")
	}
}

// TestBuildAcceptsAnotherVersionOrNoPreviousLock: a lock that changes
// versions is what a rebuild is for, a checksum the previous lock did not
// record is nothing to compare, and a previous lock frostroot cannot read
// is replaced, as it always was.
func TestBuildAcceptsAnotherVersionOrNoPreviousLock(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(lock *recipe.Lockfile)
		raw  string // written as the previous lock instead of an edited one
	}{
		{name: "another version", edit: func(lock *recipe.Lockfile) {
			for i := range lock.Packages {
				if lock.Packages[i].Name == "git" {
					lock.Packages[i].Version = "1:2.34.1-1ubuntu1.10"
					lock.Packages[i].Filename = "pool/main/g/git/git_1%3a2.34.1-1ubuntu1.10_amd64.deb"
					lock.Packages[i].SHA256 = "2222222222222222222222222222222222222222222222222222222222222222"
				}
			}
		}},
		{name: "a lock from before checksums", edit: func(lock *recipe.Lockfile) {
			for i := range lock.Packages {
				lock.Packages[i].SHA256, lock.Packages[i].Size, lock.Packages[i].Filename = "", 0, ""
			}
		}},
		{name: "another source of the same version", edit: func(lock *recipe.Lockfile) {
			for i := range lock.Packages {
				if lock.Packages[i].Name == "git" {
					lock.Packages[i].Source = "git-ppa"
					lock.Packages[i].SHA256 = "3333333333333333333333333333333333333333333333333333333333333333"
				}
			}
		}},
		{name: "an unreadable lock", raw: "not a lock"},
	} {
		t.Run(test.name, func(t *testing.T) {
			options, _ := newTestOptions(t)
			if _, err := buildWith(&fakeBootstrapper{}, options); err != nil {
				t.Fatal(err)
			}
			if test.raw != "" {
				if err := os.WriteFile(filepath.Join(options.RecipeDir, LockFileName), []byte(test.raw), 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				editPlacedLock(t, options, test.edit)
			}
			if _, err := buildWith(&fakeBootstrapper{}, options); err != nil {
				t.Fatalf("Build: %v", err)
			}
			lock, err := recipe.LoadLock(filepath.Join(options.RecipeDir, LockFileName))
			if err != nil {
				t.Fatal(err)
			}
			for _, locked := range lock.Packages {
				if locked.Name == "git" && locked.SHA256 != sampleGitSHA256 {
					t.Errorf("the new lock records git as %s, want %s", locked.SHA256, sampleGitSHA256)
				}
			}
		})
	}
}

// TestBuildRefusesAWheelServedWithOtherBytes: PyPI never takes a file
// name twice, so a wheel of the same name from the same index with
// another SHA-256 is another file, and pip's resolve has nothing but the
// connection to trust. The same file name from another index is another
// project's, and is not compared.
func TestBuildRefusesAWheelServedWithOtherBytes(t *testing.T) {
	report, err := os.ReadFile(filepath.Join("testdata", "pip-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	imageRecipe := sampleRecipe()
	imageRecipe.Python = &recipe.Python{Include: []string{"numpy"}}
	build := func(options Options) error {
		_, err := (&Builder{Bootstrapper: &fakeBootstrapper{pipReport: string(report)}}).Build(context.Background(), imageRecipe, options)
		return err
	}
	const recorded = "4444444444444444444444444444444444444444444444444444444444444444"
	for _, test := range []struct {
		name      string
		indexURL  string
		wantError bool
	}{
		{name: "the same index", wantError: true},
		{name: "another index", indexURL: "https://pypi.example.org/simple"},
	} {
		t.Run(test.name, func(t *testing.T) {
			options, _ := newTestOptions(t)
			if err := build(options); err != nil {
				t.Fatal(err)
			}
			var wheel string
			editPlacedLock(t, options, func(lock *recipe.Lockfile) {
				if len(lock.PyPI) == 0 {
					t.Fatal("the build locked no wheel")
				}
				wheel = lock.PyPI[0].Filename
				lock.PyPI[0].SHA256 = recorded
				lock.Python.IndexURL = test.indexURL
			})
			err := build(options)
			if !test.wantError {
				if err != nil {
					t.Fatalf("Build: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrLockedFileChanged) {
				t.Fatalf("Build = %v, want ErrLockedFileChanged", err)
			}
			if !strings.Contains(err.Error(), wheel) || !strings.Contains(err.Error(), recorded) {
				t.Errorf("the refusal does not name %s and its recorded hash: %v", wheel, err)
			}
		})
	}
}

// TestCheckLockedFilesUnchangedNamesTenAndCountsTheRest: a mirror that
// serves a whole other archive changes every file; the refusal stays
// readable.
func TestCheckLockedFilesUnchangedNamesTenAndCountsTheRest(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), LockFileName)
	var previous, current recipe.Lockfile
	previous.Version, current.Version = 1, 1
	for i := range 12 {
		name := "package" + string(rune('a'+i))
		previous.Packages = append(previous.Packages, recipe.LockPackage{Name: name, Version: "1", Arch: "amd64", SHA256: strings.Repeat("a", 64), Filename: name + ".deb"})
		current.Packages = append(current.Packages, recipe.LockPackage{Name: name, Version: "1", Arch: "amd64", SHA256: strings.Repeat("b", 64), Filename: name + ".deb"})
	}
	if err := recipe.SaveLock(lockPath, previous); err != nil {
		t.Fatal(err)
	}
	err := checkLockedFilesUnchanged(lockPath, current)
	if !errors.Is(err, ErrLockedFileChanged) {
		t.Fatalf("got %v, want ErrLockedFileChanged", err)
	}
	if got := strings.Count(err.Error(), ".deb:"); got != maxChangedFilesSaid {
		t.Errorf("the refusal names %d files, want %d: %v", got, maxChangedFilesSaid, err)
	}
	if !strings.Contains(err.Error(), "and 2 more") {
		t.Errorf("the refusal does not count the rest: %v", err)
	}
	if err := checkLockedFilesUnchanged(filepath.Join(t.TempDir(), LockFileName), current); err != nil {
		t.Errorf("without a previous lock: %v", err)
	}
}
