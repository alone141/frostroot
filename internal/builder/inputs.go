package builder

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"frostroot/internal/distro"
	"frostroot/internal/pool"
	"frostroot/internal/recipe"
)

// RecipeFileName is the recipe every build reads, in the recipe directory.
const RecipeFileName = "frostroot.toml"

// InputFiles returns the files a build of imageRecipe in recipeDir reads
// from that directory, as names relative to it, slash-separated, cleaned
// and once each: the recipe; the lock, when there is one, which an online
// build reads only to put it back should placing the image fail; each key
// file of the recipe's sources and each certificate file it names; and
// offline, the files of vendor/debs or vendor/rpms and of vendor/wheels the
// lock names. Nothing else in the directory is listed. imageRecipe is
// checked with recipe.Validate first, as for Build, and of the flags only
// --offline changes the list.
//
// Everything is checked as Build checks it before any work, by the same
// functions: the key and certificate files are read, through links only
// as far as the recipe directory, and offline the lock is read as hostile
// input and compared with the recipe, so a file name the lock gives can
// neither leave the pool directory nor be absolute. The error is the one
// Build would return. Whether the pool holds the files is for VerifyPool.
//
// --ca-bundle's file is not among them: it is the host's, outside the
// recipe directory, and whoever passes the flag on names it.
func InputFiles(recipeDir string, imageRecipe recipe.Recipe, offline bool) ([]string, error) {
	family, err := distro.FamilyOf(imageRecipe.Image.Distro)
	if err != nil {
		return nil, err
	}
	if err := checkFamilyTarget(family, imageRecipe); err != nil {
		return nil, err
	}
	var plan *offlinePlan
	switch {
	case offline:
		// planOffline reads the keys and the certificates too.
		if plan, err = planOfflineOf(recipeDir, imageRecipe, family); err != nil {
			return nil, err
		}
	case family == distro.Fedora:
		if _, err := distro.LookupFedora(imageRecipe.Image.Release, imageRecipe.Image.Arch); err != nil {
			return nil, err
		}
	default:
		if _, err := distro.Lookup(imageRecipe.Image.Release, imageRecipe.Image.Arch); err != nil {
			return nil, err
		}
		if _, err := readSourceKeys(recipeDir, imageRecipe.Sources); err != nil {
			return nil, err
		}
		if _, err := ReadCertificates(recipeDir, imageRecipe.CertificatePaths()); err != nil {
			return nil, err
		}
	}

	var names []string
	seen := map[string]bool{}
	add := func(name string) {
		name = path.Clean(name)
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	add(RecipeFileName)
	if plan != nil {
		add(LockFileName)
	} else {
		hasLock, err := lockPresent(recipeDir)
		if err != nil {
			return nil, err
		}
		if hasLock {
			add(LockFileName)
		}
	}
	// A Fedora build reads neither, and a Fedora recipe that passed
	// recipe.Validate names neither.
	if family == distro.Ubuntu {
		for _, source := range imageRecipe.Sources {
			add(source.Key)
		}
		for _, certificatePath := range imageRecipe.CertificatePaths() {
			add(certificatePath)
		}
	}
	if plan != nil {
		poolDirName := pool.DirName(plan.lock)
		for _, entry := range plan.entries {
			add(path.Join(poolDirName, entry.FileName))
		}
		for _, entry := range plan.wheelEntries {
			add(path.Join(pool.WheelsDirName, entry.FileName))
		}
	}
	return names, nil
}

// VerifyPool checks, for an offline build of imageRecipe in recipeDir, that
// the pool holds every file the lock names, with its size and SHA-256, as
// Build checks it before any work, by the same function: a file missing or
// changed is ErrPoolIncomplete, naming it and frostroot vendor. It is for
// a build that runs elsewhere, as on Windows in a guest, which then finds
// such a pool before anything starts rather than once it has. The recipe
// and the lock are checked first, as InputFiles checks them. A canceled ctx
// stops it between two files.
func VerifyPool(ctx context.Context, recipeDir string, imageRecipe recipe.Recipe) error {
	family, err := distro.FamilyOf(imageRecipe.Image.Distro)
	if err != nil {
		return err
	}
	if err := checkFamilyTarget(family, imageRecipe); err != nil {
		return err
	}
	plan, err := planOfflineOf(recipeDir, imageRecipe, family)
	if err != nil {
		return err
	}
	return verifyPool(ctx, plan, discardProgress{})
}

// CheckLockMatches reports whether the lock in recipeDir still describes
// imageRecipe, as build --offline checks it before any work, by the same
// function: nil when it does, an error wrapping ErrLockMismatch, naming
// what changed, when the recipe changed since the lock was written, and
// the error an offline build would refuse with otherwise (ErrNoLock, a lock
// that does not load). It reads the recipe directory and changes nothing,
// and does not look at the pool, which VerifyPool checks.
func CheckLockMatches(recipeDir string, imageRecipe recipe.Recipe) error {
	family, err := distro.FamilyOf(imageRecipe.Image.Distro)
	if err != nil {
		return err
	}
	if err := checkFamilyTarget(family, imageRecipe); err != nil {
		return err
	}
	_, err = planOfflineOf(recipeDir, imageRecipe, family)
	return err
}

// planOfflineOf plans the offline build of imageRecipe, of family, in
// recipeDir.
func planOfflineOf(recipeDir string, imageRecipe recipe.Recipe, family distro.Family) (*offlinePlan, error) {
	if family == distro.Fedora {
		release, err := distro.LookupFedora(imageRecipe.Image.Release, imageRecipe.Image.Arch)
		if err != nil {
			return nil, err
		}
		return planFedoraOffline(recipeDir, imageRecipe, release)
	}
	release, err := distro.Lookup(imageRecipe.Image.Release, imageRecipe.Image.Arch)
	if err != nil {
		return nil, err
	}
	return planOffline(recipeDir, imageRecipe, release)
}

// lockPresent reports whether recipeDir holds a lock, which an online build
// replaces, refusing a directory in its place as Build does.
func lockPresent(recipeDir string) (bool, error) {
	lockPath := filepath.Join(recipeDir, LockFileName)
	if err := checkNoDirectoryInTheWay(lockPath); err != nil {
		return false, err
	}
	if _, err := os.Stat(lockPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("reading %s: %w", LockFileName, err)
	}
	return true, nil
}
