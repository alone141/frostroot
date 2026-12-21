package capture

import (
	"crypto/md5" // dpkg records conffile checksums as MD5; this only compares against them
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"frostroot/internal/builder"
	"frostroot/internal/recipe"
)

// Package bookkeeping files, relative to the root.
const (
	dpkgStatusPath     = "var/lib/dpkg/status"
	dpkgInfoDir        = "var/lib/dpkg/info"
	extendedStatesPath = "var/lib/apt/extended_states"
	aptListsDir        = "var/lib/apt/lists"
	aptSourcesPath     = "etc/apt/sources.list"
	aptSourcesDir      = "etc/apt/sources.list.d"
)

// Priorities that --variant=important installs without being asked.
var basePriorities = []string{"required", "important"}

// metapackages are the sets an Ubuntu installation is made of. A recipe does
// not name one: it would hide what the image holds, and bring in whatever
// the set has become by the day of the build. What an installed one brought
// in is listed by name instead (membersOfMetapackages): apt marks those
// packages automatic, so nothing else would list them, and rsync, wget and
// man-db, which ubuntu-standard and ubuntu-wsl depend on, once went missing
// from every recipe captured from a stock Ubuntu.
var metapackages = []string{"ubuntu-minimal", "ubuntu-standard", "ubuntu-wsl", "ubuntu-server", "ubuntu-desktop", "ubuntu-desktop-minimal"}

// conffile is one configuration file a package owns, with the checksum of
// the version the package shipped.
type conffile struct {
	path string
	md5  string
}

// installedPackage is what capture needs from a dpkg status stanza.
type installedPackage struct {
	name      string
	priority  string
	arch      string
	conffiles []conffile
	// brings names what a metapackage depends on and recommends, every
	// alternative of each; it is read for no other package.
	brings []string
}

// installedPackages reads the dpkg status and returns the packages whose
// status word is "installed", sorted by name. found is false when there is
// no status to read; a status that cannot be read to its end is an error.
func (root systemRoot) installedPackages() (packages []installedPackage, found bool, err error) {
	file, err := root.openInRoot(dpkgStatusPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, fmt.Errorf("reading /%s: %w", dpkgStatusPath, err)
	}
	defer func() { _ = file.Close() }() // read-only
	entries, err := readStanzas(file)
	if err != nil {
		return nil, true, fmt.Errorf("reading /%s: %w", dpkgStatusPath, err)
	}
	for _, entry := range entries {
		statusWords := strings.Fields(entry["Status"])
		if len(statusWords) != 3 || statusWords[2] != "installed" {
			continue
		}
		installed := installedPackage{name: entry["Package"], priority: entry["Priority"], arch: entry["Architecture"]}
		for _, line := range continuationLines(entry["Conffiles"]) {
			fields := strings.Fields(line)
			if len(fields) >= 2 && fields[1] != "obsolete" {
				installed.conffiles = append(installed.conffiles, conffile{path: fields[0], md5: fields[1]})
			}
		}
		if slices.Contains(metapackages, installed.name) {
			installed.brings = dependencyNames(entry["Pre-Depends"], entry["Depends"], entry["Recommends"])
		}
		packages = append(packages, installed)
	}
	slices.SortFunc(packages, func(a, b installedPackage) int { return strings.Compare(a.name, b.name) })
	return packages, true, nil
}

// autoInstalled returns the packages apt marked as installed automatically,
// to satisfy a dependency. found is false when apt kept no record. A record
// that cannot be read to its end is an error: the marks it lost would list
// automatic packages as asked for.
func (root systemRoot) autoInstalled() (auto map[string]bool, found bool, err error) {
	file, err := root.openInRoot(extendedStatesPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("reading /%s: %w", extendedStatesPath, err)
	}
	defer func() { _ = file.Close() }() // read-only
	entries, err := readStanzas(file)
	if err != nil {
		return nil, false, fmt.Errorf("reading /%s: %w", extendedStatesPath, err)
	}
	auto = map[string]bool{}
	for _, entry := range entries {
		if entry["Auto-Installed"] == "1" {
			auto[entry["Package"]] = true
		}
	}
	return auto, len(auto) > 0, nil
}

// Packages that belong to the machine rather than to the image: a kernel, a
// bootloader, firmware, drivers and the tools that assemble a disk. An
// installer marks them manual, so they read as packages someone asked for,
// but WSL brings its own kernel and has no bootloader and no disks to
// assemble. In an image they are dead weight, and their maintainer scripts
// (update-initramfs, grub hooks) make every build slower.
//
// Matched by whole name, by prefix and by suffix rather than by a bare
// "linux-" prefix, because linux-tools-* is perf and friends, which are
// useful inside WSL and must not be swept up with the rest.
var (
	machinePackageNames = []string{
		"linux-firmware", "shim-signed", "ubuntu-drivers-common", "efibootmgr",
		"os-prober", "initramfs-tools", "cryptsetup-initramfs", "mdadm", "lvm2",
		// What ubuntu-standard and ubuntu-server bring to a machine that
		// boots: the splash and the recovery menu, initramfs hooks, storage
		// the kernel assembles, firmware updates and hypervisors' agents.
		"plymouth", "friendly-recovery", "overlayroot", "multipath-tools",
		"open-iscsi", "bcache-tools", "fwupd", "open-vm-tools", "lxd-agent-loader",
	}
	machinePackagePrefixes = []string{
		"linux-image-", "linux-headers-", "linux-modules-", "linux-generic",
		"grub-", "nvidia-driver-", "nvidia-dkms-", "plymouth-", "cloud-initramfs-",
	}
	machinePackageSuffixes = []string{"-microcode"}
)

// belongsToTheMachine reports whether a package describes the hardware the
// system runs on rather than the software an image should hold.
func belongsToTheMachine(name string) bool {
	if slices.Contains(machinePackageNames, name) {
		return true
	}
	for _, prefix := range machinePackagePrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	for _, suffix := range machinePackageSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// dependencyNames returns the package names that dependency fields of a
// status stanza list, every alternative of each, without versions and
// architectures: "a (>= 1), b:any | c" names a, b and c.
func dependencyNames(fields ...string) []string {
	var names []string
	for _, field := range fields {
		for _, clause := range strings.FieldsFunc(field, func(r rune) bool { return r == ',' || r == '|' }) {
			name := strings.TrimSpace(clause)
			if end := strings.IndexAny(name, " \t\n(["); end >= 0 {
				name = name[:end]
			}
			name, _, _ = strings.Cut(name, ":")
			if name != "" {
				names = append(names, name)
			}
		}
	}
	return names
}

// membersOfMetapackages returns, for every name an installed metapackage
// depends on or recommends, the metapackages that name it, in name order.
func membersOfMetapackages(installed []installedPackage) map[string][]string {
	members := map[string][]string{}
	for _, pkg := range installed {
		if !slices.Contains(metapackages, pkg.name) {
			continue
		}
		for _, name := range pkg.brings {
			if !slices.Contains(members[name], pkg.name) {
				members[name] = append(members[name], pkg.name)
			}
		}
	}
	return members
}

// setsOf returns the metapackages that brought in any of names, sorted.
func setsOf(names []string, members map[string][]string) []string {
	var sets []string
	for _, name := range names {
		for _, set := range members[name] {
			if !slices.Contains(sets, set) {
				sets = append(sets, set)
			}
		}
	}
	slices.Sort(sets)
	return sets
}

// requestedPackages returns the packages a recipe has to name, in name
// order: installed, not part of the base a build provides anyway, and
// either not automatic or brought in by a metapackage, whose members apt
// marks automatic and the recipe has no other name for. fromSets lists
// those of requested that are there for a metapackage alone. dropped lists
// names that fail the recipe's package rule, and machine lists the ones
// that belong to the hardware; both are reported rather than written, since
// the form's free-text field has no "present but unselected".
func requestedPackages(installed []installedPackage, auto map[string]bool, members map[string][]string) (requested, fromSets, dropped, machine []string) {
	for _, pkg := range installed {
		ofASet := auto[pkg.name] && len(members[pkg.name]) > 0
		switch {
		case auto[pkg.name] && !ofASet,
			slices.Contains(basePriorities, pkg.priority),
			slices.Contains(builder.EssentialPackages, pkg.name),
			slices.Contains(metapackages, pkg.name):
			continue
		}
		if recipe.CheckPackageName(pkg.name) != nil {
			dropped = append(dropped, pkg.name)
			continue
		}
		if belongsToTheMachine(pkg.name) {
			machine = append(machine, pkg.name)
			continue
		}
		requested = append(requested, pkg.name)
		if ofASet {
			fromSets = append(fromSets, pkg.name)
		}
	}
	return requested, fromSets, dropped, machine
}

// dpkgArchitecture returns the architecture of the dpkg package itself,
// which is the system's.
func dpkgArchitecture(installed []installedPackage) string {
	for _, pkg := range installed {
		if pkg.name == "dpkg" {
			return pkg.arch
		}
	}
	return ""
}

// ownedPaths returns every path some installed package owns, from the
// .list files in the dpkg info directory.
func (root systemRoot) ownedPaths() (map[string]bool, bool) {
	entries, err := os.ReadDir(root.path(dpkgInfoDir))
	if err != nil {
		return nil, false
	}
	owned := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".list") {
			continue
		}
		content, ok := root.readText(dpkgInfoDir + "/" + entry.Name())
		if !ok {
			continue
		}
		for _, line := range strings.Split(content, "\n") {
			if line != "" {
				owned[line] = true
			}
		}
	}
	return owned, true
}

// modifiedConffiles returns the configuration files whose content no longer
// matches the checksum dpkg recorded: the ones somebody edited. A path the
// status names is the captured machine's, and a symlink in it points into
// that machine too, so both are resolved under the root; one that leaves it
// is not compared, like a file that cannot be read. With --root DIR the
// status was written by another machine: a ".." that climbs out of the tree
// would otherwise read this host and name its files in the report, and a
// link would be compared with this host's copy.
func (root systemRoot) modifiedConffiles(installed []installedPackage) []string {
	var modified []string
	for _, pkg := range installed {
		for _, file := range pkg.conffiles {
			path, inside := root.pathInRoot(strings.TrimPrefix(file.path, "/"))
			if !inside {
				continue
			}
			content, err := readRegular(path)
			if err != nil {
				continue // deleted, unreadable or no file: nothing to compare
			}
			sum := md5.Sum(content)
			if hex.EncodeToString(sum[:]) != file.md5 {
				modified = append(modified, file.path)
			}
		}
	}
	slices.Sort(modified)
	return modified
}

// ubuntuArchiveHosts are the hosts Ubuntu's own archive lives on, as they
// appear at the start of apt's index file names.
var ubuntuArchiveHosts = []string{"archive.ubuntu.com", "security.ubuntu.com", "ports.ubuntu.com", "esm.ubuntu.com"}

// isUbuntuArchive reports whether an apt index file name comes from Ubuntu's
// archive rather than a third-party source. Country mirrors are
// "<cc>.archive.ubuntu.com".
func isUbuntuArchive(indexFileName string) bool {
	host, _, _ := strings.Cut(indexFileName, "_")
	for _, archiveHost := range ubuntuArchiveHosts {
		if host == archiveHost || strings.HasSuffix(host, "."+archiveHost) {
			return true
		}
	}
	return false
}

// aptIndex identifies the repository one apt index file came from: the base
// URL as apt renders it in a file name, and the suite. The host alone will
// not do, because every Launchpad PPA shares ppa.launchpadcontent.net, and
// packages.microsoft.com and deb.nodesource.com serve several repositories
// each; keying on the host lets one carried source vouch for all of them.
type aptIndex struct {
	prefix string
	suite  string
}

// Describe renders an index the way the report should name it: the URL apt
// built the file name from, and the suite. Apt clears a URL's credentials
// before it names the file, but not its query, so a token a sources.list
// passed in a query is in the file name too, and is redacted here as the
// source's own line is.
func (index aptIndex) Describe() string {
	path := strings.ReplaceAll(index.prefix, "_", "/")
	if decoded, err := url.PathUnescape(path); err == nil {
		path = decoded
	}
	return recipe.RedactURL(path) + " " + index.suite
}

// aptIndexOf reads an apt list file name back into the repository it came
// from. Apt writes "<prefix>_dists_<suite>_<component>_binary-<arch>_Packages"
// and percent-encodes any underscore of its own, so every underscore here
// separates two segments and the split is exact.
func aptIndexOf(indexFileName string) (aptIndex, bool) {
	fields := strings.Split(indexFileName, "_")
	for position, field := range fields {
		// The first "dists" wins: a repository whose own path ends in
		// "dists" would otherwise take the suite from the wrong place.
		if field == "dists" && position > 0 && position+1 < len(fields) {
			return aptIndex{prefix: strings.Join(fields[:position], "_"), suite: fields[position+1]}, true
		}
	}
	return aptIndex{}, false
}

// packageOrigins says, for every package listed in some apt index, whether
// Ubuntu's archive offers it and which third-party repositories do. The map
// is nil when there are no indexes at all (apt update never ran).
type packageOrigins struct {
	inUbuntu   map[string]bool
	thirdParty map[string][]aptIndex // package name to the indexes offering it
	hasIndexes bool
}

func (root systemRoot) packageOrigins() packageOrigins {
	origins := packageOrigins{inUbuntu: map[string]bool{}, thirdParty: map[string][]aptIndex{}}
	entries, err := os.ReadDir(root.path(aptListsDir))
	if err != nil {
		return origins
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_Packages") {
			continue
		}
		index, named := aptIndexOf(entry.Name())
		if !named {
			continue // not a dists index: nothing to attribute it to
		}
		file, err := root.openInRoot(aptListsDir + "/" + entry.Name())
		if err != nil {
			continue
		}
		stanzas, err := readStanzas(file)
		_ = file.Close() // read-only
		if err != nil {
			// The lists only attribute packages to repositories, for the
			// report; one that cannot be read attributes nothing rather
			// than half of what it lists.
			continue
		}
		origins.hasIndexes = true
		fromUbuntu := isUbuntuArchive(entry.Name())
		for _, stanza := range stanzas {
			name := stanza["Package"]
			if name == "" {
				continue
			}
			if fromUbuntu {
				origins.inUbuntu[name] = true
			} else if !slices.Contains(origins.thirdParty[name], index) {
				origins.thirdParty[name] = append(origins.thirdParty[name], index)
			}
		}
	}
	return origins
}

// isUbuntuArchiveURI reports whether a source URI points at Ubuntu's archive.
func isUbuntuArchiveURI(uri string) bool {
	_, rest, found := strings.Cut(uri, "://")
	if !found {
		return false
	}
	host, _, _ := strings.Cut(rest, "/")
	return isUbuntuArchive(host + "_")
}

// relativePath returns path relative to the root with a leading slash, for
// reports; paths outside the root are returned unchanged.
func (root systemRoot) relativePath(path string) string {
	relative, err := filepath.Rel(string(root), path)
	if err != nil || strings.HasPrefix(relative, "..") {
		return path
	}
	return "/" + filepath.ToSlash(relative)
}
