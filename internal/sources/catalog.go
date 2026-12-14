// Package sources knows the third-party apt repositories frostroot offers by
// name, how a PPA becomes a source, and how to fetch and check a source's
// signing key. It decides nothing about images; the recipe carries the
// result.
package sources

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"frostroot/internal/recipe"
)

// Entry is one repository the form offers. URL and Suite may contain
// "{suite}", replaced by the release's code name. Fingerprints pins the
// signing key file: a fetched file holding any key not named there is
// refused.
type Entry struct {
	Name        string // the recipe source name; stable
	Title       string
	Description string // what it is for, in a few words
	Category    string
	URL         string
	Suite       string // "" means the release's code name
	Components  []string
	KeyURL      string
	// Fingerprints names every primary key the served file may hold,
	// uppercase hex and no spaces. The whole set is pinned rather than one
	// key, because the file is written whole into the source's signed-by
	// keyring and apt accepts a Release signed by any key in it: pinning only
	// the first would let whoever answers KeyURL append a key of their own
	// and have it trusted alongside the expected one.
	Fingerprints []string
}

// catalog lists the repositories init offers. Every entry was checked on
// 2026-09-17 to publish an InRelease for 20.04, 22.04 and 24.04 (or for its
// single suite), and every fingerprint was computed with gpg from the key
// its KeyURL served that day.
//
// On 2026-09-19 every KeyURL was fetched again and its primary keys counted,
// because the pin is now the whole set: seven serve exactly the one key
// already named here, and github-cli serves two.
//
// On 2026-09-28 every entry was checked for 26.04: the five that follow the
// release's code name publish an InRelease for resolute, the other three
// use one suite for every release, and init fetched all eight keys against
// these pins.
//
// On 2026-12-14 seven entries were added at the end, so that the plain
// interface's numbers for the first eight stay what they were:
// ubuntu-toolchain, golang-backports, ansible, azure-cli, wireshark, uhd and
// ros2. Each publishes amd64 packages in main for
// focal, jammy, noble and resolute. Each pin is the one primary key of the
// file its KeyURL served, and that key's good signature was found on all
// four InRelease files. For a PPA the key is also the one Launchpad's API
// names. ROS 2's matches the fingerprint the ROS documentation publishes,
// and Azure CLI's is Microsoft's key that vscode pins too.
var catalog = []Entry{
	{
		Name: "deadsnakes", Title: "deadsnakes PPA", Description: "newer and older Python versions (python3.12, python3.13...)", Category: "Languages",
		URL: "https://ppa.launchpadcontent.net/deadsnakes/ppa/ubuntu", KeyURL: keyserverURL("F23C5A6CF475977595C89F51BA6932366A755776"),
		Fingerprints: []string{"F23C5A6CF475977595C89F51BA6932366A755776"},
	},
	{
		Name: "nodesource", Title: "NodeSource", Description: "Node.js 22", Category: "Languages",
		URL: "https://deb.nodesource.com/node_22.x", Suite: "nodistro", KeyURL: "https://deb.nodesource.com/gpgkey/nodesource-repo.gpg.key",
		Fingerprints: []string{"6F71F525282841EEDAF851B42F59B5F99B1BE0B4"},
	},
	{
		Name: "llvm", Title: "LLVM", Description: "the current clang, lld and lldb from apt.llvm.org", Category: "Languages",
		URL: "https://apt.llvm.org/{suite}", Suite: "llvm-toolchain-{suite}", KeyURL: "https://apt.llvm.org/llvm-snapshot.gpg.key",
		Fingerprints: []string{"6084F3CF814B57C1CF12EFD515CF4D18AF4F7421"},
	},
	{
		Name: "git-core", Title: "git-core PPA", Description: "the current git", Category: "Tools",
		URL: "https://ppa.launchpadcontent.net/git-core/ppa/ubuntu", KeyURL: keyserverURL("F911AB184317630C59970973E363C90F8F1B6217"),
		Fingerprints: []string{"F911AB184317630C59970973E363C90F8F1B6217"},
	},
	{
		Name: "github-cli", Title: "GitHub CLI", Description: "the gh command", Category: "Tools",
		URL: "https://cli.github.com/packages", Suite: "stable", KeyURL: "https://cli.github.com/packages/githubcli-archive-keyring.gpg",
		// GitHub's keyring holds two primary keys: one from 2022, which
		// expired on 2026-09-05, and one added on 2026-04-07, which the
		// repository signs with now. Both are named, because both are in the
		// file that becomes the signed-by keyring.
		Fingerprints: []string{
			"2C6106201985B60E6C7AC87323F3D4EA75716059",
			"7F38BBB59D064DBCB3D84D725612B36462313325",
		},
	},
	{
		Name: "kitware", Title: "Kitware", Description: "the current CMake", Category: "Tools",
		URL: "https://apt.kitware.com/ubuntu", KeyURL: "https://apt.kitware.com/keys/kitware-archive-latest.asc",
		Fingerprints: []string{"4DBEBE3EEC96E7B8C6EC5BE99E92FDC6C5B9BA75"},
	},
	{
		Name: "docker", Title: "Docker", Description: "Docker Engine and Compose (docker-ce)", Category: "Tools",
		URL: "https://download.docker.com/linux/ubuntu", Components: []string{"stable"}, KeyURL: "https://download.docker.com/linux/ubuntu/gpg",
		Fingerprints: []string{"9DC858229FC7DD38854AE2D88D81803C0EBFCD88"},
	},
	{
		Name: "vscode", Title: "Visual Studio Code", Description: "the code package from Microsoft", Category: "Editors",
		URL: "https://packages.microsoft.com/repos/code", Suite: "stable", KeyURL: "https://packages.microsoft.com/keys/microsoft.asc",
		Fingerprints: []string{"BC528686B50D79E339D3721CEB3E94ADBE1229CF"},
	},
	{
		Name: "ubuntu-toolchain", Title: "Ubuntu Toolchain test PPA", Description: "newer GCC and G++ (gcc-13, gcc-14...)", Category: "Languages",
		URL: "https://ppa.launchpadcontent.net/ubuntu-toolchain-r/test/ubuntu", KeyURL: keyserverURL("C8EC952E2A0E1FBDC5090F6A2C277A0A352154E5"),
		Fingerprints: []string{"C8EC952E2A0E1FBDC5090F6A2C277A0A352154E5"},
	},
	{
		Name: "golang-backports", Title: "Go backports PPA", Description: "the current Go (golang-go)", Category: "Languages",
		URL: "https://ppa.launchpadcontent.net/longsleep/golang-backports/ubuntu", KeyURL: keyserverURL("876B22BA887CA91614B5323FC631127F87FA12D1"),
		Fingerprints: []string{"876B22BA887CA91614B5323FC631127F87FA12D1"},
	},
	{
		Name: "ansible", Title: "Ansible PPA", Description: "the current Ansible", Category: "Tools",
		URL: "https://ppa.launchpadcontent.net/ansible/ansible/ubuntu", KeyURL: keyserverURL("6125E2A8C77F2818FB7BD15B93C4A3FD7BB9C367"),
		Fingerprints: []string{"6125E2A8C77F2818FB7BD15B93C4A3FD7BB9C367"},
	},
	{
		Name: "azure-cli", Title: "Azure CLI", Description: "the az command from Microsoft", Category: "Tools",
		URL: "https://packages.microsoft.com/repos/azure-cli", KeyURL: "https://packages.microsoft.com/keys/microsoft.asc",
		Fingerprints: []string{"BC528686B50D79E339D3721CEB3E94ADBE1229CF"},
	},
	{
		Name: "wireshark", Title: "Wireshark PPA", Description: "the current Wireshark and tshark", Category: "Tools",
		URL: "https://ppa.launchpadcontent.net/wireshark-dev/stable/ubuntu", KeyURL: keyserverURL("A2E402B85A4B70CD78D8A3D9D875551314ECA0F0"),
		Fingerprints: []string{"A2E402B85A4B70CD78D8A3D9D875551314ECA0F0"},
	},
	{
		Name: "uhd", Title: "Ettus UHD PPA", Description: "USRP Hardware Driver (libuhd-dev, uhd-host)", Category: "Radio",
		URL: "https://ppa.launchpadcontent.net/ettusresearch/uhd/ubuntu", KeyURL: keyserverURL("463896EF9B898A846C7EC0E109FE61056169358E"),
		Fingerprints: []string{"463896EF9B898A846C7EC0E109FE61056169358E"},
	},
	{
		Name: "ros2", Title: "ROS 2", Description: "the Robot Operating System 2 packages of Open Robotics", Category: "Robotics",
		// packages.ros.org answers only http; apt holds what it serves to
		// this pinned key.
		URL: "http://packages.ros.org/ros2/ubuntu", KeyURL: "https://raw.githubusercontent.com/ros/rosdistro/master/ros.key",
		Fingerprints: []string{"C1CF6E31E6BADE8868B172B4F42ED6FBAB17C654"},
	},
}

// Catalog returns every entry in display order.
func Catalog() []Entry { return slices.Clone(catalog) }

// Lookup returns the catalog entry named name.
func Lookup(name string) (Entry, bool) {
	for _, entry := range catalog {
		if entry.Name == name {
			return entry, true
		}
	}
	return Entry{}, false
}

// KeysDirName is where recipe directories keep signing keys.
const KeysDirName = "keys"

// KeyPathFor returns the recipe-relative key path of a source by name.
func KeyPathFor(name string) string { return KeysDirName + "/" + name + ".asc" }

// Source returns the recipe source for entry on a release.
func (e Entry) Source(releaseSuite string) recipe.Source {
	return recipe.Source{
		Name:       e.Name,
		URL:        strings.ReplaceAll(e.URL, "{suite}", releaseSuite),
		Suite:      strings.ReplaceAll(e.Suite, "{suite}", releaseSuite),
		Components: slices.Clone(e.Components),
		Key:        KeyPathFor(e.Name),
	}
}

// Launchpad locations.
const (
	ppaHost          = "ppa.launchpadcontent.net"
	launchpadAPIBase = "https://api.launchpad.net/1.0"
	keyserverBase    = "https://keyserver.ubuntu.com/pks/lookup?op=get&options=mr&search=0x"
)

// ppaNamePattern is what Launchpad allows in an owner or archive name.
var ppaNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.+-]*$`)

// ParsePPA reads "owner/name" or "ppa:owner/name".
func ParsePPA(text string) (owner, name string, err error) {
	text = strings.TrimPrefix(strings.TrimSpace(text), "ppa:")
	owner, name, found := strings.Cut(text, "/")
	if !found || !ppaNamePattern.MatchString(owner) || !ppaNamePattern.MatchString(name) {
		return "", "", fmt.Errorf("invalid PPA %q (expected owner/name, such as deadsnakes/ppa)", text)
	}
	return owner, name, nil
}

// PPA returns the recipe source for a Launchpad PPA on the release's suite.
func PPA(owner, name string) recipe.Source {
	sourceName := ppaSourceName(owner, name)
	return recipe.Source{Name: sourceName, URL: ppaURL(owner, name), Key: KeyPathFor(sourceName)}
}

// ppaUnsafe matches the characters a source name cannot hold. Launchpad
// allows a dot and a plus in an owner or an archive name; a source name
// allows neither.
var ppaUnsafe = regexp.MustCompile(`[^a-z0-9-]+`)

// ppaSourceName turns owner and name into a source name: "ppa-<owner>-<name>"
// with the characters a source name cannot hold replaced. A name that would
// pass the recipe's length limit is cut short and given a suffix taken from
// the PPA itself, so that a long PPA still has a name and two long ones do
// not land on the same one. Short names are returned exactly as before,
// because they are already in recipes, in lock files and in the key file
// paths beside them, and changing one would orphan its key.
//
// This is not injective on its own: "foo-bar/baz" and "foo/bar-baz" both
// fold to ppa-foo-bar-baz, and no encoding that keeps the old short names
// can avoid that. The PPA field refuses a pair that collides, which is
// where a person can still fix it.
func ppaSourceName(owner, name string) string {
	full := "ppa-" + ppaUnsafe.ReplaceAllString(owner, "-") + "-" + ppaUnsafe.ReplaceAllString(name, "-")
	if len(full) <= recipe.MaxSourceNameLength {
		return full
	}
	suffix := "-" + ppaNameDigest(owner, name)
	return strings.TrimRight(full[:recipe.MaxSourceNameLength-len(suffix)], "-") + suffix
}

// ShortName is what to call a source where there is not room for its whole
// name: a package picker's row, where the name shares a line with a version
// and a description. A PPA's source name carries a "ppa-" prefix and, for
// the usual archive called "ppa", a "-ppa" ending too, so "ppa-deadsnakes-ppa"
// is eighteen characters to say "deadsnakes". Anything else is returned as
// it is — a catalog source is already short, and a hand-written one is
// called what its author called it.
//
// It is for display and nothing else. The recipe, the lock and the key file
// beside them all keep the whole name, and a shortened one is not unique:
// "ppa-x-ppa" and a source someone named "x" both show as "x".
func ShortName(sourceName string) string {
	short, isPPA := strings.CutPrefix(sourceName, "ppa-")
	if !isPPA {
		return sourceName
	}
	if trimmed, isUsualArchive := strings.CutSuffix(short, "-ppa"); isUsualArchive && trimmed != "" {
		return trimmed
	}
	return short
}

// ppaNameDigest is a short, stable tag for one PPA, for the names too long
// to carry in full. Four hex characters: this only has to separate the
// handful of PPAs one recipe names, not to resist anyone.
func ppaNameDigest(owner, name string) string {
	digest := sha256.Sum256([]byte(owner + "/" + name))
	return hex.EncodeToString(digest[:])[:4]
}

func ppaURL(owner, name string) string {
	return "https://" + ppaHost + "/" + owner + "/" + name + "/ubuntu"
}

// PPAOf reports whether sourceURL is a Launchpad PPA and which.
func PPAOf(sourceURL string) (owner, name string, isPPA bool) {
	rest, found := strings.CutPrefix(strings.TrimSuffix(sourceURL, "/"), "https://"+ppaHost+"/")
	if !found {
		rest, found = strings.CutPrefix(strings.TrimSuffix(sourceURL, "/"), "http://"+ppaHost+"/")
	}
	if !found {
		return "", "", false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 3 || parts[2] != "ubuntu" || !ppaNamePattern.MatchString(parts[0]) || !ppaNamePattern.MatchString(parts[1]) {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// PPAFilesURL returns where Launchpad serves a file published to a PPA,
// whatever pool path it had: the fallback when the PPA has dropped it.
func PPAFilesURL(owner, name, fileName string) string {
	return "https://launchpad.net/~" + owner + "/+archive/ubuntu/" + name + "/+files/" + fileName
}

// PPAPageURL returns the PPA's page on Launchpad, which shows its signing
// key's fingerprint: where a person checks a key that was fetched over a
// connection they chose not to verify.
func PPAPageURL(owner, name string) string {
	return "https://launchpad.net/~" + owner + "/+archive/ubuntu/" + name
}

// launchpadArchiveURL is the API resource describing a PPA, whose
// signing_key_fingerprint says which key signs it.
func launchpadArchiveURL(owner, name string) string {
	return launchpadAPIBase + "/~" + owner + "/+archive/ubuntu/" + name
}

// keyserverURL returns where the Ubuntu keyserver serves a key by
// fingerprint, armored.
func keyserverURL(fingerprint string) string { return keyserverBase + fingerprint }

// Describe returns a short description of a recipe source for summaries:
// the catalog title, "PPA owner/name", or the URL.
func Describe(source recipe.Source) string {
	if entry, isCatalog := Lookup(source.Name); isCatalog {
		return entry.Title
	}
	if owner, name, isPPA := PPAOf(source.URL); isPPA {
		return "PPA " + owner + "/" + name
	}
	return source.URL
}
