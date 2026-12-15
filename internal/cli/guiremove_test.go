package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"frostroot/internal/form"
)

// TestGuiRemovesAnImageItMadeToTheRecycleBin: an image the GUI made is
// handed to the Recycle Bin whole and leaves the list; an opened folder is
// never handed to it.
func TestGuiRemovesAnImageItMadeToTheRecycleBin(t *testing.T) {
	_, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	var recycled []string
	commands.recycle = func(dir string) error {
		recycled = append(recycled, dir)
		return os.RemoveAll(dir) // the bin, as far as the list can tell
	}
	written, err := commands.WriteAnswers(t.Context(), "", form.Values{form.KeyImageName: "lab2"})
	if err != nil || !written.Wrote || written.Image == nil {
		t.Fatalf("WriteAnswers = %+v, %v", written, err)
	}
	made := written.Image.Dir
	opened := newRecipeDir(t, "valid.toml")
	if _, err := commands.OpenFolder(opened); err != nil {
		t.Fatal(err)
	}
	images := commands.Images()
	if len(images) != 2 || images[0].Dir != made || images[0].Opened || images[1].Dir != opened || !images[1].Opened {
		t.Fatalf("Images = %+v, want the made image, then the opened one marked so", images)
	}
	removed, err := commands.RemoveImage(made)
	if err != nil || !removed.Recycled {
		t.Fatalf("RemoveImage(made) = %+v, %v", removed, err)
	}
	if !slices.Equal(recycled, []string{made}) {
		t.Errorf("recycled %q, want only %s", recycled, made)
	}
	if images := commands.Images(); len(images) != 1 || images[0].Dir != opened {
		t.Errorf("Images = %+v, want the opened folder alone", images)
	}
}

// TestGuiRemovesAnOpenedFolderFromTheListOnly: its files stay, the list
// forgets it, and opening it again brings it back.
func TestGuiRemovesAnOpenedFolderFromTheListOnly(t *testing.T) {
	_, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	commands.recycle = func(dir string) error {
		t.Errorf("%s went to the Recycle Bin", dir)
		return nil
	}
	opened := newRecipeDir(t, "valid.toml")
	if _, err := commands.OpenFolder(opened); err != nil {
		t.Fatal(err)
	}
	removed, err := commands.RemoveImage(opened)
	if err != nil || removed.Recycled {
		t.Fatalf("RemoveImage(opened) = %+v, %v", removed, err)
	}
	if images := commands.Images(); len(images) != 0 {
		t.Errorf("Images = %+v, want none", images)
	}
	if _, err := os.Stat(filepath.Join(opened, recipeFileName)); err != nil {
		t.Errorf("the opened folder's recipe is gone: %v", err)
	}
	if _, err := commands.OpenFolder(opened); err != nil {
		t.Fatal(err)
	}
	if images := commands.Images(); len(images) != 1 {
		t.Errorf("Images after opening it again = %+v", images)
	}
}

// TestGuiOpensAndRemovesFoldersAtOnce: folders opened at once all reach
// the list, and a folder removed while others are opened stays off it, as
// the server's handlers and the window's goroutines may do.
func TestGuiOpensAndRemovesFoldersAtOnce(t *testing.T) {
	_, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	removed := newRecipeDir(t, "valid.toml")
	if _, err := commands.OpenFolder(removed); err != nil {
		t.Fatal(err)
	}
	var want []string
	for range 16 {
		want = append(want, newRecipeDir(t, "valid.toml"))
	}
	var wait sync.WaitGroup
	errs := make(chan error, len(want)+1)
	wait.Go(func() {
		if _, err := commands.RemoveImage(removed); err != nil {
			errs <- err
		}
	})
	for _, dir := range want {
		wait.Go(func() {
			if _, err := commands.OpenFolder(dir); err != nil {
				errs <- err
			}
		})
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	var got []string
	for _, image := range commands.Images() {
		got = append(got, image.Dir)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("Images lists %q, want the %d folders opened at once and not %s", got, len(want), removed)
	}
}

// TestGuiRemoveRefusesWhatIsNoImageOfItsList: a folder neither made nor
// opened, a made folder without its recipe and a path that climbs out of
// the images folder are refused, and nothing goes to the Recycle Bin; a
// Recycle Bin that fails says so.
func TestGuiRemoveRefusesWhatIsNoImageOfItsList(t *testing.T) {
	_, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	recycleErr := errors.New("access denied")
	var recycled []string
	commands.recycle = func(dir string) error {
		recycled = append(recycled, dir)
		return recycleErr
	}
	written, err := commands.WriteAnswers(t.Context(), "", form.Values{form.KeyImageName: "lab2"})
	if err != nil || !written.Wrote || written.Image == nil {
		t.Fatalf("WriteAnswers = %+v, %v", written, err)
	}
	made := written.Image.Dir
	imagesDir := filepath.Dir(made)
	empty := filepath.Join(imagesDir, "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{t.TempDir(), empty, filepath.Join(imagesDir, "lab2", "..", "lab2") + string(filepath.Separator), imagesDir} {
		if _, err := commands.RemoveImage(dir); err == nil {
			t.Errorf("RemoveImage(%s) took it", dir)
		}
	}
	if len(recycled) != 0 {
		t.Errorf("recycled %q", recycled)
	}
	if _, err := commands.RemoveImage(made); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Errorf("RemoveImage with a failing Recycle Bin = %v", err)
	}
	if images := commands.Images(); len(images) != 1 || images[0].Dir != made {
		t.Errorf("Images = %+v, want the image still there", images)
	}
}
