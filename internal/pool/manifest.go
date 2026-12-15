// Package pool keeps the vendored packages a lock names, .deb files in
// vendor/debs/ or a Fedora lock's .rpm files in vendor/rpms/: it derives from
// the lock what should be there, checks what is, downloads what is missing,
// and stages the files an offline build installs from. It reports progress
// through small callbacks rather than the builder's events, because the
// builder imports it.
package pool

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode"

	"frostroot/internal/distro"
	"frostroot/internal/recipe"
	"frostroot/internal/sources"
)

// DebsDirName is where the vendored packages live, relative to the recipe
// directory.
const DebsDirName = "vendor/debs"

// WheelsDirName is where the vendored Python wheels live, relative to the
// recipe directory.
const WheelsDirName = "vendor/wheels"

// Errors a caller can act on. Compare with errors.Is.
var (
	// ErrNoChecksums means the lock predates frostroot 0.4 and records no
	// checksums, so nothing can be vendored or verified from it.
	ErrNoChecksums = errors.New("frostroot.lock records no checksums")
	// ErrBadLock means the lock is not one this version understands.
	ErrBadLock = errors.New("unusable frostroot.lock")
)

// Entry is one vendored file: what the lock says about it and where it
// lives.
type Entry struct {
	Package  string // apt package name, or the PyPI distribution name
	Version  string
	Arch     string
	FileName string // base name in the pool directory, from the lock's filename
	URLPath  string // the lock's filename: the path below BaseURL
	BaseURL  string // the archive's mirror, or the extra source's URL
	Source   string // the lock's source name; "" for the archive
	// SourceRPM is the source package a Fedora package was built from, which
	// names where Fedora's build system keeps it.
	SourceRPM string
	// URL is the whole address of the file, used instead of BaseURL and
	// URLPath when it is set. A wheel has one: PyPI serves files from a
	// content-addressed path, so there is no base URL to join a name to.
	URL string
	// Size is the file's length, or 0 when the lock does not know it. pip's
	// installation report gives no size, so a wheel is checked by its
	// checksum alone.
	Size   int64
	SHA256 string // lowercase hex
}

// DownloadURL returns where the entry is fetched from.
func (e Entry) DownloadURL() string {
	if e.URL != "" {
		return e.URL
	}
	return strings.TrimRight(e.BaseURL, "/") + "/" + e.URLPath
}

// Manifest lists what a complete pool for lock holds, in the lock's order:
// the image's packages, then the disk tools tree's for a disk image, once
// each. It refuses locks of another format version or of a family it cannot
// vendor, locks without checksums, packages from a repository the lock does
// not describe, file names that could escape the pool directory, and URLs
// that carry credentials or are not plain, as checkPlainURL says.
func Manifest(lock recipe.Lockfile) ([]Entry, error) {
	if lock.Version != 1 {
		return nil, fmt.Errorf("%w: format version %d, want 1", ErrBadLock, lock.Version)
	}
	// Only an Ubuntu lock names .deb files, and a lock that names no family
	// is Ubuntu's, as a recipe that names none is.
	family, err := distro.FamilyOf(lock.Distro)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadLock, err)
	}
	if family == distro.Fedora {
		return fedoraManifest(lock)
	}
	// A lock with no mirror is built from the release's archive.
	if lock.Mirror != "" {
		if err := checkPlainURL("mirror", lock.Mirror, "http", "https"); err != nil {
			return nil, err
		}
	}
	for _, repository := range lock.Repositories {
		if err := checkPlainURL("repository "+repository.Name, repository.URL, "http", "https"); err != nil {
			return nil, err
		}
	}
	if !lock.HasChecksums() {
		return nil, ErrNoChecksums
	}
	entries := make([]Entry, 0, len(lock.Packages)+len(lock.DiskTools))
	seen := map[string]recipe.LockPackage{} // by file name
	for _, locked := range lock.Packages {
		entry, err := ubuntuEntry(lock, locked)
		if err != nil {
			return nil, err
		}
		if other, dup := seen[entry.FileName]; dup {
			return nil, fmt.Errorf("%w: packages %s and %s share the file name %s", ErrBadLock, other.Name, locked.Name, entry.FileName)
		}
		seen[entry.FileName] = locked
		entries = append(entries, entry)
	}
	// The disk tools tree's packages are vendored beside the image's. A
	// file both hold, one name with one checksum, is vendored once; one
	// name with two checksums is an edited lock.
	for _, locked := range lock.DiskTools {
		if locked.SHA256 == "" || locked.Size <= 0 || locked.Filename == "" {
			return nil, fmt.Errorf("%w: disk tools package %s records no checksum, size or file name", ErrBadLock, locked.Name)
		}
		entry, err := ubuntuEntry(lock, locked)
		if err != nil {
			return nil, err
		}
		if other, dup := seen[entry.FileName]; dup {
			if strings.ToLower(other.SHA256) != entry.SHA256 {
				return nil, fmt.Errorf("%w: packages %s and %s share the file name %s with different checksums", ErrBadLock, other.Name, locked.Name, entry.FileName)
			}
			continue
		}
		seen[entry.FileName] = locked
		entries = append(entries, entry)
	}
	return entries, nil
}

// ubuntuEntry returns the entry for one package of an Ubuntu lock, from
// the archive or from the source the lock describes.
func ubuntuEntry(lock recipe.Lockfile, locked recipe.LockPackage) (Entry, error) {
	fileName, err := poolFileName(locked.Filename)
	if err != nil {
		return Entry{}, fmt.Errorf("%w: package %s: %w", ErrBadLock, locked.Name, err)
	}
	baseURL := lock.Mirror
	if locked.Source != "" {
		repository, found := lock.Repository(locked.Source)
		if !found {
			return Entry{}, fmt.Errorf("%w: package %s comes from source %q, which the lock does not describe", ErrBadLock, locked.Name, locked.Source)
		}
		baseURL = repository.URL
	}
	return Entry{
		Package:  locked.Name,
		Version:  locked.Version,
		Arch:     locked.Arch,
		FileName: fileName,
		URLPath:  locked.Filename,
		BaseURL:  baseURL,
		Source:   locked.Source,
		Size:     locked.Size,
		SHA256:   strings.ToLower(locked.SHA256),
	}, nil
}

// WheelManifest lists what a complete wheel pool for lock holds, in the
// lock's order: every Python package the image's virtual environment was
// installed from. It refuses locks of another format version, wheels without
// what vendoring needs, file names that could escape the pool directory, and
// anything but an https URL without credentials, since the whole address
// comes from the lock.
func WheelManifest(lock recipe.Lockfile) ([]Entry, error) {
	if lock.Version != 1 {
		return nil, fmt.Errorf("%w: format version %d, want 1", ErrBadLock, lock.Version)
	}
	if len(lock.PyPI) == 0 {
		return nil, nil
	}
	if !lock.HasWheelChecksums() {
		return nil, ErrNoChecksums
	}
	entries := make([]Entry, 0, len(lock.PyPI))
	seenFileNames := map[string]string{}
	for _, wheel := range lock.PyPI {
		fileName, err := wheelPoolFileName(wheel.Filename)
		if err != nil {
			return nil, fmt.Errorf("%w: package %s: %w", ErrBadLock, wheel.Name, err)
		}
		if other, seen := seenFileNames[fileName]; seen {
			return nil, fmt.Errorf("%w: packages %s and %s share the file name %s", ErrBadLock, other, wheel.Name, fileName)
		}
		seenFileNames[fileName] = wheel.Name
		// Credentials first, so that a URL wrong in both ways is not quoted
		// whole by the https refusal.
		if err := refuseCredentials("package "+wheel.Name, wheel.URL); err != nil {
			return nil, err
		}
		if !strings.HasPrefix(wheel.URL, "https://") {
			return nil, fmt.Errorf("%w: package %s has url %q, which is not https", ErrBadLock, wheel.Name, recipe.RedactURL(wheel.URL))
		}
		entries = append(entries, Entry{
			Package:  wheel.Name,
			Version:  wheel.Version,
			FileName: fileName,
			URL:      wheel.URL,
			Size:     wheel.Size,
			SHA256:   strings.ToLower(wheel.SHA256),
		})
	}
	return entries, nil
}

// checkPlainURL refuses rawURL, which what names, unless it is a URL of
// one of schemes with a host and no credentials, query, fragment or space:
// every URL a build records is one. vendor joins a package's path to it,
// which would land inside a query, and a token in one must not be quoted.
func checkPlainURL(what, rawURL string, schemes ...string) error {
	// Credentials first, so that the refusal says why: in
	// "https://user:12?s@host" net/url reads no userinfo, only a query.
	if err := refuseCredentials(what, rawURL); err != nil {
		return err
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || !slices.Contains(schemes, parsed.Scheme) || parsed.Host == "" || strings.ContainsAny(rawURL, "?# \t\r\n\v\f") {
		return fmt.Errorf("%w: %s has url %q, which is not a plain %s URL with no query, fragment or space", ErrBadLock, what, recipe.RedactURL(rawURL), strings.Join(schemes, " or "))
	}
	return nil
}

// refuseCredentials returns ErrBadLock when rawURL, which the lock gives for
// what, carries a userinfo, naming it redacted. A lock frostroot writes
// never has one, since the recipe and --mirror refuse them, but an edited
// lock would have vendor send the secret to the server and print it in its
// subtitle and its errors. A URL url.Parse refuses is redacted by its text,
// so it counts as well. A userinfo that is already the word REDACTED reads
// as none, and holds no secret.
func refuseCredentials(what, rawURL string) error {
	if recipe.RedactURLCredentials(rawURL) == rawURL {
		return nil
	}
	// Quoted without its query or fragment either, which may hold a token.
	return fmt.Errorf("%w: %s has url %q, which carries credentials; a lock never records them", ErrBadLock, what, recipe.RedactURL(rawURL))
}

// FallbackURL returns the Fetch fallback for lock: Launchpad's librarian for
// a package of the Ubuntu archive, Launchpad's PPA files for a package of a
// PPA, Fedora's build system for a Fedora package, which the updates
// repository drops once a newer update replaces it, and nothing for other
// sources.
func FallbackURL(lock recipe.Lockfile) func(Entry) string {
	if family, err := distro.FamilyOf(lock.Distro); err == nil && family == distro.Fedora {
		keyID := fedoraKeyID(lock)
		return func(entry Entry) string {
			if keyID == "" {
				return ""
			}
			return kojiURL(entry, keyID)
		}
	}
	return func(entry Entry) string {
		if entry.Source == "" {
			if family, err := distro.FamilyOf(lock.Distro); err == nil && family == distro.Ubuntu {
				return LaunchpadURL(entry)
			}
			return ""
		}
		if owner, name, isPPA := sources.PPAOf(entry.BaseURL); isPPA {
			return sources.PPAFilesURL(owner, name, entry.FileName)
		}
		return ""
	}
}

// poolFileName returns the base name of an index Filename, refusing anything
// that is not a plain relative path to a .deb file. The lock is written by
// frostroot, but it is also a text file anyone can edit.
func poolFileName(indexFileName string) (string, error) {
	if err := checkFileNameCharacters(indexFileName); err != nil {
		return "", err
	}
	cleaned := path.Clean(indexFileName)
	if indexFileName == "" || strings.HasPrefix(indexFileName, "/") || cleaned != indexFileName || strings.HasPrefix(cleaned, "../") || cleaned == ".." {
		return "", fmt.Errorf("filename %q is not a plain relative path", indexFileName)
	}
	fileName := path.Base(cleaned)
	if !strings.HasSuffix(fileName, ".deb") || fileName == ".deb" || strings.ContainsAny(fileName, "\\\x00") {
		return "", fmt.Errorf("filename %q does not name a .deb file", indexFileName)
	}
	return fileName, nil
}

// wheelPoolFileName returns the base name of a lock's wheel file name,
// refusing anything that is not a plain .whl file name. The lock is written
// by frostroot, but it is also a text file anyone can edit.
func wheelPoolFileName(lockFileName string) (string, error) {
	if err := checkFileNameCharacters(lockFileName); err != nil {
		return "", err
	}
	cleaned := path.Clean(lockFileName)
	if lockFileName == "" || cleaned != lockFileName || strings.ContainsAny(lockFileName, `/\`+"\x00") {
		return "", fmt.Errorf("filename %q is not a plain file name", lockFileName)
	}
	if !strings.HasSuffix(cleaned, ".whl") || cleaned == ".whl" {
		return "", fmt.Errorf("filename %q does not name a .whl file", lockFileName)
	}
	return cleaned, nil
}

// checkFileNameCharacters refuses a lock's file name that holds a control
// character or whitespace anywhere. No package file is named so, and the name
// is written as it is into lines of text: the local Packages index an
// offline build installs from, and a URL.
func checkFileNameCharacters(lockFileName string) error {
	for _, character := range lockFileName {
		if unicode.IsControl(character) || unicode.IsSpace(character) {
			return fmt.Errorf("filename %q holds a control character or whitespace", lockFileName)
		}
	}
	return nil
}

// TotalSize returns the size of every entry added up.
func TotalSize(entries []Entry) int64 {
	var total int64
	for _, entry := range entries {
		total += entry.Size
	}
	return total
}
