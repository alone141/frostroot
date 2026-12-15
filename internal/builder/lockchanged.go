package builder

import (
	"errors"
	"fmt"
	"strings"

	"frostroot/internal/recipe"
)

// ErrLockedFileChanged means an online build was served a file the previous
// lock names, at the same name, version and repository, with another
// SHA-256 than the lock recorded. A package file or a wheel never changes
// under its name, so the archive, the index, a proxy between them and this
// machine, or someone on the path served other bytes.
var ErrLockedFileChanged = errors.New("a file frostroot.lock names came with other bytes than the lock recorded")

// maxChangedFilesSaid is how many changed files the refusal names; the
// rest it counts.
const maxChangedFilesSaid = 10

// checkLockedFilesUnchanged compares lock, which an online build has just
// composed, with the previous lock at lockPath, and refuses a file both
// name, as the same package or wheel from the same place, whose SHA-256
// differs. A version that changed is another file and the normal case, and
// says nothing; so does a file only one of them names. Without a previous
// lock, or with one frostroot cannot read, which an online build has
// always replaced, there is nothing to compare.
func checkLockedFilesUnchanged(lockPath string, lock recipe.Lockfile) error {
	previous, err := recipe.LoadLock(lockPath)
	if err != nil {
		return nil
	}
	recorded := lockedFileDigests(previous)
	var changed []string
	for _, file := range lockedFiles(lock) {
		was, found := recorded[file.key]
		if !found || was == file.sha256 {
			continue
		}
		changed = append(changed, fmt.Sprintf("%s: the lock recorded sha256 %s, this build was served %s", file.said, was, file.sha256))
	}
	if len(changed) == 0 {
		return nil
	}
	said := changed
	if len(said) > maxChangedFilesSaid {
		said = append(said[:maxChangedFilesSaid:maxChangedFilesSaid], fmt.Sprintf("and %d more", len(changed)-maxChangedFilesSaid))
	}
	return fmt.Errorf("%w: %s. A file under the same name and version is never published twice, so the archive or index, a proxy, or someone between it and this machine served other bytes. The previous lock and image are as they were; if you trust the new files, delete frostroot.lock and build again",
		ErrLockedFileChanged, strings.Join(said, "; "))
}

// lockedFile is one file a lock names with its digest: key says which
// file it is, from where, and said names it to a person.
type lockedFile struct {
	key, said, sha256 string
}

// lockedFiles returns every file lock names with a digest: the image's
// packages, a Fedora build's tools, a disk's tools and the wheels.
func lockedFiles(lock recipe.Lockfile) []lockedFile {
	var files []lockedFile
	addPackages := func(list string, packages []recipe.LockPackage) {
		for _, locked := range packages {
			if locked.SHA256 == "" {
				continue
			}
			// The archive's files are the same whichever mirror serves
			// them; a source's are its repository's, and another
			// repository under the same name may build the same version
			// anew.
			from := ""
			if locked.Source != "" {
				from = locked.Source
				if repository, found := lock.Repository(locked.Source); found {
					from += " " + repository.URL
				}
			}
			said := locked.Filename
			if said == "" {
				said = locked.Name + " " + locked.Version + " " + locked.Arch
			}
			files = append(files, lockedFile{
				key:    strings.Join([]string{list, from, locked.Name, locked.Version, locked.Arch}, "\x00"),
				said:   said,
				sha256: strings.ToLower(locked.SHA256),
			})
		}
	}
	addPackages("packages", lock.Packages)
	addPackages("tools", lock.Tools)
	addPackages("disk_tools", lock.DiskTools)
	// A wheel's file name is its identity on one index: the same name on
	// another index can be another project.
	index := ""
	if lock.Python != nil {
		index = lock.Python.IndexURL
	}
	for _, wheel := range lock.PyPI {
		if wheel.SHA256 == "" || wheel.Filename == "" {
			continue
		}
		files = append(files, lockedFile{
			key:    strings.Join([]string{"pypi", index, wheel.Filename}, "\x00"),
			said:   wheel.Filename,
			sha256: strings.ToLower(wheel.SHA256),
		})
	}
	return files
}

// lockedFileDigests returns lockedFiles(lock)'s digests by key.
func lockedFileDigests(lock recipe.Lockfile) map[string]string {
	digests := map[string]string{}
	for _, file := range lockedFiles(lock) {
		digests[file.key] = file.sha256
	}
	return digests
}
