package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"frostroot/internal/builder"
	"frostroot/internal/form"
	"frostroot/internal/gui"
	"frostroot/internal/pool"
	"frostroot/internal/recipe"
	"frostroot/internal/remote"
	"frostroot/internal/wslapi"
)

// lockedPoolBytes returns the sizes the lock at lockPath records for the
// files it names, summed.
func lockedPoolBytes(t *testing.T, lockPath string) int64 {
	t.Helper()
	lock, err := recipe.LoadLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := pool.Manifest(lock)
	if err != nil {
		t.Fatal(err)
	}
	wheels, err := pool.WheelManifest(lock)
	if err != nil {
		t.Fatal(err)
	}
	total := int64(0)
	for _, entry := range append(entries, wheels...) {
		total += entry.Size
	}
	return total
}

// TestCheckNewImageFolder: a folder takes a new image when it is new in a
// folder that exists, empty, or holds only what frostroot writes beside a
// recipe; a recipe makes it an image to open, and anything else is refused,
// naming it.
func TestCheckNewImageFolder(t *testing.T) {
	parent := t.TempDir()
	makeFolder := func(name string, entries ...string) string {
		folder := filepath.Join(parent, name)
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if strings.HasSuffix(entry, "/") {
				if err := os.Mkdir(filepath.Join(folder, entry), 0o755); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.WriteFile(filepath.Join(folder, entry), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return folder
	}
	file := filepath.Join(parent, "a-file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, folder string
		wantUsable   bool
		wantImage    bool
		wantWords    string
	}{
		{"new", filepath.Join(parent, "new"), true, false, ""},
		{"empty", makeFolder("empty"), true, false, ""},
		{"frostroot's own", makeFolder("own", "frostroot.lock", "dist/", "vendor/", "certs/", "keys/"), true, false, ""},
		{"an image", makeFolder("image", recipeFileName), false, true, "already exists"},
		{"something else", makeFolder("other", "notes.txt"), false, false, "notes.txt"},
		{"in a folder that is not there", filepath.Join(parent, "missing", "lab"), false, false, "does not exist"},
		{"a file", file, false, false, "not a folder"},
		{"relative", "lab", false, false, "not an absolute path"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
			check := commands.CheckFolder(test.folder)
			if check.Usable != test.wantUsable || check.HasImage != test.wantImage || !strings.Contains(check.Problem, test.wantWords) || (test.wantUsable != (check.Problem == "")) {
				t.Errorf("CheckFolder(%s) = %+v, want usable %v, image %v, words %q", test.folder, check, test.wantUsable, test.wantImage, test.wantWords)
			}
		})
	}
}

// TestGuiWritesANewImageInTheFolderChosen: a new image goes in the folder
// chosen, as init writes it, and is listed as an opened folder; a folder
// that already holds an image is never written over, and a folder made for
// an image that was refused is removed.
func TestGuiWritesANewImageInTheFolderChosen(t *testing.T) {
	_, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	folder := filepath.Join(t.TempDir(), "course")
	written, err := commands.WriteNewImage(t.Context(), folder, form.Values{form.KeyImageName: "lab"})
	if err != nil || !written.Wrote || written.Image == nil || written.Image.Dir != folder {
		t.Fatalf("WriteNewImage = %+v, %v; want it written in %s", written, err, folder)
	}
	if imageRecipe, err := recipe.Load(filepath.Join(folder, recipeFileName)); err != nil || imageRecipe.Image.Name != "lab" {
		t.Errorf("the recipe = %+v, %v; want lab's", imageRecipe, err)
	}
	if images := commands.Images(); len(images) != 1 || images[0].Dir != folder {
		t.Errorf("Images = %+v, want the folder chosen", images)
	}
	before, err := os.ReadFile(filepath.Join(folder, recipeFileName))
	if err != nil {
		t.Fatal(err)
	}
	again, err := commands.WriteNewImage(t.Context(), folder, form.Values{form.KeyImageName: "other"})
	if err != nil || again.Wrote || len(again.Problems) == 0 || !strings.Contains(again.Problems[0], "already exists") {
		t.Errorf("a second image in %s = %+v, %v; want it refused", folder, again, err)
	}
	if after, _ := os.ReadFile(filepath.Join(folder, recipeFileName)); !bytes.Equal(before, after) {
		t.Error("the first image's recipe changed")
	}
	refusedFolder := filepath.Join(t.TempDir(), "refused")
	refused, err := commands.WriteNewImage(t.Context(), refusedFolder, form.Values{form.KeyImageName: "lab", form.KeyUserName: "Not A User"})
	if err != nil || refused.Wrote || len(refused.Problems) == 0 {
		t.Errorf("a bad user name = %+v, %v; want it refused", refused, err)
	}
	if _, err := os.Stat(refusedFolder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused image left the folder made for it: %v", err)
	}
}

// fakeRegistry is wslAPI with a set of registered names; nothing else of it
// is asked.
type fakeRegistry struct {
	wslAPI
	registered map[string]bool
	failure    error
}

func (f fakeRegistry) IsRegistered(name string) (bool, error) {
	return f.registered[name], f.failure
}

// TestGuiChecksAnImportName: on Windows a name is checked as import checks
// its NAME, and a taken one comes with a free name like it; elsewhere
// import is not offered.
func TestGuiChecksAnImportName(t *testing.T) {
	app, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	if check := commands.CheckImportName("lab"); check.Offered || check.Free || !strings.Contains(check.Problem, windowsBinaryName) {
		t.Errorf("CheckImportName on Linux = %+v, want import's refusal", check)
	}
	app.GOOS = "windows"
	app.wsl = fakeRegistry{registered: map[string]bool{"lab": true, "lab-2": true}}
	for _, test := range []struct {
		name           string
		wantFree       bool
		wantWords      string
		wantSuggestion string
	}{
		{"course", true, "", ""},
		{"lab", false, "a distribution named lab is already registered", "lab-3"},
		{"Bad Name", false, "NAME:", ""},
	} {
		check := commands.CheckImportName(test.name)
		if !check.Offered || check.Free != test.wantFree || !strings.Contains(check.Problem, test.wantWords) || check.Suggestion != test.wantSuggestion {
			t.Errorf("CheckImportName(%q) = %+v, want free %v, words %q, suggestion %q", test.name, check, test.wantFree, test.wantWords, test.wantSuggestion)
		}
	}
	app.wsl = fakeRegistry{failure: wslapi.ErrNoWSL}
	if check := commands.CheckImportName("course"); check.Free || check.Suggestion != "" || check.Problem == "" {
		t.Errorf("CheckImportName without WSL = %+v, want it not free, saying why", check)
	}
}

// TestGuiImportTakesOnlyAWholeInstallFolder: the install folder a page
// names is refused unless it is a whole path, before import starts.
func TestGuiImportTakesOnlyAWholeInstallFolder(t *testing.T) {
	app, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	app.GOOS = "windows"
	outcome := commands.Import(t.Context(), gui.ImportRequest{Dir: newRecipeDir(t, "valid.toml"), InstallDir: "wsl/lab"}, (&eventLog{}).report)
	if failure := outcome.Failure; failure == nil || failure.ExitCode != exitUserError || !strings.Contains(failure.Message, "not an absolute path") {
		t.Errorf("Import into a relative folder = %+v, want it refused, exit 1", failure)
	}
}

// TestGuiSaysWhatItKnowsOfSizes: the guest image's sizes are the pin's, on
// a host that builds in the guest, and none elsewhere.
func TestGuiSaysWhatItKnowsOfSizes(t *testing.T) {
	app, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	if ready := commands.Readiness(t.Context()); ready.GuestDownloadBytes != 0 || ready.GuestDiskBytes != 0 {
		t.Errorf("Readiness on Linux = %+v, want no guest sizes", ready)
	}
	app.guestImage = &remote.GuestImage{CompressedSize: 1200, Size: 3000}
	download, disk := app.pinnedGuestSizes()
	if download != 1200 || disk != 3000 {
		t.Errorf("pinnedGuestSizes = %d, %d; want the pin's 1200, 3000", download, disk)
	}
}

// TestGuiSaysWhenTheRecipeChangedSinceTheLock: an image whose recipe no
// longer matches its lock says so, in build --offline's words, and one
// that matches does not.
func TestGuiSaysWhenTheRecipeChangedSinceTheLock(t *testing.T) {
	_, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	recipeDir := newRecipeDir(t, "valid.toml")
	if outcome := commands.Build(t.Context(), gui.BuildRequest{Dir: recipeDir}, (&eventLog{}).report); outcome.Failure != nil {
		t.Fatalf("Build = %+v", outcome.Failure)
	}
	vendorFakePool(t, recipeDir)
	if image := commands.describeImage(recipeDir); !image.Locked || !image.Vendored || image.Changed || image.ChangedBecause != "" {
		t.Errorf("an image as built and vendored = %+v, want it unchanged", image)
	}
	if written, err := commands.WriteAnswers(t.Context(), recipeDir, form.Values{form.KeyOtherPackages: "htop"}); err != nil || !written.Wrote {
		t.Fatalf("WriteAnswers = %+v, %v", written, err)
	}
	image := commands.describeImage(recipeDir)
	if !image.Changed || !strings.Contains(image.ChangedBecause, "htop") || !strings.Contains(image.ChangedBecause, builder.ErrLockMismatch.Error()) {
		t.Errorf("an image that gained htop = %+v, want it changed, saying so", image)
	}
	if written, err := commands.WriteAnswers(t.Context(), recipeDir, form.Values{form.KeyUserName: "pat"}); err != nil || !written.Wrote {
		t.Fatalf("WriteAnswers = %+v, %v", written, err)
	}
	if image := commands.describeImage(recipeDir); !image.Changed {
		t.Errorf("an image whose user changed too = %+v, want it still changed by htop", image)
	}
}
