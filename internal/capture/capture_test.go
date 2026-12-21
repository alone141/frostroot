package capture

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/md5"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"frostroot/internal/builder"
	"frostroot/internal/pgp"
	"frostroot/internal/recipe"
)

// fakeKeyPacket is the smallest OpenPGP public key pgp accepts.
var fakeKeyPacket = []byte{0x99, 0x00, 0x03, 0x04, 0x00, 0x00}

// buildRoot creates a fake root filesystem from path to content; a value
// starting with "-> " makes a symlink to the rest of it.
func buildRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	// The files first and the links after them, in the order of their names
	// and not in a map's: Windows makes a link to a directory only when the
	// directory is there already, and a link to nothing a link to a file,
	// which no reader then takes for a directory.
	links := map[string]string{}
	for relative, content := range files {
		path := filepath.Join(root, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if target, isLink := strings.CutPrefix(content, "-> "); isLink {
			links[path] = target
			continue
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range slices.Sorted(maps.Keys(links)) {
		symlink(t, links[path], path)
	}
	return root
}

// errPrivilegeNotHeld is Windows' ERROR_PRIVILEGE_NOT_HELD, which making
// a symbolic link fails with for a user who may not make one.
const errPrivilegeNotHeld = syscall.Errno(1314)

// symlink makes a symbolic link at path to target, as the Linux systems
// capture reads are full of. Windows lets only an administrator, or any
// user in developer mode, make one; for any other user the test is skipped,
// since what it checks is how a link is read. Any other failure fails it.
func symlink(t *testing.T, target, path string) {
	t.Helper()
	err := os.Symlink(target, path)
	if runtime.GOOS == "windows" && errors.Is(err, errPrivilegeNotHeld) {
		t.Skipf("this Windows user may not make a symbolic link, which the test needs: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// md5Of returns the checksum dpkg would record for content.
func md5Of(content string) string {
	sum := md5.Sum([]byte(content))
	return hex.EncodeToString(sum[:])
}

// dpkgStanza renders one status stanza.
func dpkgStanza(name, priority, status string, extra ...string) string {
	lines := []string{"Package: " + name, "Status: " + status, "Priority: " + priority, "Architecture: amd64", "Version: 1"}
	lines = append(lines, extra...)
	return strings.Join(lines, "\n") + "\n\n"
}

const (
	installed          = "install ok installed"
	shippedAdduserConf = "# adduser defaults\nDIR_MODE=0750\n"
	editedAdduserConf  = "# adduser defaults\nDIR_MODE=0755\n"
)

// wslMachine is a laptop's WSL distribution grown over a semester.
func wslMachine() map[string]string {
	status := dpkgStanza("dpkg", "required", installed) +
		dpkgStanza("bash", "required", installed) +
		dpkgStanza("sudo", "important", installed) +
		dpkgStanza("adduser", "important", installed, "Conffiles:", " /etc/adduser.conf "+md5Of(shippedAdduserConf)) +
		dpkgStanza("git", "optional", installed, "Conffiles:", " /etc/bash_completion.d/git-prompt "+md5Of("git prompt")) +
		dpkgStanza("curl", "optional", installed) +
		dpkgStanza("libcurl4", "optional", installed) +
		dpkgStanza("golang-1.24", "optional", installed) +
		dpkgStanza("mytool", "optional", installed) +
		dpkgStanza("docker-ce", "optional", installed) +
		dpkgStanza("ubuntu-wsl", "optional", installed) +
		dpkgStanza("oldthing", "optional", "deinstall ok config-files")
	inlineKey := strings.ReplaceAll(strings.TrimRight(string(pgp.Armor(fakeKeyPacket)), "\n"), "\n\n", "\n.\n")
	return map[string]string{
		// Third-party sources: Docker (deb822, key file) and an inline-key
		// source are carried; a PPA without signed-by and a flat repository
		// are not; deb-src installs nothing.
		"etc/apt/sources.list.d/docker.sources": "Types: deb\nURIs: https://download.docker.com/linux/ubuntu\nSuites: noble\nComponents: stable\nSigned-By: /etc/apt/keyrings/docker.gpg\n",
		"etc/apt/keyrings/docker.gpg":           string(fakeKeyPacket),
		"etc/apt/sources.list.d/corp.sources":   "Types: deb deb-src\nURIs: https://apt.corp.example/ubuntu/\nSuites: noble noble-extras\nComponents: main tools\nSigned-By:\n " + strings.ReplaceAll(inlineKey, "\n", "\n ") + "\n",
		"etc/apt/sources.list.d/flat.list":      "deb [signed-by=/etc/apt/keyrings/docker.gpg] https://flat.example/repo ./\ndeb-src https://ppa.launchpadcontent.net/longsleep/golang-backports/ubuntu noble main\n",
		"etc/os-release":                        "NAME=\"Ubuntu\"\nID=ubuntu\nVERSION_ID=\"24.04\"\nVERSION_CODENAME=noble\n",
		"etc/hostname":                          "Melik's Laptop\n",
		"etc/wsl.conf":                          "[boot]\nsystemd=true\n\n[user]\ndefault=melik\n",
		"etc/passwd":                            "root:x:0:0:root:/root:/bin/bash\nmelik:x:1000:1000::/home/melik:/bin/bash\nother:x:1001:1001::/home/other:/bin/bash\nnobody:x:65534:65534::/nonexistent:/usr/sbin/nologin\n",
		"etc/group":                             "root:x:0:\nsudo:x:27:melik\ndocker:x:999:melik,other\nmelik:x:1000:\nplugdev:x:46:melik\n",
		"etc/default/locale":                    "LANG=en_US.UTF-8\n",
		"etc/timezone":                          "Europe/Istanbul\n",
		"etc/adduser.conf":                      editedAdduserConf,
		"etc/bash_completion.d/git-prompt":      "git prompt",
		"etc/profile.d/go.sh":                   "export PATH=$PATH:/usr/lib/go-1.24/bin\n",
		"etc/alternatives/awk":                  "-> /usr/bin/mawk",
		"etc/ld.so.cache":                       "cache",
		"etc/systemd/system/myapp.service":      "[Service]\nExecStart=/usr/local/bin/mytool\n",
		"etc/systemd/system/owned.service":      "[Service]\n",
		"etc/cron.d/backup":                     "0 3 * * * root /usr/local/bin/backup\n",
		"etc/apt/sources.list.d/ubuntu.sources": "Types: deb\nURIs: http://archive.ubuntu.com/ubuntu/\nSuites: noble noble-updates\nComponents: main universe\n",
		"etc/apt/sources.list.d/golang.list":    "deb https://ppa.launchpadcontent.net/longsleep/golang-backports/ubuntu noble main\n",
		"var/lib/dpkg/status":                   status,
		"var/lib/apt/extended_states":           "Package: libcurl4\nArchitecture: amd64\nAuto-Installed: 1\n\n",
		"var/lib/dpkg/info/git.list":            "/.\n/etc\n/etc/bash_completion.d\n/etc/bash_completion.d/git-prompt\n",
		"var/lib/dpkg/info/adduser.list":        "/etc/adduser.conf\n",
		"var/lib/dpkg/info/owned.list":          "/etc/systemd/system/owned.service\n",
		"var/lib/apt/lists/archive.ubuntu.com_ubuntu_dists_noble_main_binary-amd64_Packages":                                  "Package: git\nVersion: 1\n\nPackage: curl\nVersion: 1\n\nPackage: libcurl4\nVersion: 1\n\nPackage: bash\nVersion: 1\n\n",
		"var/lib/apt/lists/ppa.launchpadcontent.net_longsleep_golang-backports_ubuntu_dists_noble_main_binary-amd64_Packages": "Package: golang-1.24\nVersion: 1\n\n",
		"var/lib/apt/lists/download.docker.com_linux_ubuntu_dists_noble_stable_binary-amd64_Packages":                         "Package: docker-ce\nVersion: 1\n\n",
		"usr/local/bin/mytool": "#!/bin/sh\n",
		"opt/myide/bin/ide":    "binary",
		"usr/local/lib/python3.12/dist-packages/requests-2.32.3.dist-info/METADATA": "Name: requests\n",
		"usr/local/lib/node_modules/typescript/package.json":                        "{}",
		"usr/local/lib/node_modules/npm/package.json":                               "{}",
		"home/melik/.bashrc":         "alias ll='ls -l'\n",
		"home/melik/.ssh/id_ed25519": "PRIVATE KEY",
		"home/melik/.cargo/bin/rg":   "binary",
		"home/melik/.local/lib/python3.12/site-packages/numpy-2.0.dist-info/METADATA": "Name: numpy\n",
		"home/melik/project/main.cpp": "int main() {}\n",
		"home/other/.bashrc":          "",
	}
}

func findingByArea(t *testing.T, snapshot Snapshot, area string) Finding {
	t.Helper()
	for _, finding := range snapshot.Findings {
		if finding.Area == area {
			return finding
		}
	}
	t.Fatalf("no finding for area %q", area)
	return Finding{}
}

func TestReadWSLMachine(t *testing.T) {
	snapshot, err := Read(buildRoot(t, wslMachine()))
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.ImageName != "melik-s-laptop" || snapshot.Release != "24.04" || snapshot.Arch != "amd64" {
		t.Errorf("identity = %q %q %q", snapshot.ImageName, snapshot.Release, snapshot.Arch)
	}
	if snapshot.UserName != "melik" || !snapshot.Sudo || !snapshot.Systemd {
		t.Errorf("user = %q sudo %v systemd %v", snapshot.UserName, snapshot.Sudo, snapshot.Systemd)
	}
	if snapshot.Locale != "en_US.UTF-8" || snapshot.Timezone != "Europe/Istanbul" {
		t.Errorf("locale = %q timezone %q", snapshot.Locale, snapshot.Timezone)
	}
	// Required/important, automatic, metapackage and removed packages are
	// out; what someone asked for stays, sorted.
	if want := []string{"curl", "docker-ce", "git", "golang-1.24", "mytool"}; !slices.Equal(snapshot.Packages, want) {
		t.Errorf("packages = %q, want %q", snapshot.Packages, want)
	}
	if snapshot.InstalledCount != 11 {
		t.Errorf("installed = %d, want 11 (the removed package does not count)", snapshot.InstalledCount)
	}
	wantSources := []recipe.Source{ // source files are read in name order
		{Name: "apt-corp-example", URL: "https://apt.corp.example/ubuntu", Components: []string{"main", "tools"}, Key: "keys/apt-corp-example.asc"},
		{Name: "apt-corp-example-2", URL: "https://apt.corp.example/ubuntu", Suite: "noble-extras", Components: []string{"main", "tools"}, Key: "keys/apt-corp-example-2.asc"},
		{Name: "docker", URL: "https://download.docker.com/linux/ubuntu", Components: []string{"stable"}, Key: "keys/docker.asc"},
	}
	if !reflect.DeepEqual(snapshot.Sources, wantSources) {
		t.Errorf("sources =\n%+v\nwant\n%+v", snapshot.Sources, wantSources)
	}
	for _, source := range wantSources {
		key, err := pgp.ParsePublicKey(snapshot.Keys[source.Name])
		if err != nil || !key.Armored {
			t.Errorf("key of %s: %v", source.Name, err)
		}
	}
	if !slices.ContainsFunc(snapshot.Evidence, func(line string) bool {
		return strings.Contains(line, `source "docker" (Docker) from /etc/apt/sources.list.d/docker.sources, key /etc/apt/keyrings/docker.gpg`)
	}) {
		t.Errorf("evidence should name the carried source and its key: %q", snapshot.Evidence)
	}
	thirdPartySources := findingByArea(t, snapshot, AreaThirdPartySources)
	if thirdPartySources.Count != 2 || !strings.Contains(thirdPartySources.Examples[0], "flat.list (https://flat.example/repo ./): a flat repository") || !strings.Contains(thirdPartySources.Examples[1], "golang.list (https://ppa.launchpadcontent.net/longsleep/golang-backports/ubuntu noble): no signed-by key") {
		t.Errorf("third-party sources = %+v", thirdPartySources)
	}
	expectations := map[string][]string{
		AreaThirdPartyPackages: {"golang-1.24 (ppa.launchpadcontent.net/longsleep/golang-backports/ubuntu noble)"}, // docker-ce's source is in the recipe now
		AreaUnsourcedPackages:  {"mytool"},
		AreaModifiedConfig:     {"/etc/adduser.conf"},
		AreaAddedEtc:           {"/etc/profile.d/go.sh"},
		AreaOutsideApt: {
			"/opt/myide", "/usr/local/bin/mytool", "cargo binaries (~/.cargo/bin)",
			"npm (global): typescript", "pip (system): requests 2.32.3", "pip (user): numpy 2.0",
		},
		AreaServices:   {"/etc/cron.d/backup", "/etc/systemd/system/myapp.service"},
		AreaOtherUsers: {"other (uid 1001)"},
		AreaGroups:     {"docker"},
	}
	for area, wantExamples := range expectations {
		finding := findingByArea(t, snapshot, area)
		if finding.Unavailable != "" || !slices.Equal(finding.Examples, wantExamples) || finding.Count != len(wantExamples) {
			t.Errorf("%s = %+v, want examples %q", area, finding, wantExamples)
		}
	}
	home := findingByArea(t, snapshot, AreaHome)
	wantHome := []string{".bashrc", ".cargo/", ".local/", ".ssh (secrets: never copy)", "and 1 other files and directories"}
	if !slices.Equal(home.Examples, wantHome) || home.Count != 5 {
		t.Errorf("home = %+v, want %q", home, wantHome)
	}
	for _, finding := range snapshot.Findings {
		if finding.Advice == "" {
			t.Errorf("%s has no advice", finding.Area)
		}
	}
}

func TestReadNeverReadsHomeContents(t *testing.T) {
	files := wslMachine()
	root := buildRoot(t, files)
	// Secrets are unreadable to prove capture does not need to read them.
	for _, secret := range []string{"home/melik/.ssh/id_ed25519", "etc/shadow", "etc/sudoers"} {
		path := filepath.Join(root, filepath.FromSlash(secret))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("secret"), 0o000); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Read(root); err != nil {
		t.Fatalf("unreadable secrets must not matter: %v", err)
	}
}

func TestReadBareServerFallsBack(t *testing.T) {
	root := buildRoot(t, map[string]string{
		"etc/os-release":      "ID=ubuntu\nVERSION_ID=\"22.04\"\n",
		"etc/hostname":        "---\n",
		"etc/passwd":          "root:x:0:0::/root:/bin/bash\nbob:x:1001:1001::/home/bob:/bin/bash\nalice:x:1000:1000::/home/alice:/bin/bash\n",
		"etc/group":           "alice:x:1000:\nbob:x:1001:\n",
		"etc/localtime":       "-> ../usr/share/zoneinfo/Asia/Tokyo",
		"var/lib/dpkg/status": dpkgStanza("dpkg", "required", installed) + dpkgStanza("vim", "optional", installed) + dpkgStanza("libvim", "optional", installed),
	})
	snapshot, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.ImageName != fallbackImageName {
		t.Errorf("image name = %q, want the fallback for an unusable hostname", snapshot.ImageName)
	}
	if snapshot.UserName != "alice" || snapshot.Sudo || !snapshot.Systemd {
		t.Errorf("user = %q sudo %v systemd %v; want the lowest uid, no sudo, systemd on", snapshot.UserName, snapshot.Sudo, snapshot.Systemd)
	}
	if snapshot.Locale != fallbackLocale || snapshot.Timezone != "Asia/Tokyo" {
		t.Errorf("locale = %q timezone %q", snapshot.Locale, snapshot.Timezone)
	}
	// No automatic marks: every non-base package is listed, and the report
	// says why.
	if want := []string{"libvim", "vim"}; !slices.Equal(snapshot.Packages, want) {
		t.Errorf("packages = %q, want %q", snapshot.Packages, want)
	}
	if !slices.ContainsFunc(snapshot.Evidence, func(line string) bool { return strings.Contains(line, "kept no record") }) {
		t.Errorf("evidence should explain the missing automatic marks: %q", snapshot.Evidence)
	}
	if finding := findingByArea(t, snapshot, AreaThirdPartyPackages); finding.Unavailable == "" {
		t.Errorf("without apt indexes, origins cannot be checked: %+v", finding)
	}
	if finding := findingByArea(t, snapshot, AreaAddedEtc); finding.Unavailable == "" {
		t.Errorf("without dpkg file lists, ownership cannot be checked: %+v", finding)
	}
	if finding := findingByArea(t, snapshot, AreaOtherUsers); !slices.Equal(finding.Examples, []string{"bob (uid 1001)"}) {
		t.Errorf("other users = %+v", finding)
	}
}

func TestReadRefusesWhatItCannotDescribe(t *testing.T) {
	ubuntuStatus := dpkgStanza("dpkg", "required", installed)
	testCases := []struct {
		name    string
		files   map[string]string
		wantErr error
	}{
		{name: "empty directory", files: map[string]string{}, wantErr: ErrNotLinuxRoot},
		{name: "no dpkg", files: map[string]string{"etc/os-release": "ID=ubuntu\nVERSION_ID=\"24.04\"\n"}, wantErr: ErrNotLinuxRoot},
		{name: "debian", files: map[string]string{"etc/os-release": "ID=debian\nVERSION_ID=\"12\"\n", "var/lib/dpkg/status": ubuntuStatus}, wantErr: ErrNotUbuntu},
		{name: "unsupported release", files: map[string]string{"etc/os-release": "ID=ubuntu\nVERSION_ID=\"23.10\"\n", "var/lib/dpkg/status": ubuntuStatus}, wantErr: ErrUnsupportedRelease},
		{name: "arm64", files: map[string]string{"etc/os-release": "ID=ubuntu\nVERSION_ID=\"24.04\"\n", "var/lib/dpkg/status": strings.Replace(ubuntuStatus, "amd64", "arm64", 1)}, wantErr: ErrUnsupportedArch},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := Read(buildRoot(t, testCase.files))
			if !errors.Is(err, testCase.wantErr) {
				t.Errorf("Read() error = %v, want %v", err, testCase.wantErr)
			}
		})
	}
}

func TestRecipeFromSnapshotValidates(t *testing.T) {
	snapshot, err := Read(buildRoot(t, wslMachine()))
	if err != nil {
		t.Fatal(err)
	}
	imageRecipe := snapshot.Recipe()
	if imageRecipe.WSL.DefaultUser != "melik" || imageRecipe.Image.Arch != "amd64" {
		t.Errorf("recipe = %+v", imageRecipe)
	}
	if problems := recipe.Validate(imageRecipe); len(problems) != 0 {
		t.Errorf("captured recipe does not validate: %v", problems)
	}
}

func TestReportAndSummary(t *testing.T) {
	snapshot, err := Read(buildRoot(t, wslMachine()))
	if err != nil {
		t.Fatal(err)
	}
	report := snapshot.Report()
	for _, wantText := range []string{
		"# frostroot capture report", "## Captured", "## Not captured",
		"- Ubuntu 24.04, amd64", "user \"melik\" from /etc/wsl.conf",
		"### Packages from third-party sources (1)", "- golang-1.24 (ppa.launchpadcontent.net/longsleep/golang-backports/ubuntu noble)",
		"### Modified configuration files (1)", "- /etc/adduser.conf",
		"### The user's home directory (5)", ".ssh (secrets: never copy)",
	} {
		if !strings.Contains(report, wantText) {
			t.Errorf("report lacks %q:\n%s", wantText, report)
		}
	}
	for _, area := range []string{AreaThirdPartySources, AreaUnsourcedPackages, AreaAddedEtc, AreaOutsideApt, AreaServices, AreaOtherUsers, AreaGroups} {
		if !strings.Contains(report, "### "+area) {
			t.Errorf("report lacks the %s section", area)
		}
	}
	summary := snapshot.Summary()
	if len(summary) != len(snapshot.Findings) || !strings.Contains(strings.Join(summary, "\n"), "Modified configuration files") {
		t.Errorf("summary = %q", summary)
	}
}

func TestReportSaysWhenNothingWasFound(t *testing.T) {
	report := Snapshot{Findings: []Finding{
		{Area: "Quiet area"},
		{Area: "Blind area", Unavailable: "the files were missing."},
		{Area: "Busy area", Count: 25, Examples: make([]string, 25), Advice: "Do something."},
	}}.Report()
	for _, wantText := range []string{"### Quiet area\n\nNothing found.", "### Blind area\n\nCould not check: the files were missing.", "### Busy area (25)", "- and 5 more"} {
		if !strings.Contains(report, wantText) {
			t.Errorf("report lacks %q:\n%s", wantText, report)
		}
	}
}

func TestReadStanzas(t *testing.T) {
	stanzas, err := readStanzas(strings.NewReader("Package: a\nConffiles:\n /etc/a 0123\n /etc/b 4567 obsolete\nDescription: first\n more\n\n\nPackage: b\nbroken line\nStatus: install ok installed\n"))
	if err != nil || len(stanzas) != 2 || stanzas[0]["Package"] != "a" || stanzas[1]["Status"] != "install ok installed" {
		t.Fatalf("stanzas = %+v, err = %v", stanzas, err)
	}
	if lines := continuationLines(stanzas[0]["Conffiles"]); !slices.Equal(lines, []string{"/etc/a 0123", "/etc/b 4567 obsolete"}) {
		t.Errorf("conffile lines = %q", lines)
	}
	if stanzas[0]["Description"] != "first\nmore" {
		t.Errorf("description = %q", stanzas[0]["Description"])
	}
}

// failingReader yields its text, then an I/O error, as a damaged disk does.
type failingReader struct{ text *strings.Reader }

func (f failingReader) Read(buffer []byte) (int, error) {
	if f.text.Len() == 0 {
		return 0, errors.New("input/output error")
	}
	return f.text.Read(buffer)
}

// TestCaptureRefusesADpkgStatusItCannotReadToTheEnd: the scanner's error
// was never looked at, so a read error, or one line past its limit, ended
// the package list there, and capture wrote a recipe of the first part of
// the machine, counting only that part as installed.
func TestCaptureRefusesADpkgStatusItCannotReadToTheEnd(t *testing.T) {
	if _, err := readStanzas(failingReader{strings.NewReader("Package: a\nStatus: install ok installed\n\n")}); err == nil {
		t.Error("readStanzas of a reader that fails = nil error")
	}
	overLong := dpkgStanza("dpkg", "required", installed) + dpkgStanza("git", "optional", installed, "Description: "+strings.Repeat("x", 5<<20))
	for name, files := range map[string]map[string]string{
		"the status":       {"var/lib/dpkg/status": overLong},
		"apt's auto marks": {"var/lib/dpkg/status": dpkgStanza("dpkg", "required", installed), "var/lib/apt/extended_states": "Package: git\nAuto-Installed: 1\nDescription: " + strings.Repeat("x", 5<<20) + "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			root := systemRoot(buildRoot(t, files))
			_, _, statusErr := root.installedPackages()
			_, _, autoErr := root.autoInstalled()
			if statusErr == nil && autoErr == nil {
				t.Error("a file with a line past the scanner's limit was read as if it ended there")
			}
		})
	}
}

func TestImageNameFromHostname(t *testing.T) {
	for hostname, want := range map[string]string{"cpp-lab": "cpp-lab", "Melik's Laptop": "melik-s-laptop", "DESKTOP-ABC123": "desktop-abc123", "---": fallbackImageName, "": fallbackImageName, ".hidden.": "hidden"} {
		if got := imageNameFromHostname(hostname, fallbackImageName); got != want {
			t.Errorf("imageNameFromHostname(%q) = %q, want %q", hostname, got, want)
		}
	}
}

func TestParseSourceFiles(t *testing.T) {
	oneLine := "# comment\ndeb [arch=amd64 signed-by=/k.gpg,/other.gpg] https://ppa.example/ubuntu noble main universe\ndeb-src http://archive.ubuntu.com/ubuntu noble main\ndeb http://plain.example/repo noble main\nbroken\n"
	got := parseOneLineSources("/etc/apt/sources.list", oneLine)
	want := []aptSource{
		{file: "/etc/apt/sources.list", uri: "https://ppa.example/ubuntu", suite: "noble", components: []string{"main", "universe"}, signedBy: "/k.gpg,/other.gpg"},
		{file: "/etc/apt/sources.list", uri: "http://plain.example/repo", suite: "noble", components: []string{"main"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("one-line =\n%+v\nwant\n%+v", got, want)
	}
	deb822 := "Types: deb\nURIs: http://tr.archive.ubuntu.com/ubuntu/ http://security.ubuntu.com/ubuntu/\nSuites: noble noble-updates\nComponents: main\n\nTypes: deb-src\nURIs: https://src.example\nSuites: noble\n\nTypes: deb\nURIs: https://off.example\nSuites: noble\nEnabled: no\n"
	entries := parseDeb822Sources("/etc/apt/sources.list.d/ubuntu.sources", deb822)
	if len(entries) != 4 || !isUbuntuArchiveURI(entries[0].uri) || entries[3].suite != "noble-updates" {
		t.Errorf("deb822 = %+v, want two URIs times two suites, no deb-src, nothing disabled", entries)
	}
	if isUbuntuArchiveURI("https://ppa.launchpadcontent.net/x/y/ubuntu") || isUbuntuArchive("notubuntu.com_dists_x_Packages") {
		t.Error("third-party hosts must not count as the Ubuntu archive")
	}
	if got := deb822SignedBy("\n-----BEGIN PGP PUBLIC KEY BLOCK-----\n.\nmQIN\n-----END PGP PUBLIC KEY BLOCK-----"); got != "-----BEGIN PGP PUBLIC KEY BLOCK-----\n\nmQIN\n-----END PGP PUBLIC KEY BLOCK-----\n" {
		t.Errorf("inline key = %q", got)
	}
}

func TestSourceNameFor(t *testing.T) {
	used := map[string]bool{}
	for uri, want := range map[string]string{
		"https://download.docker.com/linux/ubuntu/":                          "docker",
		"https://ppa.launchpadcontent.net/deadsnakes/ppa/ubuntu":             "deadsnakes", // the catalog knows this PPA
		"https://ppa.launchpadcontent.net/longsleep/golang-backports/ubuntu": "golang-backports",
		"https://ppa.launchpadcontent.net/ondrej/php/ubuntu":                 "ppa-ondrej-php",
		"https://apt.corp.example/ubuntu":                                    "apt-corp-example",
		"http://127.0.0.1:8099":                                              "127-0-0-1",
	} {
		if got := sourceNameFor(uri, "noble", "noble", used); got != want {
			t.Errorf("sourceNameFor(%q) = %q, want %q", uri, got, want)
		}
	}
	used["apt-corp-example"] = true
	if got := sourceNameFor("https://apt.corp.example/ubuntu", "noble-extras", "noble", used); got != "apt-corp-example-2" {
		t.Errorf("second name = %q", got)
	}
	// Docker on another suite is not the catalog's Docker entry.
	if got := sourceNameFor("https://download.docker.com/linux/ubuntu", "jammy", "noble", map[string]bool{}); got != "download-docker-com" {
		t.Errorf("docker on jammy = %q", got)
	}
}

func TestSourcesForRecipeReportsUnreadableKeys(t *testing.T) {
	root := buildRoot(t, map[string]string{
		"etc/apt/sources.list.d/a.list": "deb [signed-by=/etc/apt/keyrings/missing.gpg] https://a.example/ubuntu noble main\n",
		"etc/apt/sources.list.d/b.list": "deb [signed-by=/etc/apt/keyrings/html.gpg] https://b.example/ubuntu noble main\n",
		"etc/apt/keyrings/html.gpg":     "<html>",
	})
	carried, left := systemRoot(root).sourcesForRecipe("noble")
	if len(carried) != 0 || len(left) != 2 {
		t.Fatalf("carried %+v, left %+v", carried, left)
	}
	if !strings.Contains(left[0].reason, "missing.gpg could not be read") || !strings.Contains(left[1].reason, "not an OpenPGP public key") {
		t.Errorf("reasons = %q, %q", left[0].reason, left[1].reason)
	}
}

func TestIsGeneratedEtcPath(t *testing.T) {
	for path, want := range map[string]bool{
		"/etc/alternatives/awk": true, "/etc/systemd/system/multi-user.target.wants/x.service": true, "/etc/passwd-": true,
		"/etc/ssl/certs/ca-certificates.crt": true, "/etc/apt/sources.list.d/x.list": true, "/etc/ca-certificates.conf.dpkg-old": true,
		"/etc/systemd/system/myapp.service": true, // reported under services, not here
		"/etc/profile.d/go.sh":              false, "/etc/nginx/nginx.conf": false, "/etc/myapp/config.yaml": false,
	} {
		if got := isGeneratedEtcPath(path); got != want {
			t.Errorf("isGeneratedEtcPath(%q) = %v, want %v", path, got, want)
		}
	}
}

// TestSourcesForRecipeCarriesTheSignedCopy is the duplicate URI+suite case:
// a vendor's current instructions add a .sources file beside the .list an
// older version left, and both name one repository. Deciding on the first
// copy alone dropped the signed one silently, so the repository reached
// neither the recipe nor the report.
func TestSourcesForRecipeCarriesTheSignedCopy(t *testing.T) {
	root := buildRoot(t, map[string]string{
		"etc/apt/keyrings/docker.asc": string(pgp.Armor(fakeKeyPacket)),
		// Read first, and unsigned: on its own it could only be reported.
		"etc/apt/sources.list.d/docker.list": "deb https://download.docker.com/linux/ubuntu noble stable\n",
		"etc/apt/sources.list.d/docker.sources": "Types: deb\nURIs: https://download.docker.com/linux/ubuntu\n" +
			"Suites: noble\nComponents: edge\nSigned-By: /etc/apt/keyrings/docker.asc\n",
	})
	carried, left := systemRoot(root).sourcesForRecipe("noble")
	if len(carried) != 1 || len(left) != 0 {
		t.Fatalf("carried %+v, left %+v", carried, left)
	}
	source := carried[0].source
	if source.Name != "docker" || source.URL != "https://download.docker.com/linux/ubuntu" {
		t.Errorf("source = %+v", source)
	}
	// Both lines were live, so both components are what the machine fetched.
	if !slices.Equal(source.Components, []string{"stable", "edge"}) {
		t.Errorf("components = %v, want [stable edge]", source.Components)
	}
	// The key came from the .sources copy, and folding the two is visible.
	if !strings.Contains(carried[0].from, "docker.sources") || !strings.Contains(carried[0].from, "also listed in") {
		t.Errorf("from = %q", carried[0].from)
	}
}

// TestSourcesForRecipeStillReportsAnUnsignedOnlyRepository keeps the other
// half honest: with no signed copy, the repository is still reported.
func TestSourcesForRecipeStillReportsAnUnsignedOnlyRepository(t *testing.T) {
	root := buildRoot(t, map[string]string{
		"etc/apt/sources.list.d/docker.list":  "deb https://download.docker.com/linux/ubuntu noble stable\n",
		"etc/apt/sources.list.d/docker2.list": "deb https://download.docker.com/linux/ubuntu noble edge\n",
	})
	carried, left := systemRoot(root).sourcesForRecipe("noble")
	if len(carried) != 0 || len(left) != 1 {
		t.Fatalf("carried %+v, left %+v", carried, left)
	}
	if !strings.Contains(left[0].reason, "no signed-by key") {
		t.Errorf("reason = %q", left[0].reason)
	}
}

// TestSourcesForRecipePrefersTheMostSpecificFailure: when no copy can be
// carried, the copy that named a key says more than the one that did not.
func TestSourcesForRecipePrefersTheMostSpecificFailure(t *testing.T) {
	root := buildRoot(t, map[string]string{
		"etc/apt/sources.list.d/a.list": "deb https://x.example/ubuntu noble main\n",
		"etc/apt/sources.list.d/b.list": "deb [signed-by=/etc/apt/keyrings/gone.gpg] https://x.example/ubuntu noble main\n",
	})
	_, left := systemRoot(root).sourcesForRecipe("noble")
	if len(left) != 1 || !strings.Contains(left[0].reason, "gone.gpg could not be read") {
		t.Fatalf("left = %+v", left)
	}
}

// TestSourcesForRecipeLeavesACredentialedSourceWithoutItsPassword: the
// recipe refuses a URL carrying credentials, so the source is left behind —
// and the report, a file written beside the recipe, must say so without
// copying the password out of the machine's sources.list.
func TestSourcesForRecipeLeavesACredentialedSourceWithoutItsPassword(t *testing.T) {
	// The second URL does not parse, "%t" being no escape, and used to be
	// reported, and refused, quoting the password whole.
	for _, sourceURL := range []string{
		"https://buildbot:s3cret@apt.corp.example/ubuntu",
		"https://buildbot:s3cret%t@apt.corp.example/ubuntu",
	} {
		t.Run(sourceURL, func(t *testing.T) {
			root := buildRoot(t, map[string]string{
				"etc/apt/keyrings/corp.asc":        string(pgp.Armor(fakeKeyPacket)),
				"etc/apt/sources.list.d/corp.list": "deb [signed-by=/etc/apt/keyrings/corp.asc] " + sourceURL + " noble main\n",
			})
			carried, left := systemRoot(root).sourcesForRecipe("noble")
			if len(carried) != 0 || len(left) != 1 {
				t.Fatalf("carried %+v, left %+v", carried, left)
			}
			reported := left[0].String()
			if strings.Contains(reported, "s3cret") {
				t.Errorf("the report line quotes the password: %q", reported)
			}
			if !strings.Contains(reported, "credentials") || !strings.Contains(reported, "apt.corp.example/ubuntu") {
				t.Errorf("the report line should name the repository and the reason: %q", reported)
			}
		})
	}
}

// TestCaptureReportQuotesNoTokenOfASourceURL: a repository token is as
// often in a query or a fragment as in the userinfo, and the report is a
// file written beside the recipe, so neither the line that says why the
// source was left out nor anything else capture says may quote it. One-line
// and deb822 files both, since capture reads both.
func TestCaptureReportQuotesNoTokenOfASourceURL(t *testing.T) {
	machine := wslMachine()
	machine["etc/apt/sources.list"] = "deb [signed-by=/etc/apt/keyrings/docker.gpg] https://query.example/ubuntu?token=s3cretquery noble main\n" +
		"deb [signed-by=/etc/apt/keyrings/docker.gpg] https://bot:s3cretpass@both.example/ubuntu?token=s3cretboth noble main\n" +
		// "#" starts a comment in a one-line file, so this one names no
		// suite and is not a source at all; it must not be quoted either.
		"deb [signed-by=/etc/apt/keyrings/docker.gpg] https://fragment.example/ubuntu#s3cretfragment noble main\n"
	machine["etc/apt/sources.list.d/tokens.sources"] = "Types: deb\n" +
		"URIs: https://query822.example/ubuntu?token=s3cretquery822 https://fragment822.example/ubuntu#s3cretfragment822 https://bot:s3cretpass822@both822.example/ubuntu?k=s3cretboth822\n" +
		"Suites: noble\nComponents: main\nSigned-By: /etc/apt/keyrings/docker.gpg\n"
	snapshot, err := Read(buildRoot(t, machine))
	if err != nil {
		t.Fatal(err)
	}
	said := strings.Join([]string{snapshot.Report(), strings.Join(snapshot.Summary(), "\n"), strings.Join(snapshot.Evidence, "\n"), fmt.Sprint(snapshot.Recipe())}, "\n")
	if strings.Contains(said, "s3cret") {
		t.Errorf("capture quotes a token of a source URL:\n%s", said)
	}
	// Each refused source is still named, so a person knows what to fix.
	left := strings.Join(findingByArea(t, snapshot, AreaThirdPartySources).Examples, "\n")
	for _, wantText := range []string{"https://query.example/ubuntu?REDACTED", "https://REDACTED@both.example/ubuntu?REDACTED", "https://query822.example/ubuntu?REDACTED", "https://fragment822.example/ubuntu#REDACTED", "https://REDACTED@both822.example/ubuntu?REDACTED"} {
		if !strings.Contains(left, wantText) {
			t.Errorf("the left-out sources lack %q:\n%s", wantText, left)
		}
	}
}

// TestAptIndexDescribeQuotesNoQueryToken: apt clears a URL's credentials
// before it names the index file, but keeps its query, so the third-party
// package lines of the report would quote a token read from a file name.
func TestAptIndexDescribeQuotesNoQueryToken(t *testing.T) {
	index, ok := aptIndexOf("query.example_ubuntu?token%3ds3cret_dists_noble_main_binary-amd64_Packages")
	if !ok {
		t.Fatal("the index was not recognized")
	}
	if got, want := index.Describe(), "query.example/ubuntu?REDACTED noble"; got != want {
		t.Errorf("Describe = %q, want %q", got, want)
	}
}

// TestPackageOriginsSeparateRepositoriesOnOneHost is the PPA case: every
// Launchpad PPA lives on ppa.launchpadcontent.net, so attributing packages
// to the host alone let one carried PPA vouch for all the others.
func TestPackageOriginsSeparateRepositoriesOnOneHost(t *testing.T) {
	const launchpad = "var/lib/apt/lists/ppa.launchpadcontent.net_"
	root := systemRoot(buildRoot(t, map[string]string{
		launchpad + "deadsnakes_ppa_ubuntu_dists_noble_main_binary-amd64_Packages":             "Package: python3.13\n",
		launchpad + "longsleep_golang-backports_ubuntu_dists_noble_main_binary-amd64_Packages": "Package: golang-1.24\n",
	}))
	origins := root.packageOrigins()
	// Only deadsnakes is in the recipe.
	carriedIndexes := map[aptIndex]bool{
		{prefix: builder.AptListPrefix("https://ppa.launchpadcontent.net/deadsnakes/ppa/ubuntu"), suite: "noble"}: true,
	}
	thirdParty, unsourced := thirdPartyPackageFindings([]string{"python3.13", "golang-1.24"}, origins, carriedIndexes)
	if unsourced.Count != 0 {
		t.Errorf("unsourced = %+v", unsourced)
	}
	want := []string{"golang-1.24 (ppa.launchpadcontent.net/longsleep/golang-backports/ubuntu noble)"}
	if !slices.Equal(thirdParty.Examples, want) {
		t.Errorf("third-party = %v, want %v", thirdParty.Examples, want)
	}
}

func TestAptIndexOf(t *testing.T) {
	index, ok := aptIndexOf("ppa.launchpadcontent.net_longsleep_golang-backports_ubuntu_dists_noble_main_binary-amd64_Packages")
	if !ok || index.prefix != "ppa.launchpadcontent.net_longsleep_golang-backports_ubuntu" || index.suite != "noble" {
		t.Fatalf("aptIndexOf = %+v, ok %v", index, ok)
	}
	// Apt writes a literal underscore as %5f, so Describe reads the URL back.
	escaped, _ := aptIndexOf("ex.com_my%5frepo_ubuntu_dists_noble_main_binary-amd64_Packages")
	if got := escaped.Describe(); got != "ex.com/my_repo/ubuntu noble" {
		t.Errorf("Describe = %q", got)
	}
	if _, ok := aptIndexOf("weird_file_name_Packages"); ok {
		t.Error("a name without a dists segment must not be attributed")
	}
}

// TestCaptureKeepsSignedByInsideTheRoot: with --root DIR the tree was
// written by another machine, so a Signed-By that climbs out of it, or a
// symlink that leaves it without climbing, must not read this machine's
// files into the recipe.
func TestCaptureKeepsSignedByInsideTheRoot(t *testing.T) {
	outside := t.TempDir()
	hostKey := filepath.Join(outside, "host.asc")
	if err := os.WriteFile(hostKey, pgp.Armor(fakeKeyPacket), 0o644); err != nil {
		t.Fatal(err)
	}
	root := buildRoot(t, map[string]string{
		"etc/apt/sources.list.d/climb.list": "deb [signed-by=/etc/apt/keyrings/../../../../" +
			strings.TrimPrefix(hostKey, "/") + "] https://climb.example/ubuntu noble main\n",
		"etc/apt/sources.list.d/link.list": "deb [signed-by=/etc/apt/keyrings/link.asc] https://link.example/ubuntu noble main\n",
		"etc/apt/keyrings/link.asc":        "-> " + hostKey,
	})
	carried, left := systemRoot(root).sourcesForRecipe("noble")
	if len(carried) != 0 {
		t.Fatalf("a key outside the root was carried: %+v", carried)
	}
	if len(left) != 2 {
		t.Fatalf("left = %+v", left)
	}
	for _, source := range left {
		if !strings.Contains(source.reason, "outside") {
			t.Errorf("reason = %q, want it to say the key is outside the root", source.reason)
		}
	}
}

// A Signed-By with a harmless ".." that stays inside the root still works:
// the rule is about leaving, not about the characters.
func TestCaptureAllowsDotDotThatStaysInsideTheRoot(t *testing.T) {
	root := buildRoot(t, map[string]string{
		"etc/apt/sources.list.d/x.list": "deb [signed-by=/etc/apt/keyrings/../keyrings/x.asc] https://x.example/ubuntu noble main\n",
		"etc/apt/keyrings/x.asc":        string(pgp.Armor(fakeKeyPacket)),
	})
	carried, left := systemRoot(root).sourcesForRecipe("noble")
	if len(carried) != 1 || len(left) != 0 {
		t.Fatalf("carried %+v, left %+v", carried, left)
	}
}

// TestParseOneLineSourcesStripsComments: apt takes "#" as a comment to the
// end of the line wherever it sits, so a hand-added note after the
// components is not two more components. It used to make CheckSource refuse
// the source, which reported a working repository as one it could not carry.
func TestParseOneLineSourcesStripsComments(t *testing.T) {
	entries := parseOneLineSources("/etc/apt/sources.list", strings.Join([]string{
		"deb [signed-by=/k.gpg] https://example.com noble main # vendor said so",
		"# a whole-line comment",
		"   ",
		"deb [signed-by=/k.gpg] https://two.example noble main universe",
		"deb [signed-by=/k.gpg] https://hash.example/a#b noble main", // apt drops this line
	}, "\n"))
	if len(entries) != 2 {
		t.Fatalf("entries = %+v, want the two apt would use", entries)
	}
	if !slices.Equal(entries[0].components, []string{"main"}) {
		t.Errorf("components = %v, want [main]", entries[0].components)
	}
	if !slices.Equal(entries[1].components, []string{"main", "universe"}) {
		t.Errorf("components = %v, want [main universe]", entries[1].components)
	}
}

// selfSignedPEM returns one certificate, for fixtures that need a real one.
func selfSignedPEM(t *testing.T, commonName string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// TestCaptureCarriesTheMachinesCertificateAuthorities: the authorities an
// organization added live in /usr/local/share/ca-certificates, which is
// outside /etc and so outside everything else capture reads. They are
// exactly what a machine behind a TLS-inspecting proxy needs in its image.
func TestCaptureCarriesTheMachinesCertificateAuthorities(t *testing.T) {
	corp := selfSignedPEM(t, "corp-root")
	root := systemRoot(buildRoot(t, map[string]string{
		"usr/local/share/ca-certificates/corp root.crt": string(corp),
		"usr/local/share/ca-certificates/notes.txt":     "not a certificate, and not a .crt",
		"usr/local/share/ca-certificates/broken.crt":    "-----BEGIN CERTIFICATE-----\nnonsense\n-----END CERTIFICATE-----\n",
	}))
	carried, left := root.certificatesForRecipe()
	if len(carried) != 1 {
		t.Fatalf("carried %+v, want the one real certificate", carried)
	}
	// The file name becomes one the recipe accepts, and the path is relative.
	if carried[0].path != "certs/corp-root.pem" {
		t.Errorf("path = %q, want certs/corp-root.pem", carried[0].path)
	}
	if err := recipe.CheckCertificatePath(carried[0].path); err != nil {
		t.Errorf("the path the recipe would hold is invalid: %v", err)
	}
	if !strings.Contains(string(carried[0].pem), "BEGIN CERTIFICATE") {
		t.Errorf("pem = %q", carried[0].pem)
	}
	// A .crt that is not a certificate is reported, not written as one.
	if len(left) != 1 || !strings.Contains(left[0].description, "broken.crt") {
		t.Errorf("left = %+v, want the unreadable .crt reported", left)
	}
}

// TestCaptureReportsTrustNoPackageOwns: update-ca-certificates rebuilds
// /etc/ssl/certs, so a file put there by hand is not carried and will not
// survive into an image. Capture's rule is that it says so.
func TestCaptureReportsTrustNoPackageOwns(t *testing.T) {
	root := systemRoot(buildRoot(t, map[string]string{
		"etc/ssl/certs/ca-certificates.crt": "the generated bundle",
		"etc/ssl/certs/DigiCert.pem":        "owned by the ca-certificates package",
		"etc/ssl/certs/by-hand.pem":         "put here by someone",
	}))
	owned := map[string]bool{"/etc/ssl/certs/DigiCert.pem": true}
	finding := root.unaccountedTrustFinding(owned, true, nil)
	if finding.Count != 1 || !slices.Equal(finding.Examples, []string{"/etc/ssl/certs/by-hand.pem"}) {
		t.Errorf("finding = %+v, want only the hand-placed file", finding)
	}
	// Without dpkg's file lists the area is unavailable, not empty.
	if unavailable := root.unaccountedTrustFinding(nil, false, nil); unavailable.Unavailable == "" {
		t.Error("with no ownership data the area must say it could not be checked")
	}
}

// TestCaptureLeavesOutPackagesThatBelongToTheMachine: capture works on any
// amd64 Ubuntu root, including one installed from the Ubuntu installer,
// which marks its kernel, bootloader, firmware and drivers as manual. Those
// read as packages someone asked for, and WSL has its own kernel and no
// bootloader, so carrying them is dead weight whose maintainer scripts slow
// every build. They are left out, and never silently.
func TestCaptureLeavesOutPackagesThatBelongToTheMachine(t *testing.T) {
	var status strings.Builder
	machine := []string{
		"linux-image-generic", "linux-headers-6.8.0-45", "linux-modules-6.8.0-45",
		"linux-generic-hwe-24.04", "linux-firmware", "grub-efi-amd64", "shim-signed",
		"intel-microcode", "amd64-microcode", "nvidia-driver-550", "nvidia-dkms-550",
		"ubuntu-drivers-common", "efibootmgr", "os-prober", "initramfs-tools",
		"cryptsetup-initramfs", "mdadm", "lvm2",
		"plymouth", "plymouth-theme-ubuntu-text", "friendly-recovery", "overlayroot",
		"cloud-initramfs-copymods", "multipath-tools", "open-iscsi", "bcache-tools",
		"fwupd", "open-vm-tools", "lxd-agent-loader",
	}
	// linux-tools-* is perf and friends, useful inside WSL: a bare "linux-"
	// prefix would sweep it up with the kernel, and must not.
	keep := []string{"build-essential", "git", "linux-tools-generic", "linux-tools-common"}
	for _, name := range append(append([]string{}, machine...), keep...) {
		fmt.Fprintf(&status, "Package: %s\nStatus: install ok installed\nPriority: optional\nArchitecture: amd64\n\n", name)
	}
	fmt.Fprint(&status, "Package: dpkg\nStatus: install ok installed\nPriority: required\nArchitecture: amd64\n\n")

	root := buildRoot(t, map[string]string{
		"etc/os-release":      "ID=ubuntu\nVERSION_ID=\"24.04\"\n",
		"etc/hostname":        "server\n",
		"etc/passwd":          "root:x:0:0::/root:/bin/bash\nadmin:x:1000:1000::/home/admin:/bin/bash\n",
		"var/lib/dpkg/status": status.String(),
	})
	snapshot, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range machine {
		if slices.Contains(snapshot.Packages, name) {
			t.Errorf("%s belongs to the machine and must not be in the recipe", name)
		}
	}
	for _, name := range keep {
		if !slices.Contains(snapshot.Packages, name) {
			t.Errorf("%s is useful in an image and must stay in the recipe", name)
		}
	}
	finding := snapshot.Finding(AreaMachinePackages)
	if finding.Count != len(machine) {
		t.Errorf("finding count = %d, want %d: %v", finding.Count, len(machine), finding.Examples)
	}
	for _, name := range machine {
		if !slices.Contains(finding.Examples, name) {
			t.Errorf("%s was left out without being reported", name)
		}
	}
}

// A WSL root has none of them, and the area reports nothing found rather
// than going missing.
func TestCaptureMachinePackagesAreNothingOnAWSLRoot(t *testing.T) {
	root := buildRoot(t, map[string]string{
		"etc/os-release":      "ID=ubuntu\nVERSION_ID=\"24.04\"\n",
		"etc/hostname":        "wsl\n",
		"etc/passwd":          "root:x:0:0::/root:/bin/bash\nmelik:x:1000:1000::/home/melik:/bin/bash\n",
		"var/lib/dpkg/status": "Package: dpkg\nStatus: install ok installed\nPriority: required\nArchitecture: amd64\n\nPackage: git\nStatus: install ok installed\nPriority: optional\nArchitecture: amd64\n\n",
	})
	snapshot, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	finding := snapshot.Finding(AreaMachinePackages)
	if finding.Area != AreaMachinePackages || finding.Count != 0 {
		t.Errorf("finding = %+v, want the area present with nothing found", finding)
	}
}

// TestCaptureLeavesASymlinkedCertificateOutsideTheRoot: update-ca-certificates
// follows symlinks, so a link under ca-certificates is an ordinary layout.
// Capturing a mounted tree, a link whose target is not in that tree resolves
// on this machine, and its bytes used to be copied into the recipe as the
// other machine's authority. It is reported instead, and a link that stays
// inside the tree is read like a file.
func TestCaptureLeavesASymlinkedCertificateOutsideTheRoot(t *testing.T) {
	hostAuthority := filepath.Join(t.TempDir(), "host-root.crt")
	if err := os.WriteFile(hostAuthority, selfSignedPEM(t, "host-root"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := systemRoot(buildRoot(t, map[string]string{
		"usr/local/share/ca-certificates/from-host.crt": "-> " + hostAuthority,
		"usr/local/share/ca-certificates/inside.crt":    "-> ../../../share/pki/corp.crt",
		"usr/share/pki/corp.crt":                        string(selfSignedPEM(t, "corp-root")),
	}))
	carried, left := root.certificatesForRecipe()
	if len(carried) != 1 || carried[0].path != "certs/inside.pem" {
		t.Errorf("carried %+v, want only the link that stays inside the root", carried)
	}
	if len(left) != 1 || !strings.Contains(left[0].description, "from-host.crt") || !strings.Contains(left[0].reason, "symlink out of") {
		t.Errorf("left = %+v, want the link out of the root reported", left)
	}
}

// TestCaptureLeavesACertificateDirectoryBehindASymlinkOutOfTheRoot: only a
// link that was itself the certificate was checked, so with usr/local a link
// to a directory on this machine, every .crt there was carried as the
// captured machine's authority. The directory is reported once instead.
func TestCaptureLeavesACertificateDirectoryBehindASymlinkOutOfTheRoot(t *testing.T) {
	host := t.TempDir()
	hostAuthority := filepath.Join(host, "share", "ca-certificates", "host-root.crt")
	if err := os.MkdirAll(filepath.Dir(hostAuthority), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hostAuthority, selfSignedPEM(t, "host-root"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := systemRoot(buildRoot(t, map[string]string{
		"usr/local": "-> " + host,
	}))
	carried, left := root.certificatesForRecipe()
	if len(carried) != 0 {
		t.Errorf("carried %+v, want nothing from this machine", carried)
	}
	if len(left) != 1 || left[0].description != "/usr/local/share/ca-certificates" || !strings.Contains(left[0].reason, "symlink out of") {
		t.Errorf("left = %+v, want the directory reported once", left)
	}
}

// TestCaptureCarriesACertificateDirectoryBehindASymlinkInsideTheRoot: a link
// above the directory that stays in the tree is an ordinary layout, and the
// certificates are carried and named as if it were not there.
func TestCaptureCarriesACertificateDirectoryBehindASymlinkInsideTheRoot(t *testing.T) {
	root := systemRoot(buildRoot(t, map[string]string{
		"usr/local": "-> ../opt/local",
		"opt/local/share/ca-certificates/corp.crt": string(selfSignedPEM(t, "corp-root")),
	}))
	carried, left := root.certificatesForRecipe()
	if len(carried) != 1 || carried[0].path != "certs/corp.pem" || carried[0].from != "/usr/local/share/ca-certificates/corp.crt" {
		t.Errorf("carried %+v, want corp.crt read through the link", carried)
	}
	if len(left) != 0 {
		t.Errorf("left = %+v, want nothing", left)
	}
}

// TestCaptureCarriesCertificatesInSubdirectories: update-ca-certificates
// trusts every .crt below /usr/local/share/ca-certificates, and a machine
// keeping its authority at corp/root.crt used to yield nothing carried and
// nothing reported. The path below the directory names the certificate, and
// a symlinked directory, which capture does not descend, is reported.
func TestCaptureCarriesCertificatesInSubdirectories(t *testing.T) {
	root := systemRoot(buildRoot(t, map[string]string{
		"usr/local/share/ca-certificates/corp/root.crt":        string(selfSignedPEM(t, "corp-root")),
		"usr/local/share/ca-certificates/corp/issuing/sub.crt": string(selfSignedPEM(t, "corp-issuing")),
		"usr/local/share/ca-certificates/more":                 "-> ../../../share/pki",
		"usr/share/pki/other.crt":                              string(selfSignedPEM(t, "other")),
	}))
	carried, left := root.certificatesForRecipe()
	var paths, origins []string
	for _, certificate := range carried {
		paths = append(paths, certificate.path)
		origins = append(origins, certificate.from)
	}
	if !slices.Equal(paths, []string{"certs/corp-issuing-sub.pem", "certs/corp-root.pem"}) {
		t.Errorf("carried %q, want both certificates named after their paths", paths)
	}
	if !slices.Equal(origins, []string{"/usr/local/share/ca-certificates/corp/issuing/sub.crt", "/usr/local/share/ca-certificates/corp/root.crt"}) {
		t.Errorf("origins = %q", origins)
	}
	if len(left) != 1 || !strings.Contains(left[0].description, "/more") || !strings.Contains(left[0].reason, "directory") {
		t.Errorf("left = %+v, want the symlinked directory reported", left)
	}
}

// TestModifiedConffilesStayInsideTheRoot: dpkg's status names the files a
// package owns, and a mounted tree's status was written by another machine.
// A ".." that climbs out of the tree, or a conffile that is a symlink to a
// path on this machine, used to be read here and compared, so a hostile
// status could name this host's files in the report, and a benign link was
// compared with the wrong machine's copy. Neither is read; an edited file
// inside the tree still is.
func TestModifiedConffilesStayInsideTheRoot(t *testing.T) {
	hostFile := filepath.Join(t.TempDir(), "host.conf")
	if err := os.WriteFile(hostFile, []byte("this machine's\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	climb := "/etc/" + strings.Repeat("../", 12) + strings.TrimPrefix(hostFile, "/")
	root := systemRoot(buildRoot(t, map[string]string{
		"var/lib/dpkg/status": dpkgStanza("hostile", "optional", installed, "Conffiles:",
			" "+climb+" "+md5Of("something else"),
			" /etc/linked.conf "+md5Of("something else"),
			" /etc/edited.conf "+md5Of("shipped\n")),
		"etc/linked.conf": "-> " + hostFile,
		"etc/edited.conf": "edited\n",
	}))
	packages, ok, err := root.installedPackages()
	if !ok || err != nil {
		t.Fatalf("the status could not be read: %v", err)
	}
	if modified := root.modifiedConffiles(packages); !slices.Equal(modified, []string{"/etc/edited.conf"}) {
		t.Errorf("modified = %q, want only the edited file inside the root", modified)
	}
}

// TestParseDeb822SourcesEnabled: apt reads Enabled with StringToBool, so
// "false", "0", "off" and "disable" turn a stanza off as "no" does, and a
// word apt does not know leaves it on, as its default is. Only "no" used to
// count, and a repository its owner had turned off with "false" was carried
// as live, re-enabling it in the image.
func TestParseDeb822SourcesEnabled(t *testing.T) {
	for value, live := range map[string]bool{
		"": true, "yes": true, "enabled": true, "true": true, "1": true, "on": true, "maybe": true,
		"no": false, "No": false, "false": false, "FALSE": false, "0": false, "off": false, "disable": false, "without": false,
	} {
		stanza := "Types: deb\nURIs: https://x.example\nSuites: noble\nComponents: main\n"
		if value != "" {
			stanza += "Enabled: " + value + "\n"
		}
		if got := len(parseDeb822Sources("/etc/apt/sources.list.d/x.sources", stanza)) == 1; got != live {
			t.Errorf("Enabled: %q carried = %v, want %v, as apt reads it", value, got, live)
		}
	}
}

// TestSourcesForRecipeFoldsATrailingSlash: the same repository in a .list
// with a trailing slash and a .sources without used to be two sources,
// docker and docker-2, two key files, and a recipe configuring one
// repository twice, which validate does not refuse. Everything downstream
// trims the slash; so does the identity the copies are grouped by.
func TestSourcesForRecipeFoldsATrailingSlash(t *testing.T) {
	root := buildRoot(t, map[string]string{
		"etc/apt/keyrings/docker.asc":        string(pgp.Armor(fakeKeyPacket)),
		"etc/apt/sources.list.d/docker.list": "deb [signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu/ noble stable\n",
		"etc/apt/sources.list.d/docker.sources": "Types: deb\nURIs: https://download.docker.com/linux/ubuntu\n" +
			"Suites: noble\nComponents: stable\nSigned-By: /etc/apt/keyrings/docker.asc\n",
	})
	carried, left := systemRoot(root).sourcesForRecipe("noble")
	if len(carried) != 1 || len(left) != 0 {
		t.Fatalf("carried %+v, left %+v; want one repository", carried, left)
	}
	if carried[0].source.Name != "docker" || carried[0].source.URL != "https://download.docker.com/linux/ubuntu" {
		t.Errorf("source = %+v", carried[0].source)
	}
	if !strings.Contains(carried[0].from, "also listed in") {
		t.Errorf("from = %q, want the folded copy named", carried[0].from)
	}
}

// TestSourcesForRecipeCarriesEveryKeyringSignedByNames: apt lets Signed-By
// name several keyrings, which is what a vendor's key rotation instructions
// produce, and trusts a Release signed by any key in any of them. The deb822
// parser handed the whole list to one file read, so a working repository
// was reported as unreadable, and the one-line parser kept only the first
// keyring. Both carry every keyring now, together in the recipe's key file,
// so the build trusts what the machine did; a keyring that cannot be read is
// still a reason to report the repository.
func TestSourcesForRecipeCarriesEveryKeyringSignedByNames(t *testing.T) {
	second := slices.Clone(fakeKeyPacket)
	second[len(second)-1] = 0x01
	root := buildRoot(t, map[string]string{
		"etc/apt/keyrings/old.gpg": string(fakeKeyPacket),
		"etc/apt/keyrings/new.gpg": string(second),
		"etc/apt/sources.list.d/vendor.sources": "Types: deb\nURIs: https://apt.vendor.example/ubuntu\nSuites: noble\nComponents: main\n" +
			"Signed-By: /etc/apt/keyrings/old.gpg,/etc/apt/keyrings/new.gpg\n",
		"etc/apt/sources.list.d/other.list": "deb [signed-by=/etc/apt/keyrings/old.gpg,/etc/apt/keyrings/new.gpg] https://apt.other.example/ubuntu noble main\n",
	})
	carried, left := systemRoot(root).sourcesForRecipe("noble")
	if len(carried) != 2 || len(left) != 0 {
		t.Fatalf("carried %+v, left %+v; want both repositories", carried, left)
	}
	for _, source := range carried {
		key, err := pgp.ParsePublicKey(source.key)
		if err != nil || len(key.Fingerprints) != 2 {
			t.Errorf("%s: key = %+v, %v; want both keyrings' keys in one file", source.source.Name, key, err)
		}
		if !strings.Contains(source.from, "old.gpg") || !strings.Contains(source.from, "new.gpg") {
			t.Errorf("%s: from = %q, want both keyrings named", source.source.Name, source.from)
		}
	}

	root = buildRoot(t, map[string]string{
		"etc/apt/keyrings/old.gpg": string(fakeKeyPacket),
		"etc/apt/sources.list.d/vendor.sources": "Types: deb\nURIs: https://apt.vendor.example/ubuntu\nSuites: noble\nComponents: main\n" +
			"Signed-By: /etc/apt/keyrings/old.gpg /etc/apt/keyrings/gone.gpg\n",
	})
	carried, left = systemRoot(root).sourcesForRecipe("noble")
	if len(carried) != 0 || len(left) != 1 || !strings.Contains(left[0].reason, "gone.gpg could not be read") {
		t.Errorf("carried %+v, left %+v; want the missing keyring reported", carried, left)
	}
}

// stockWSLStatus is the dpkg status of Ubuntu's own WSL image after someone
// installed git: the three sets it is made of, what they depend on and
// recommend as dpkg records it, and the marks apt keeps beside it.
func stockWSLStatus() (status, extendedStates string) {
	status = dpkgStanza("dpkg", "required", installed) +
		dpkgStanza("sudo", "important", installed) +
		dpkgStanza("ubuntu-minimal", "optional", installed, "Depends: sudo, dpkg (>= 1.15)") +
		dpkgStanza("ubuntu-standard", "optional", installed, "Depends: rsync, lshw, wget", "Recommends: plymouth, nano | vim-tiny") +
		dpkgStanza("ubuntu-wsl", "optional", installed,
			"Pre-Depends: dpkg (>= 1.15.7.2)",
			"Depends: rsync, wget (>= 1.0), man-db:any, dbus-x11 | dbus-broker,",
			" libpam-systemd",
			"Recommends: snapd, nano") +
		dpkgStanza("rsync", "optional", installed) +
		dpkgStanza("libpopt0", "optional", installed) + // rsync's own dependency
		dpkgStanza("lshw", "optional", installed) +
		dpkgStanza("wget", "optional", installed) +
		dpkgStanza("man-db", "optional", installed) +
		dpkgStanza("dbus-x11", "optional", installed) +
		dpkgStanza("libpam-systemd", "optional", installed) +
		dpkgStanza("nano", "optional", installed) +
		dpkgStanza("plymouth", "optional", installed) +
		dpkgStanza("git", "optional", installed)
	// snapd, which ubuntu-wsl recommends, was removed, and vim-tiny and
	// dbus-broker were never there.
	for _, name := range []string{"sudo", "rsync", "libpopt0", "lshw", "wget", "man-db", "dbus-x11", "libpam-systemd", "nano", "plymouth"} {
		extendedStates += "Package: " + name + "\nArchitecture: amd64\nAuto-Installed: 1\n\n"
	}
	return status, extendedStates
}

// TestCaptureListsWhatAMetapackageBroughtIn: Ubuntu's own images are made of
// sets, ubuntu-minimal, ubuntu-standard and ubuntu-wsl among them, and apt
// marks everything such a set depends on as automatic. Capture names no set
// in a recipe and listed nothing automatic, so rsync, wget and man-db, which
// every stock WSL image has, were in no captured recipe, and nothing said
// so. What an installed set brought in is listed by name.
func TestCaptureListsWhatAMetapackageBroughtIn(t *testing.T) {
	status, extendedStates := stockWSLStatus()
	snapshot, err := Read(buildRoot(t, map[string]string{
		"etc/os-release":              "ID=ubuntu\nVERSION_ID=\"24.04\"\n",
		"etc/hostname":                "wsl\n",
		"etc/passwd":                  "root:x:0:0::/root:/bin/bash\nmelik:x:1000:1000::/home/melik:/bin/bash\n",
		"var/lib/dpkg/status":         status,
		"var/lib/apt/extended_states": extendedStates,
	}))
	if err != nil {
		t.Fatal(err)
	}
	// git was asked for. The rest came with a set: every alternative that
	// is installed, without its version or architecture, a continuation
	// line's too. libpopt0 is rsync's own dependency and comes with it;
	// sudo is in the base; snapd is not installed; plymouth belongs to the
	// machine; and no set is named.
	want := []string{"dbus-x11", "git", "libpam-systemd", "lshw", "man-db", "nano", "rsync", "wget"}
	if !slices.Equal(snapshot.Packages, want) {
		t.Errorf("packages = %q, want %q", snapshot.Packages, want)
	}
	wantFromSets := []string{"dbus-x11", "libpam-systemd", "lshw", "man-db", "nano", "rsync", "wget"}
	if !slices.Equal(snapshot.FromMetapackages, wantFromSets) {
		t.Errorf("from metapackages = %q, want %q", snapshot.FromMetapackages, wantFromSets)
	}
	// ubuntu-minimal is installed and brought in nothing the base lacks.
	if wantSets := []string{"ubuntu-standard", "ubuntu-wsl"}; !slices.Equal(snapshot.Metapackages, wantSets) {
		t.Errorf("metapackages = %q, want %q", snapshot.Metapackages, wantSets)
	}
	wantNote := "7 of those came with ubuntu-standard, ubuntu-wsl: "
	if !slices.ContainsFunc(snapshot.Evidence, func(line string) bool { return strings.HasPrefix(line, wantNote) }) {
		t.Errorf("the report should say what came with a set, as %q: %q", wantNote, snapshot.Evidence)
	}
	if !strings.Contains(snapshot.Report(), "- "+wantNote) {
		t.Errorf("the report lacks %q:\n%s", wantNote, snapshot.Report())
	}
	if machine := snapshot.Finding(AreaMachinePackages); !slices.Equal(machine.Examples, []string{"plymouth"}) {
		t.Errorf("machine packages = %+v, want plymouth, which ubuntu-standard recommends, reported as left out", machine)
	}
	if problems := recipe.Validate(snapshot.Recipe()); len(problems) != 0 {
		t.Errorf("the captured recipe does not validate: %v", problems)
	}
}

// Without a set installed nothing changes: an automatic package is a
// dependency of something the recipe names, and comes with it.
func TestCaptureListsNothingAutomaticWithoutAMetapackage(t *testing.T) {
	status, extendedStates := stockWSLStatus()
	for _, set := range metapackages {
		status = strings.ReplaceAll(status, "Package: "+set+"\nStatus: "+installed, "Package: "+set+"\nStatus: deinstall ok config-files")
	}
	snapshot, err := Read(buildRoot(t, map[string]string{
		"etc/os-release":              "ID=ubuntu\nVERSION_ID=\"24.04\"\n",
		"etc/hostname":                "wsl\n",
		"etc/passwd":                  "root:x:0:0::/root:/bin/bash\nmelik:x:1000:1000::/home/melik:/bin/bash\n",
		"var/lib/dpkg/status":         status,
		"var/lib/apt/extended_states": extendedStates,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"git"}; !slices.Equal(snapshot.Packages, want) {
		t.Errorf("packages = %q, want %q: a removed set brings in nothing", snapshot.Packages, want)
	}
	if len(snapshot.FromMetapackages) != 0 || len(snapshot.Metapackages) != 0 {
		t.Errorf("from metapackages = %q of %q, want none", snapshot.FromMetapackages, snapshot.Metapackages)
	}
	if slices.ContainsFunc(snapshot.Evidence, func(line string) bool { return strings.Contains(line, "came with") }) {
		t.Errorf("the report names a set that is not installed: %q", snapshot.Evidence)
	}
}

func TestDependencyNames(t *testing.T) {
	cases := []struct {
		fields []string
		want   []string
	}{
		{fields: []string{"rsync, wget"}, want: []string{"rsync", "wget"}},
		{fields: []string{"wget (>= 1.0), man-db:any"}, want: []string{"wget", "man-db"}},
		{fields: []string{"dbus-x11 | dbus-broker (>= 30) | dbus:amd64"}, want: []string{"dbus-x11", "dbus-broker", "dbus"}},
		{fields: []string{"a,\nb (>= 1),\nc"}, want: []string{"a", "b", "c"}},
		{fields: []string{"a", "", "b(= 2)"}, want: []string{"a", "b"}},
		{fields: []string{" , | ,"}, want: nil},
		{fields: nil, want: nil},
	}
	for _, c := range cases {
		if got := dependencyNames(c.fields...); !slices.Equal(got, c.want) {
			t.Errorf("dependencyNames(%q) = %q, want %q", c.fields, got, c.want)
		}
	}
}
