package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"frostroot/internal/builder"
	"frostroot/internal/form"
	"frostroot/internal/gui"
	"frostroot/internal/recipe"
	"frostroot/internal/remote"
	"frostroot/internal/sources"
)

// errFolderHasImage is a folder chosen for a new image that holds a recipe
// already: init would not write over it without --force, which the GUI
// never passes, so it is opened instead.
var errFolderHasImage = errors.New("the folder holds an image already")

// frostrootFolderNames are what frostroot itself writes in a recipe
// directory beside the recipe: the lock, the built image, the vendored
// files, the certificates and the sources' keys. A folder that holds
// nothing else can take a new image.
var frostrootFolderNames = []string{
	builder.LockFileName,
	"dist",
	"vendor",
	recipe.CertificatesDirName,
	sources.KeysDirName,
}

// checkNewImageFolder reports why folder cannot take a new image, or nil:
// it must be an absolute path, below the top of a drive, and either new, in
// a folder that exists, or a folder that holds nothing but what frostroot
// writes beside a recipe, and no recipe. A Windows drive under /mnt is
// accepted, as build accepts a recipe directory there; only its work root
// may not be under /mnt.
func checkNewImageFolder(folder string) error {
	if !filepath.IsAbs(folder) {
		return fmt.Errorf("%s is not an absolute path", folder)
	}
	parentDir := filepath.Dir(folder)
	if parentDir == folder {
		return fmt.Errorf("%s is the top of a drive; choose or make a folder in it", folder)
	}
	info, err := os.Lstat(folder)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if parentInfo, err := os.Stat(parentDir); err != nil || !parentInfo.IsDir() {
			return fmt.Errorf("%s, the folder it goes in, does not exist", parentDir)
		}
		return nil
	case err != nil:
		return err
	case !info.IsDir():
		return fmt.Errorf("%s exists and is not a folder", folder)
	}
	recipePath := filepath.Join(folder, recipeFileName)
	if _, err := os.Lstat(recipePath); err == nil {
		return fmt.Errorf("%w: %s already exists; open the folder to change that image", errFolderHasImage, recipePath)
	}
	entries, err := os.ReadDir(folder)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !slices.Contains(frostrootFolderNames, entry.Name()) {
			return fmt.Errorf("%s holds %s, which frostroot does not write; choose a new or empty folder", folder, entry.Name())
		}
	}
	return nil
}

// CheckFolder implements gui.Commands.
func (c *guiCommands) CheckFolder(folder string) gui.FolderCheck {
	check := gui.FolderCheck{Folder: folder}
	if err := checkNewImageFolder(folder); err != nil {
		check.Problem, check.HasImage = err.Error(), errors.Is(err, errFolderHasImage)
		return check
	}
	check.Usable = true
	return check
}

// WriteNewImage implements gui.Commands: what init writes, in the folder
// the person chose, which the GUI then lists as a folder it opened. A
// folder it made for the image is removed again when nothing was written.
func (c *guiCommands) WriteNewImage(ctx context.Context, folder string, answers form.Values) (gui.Written, error) {
	if folder == "" {
		return c.WriteAnswers(ctx, "", answers)
	}
	if c.dataDir == "" {
		return gui.Written{}, errors.New("there is nowhere to remember the folder: neither LOCALAPPDATA, XDG_DATA_HOME nor HOME is an absolute path")
	}
	if err := checkNewImageFolder(folder); err != nil {
		return gui.Written{Problems: []string{err.Error()}}, nil
	}
	createdDir := ""
	if err := os.Mkdir(folder, 0o755); err == nil {
		createdDir = folder
	} else if !errors.Is(err, os.ErrExist) {
		return gui.Written{}, err
	}
	written, err := c.writeAnswersIn(ctx, folder, true, createdDir, answers)
	if err != nil || !written.Wrote {
		return written, err
	}
	image, err := c.OpenFolder(folder)
	if err != nil {
		written.Problems = append(written.Problems, err.Error())
		return written, nil
	}
	written.Image = &image
	return written, nil
}

// maxNameSuggestions is how many names like a taken one CheckImportName
// asks Windows about before it offers none.
const maxNameSuggestions = 9

// CheckImportName implements gui.Commands with import's own checks of its
// NAME: the image-name rule, and whether Windows has a distribution of that
// name. For a name taken it offers the first of NAME-2 to NAME-10 that is
// free.
func (c *guiCommands) CheckImportName(name string) gui.NameCheck {
	check := gui.NameCheck{Name: name}
	app := c.appFor("", &lineWriter{})
	if app.GOOS != "windows" {
		check.Problem = errImportNeedsWindows().Error()
		return check
	}
	check.Offered = true
	if err := checkImportName(name); err != nil {
		check.Problem = err.Error()
		return check
	}
	err := app.checkNameUnregistered(name)
	if err == nil {
		check.Free = true
		return check
	}
	check.Problem = err.Error()
	var taken *nameRegisteredError
	if !errors.As(err, &taken) {
		return check
	}
	for index := 2; index <= maxNameSuggestions+1; index++ {
		candidate := name + "-" + strconv.Itoa(index)
		if checkImportName(candidate) == nil && app.checkNameUnregistered(candidate) == nil {
			check.Suggestion = candidate
			break
		}
	}
	return check
}

// pinnedGuestSizes returns the guest image's sizes as this frostroot pins
// them: to download, and on disk. Nothing is measured.
func (a *App) pinnedGuestSizes() (download, disk int64) {
	guestImage := remote.Guest
	if a.guestImage != nil {
		guestImage = *a.guestImage
	}
	return guestImage.CompressedSize, guestImage.Size
}

// changedSinceLock reports whether the recipe changed since the lock in dir
// was written, by the check build --offline refuses such a recipe with, and
// what it says. A lock that cannot be checked at all is not a change: build
// --offline says what is wrong with it.
func changedSinceLock(dir string, imageRecipe recipe.Recipe) (bool, string) {
	err := builder.CheckLockMatches(dir, imageRecipe)
	if !errors.Is(err, builder.ErrLockMismatch) {
		return false, ""
	}
	return true, err.Error()
}
