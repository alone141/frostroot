package builder

import (
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"frostroot/internal/deb"
	"frostroot/internal/distro"
	"frostroot/internal/pool"
	"frostroot/internal/recipe"
)

// LockFileName is the lock every build writes or, offline, reads, in the
// recipe directory.
const LockFileName = "frostroot.lock"

// Errors of an offline build that the user can fix before any work is done.
// Compare with errors.Is.
var (
	// ErrNoLock means an offline build found no frostroot.lock.
	ErrNoLock = errors.New("no frostroot.lock")
	// ErrLockMismatch means frostroot.toml has changed since frostroot.lock
	// was written, in a way that changes the packages.
	ErrLockMismatch = errors.New("frostroot.lock does not match frostroot.toml")
	// ErrPoolIncomplete means vendor/debs, vendor/rpms or vendor/wheels
	// lacks files the lock names, or holds corrupt ones.
	ErrPoolIncomplete = errors.New("the vendored files are incomplete")
	// ErrImageDiffersFromLock means an offline build produced another set of
	// packages than the lock records. The build fails; nothing is placed.
	ErrImageDiffersFromLock = errors.New("the rebuilt image differs from frostroot.lock")
)

// packageKey identifies one installed package the way the lock does.
type packageKey struct {
	name, version, arch string
}

func keyOf(locked recipe.LockPackage) packageKey {
	return packageKey{name: locked.Name, version: locked.Version, arch: locked.Arch}
}

func (k packageKey) String() string { return k.name + " " + k.version + " " + k.arch }

// offlinePlan is what an offline build knows before any work directory
// exists: the lock it rebuilds and the pool it rebuilds from.
type offlinePlan struct {
	lockPath string
	// lockInfo is the lock file as it was before it was read, for
	// checkLockUnchanged.
	lockInfo os.FileInfo
	lock     recipe.Lockfile
	// entries is everything the pool must hold, once each: the image's
	// packages and, for a disk image, the disk tools tree's; entriesFor
	// picks either's.
	entries []pool.Entry
	poolDir string
	// wheelEntries and wheelPoolDir are the Python side, empty for a lock
	// with no Python packages.
	wheelEntries []pool.Entry
	wheelPoolDir string
	// sourceKeys and certificates are what was compared with the lock, kept
	// so that the build installs those bytes and not a later read of files
	// that may have changed since. Fedora's plan has neither.
	sourceKeys   map[string]sourceKey
	certificates CertificateSet
}

// packageNames returns every locked package name, sorted, for --include.
func (p *offlinePlan) packageNames() []string {
	return lockedNames(p.lock.Packages)
}

// lockedNames returns the names of packages, sorted, once each.
func lockedNames(packages []recipe.LockPackage) []string {
	names := make([]string, 0, len(packages))
	for _, locked := range packages {
		names = append(names, locked.Name)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// entriesFor returns the pool entries of packages, in their order: the
// image's for a local repository the image installs from, the disk tools
// tree's for its own, so that neither sees the other's versions.
func (p *offlinePlan) entriesFor(packages []recipe.LockPackage) []pool.Entry {
	byFileName := map[string]pool.Entry{}
	for _, entry := range p.entries {
		byFileName[entry.FileName] = entry
	}
	entries := make([]pool.Entry, 0, len(packages))
	for _, locked := range packages {
		entries = append(entries, byFileName[path.Base(locked.Filename)])
	}
	return entries
}

// checkDiskToolsLock checks what a disk image's lock says of the tree an
// offline build makes, which is hostile input: packages it has, each with
// a name apt can be asked for.
func checkDiskToolsLock(lock recipe.Lockfile) error {
	if len(lock.DiskTools) == 0 {
		return fmt.Errorf("%w: it records no disk tools; run frostroot build online, then frostroot vendor", pool.ErrBadLock)
	}
	for _, locked := range lock.DiskTools {
		if err := recipe.CheckPackageName(locked.Name); err != nil {
			return fmt.Errorf("%w: disk tools: %w", pool.ErrBadLock, err)
		}
	}
	return nil
}

// The shapes of what an Ubuntu lock records and an offline build hands on:
// the package names to apt's --include and the image's extended_states,
// each wheel's name, version and digest to the requirements file pip reads,
// line by line, as options too, and the source lines to the image's
// sources.list. None needs more than these characters, and none may hold a
// space, a newline or an option of apt's own.
var (
	lockDebVersionPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+~:-]*$`)
	lockDebArchPattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	lockPythonVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+!_-]*$`)
	lockSHA256Pattern        = regexp.MustCompile(`^[0-9A-Fa-f]{64}$`)
	// lockSourceLinePattern is a line SourceLines or UnverifiedSourceLines
	// renders: the archive's, the archive's of a mirror the recipe names
	// unverified, or an extra source's with its keyring under
	// ImageKeyringDir. The URL may not start with "[", so that an option of
	// any other kind is no URL either. Which lines may carry which option is
	// checkLockSourceLines' to say.
	lockSourceLinePattern = regexp.MustCompile(`^deb (\[(?:signed-by=` + regexp.QuoteMeta(ImageKeyringDir) + `/frostroot-[a-z0-9][a-z0-9-]*\.gpg|trusted=yes)\] )?([^\s\[]\S*) (\S+)((?: \S+)+)$`)
)

// unverifiedLineOption is the option on a line of an unverified mirror, as
// lockSourceLinePattern captures it.
const unverifiedLineOption = distro.UnverifiedOption + " "

// checkUbuntuLockEntries checks what an Ubuntu lock says that an offline
// build passes on without looking again: every package's name, version and
// architecture, every wheel's name, version and digest, and every source
// line, which becomes the image's sources.list as it is. A lock is a text
// file anyone can edit, and Fedora's offline build checks its own the same
// way (checkFedoraLockPackages).
func checkUbuntuLockEntries(lock recipe.Lockfile) error {
	for _, locked := range lock.Packages {
		if err := recipe.CheckPackageName(locked.Name); err != nil {
			return fmt.Errorf("%w: %w", pool.ErrBadLock, err)
		}
		if !lockDebVersionPattern.MatchString(locked.Version) || !lockDebArchPattern.MatchString(locked.Arch) {
			return fmt.Errorf("%w: package %s has version %q and arch %q, which are not a .deb's", pool.ErrBadLock, locked.Name, locked.Version, locked.Arch)
		}
	}
	for _, wheel := range lock.PyPI {
		if err := recipe.CheckPythonPackageName(wheel.Name); err != nil {
			return fmt.Errorf("%w: %w", pool.ErrBadLock, err)
		}
		if !lockPythonVersionPattern.MatchString(wheel.Version) || !lockSHA256Pattern.MatchString(wheel.SHA256) {
			return fmt.Errorf("%w: python package %s has version %q and sha256 %q, which pip would not read as one requirement", pool.ErrBadLock, wheel.Name, wheel.Version, wheel.SHA256)
		}
	}
	if lock.Python != nil && lock.Python.PipVersion != "" && !lockPythonVersionPattern.MatchString(lock.Python.PipVersion) {
		return fmt.Errorf("%w: pip_version %q is not a version", pool.ErrBadLock, lock.Python.PipVersion)
	}
	for _, line := range lock.Sources {
		if err := checkLockSourceLine(line, lock.MirrorUnverified); err != nil {
			return fmt.Errorf("%w: source line %q: %w", pool.ErrBadLock, redactSourceLine(line), err)
		}
	}
	return nil
}

// redactSourceLine is line as a refusal may quote it: RedactURLCredentials
// of every word, and everything after the first "?" or "#" of the line
// replaced, as recipe.RedactURL does for one URL. The line is cut rather
// than each word, because a URL with a space in its query spans two words.
func redactSourceLine(line string) string {
	words := strings.Fields(line)
	for index, word := range words {
		words[index] = recipe.RedactURLCredentials(word)
	}
	redacted := strings.Join(words, " ")
	if cut := strings.IndexAny(redacted, "?#"); cut >= 0 {
		return redacted[:cut+1] + "REDACTED"
	}
	return redacted
}

// checkLockSourceLine reports why line is not a deb line SourceLines or
// UnverifiedSourceLines could have written, or nil: an http or https URL
// with no credentials, a suite and components, and no option but an extra
// source's signed-by keyring or, in a lock that says mirrorUnverified, an
// unverified mirror's [trusted=yes]. A lock that does not say it is refused
// the option in the words it always was.
func checkLockSourceLine(line string, mirrorUnverified bool) error {
	parts := lockSourceLinePattern.FindStringSubmatch(line)
	if parts == nil || (parts[1] == unverifiedLineOption && !mirrorUnverified) {
		return errors.New("not a deb line frostroot writes")
	}
	if err := recipe.CheckSourceURL(parts[2]); err != nil {
		return err
	}
	if err := recipe.CheckSuite(parts[3]); err != nil {
		return err
	}
	for _, component := range strings.Fields(parts[4]) {
		if err := recipe.CheckComponent(component); err != nil {
			return err
		}
	}
	return nil
}

// archivePocketSuffixes are the archive's pockets every build enables, as
// suffixes of the release's suite.
var archivePocketSuffixes = []string{"", "-updates", "-security"}

// checkLockSourceLines refuses an Ubuntu lock whose source lines are not the
// ones a build of that lock writes. They become the image's sources.list as
// they are, and repositoryDifferences compares the recipe with the lock's
// repositories, never with these lines, so an edited lock could otherwise
// ship a pocket no build enables, an archive on another host, an image
// without -security, or a keyring trusted for a URL no repository names.
// A repository named twice is refused too: no recipe can name a source
// twice, and repositoryDifferences compares only the first of a name, so a
// second one could carry the URL of a signed line unseen.
// The lines must already have passed checkLockSourceLine. An archive line
// may have any of the release's components, not all of them: a lock written
// before v0.10 has main and universe only, and still rebuilds.
//
// A lock that says mirror_unverified was built from a mirror the recipe
// named without a key. Its archive lines, and only they, carry
// [trusted=yes], every one of them, at the lock's own mirror; and they are
// the pockets that mirror had, the release's own always among them. A lock
// without the field is held to the three pockets, and to no option on the
// archive's lines, whatever its mirror: a lock of build --mirror is one.
func checkLockSourceLines(lock recipe.Lockfile, release distro.Release) error {
	archiveURL := release.ArchiveURL
	if lock.Mirror != "" {
		archiveURL = lock.Mirror
	}
	archiveURL = strings.TrimRight(archiveURL, "/")
	if lock.MirrorUnverified && strings.TrimRight(lock.Mirror, "/") == "" {
		return fmt.Errorf("%w: it says mirror_unverified and names no mirror", pool.ErrBadLock)
	}
	repositoryByKeyring := map[string]recipe.LockRepository{}
	for _, repository := range lock.Repositories {
		if _, named := repositoryByKeyring[KeyringFileName(repository.Name)]; named {
			return fmt.Errorf("%w: it names repository %s twice", pool.ErrBadLock, repository.Name)
		}
		repositoryByKeyring[KeyringFileName(repository.Name)] = repository
	}
	seenPockets, seenRepositories := map[string]bool{}, map[string]bool{}
	for _, line := range lock.Sources {
		parts := lockSourceLinePattern.FindStringSubmatch(line)
		if parts == nil {
			return fmt.Errorf("%w: source line %q: not a deb line frostroot writes", pool.ErrBadLock, redactSourceLine(line))
		}
		option, lineURL, suite, components := parts[1], strings.TrimRight(parts[2], "/"), parts[3], strings.Fields(parts[4])
		var err error
		if option == "" || option == unverifiedLineOption {
			err = checkArchiveSourceLine(lineURL, suite, components, archiveURL, release, seenPockets)
			if err == nil {
				err = checkArchiveLineOption(option, lock.MirrorUnverified)
			}
		} else {
			keyring := strings.TrimSuffix(strings.TrimPrefix(option, "[signed-by="+ImageKeyringDir+"/"), "] ")
			err = checkRepositorySourceLine(lineURL, suite, components, keyring, repositoryByKeyring, seenRepositories)
		}
		if err != nil {
			return fmt.Errorf("%w: source line %q: %w", pool.ErrBadLock, redactSourceLine(line), err)
		}
	}
	requiredPockets := archivePocketSuffixes
	if lock.MirrorUnverified {
		// The pockets the mirror had; the release's own always.
		requiredPockets = []string{""}
	}
	for _, suffix := range requiredPockets {
		if !seenPockets[release.Suite+suffix] {
			return fmt.Errorf("%w: it records no source line for the archive's %s pocket", pool.ErrBadLock, release.Suite+suffix)
		}
	}
	for _, repository := range lock.Repositories {
		if !seenRepositories[repository.Name] {
			return fmt.Errorf("%w: it records no source line for repository %s", pool.ErrBadLock, repository.Name)
		}
	}
	return nil
}

// checkArchiveSourceLine reports why an unsigned source line is not one of
// the archive's three a build of the lock writes, or nil, and marks its
// pocket seen.
func checkArchiveSourceLine(lineURL, suite string, components []string, archiveURL string, release distro.Release, seenPockets map[string]bool) error {
	if lineURL != archiveURL {
		return fmt.Errorf("the archive is %s in the lock, not %s", recipe.RedactURL(archiveURL), recipe.RedactURL(lineURL))
	}
	if !slices.ContainsFunc(archivePocketSuffixes, func(suffix string) bool { return suite == release.Suite+suffix }) {
		return fmt.Errorf("suite %s is none of the archive's pockets %s, %s-updates and %s-security", suite, release.Suite, release.Suite, release.Suite)
	}
	if seenPockets[suite] {
		return fmt.Errorf("the %s pocket has a line already", suite)
	}
	seenPockets[suite] = true
	// lockSourceLinePattern requires at least one component.
	for index, component := range components {
		if !slices.Contains(release.Components, component) {
			return fmt.Errorf("component %s is none of the release's %s", component, strings.Join(release.Components, ", "))
		}
		if slices.Contains(components[:index], component) {
			return fmt.Errorf("component %s appears twice", component)
		}
	}
	return nil
}

// checkArchiveLineOption reports why an archive line's option, "" or
// unverifiedLineOption, is not the one a build of the lock writes, or nil:
// every archive line of a mirror the lock says is unverified carries
// [trusted=yes], and no other line does.
func checkArchiveLineOption(option string, mirrorUnverified bool) error {
	switch {
	case option == "" && mirrorUnverified:
		return errors.New("the lock says mirror_unverified, and this line of the mirror does not say [trusted=yes]")
	case option != "" && !mirrorUnverified:
		return errors.New("[trusted=yes] is only on the lines of a mirror the lock says is mirror_unverified")
	}
	return nil
}

// checkRepositorySourceLine reports why a line signed by keyring is not the
// line SourceLines writes for the lock repository that keyring belongs to,
// or nil, and marks that repository seen.
func checkRepositorySourceLine(lineURL, suite string, components []string, keyring string, repositoryByKeyring map[string]recipe.LockRepository, seenRepositories map[string]bool) error {
	repository, found := repositoryByKeyring[keyring]
	if !found {
		return fmt.Errorf("its keyring %s belongs to no repository of the lock", keyring)
	}
	if seenRepositories[repository.Name] {
		return fmt.Errorf("repository %s has a line already", repository.Name)
	}
	seenRepositories[repository.Name] = true
	if lineURL != strings.TrimRight(repository.URL, "/") || suite != repository.Suite || !slices.Equal(components, repository.Components) {
		return fmt.Errorf("its URL, suite or components are not those of repository %s", repository.Name)
	}
	return nil
}

// checkLockTarget refuses a lock made for the other target. A disk image's
// lock names a kernel, a bootloader and the disk's layout, which a tarball
// for WSL has none of, and the other way round, so nothing else in it is
// read. A lock that names no target is WSL's, as a recipe that names none is.
func checkLockTarget(lock recipe.Lockfile, imageRecipe recipe.Recipe) error {
	lockTarget := lock.Target
	if lockTarget == "" {
		lockTarget = recipe.TargetWSL
	}
	if lockTarget != imageRecipe.Target() {
		return fmt.Errorf("%w: target %q in the lock, %q in the recipe; run frostroot build online, then frostroot vendor", ErrLockMismatch, lockTarget, imageRecipe.Target())
	}
	return nil
}

// loadOfflineLock reads the lock in recipeDir for an offline build: its
// path, what it says, and the file as it was before it was read, so that
// checkLockUnchanged can tell, once the recipe directory is held, whether
// another run replaced it meanwhile.
func loadOfflineLock(recipeDir string) (string, recipe.Lockfile, os.FileInfo, error) {
	lockPath := filepath.Join(recipeDir, LockFileName)
	lockInfo, err := statOpened(lockPath)
	if err == nil {
		var lock recipe.Lockfile
		if lock, err = recipe.LoadLock(lockPath); err == nil {
			return lockPath, lock, lockInfo, nil
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		return "", recipe.Lockfile{}, nil, fmt.Errorf("%w in %s; run frostroot build online first, then frostroot vendor", ErrNoLock, recipeDir)
	}
	// A lock that does not parse, written by a newer frostroot or edited
	// by hand, is the person's to fix, as vendor says it is.
	return "", recipe.Lockfile{}, nil, fmt.Errorf("%w: %w", pool.ErrBadLock, err)
}

// statOpened describes the file at filePath as it is now, through a handle of
// its own. os.Stat's answer will not do for os.SameFile on Windows, where
// it learns which file it describes only when asked, by opening the path
// again: after another file was renamed over this one it names that file,
// and a lock replaced by one of the same size within one tick of the clock
// passed for the one that was read. A handle's answer holds the file's
// identity from the start.
func statOpened(filePath string) (os.FileInfo, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return info, err
}

// checkLockUnchanged fails when the lock file is no longer the one the plan
// read: another build placed a new one between the reading and the hold on
// the recipe directory, and building from what was read would end with an
// image of the old lock beside the new one.
func (p *offlinePlan) checkLockUnchanged() error {
	current, err := os.Stat(p.lockPath)
	if err == nil && p.lockInfo != nil && os.SameFile(current, p.lockInfo) && current.Size() == p.lockInfo.Size() && current.ModTime().Equal(p.lockInfo.ModTime()) {
		return nil
	}
	return fmt.Errorf("%w: %s changed while this build was starting; run it again", ErrRecipeDirBusy, LockFileName)
}

// planOffline loads the lock in recipeDir and checks that it still describes
// imageRecipe, an Ubuntu recipe: same family, same release, same
// architecture, same requested packages. The user, sudo, locale, timezone
// and systemd settings may differ; they are provisioned at build time and
// need no packages.
func planOffline(recipeDir string, imageRecipe recipe.Recipe, release distro.Release) (*offlinePlan, error) {
	lockPath, lock, lockInfo, err := loadOfflineLock(recipeDir)
	if err != nil {
		return nil, err
	}
	// A lock of another family names packages, files and repositories that
	// only that family's build can install, so nothing else in it is read.
	// A lock that names no family is Ubuntu's, as a recipe that names none
	// is; one that names a family frostroot does not know is no family's.
	if lockFamily, err := distro.FamilyOf(lock.Distro); err != nil || lockFamily != distro.Ubuntu {
		return nil, fmt.Errorf("%w: distro %q in the lock, %q in the recipe; run frostroot build online, then frostroot vendor", ErrLockMismatch, lock.Distro, distro.Ubuntu)
	}
	if err := checkLockTarget(lock, imageRecipe); err != nil {
		return nil, err
	}
	entries, err := pool.Manifest(lock)
	if errors.Is(err, pool.ErrNoChecksums) {
		return nil, fmt.Errorf("%w (written by frostroot %s); run frostroot build online once with this version, then frostroot vendor", err, lock.FrostrootVersion)
	}
	if err != nil {
		return nil, err
	}
	if imageRecipe.Target() == recipe.TargetDisk {
		if err := checkDiskToolsLock(lock); err != nil {
			return nil, err
		}
	}
	// The lock's source lines become the image's sources.list. With none,
	// nothing would be staged in their place, and the line mmdebstrap was
	// given to install from, deb [trusted=yes] copy://<work directory>/pool,
	// would stay in the image: a build host's scratch path, trusted, and
	// different in every rebuild. Every frostroot that wrote a lock wrote the
	// lines, so an empty list is an edited lock.
	if len(lock.Sources) == 0 {
		return nil, fmt.Errorf("%w: it records no sources, so the image's sources.list cannot be written; run frostroot build online, then frostroot vendor", pool.ErrBadLock)
	}
	if err := checkUbuntuLockEntries(lock); err != nil {
		return nil, err
	}
	var differences []string
	if lock.Release != imageRecipe.Image.Release || lock.Suite != release.Suite {
		differences = append(differences, fmt.Sprintf("release %s in the lock, %s in the recipe", lock.Release, imageRecipe.Image.Release))
	}
	if lock.Arch != imageRecipe.Image.Arch {
		differences = append(differences, fmt.Sprintf("arch %s in the lock, %s in the recipe", lock.Arch, imageRecipe.Image.Arch))
	}
	if added, removed := setDifferences(lock.Requested, imageRecipe.Packages.Include); len(added)+len(removed) > 0 {
		if len(added) > 0 {
			differences = append(differences, "packages added to the recipe: "+strings.Join(added, ", "))
		}
		if len(removed) > 0 {
			differences = append(differences, "packages removed from the recipe: "+strings.Join(removed, ", "))
		}
	}
	if added, removed := setDifferences(lockedPythonRequested(lock), normalizedPythonNames(imageRecipe.PythonPackages())); len(added)+len(removed) > 0 {
		if len(added) > 0 {
			differences = append(differences, "python packages added to the recipe: "+strings.Join(added, ", "))
		}
		if len(removed) > 0 {
			differences = append(differences, "python packages removed from the recipe: "+strings.Join(removed, ", "))
		}
	}
	if difference := diskSizeDifference(lock, imageRecipe); difference != "" {
		differences = append(differences, difference)
	}
	differences = append(differences, archiveDifferences(lock, imageRecipe)...)
	differences = append(differences, repositoryDifferences(lock, imageRecipe.Sources, release)...)
	// The key files are read from beside the recipe and installed as the
	// sources' signed-by keyrings, so an offline rebuild would quietly trust
	// whatever they hold now. An online build has no such check to make: it
	// writes the lock, and a changed key_sha256 is then a line in its diff.
	sourceKeys, err := readSourceKeys(recipeDir, imageRecipe.Sources)
	if err != nil {
		return nil, err
	}
	differences = append(differences, sourceKeyDifferences(lock, sourceKeys)...)
	// So are the certificate files, and for the same reason.
	certificates, err := ReadCertificates(recipeDir, imageRecipe.CertificatePaths())
	if err != nil {
		return nil, err
	}
	differences = append(differences, CheckCertificatesAgainstLock(certificates.Locked, lock.Certificates)...)
	// The same name can be a different project on a different index, so a
	// rebuild that resolved elsewhere is not the image the lock describes.
	if wanted, locked := imageRecipe.PythonIndexURL(), lockedPythonIndexURL(lock); wanted != locked {
		differences = append(differences, fmt.Sprintf("python index_url is %s, the lock resolved from %s", describeIndexURL(wanted), describeIndexURL(locked)))
	}
	if len(differences) > 0 {
		return nil, fmt.Errorf("%w: %s; run frostroot build online, then frostroot vendor", ErrLockMismatch, strings.Join(differences, "; "))
	}
	if err := checkLockSourceLines(lock, release); err != nil {
		return nil, err
	}
	wheelEntries, err := pool.WheelManifest(lock)
	if err != nil {
		return nil, err
	}
	return &offlinePlan{
		lockPath:     lockPath,
		lockInfo:     lockInfo,
		lock:         lock,
		entries:      entries,
		poolDir:      filepath.Join(recipeDir, filepath.FromSlash(pool.DebsDirName)),
		wheelEntries: wheelEntries,
		wheelPoolDir: filepath.Join(recipeDir, filepath.FromSlash(pool.WheelsDirName)),
		sourceKeys:   sourceKeys,
		certificates: certificates,
	}, nil
}

// diskSizeDifference says how the recipe's disk.size differs from the size
// the lock's disk was made for, or "" when it does not. An offline build
// makes the lock's layout, whatever the recipe now asks, so a size asked
// for since is a mismatch rather than a size quietly dropped. A lock that
// does not record the size asked for has its disk's whole size, which a
// size asked for was exactly; a recipe that asks for none matches it.
func diskSizeDifference(lock recipe.Lockfile, imageRecipe recipe.Recipe) string {
	if lock.Disk == nil || imageRecipe.Target() != recipe.TargetDisk {
		return ""
	}
	wanted := imageRecipe.DiskSize()
	if lock.Disk.Size != nil {
		if sameDiskSize(wanted, *lock.Disk.Size) {
			return ""
		}
		return fmt.Sprintf("disk.size is %s, the lock's disk was made %s", describeDiskSize(wanted), describeDiskSize(*lock.Disk.Size))
	}
	wantedBytes, err := recipe.DiskSizeBytes(wanted)
	if wanted == "" || err != nil || wantedBytes == lock.Disk.DiskBytes {
		return ""
	}
	return fmt.Sprintf("disk.size is %s, the lock's disk is %dM", wanted, lock.Disk.DiskBytes/diskMiB)
}

// sameDiskSize reports whether two disk.size values ask for one size: "16G"
// is "16384M".
func sameDiskSize(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	aBytes, aErr := recipe.DiskSizeBytes(a)
	bBytes, bErr := recipe.DiskSizeBytes(b)
	return aErr == nil && bErr == nil && aBytes == bBytes
}

// describeDiskSize names a disk.size value in a sentence.
func describeDiskSize(size string) string {
	if size == "" {
		return "sized to fit"
	}
	return size
}

// lockedPythonIndexURL returns the index the lock resolved from, or "" for
// PyPI, whether or not the lock has a [python] table at all.
func lockedPythonIndexURL(lock recipe.Lockfile) string {
	if lock.Python == nil {
		return ""
	}
	return lock.Python.IndexURL
}

// describeIndexURL names an index for a message, PyPI included.
func describeIndexURL(indexURL string) string {
	if indexURL == "" {
		return "PyPI"
	}
	return indexURL
}

// lockedPythonRequested returns the Python packages the lock's recipe asked
// for, compared the way PyPI compares names.
func lockedPythonRequested(lock recipe.Lockfile) []string {
	if lock.Python == nil {
		return nil
	}
	return normalizedPythonNames(lock.Python.Requested)
}

// normalizedPythonNames returns names as PEP 503 compares them.
func normalizedPythonNames(names []string) []string {
	normalized := make([]string, 0, len(names))
	for _, name := range names {
		normalized = append(normalized, recipe.NormalizePythonName(name))
	}
	return normalized
}

// archiveDifferences says how the mirror the recipe's [archive] names
// differs from the one the lock was built from, as repositoryDifferences
// does for a source: another mirror is other packages, and a mirror used
// unverified is other trust than an archive checked with Ubuntu's keyring.
// A recipe without [archive] and a lock that does not say mirror_unverified
// are compared with nothing here, so that a lock of build --mirror rebuilds
// as it always did. The lock's URL is hostile input, and is quoted as a
// refusal may quote one.
func archiveDifferences(lock recipe.Lockfile, imageRecipe recipe.Recipe) []string {
	wanted, locked := strings.TrimRight(imageRecipe.ArchiveURL(), "/"), strings.TrimRight(lock.Mirror, "/")
	switch {
	case wanted == "" && lock.MirrorUnverified:
		return []string{fmt.Sprintf("the recipe names no [archive], the lock was built from the mirror %s, unverified", describeLockMirror(lock.Mirror))}
	case wanted == "":
		return nil
	case locked != wanted:
		return []string{fmt.Sprintf("[archive] url is %s, the lock was built from %s", wanted, describeLockMirror(lock.Mirror))}
	case !lock.MirrorUnverified:
		return []string{fmt.Sprintf("[archive] names %s, to be used unverified, and the lock was built from it checked with Ubuntu's keyring", wanted)}
	}
	return nil
}

// describeLockMirror names the archive a lock was built from, for a message.
func describeLockMirror(mirror string) string {
	if mirror == "" {
		return "Ubuntu's archive"
	}
	return recipe.RedactURL(mirror)
}

// repositoryDifferences says how the recipe's sources differ from the lock's
// repositories: a source added, removed, or with another URL, suite or
// components changes which packages a build installs. The key file is
// sourceKeyDifferences' to compare: it needs the file read, not the recipe.
func repositoryDifferences(lock recipe.Lockfile, sources []recipe.Source, release distro.Release) []string {
	var differences []string
	inRecipe := map[string]bool{}
	for _, source := range sources {
		inRecipe[source.Name] = true
		locked, found := lock.Repository(source.Name)
		switch {
		case !found:
			differences = append(differences, "source added to the recipe: "+source.Name)
		case locked.URL != strings.TrimRight(source.URL, "/") || locked.Suite != source.SuiteFor(release.Suite) || !slices.Equal(locked.Components, source.ComponentsOrDefault()):
			differences = append(differences, "source changed in the recipe: "+source.Name)
		}
	}
	for _, locked := range lock.Repositories {
		if !inRecipe[locked.Name] {
			differences = append(differences, "source removed from the recipe: "+locked.Name)
		}
	}
	return differences
}

// sourceKeyDifferences says which sources' key files are no longer the bytes
// the lock recorded, one message per source, in the lock's order. A key is
// not only trust: the file is installed into the image as that source's
// signed-by keyring, so an offline rebuild with another key beside the
// recipe would quietly ship an image that trusts someone else — the same
// reason CheckCertificatesAgainstLock exists. A source the lock or the
// recipe lacks is repositoryDifferences' to report and is skipped here, so
// nothing is said twice.
func sourceKeyDifferences(lock recipe.Lockfile, keys map[string]sourceKey) []string {
	var differences []string
	for _, locked := range lock.Repositories {
		key, inRecipe := keys[locked.Name]
		switch {
		case !inRecipe:
		case locked.KeySHA256 == "":
			// Every frostroot that wrote [[repositories]] wrote the digest
			// with it, so a lock without one was edited, and cannot vouch
			// for the key.
			differences = append(differences, fmt.Sprintf("the lock records no key_sha256 for source %s", locked.Name))
		case locked.KeySHA256 != key.sha256:
			differences = append(differences, fmt.Sprintf("the key of source %s changed since the lock was written (lock %s, file %s)", locked.Name, shortDigest(locked.KeySHA256), shortDigest(key.sha256)))
		}
	}
	return differences
}

// setDifferences returns what is only in current and what is only in
// previous, each sorted.
func setDifferences(previous, current []string) (added, removed []string) {
	inPrevious, inCurrent := map[string]bool{}, map[string]bool{}
	for _, name := range previous {
		inPrevious[name] = true
	}
	for _, name := range current {
		inCurrent[name] = true
		if !inPrevious[name] {
			added = append(added, name)
		}
	}
	for _, name := range previous {
		if !inCurrent[name] {
			removed = append(removed, name)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return slices.Compact(added), slices.Compact(removed)
}

// compareWithLock fails when the packages installed in the image are not
// exactly the lock's, naming every difference.
func compareWithLock(lock recipe.Lockfile, installed []recipe.LockPackage) error {
	if details := packageSetDifferences(lock.Packages, installed, "the image"); len(details) > 0 {
		return fmt.Errorf("%w: %s", ErrImageDiffersFromLock, strings.Join(details, "; "))
	}
	return nil
}

// packageSetDifferences says how the packages installed in where differ from
// the locked ones, or nothing when they are the same set.
func packageSetDifferences(lockedPackages, installed []recipe.LockPackage, where string) []string {
	locked, inImage := map[packageKey]bool{}, map[packageKey]bool{}
	for _, lockedPackage := range lockedPackages {
		locked[keyOf(lockedPackage)] = true
	}
	var onlyInImage, onlyInLock []string
	for _, installedPackage := range installed {
		key := keyOf(installedPackage)
		inImage[key] = true
		if !locked[key] {
			onlyInImage = append(onlyInImage, key.String())
		}
	}
	for key := range locked {
		if !inImage[key] {
			onlyInLock = append(onlyInLock, key.String())
		}
	}
	sort.Strings(onlyInImage)
	sort.Strings(onlyInLock)
	var details []string
	if len(onlyInLock) > 0 {
		details = append(details, "in the lock but not in "+where+": "+strings.Join(onlyInLock, ", "))
	}
	if len(onlyInImage) > 0 {
		details = append(details, "in "+where+" but not in the lock: "+strings.Join(onlyInImage, ", "))
	}
	return details
}

// packagesIndexPattern matches the file names apt gives Packages indexes in
// /var/lib/apt/lists, uncompressed or gzip-compressed:
// archive.ubuntu.com_ubuntu_dists_noble-updates_main_binary-amd64_Packages.
var packagesIndexPattern = regexp.MustCompile(`_dists_[^_]+_.*_Packages(\.gz)?$`)

// indexedEntry is what an index says about a package, and whose index it
// was.
type indexedEntry struct {
	deb.IndexEntry
	source string
}

// recordChecksums fills SHA256, Size, Filename and Source of every installed
// package from the Packages indexes in listsDir, the copy of the image's
// /var/lib/apt/lists, attributing each index to an origin by its name. Every
// installed package must be listed, every index must belong to a known
// origin, and every index listing a version must agree on its checksum;
// otherwise the build fails, because a lock without a checksum, or with one
// from nowhere, is one vendor cannot act on.
func recordChecksums(listsDir string, installed []recipe.LockPackage, origins []indexOrigin) error {
	indexFiles, err := packagesIndexFiles(listsDir, origins)
	if err != nil {
		return err
	}
	wanted := map[packageKey]int{}
	for index, installedPackage := range installed {
		wanted[keyOf(installedPackage)] = index
	}
	found := map[packageKey]indexedEntry{}
	for _, indexFile := range indexFiles {
		if err := readIndexFile(indexFile.path, func(entry deb.IndexEntry) error {
			key := packageKey{name: entry.Package, version: entry.Version, arch: entry.Architecture}
			if _, isWanted := wanted[key]; !isWanted {
				return nil
			}
			entry.SHA256 = strings.ToLower(entry.SHA256)
			if earlier, seen := found[key]; seen && (earlier.SHA256 != entry.SHA256 || earlier.Size != entry.Size) {
				return fmt.Errorf("the apt indexes disagree about %s: %s (%d bytes) and %s (%d bytes)", key, earlier.SHA256, earlier.Size, entry.SHA256, entry.Size)
			}
			found[key] = indexedEntry{IndexEntry: entry, source: indexFile.origin.source} // later files rank higher
			return nil
		}); err != nil {
			return err
		}
	}
	var unlisted []string
	for index := range installed {
		key := keyOf(installed[index])
		entry, listed := found[key]
		switch {
		case !listed:
			unlisted = append(unlisted, key.String())
		case entry.SHA256 == "" || entry.Size <= 0 || entry.Filename == "":
			unlisted = append(unlisted, key.String()+" (index entry without checksum, size or file name)")
		default:
			installed[index].SHA256 = entry.SHA256
			installed[index].Size = entry.Size
			installed[index].Filename = entry.Filename
			installed[index].Source = entry.source
		}
	}
	if len(unlisted) > 0 {
		sort.Strings(unlisted)
		return fmt.Errorf("the image's apt indexes do not list %d installed package(s), so the lock cannot record their checksums: %s", len(unlisted), strings.Join(unlisted, ", "))
	}
	return nil
}

// indexFile is one Packages index in the lists directory and its origin.
type indexFile struct {
	path   string
	origin indexOrigin
}

// packagesIndexFiles lists the Packages indexes in listsDir, lowest-ranked
// origin first, then by name. An index from no known origin is an error.
func packagesIndexFiles(listsDir string, origins []indexOrigin) ([]indexFile, error) {
	directoryEntries, err := os.ReadDir(listsDir)
	if err != nil {
		return nil, fmt.Errorf("the bootstrap did not copy out the image's apt indexes: %w", err)
	}
	var indexFiles []indexFile
	for _, directoryEntry := range directoryEntries {
		if directoryEntry.IsDir() || !packagesIndexPattern.MatchString(directoryEntry.Name()) {
			continue
		}
		origin, known := originOf(directoryEntry.Name(), origins)
		if !known {
			return nil, fmt.Errorf("the apt index %s belongs to no source of this build", directoryEntry.Name())
		}
		indexFiles = append(indexFiles, indexFile{path: filepath.Join(listsDir, directoryEntry.Name()), origin: origin})
	}
	if len(indexFiles) == 0 {
		return nil, fmt.Errorf("no Packages index in %s", listsDir)
	}
	slices.SortStableFunc(indexFiles, func(left, right indexFile) int {
		if left.origin.rank != right.origin.rank {
			return left.origin.rank - right.origin.rank
		}
		return strings.Compare(left.path, right.path)
	})
	return indexFiles, nil
}

// readIndexFile streams the entries of one index, gunzipping if its name
// says so.
func readIndexFile(indexPath string, visit func(deb.IndexEntry) error) error {
	file, err := os.Open(indexPath)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }() // read-only: closing cannot lose data
	var reader io.Reader = file
	if strings.HasSuffix(indexPath, ".gz") {
		gzipReader, err := gzip.NewReader(file)
		if err != nil {
			return fmt.Errorf("%s: %w", indexPath, err)
		}
		reader = gzipReader
	}
	if err := deb.ReadIndexEntries(reader, visit); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(indexPath), err)
	}
	return nil
}
