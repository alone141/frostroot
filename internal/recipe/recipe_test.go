package recipe

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// testdataPath returns the path of a fixture in the repository's testdata
// directory.
func testdataPath(name string) string { return filepath.Join("..", "..", "testdata", name) }

// loadValidRecipe loads testdata/valid.toml, which passes validation.
func loadValidRecipe(t *testing.T) Recipe {
	t.Helper()
	imageRecipe, err := Load(testdataPath("valid.toml"))
	if err != nil {
		t.Fatal(err)
	}
	return imageRecipe
}

// writeRecipeFile writes content to a frostroot.toml in a new temporary
// directory and returns its path.
func writeRecipeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "frostroot.toml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadValid(t *testing.T) {
	got := loadValidRecipe(t)
	want := Recipe{
		Image:    Image{Name: "cpp-lab", Release: "22.04", Arch: "amd64"},
		User:     User{Name: "student", Sudo: true},
		WSL:      WSL{Systemd: true, DefaultUser: "student"},
		Locale:   Locale{Lang: "en_US.UTF-8", Timezone: "UTC"},
		Packages: Packages{Include: []string{"git", "build-essential", "cmake"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Load(valid.toml) =\n%+v\nwant\n%+v", got, want)
	}
	if problems := Validate(got); len(problems) != 0 {
		t.Fatalf("Validate(valid.toml) = %q, want no problems", problems)
	}
}

func TestLoadRejectsUnknownField(t *testing.T) {
	// A [package] typo must fail loudly, not silently yield an empty include.
	_, err := Load(testdataPath("unknown-field.toml"))
	if err == nil {
		t.Fatal("Load succeeded, want an error for the unknown [package] table")
	}
	for _, wantText := range []string{"unknown-field.toml", "[package]"} {
		if !strings.Contains(err.Error(), wantText) {
			t.Errorf("error should mention %s: %v", wantText, err)
		}
	}
}

// A decode error quotes the offending lines, and a lock is hostile input:
// what a file holds must not reach the terminal as an escape sequence, and
// the person must still see where it is.
func TestDecodeErrorsEscapeControlCharacters(t *testing.T) {
	testCases := []struct {
		name    string
		content string
		want    []string // what the message must show of the hostile bytes
	}{
		// ESC and BEL are not allowed raw in a TOML string, so go-toml
		// stops there and quotes the line.
		{"syntax error", "version = 1\nname = \"a\x1b]0;pwned\a\x1b[2Jb\"\n", []string{`\x1b]0;pwned\x07\x1b[2Jb`}},
		// TOML allows C1 characters in a string, so this one decodes and
		// the unknown field's context quotes it.
		{"unknown field", "version = 1\nsurprise = \"x\u009b2Jy\"\n", []string{`x\x9b2Jy`}},
		{"invalid UTF-8", "version = 1\nname = \"a\xffb\"\n", []string{`a\xffb`}},
	}
	loaders := map[string]func(string) error{
		"Load":     func(path string) error { _, err := Load(path); return err },
		"LoadLock": func(path string) error { _, err := LoadLock(path); return err },
	}
	for loaderName, load := range loaders {
		for _, testCase := range testCases {
			t.Run(loaderName+" "+testCase.name, func(t *testing.T) {
				err := load(writeRecipeFile(t, testCase.content))
				if err == nil {
					t.Fatal("loading succeeded, want an error")
				}
				message := err.Error()
				for _, character := range message {
					if (character < 0x20 && character != '\n' && character != '\t') || (character >= 0x7f && character <= 0x9f) {
						t.Fatalf("message holds control character %U:\n%s", character, message)
					}
				}
				if !utf8.ValidString(message) {
					t.Fatalf("message is not UTF-8:\n%q", message)
				}
				for _, want := range testCase.want {
					if !strings.Contains(message, want) {
						t.Errorf("message does not show %s:\n%s", want, message)
					}
				}
				if !strings.Contains(message, "\n") {
					t.Errorf("message lost its newlines:\n%s", message)
				}
			})
		}
	}
}

func TestLoadErrorsNameTheFile(t *testing.T) {
	testCases := []struct {
		name    string
		content string // empty means the file does not exist
	}{
		{name: "missing file"},
		{name: "syntax error", content: "[image]\nname = \n"},
		{name: "wrong type", content: "[user]\nname = \"student\"\nsudo = \"yes\"\n"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "frostroot.toml")
			if testCase.content != "" {
				path = writeRecipeFile(t, testCase.content)
			}
			_, err := Load(path)
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), "frostroot.toml") {
				t.Errorf("error should name the file: %v", err)
			}
		})
	}
}

func TestLoadAcceptsFilesFromWindowsEditors(t *testing.T) {
	// Recipes get edited in Notepad: CRLF line endings, sometimes a UTF-8 BOM.
	content, err := os.ReadFile(testdataPath("valid.toml"))
	if err != nil {
		t.Fatal(err)
	}
	withCRLF := strings.ReplaceAll(string(content), "\n", "\r\n")
	variants := map[string]string{
		"CRLF":         withCRLF,
		"BOM":          utf8ByteOrderMark + string(content),
		"BOM and CRLF": utf8ByteOrderMark + withCRLF,
	}
	for name, variant := range variants {
		t.Run(name, func(t *testing.T) {
			imageRecipe, err := Load(writeRecipeFile(t, variant))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(imageRecipe, loadValidRecipe(t)) {
				t.Fatalf("Load = %+v, want the same recipe as valid.toml", imageRecipe)
			}
		})
	}
}

func TestValidateReportsProblem(t *testing.T) {
	testCases := []struct {
		name        string
		breakRecipe func(*Recipe)
		wantMessage string
	}{
		{"unknown distro", func(imageRecipe *Recipe) { imageRecipe.Image.Distro = "debian" }, `unknown distro: "debian" (known: ubuntu, fedora)`},
		{"distro in capitals", func(imageRecipe *Recipe) { imageRecipe.Image.Distro = "Ubuntu" }, "unknown distro"},
		{"unknown release", func(imageRecipe *Recipe) { imageRecipe.Image.Release = "18.04" }, "unknown ubuntu release"},
		{"empty release", func(imageRecipe *Recipe) { imageRecipe.Image.Release = "" }, "unknown ubuntu release"},
		{"empty arch", func(imageRecipe *Recipe) { imageRecipe.Image.Arch = "" }, "amd64"},
		{"arm64", func(imageRecipe *Recipe) { imageRecipe.Image.Arch = "arm64" }, "amd64"},
		{"root user", func(imageRecipe *Recipe) { imageRecipe.User.Name = "root" }, "user name"},
		{"empty user", func(imageRecipe *Recipe) { imageRecipe.User.Name = "" }, "user name"},
		{"invalid characters in user name", func(imageRecipe *Recipe) { imageRecipe.User.Name = "Student!" }, "user name"},
		{"user name too long", func(imageRecipe *Recipe) { imageRecipe.User.Name = strings.Repeat("a", 33) }, "user name"},
		{"empty image name", func(imageRecipe *Recipe) { imageRecipe.Image.Name = "" }, "image name"},
		{"image name with path traversal", func(imageRecipe *Recipe) { imageRecipe.Image.Name = "../evil" }, "image name"},
		{"image name with slash", func(imageRecipe *Recipe) { imageRecipe.Image.Name = "a/b" }, "image name"},
		{"default_user differs from user", func(imageRecipe *Recipe) { imageRecipe.WSL.DefaultUser = "someone" }, "default_user"},
		{"shell in package name", func(imageRecipe *Recipe) { imageRecipe.Packages.Include = []string{"git; rm -rf /"} }, "package name"},
		{"version pin", func(imageRecipe *Recipe) { imageRecipe.Packages.Include = []string{"git=1:2.34.1-1ubuntu1.11"} }, "package name"},
		{"one-character package name", func(imageRecipe *Recipe) { imageRecipe.Packages.Include = []string{"a"} }, "package name"},
		// apt-get install reads "openssh-server-" as "remove openssh-server"
		// and exits 0.
		{"package name ending in a dash", func(imageRecipe *Recipe) { imageRecipe.Packages.Include = []string{"openssh-server-"} }, `trailing "-"`},
		{"shell in locale", func(imageRecipe *Recipe) { imageRecipe.Locale.Lang = "en_US.UTF-8; touch /pwned" }, "locale lang"},
		{"locale without codeset", func(imageRecipe *Recipe) { imageRecipe.Locale.Lang = "en_US" }, "locale lang"},
		{"locale with leading dash", func(imageRecipe *Recipe) { imageRecipe.Locale.Lang = "-x.UTF-8" }, "locale lang"},
		{"timezone with path traversal", func(imageRecipe *Recipe) { imageRecipe.Locale.Timezone = "../../etc/shadow" }, "timezone"},
		{"absolute timezone", func(imageRecipe *Recipe) { imageRecipe.Locale.Timezone = "/etc/passwd" }, "timezone"},
		{"timezone with leading dash", func(imageRecipe *Recipe) { imageRecipe.Locale.Timezone = "-rf" }, "timezone"},
		{"timezone with quote", func(imageRecipe *Recipe) { imageRecipe.Locale.Timezone = "Europe/Ist'anbul" }, "timezone"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			imageRecipe := loadValidRecipe(t)
			testCase.breakRecipe(&imageRecipe)
			problems := Validate(imageRecipe)
			if !strings.Contains(strings.Join(problems, "\n"), testCase.wantMessage) {
				t.Fatalf("Validate = %q, want a problem mentioning %q", problems, testCase.wantMessage)
			}
		})
	}
}

func TestValidateReportsReleaseAndArchSeparately(t *testing.T) {
	imageRecipe := loadValidRecipe(t)
	imageRecipe.Image.Release = "18.04"
	imageRecipe.Image.Arch = "arm64"
	problems := Validate(imageRecipe)
	if len(problems) != 2 {
		t.Fatalf("Validate = %q, want one problem for the release and one for the arch", problems)
	}
	if !strings.Contains(problems[0], "unknown ubuntu release") || !strings.Contains(problems[1], "arm64") {
		t.Fatalf("Validate = %q, want the release problem then the arch problem", problems)
	}
	for _, problem := range problems {
		if strings.Contains(problem, "\n") {
			t.Errorf("each problem should be one line: %q", problem)
		}
	}
}

// TestValidateNamedFamily: a recipe may name its family, and one that names
// none is Ubuntu. An unknown family is one problem: its release and arch
// cannot be checked against a table there is none of.
func TestValidateNamedFamily(t *testing.T) {
	imageRecipe, err := Load(testdataPath("distro.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if imageRecipe.Image.Distro != "ubuntu" {
		t.Fatalf("Image.Distro = %q, want ubuntu", imageRecipe.Image.Distro)
	}
	if problems := Validate(imageRecipe); len(problems) != 0 {
		t.Errorf("Validate(distro = ubuntu) = %q, want none", problems)
	}
	imageRecipe, err = Load(testdataPath("bad-distro.toml"))
	if err != nil {
		t.Fatal(err)
	}
	problems := Validate(imageRecipe)
	if len(problems) != 1 || !strings.Contains(problems[0], `unknown distro: "debian"`) {
		t.Errorf("Validate(distro = debian) = %q, want exactly the unknown distro", problems)
	}
}

func TestValidateAcceptsRealisticValues(t *testing.T) {
	testCases := []struct {
		name      string
		adjust    func(imageRecipe *Recipe, value string)
		goodValue []string
	}{
		{
			name:      "locale",
			adjust:    func(imageRecipe *Recipe, value string) { imageRecipe.Locale.Lang = value },
			goodValue: []string{"en_US.UTF-8", "C.UTF-8", "tr_TR.UTF-8", "de_DE.ISO-8859-1", "en_US.utf8"},
		},
		{
			name:      "timezone",
			adjust:    func(imageRecipe *Recipe, value string) { imageRecipe.Locale.Timezone = value },
			goodValue: []string{"UTC", "Europe/Istanbul", "America/Argentina/Buenos_Aires", "Etc/GMT+3", "Etc/GMT-14"},
		},
		{
			name:      "package",
			adjust:    func(imageRecipe *Recipe, value string) { imageRecipe.Packages.Include = []string{value} },
			goodValue: []string{"g++", "libstdc++6", "python3.12", "xz-utils", "r-base", "c++", "libsigc++-2.0-0v5"},
		},
		{
			name:      "image name",
			adjust:    func(imageRecipe *Recipe, value string) { imageRecipe.Image.Name = value },
			goodValue: []string{"cpp-lab", "Lab_2026.v1", "x"},
		},
		{
			name: "user name",
			adjust: func(imageRecipe *Recipe, value string) {
				imageRecipe.User.Name = value
				imageRecipe.WSL.DefaultUser = ""
			},
			goodValue: []string{"student", "_lab", "ta-2", strings.Repeat("a", 32)},
		},
	}
	for _, testCase := range testCases {
		for _, value := range testCase.goodValue {
			t.Run(testCase.name+" "+value, func(t *testing.T) {
				imageRecipe := loadValidRecipe(t)
				testCase.adjust(&imageRecipe, value)
				if problems := Validate(imageRecipe); len(problems) != 0 {
					t.Errorf("Validate = %q, want no problems", problems)
				}
			})
		}
	}
}

func TestValidateReportsEveryProblem(t *testing.T) {
	// An empty recipe has at least an empty image name, an unknown release
	// and arch, and an empty user name.
	if problems := Validate(Recipe{}); len(problems) < 3 {
		t.Fatalf("Validate(Recipe{}) = %q, want several problems", problems)
	}
}

func TestValidateRecipeWithoutUserSection(t *testing.T) {
	path := writeRecipeFile(t, "[image]\nname = \"lab\"\nrelease = \"24.04\"\narch = \"amd64\"\n")
	imageRecipe, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	problems := Validate(imageRecipe)
	if len(problems) != 1 || !strings.Contains(problems[0], "user name") {
		t.Fatalf("Validate = %q, want exactly one problem, about the missing user name", problems)
	}
}

func TestValidateAllowsOptionalSections(t *testing.T) {
	testCases := []struct {
		name   string
		adjust func(*Recipe)
	}{
		{"empty include", func(imageRecipe *Recipe) { imageRecipe.Packages.Include = nil }},
		// The builder falls back to en_US.UTF-8 and UTC.
		{"omitted locale", func(imageRecipe *Recipe) { imageRecipe.Locale = Locale{} }},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			imageRecipe := loadValidRecipe(t)
			testCase.adjust(&imageRecipe)
			if problems := Validate(imageRecipe); len(problems) != 0 {
				t.Fatalf("Validate = %q, want no problems", problems)
			}
		})
	}
}

// TestDefaultUserMayBeRoot: a WSL recipe may start as root, for tools
// that must run as root; any other account but the recipe's user is still
// refused.
func TestDefaultUserMayBeRoot(t *testing.T) {
	imageRecipe := loadValidRecipe(t)
	imageRecipe.WSL.DefaultUser = RootUser
	if problems := Validate(imageRecipe); len(problems) != 0 {
		t.Errorf("default_user = root: %v", problems)
	}
	if got := DefaultUser(imageRecipe); got != RootUser {
		t.Errorf("DefaultUser = %q, want root", got)
	}
	imageRecipe.WSL.DefaultUser = "someone"
	problems := Validate(imageRecipe)
	if len(problems) != 1 || !strings.Contains(problems[0], "or root") {
		t.Errorf("default_user = someone: %v, want one problem that offers root", problems)
	}
}

func TestDefaultUserFallsBackToUserName(t *testing.T) {
	imageRecipe := Recipe{User: User{Name: "student"}}
	if got := DefaultUser(imageRecipe); got != "student" {
		t.Fatalf("DefaultUser without default_user = %q, want student", got)
	}
	imageRecipe.WSL.DefaultUser = "student"
	if got := DefaultUser(imageRecipe); got != "student" {
		t.Fatalf("DefaultUser with default_user = %q, want student", got)
	}
}

// TestCheckAccountName: the shape of a recipe's user, which import holds a
// name read out of an image to before it reaches a command line. root and
// the base system's accounts have that shape; anything a shell would read
// as more than a word does not.
func TestCheckAccountName(t *testing.T) {
	for _, name := range []string{"student", "root", "www-data", "_apt", "a", strings.Repeat("a", 32)} {
		if err := CheckAccountName(name); err != nil {
			t.Errorf("CheckAccountName(%q) = %v, want nil", name, err)
		}
	}
	for _, name := range []string{"", "Student", "o'neil", "two words", "student\nroot", "$(reboot)", "-u", "1student", strings.Repeat("a", 33)} {
		if err := CheckAccountName(name); err == nil {
			t.Errorf("CheckAccountName(%q) = nil, want an error", name)
		}
	}
	if CheckUserName("root") == nil || CheckUserName("www-data") == nil {
		t.Error("CheckUserName must still refuse root and the base system's accounts")
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	original := loadValidRecipe(t)
	path := filepath.Join(t.TempDir(), "frostroot.toml")
	if err := Save(path, original); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reloaded, original) {
		t.Fatalf("round trip =\n%+v\nwant\n%+v", reloaded, original)
	}
}

// TestValidateFedora: a Fedora recipe names Fedora's packages, capitals
// included, and asks for none of what frostroot builds for Ubuntu only.
func TestValidateFedora(t *testing.T) {
	imageRecipe, err := Load(testdataPath("fedora.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if problems := Validate(imageRecipe); len(problems) != 0 {
		t.Fatalf("Validate(fedora.toml) = %q, want none", problems)
	}
	testCases := []struct {
		name        string
		breakRecipe func(*Recipe)
		wantMessage string
	}{
		{"an Ubuntu release", func(r *Recipe) { r.Image.Release = "24.04" }, `unknown fedora release: "24.04" (known: 44)`},
		{"a shell command for a name", func(r *Recipe) { r.Packages.Include = []string{"git; rm -rf /"} }, "Fedora package names only"},
		{"a group", func(r *Recipe) { r.Packages.Include = []string{"@core"} }, "Fedora package names only"},
		{"a glob", func(r *Recipe) { r.Packages.Include = []string{"python3-*"} }, "Fedora package names only"},
		{"an option", func(r *Recipe) { r.Packages.Include = []string{"--nogpgcheck"} }, "Fedora package names only"},
		{"a space", func(r *Recipe) { r.Packages.Include = []string{"git gcc"} }, "Fedora package names only"},
		{"extra sources", func(r *Recipe) {
			r.Sources = []Source{{Name: "docker", URL: "https://download.docker.com/linux/ubuntu", Key: "docker.asc"}}
		}, "[[sources]] are apt repositories"},
		{"python", func(r *Recipe) { r.Python = &Python{Include: []string{"requests"}} }, "[python] is for Ubuntu recipes so far"},
		{"certificates", func(r *Recipe) { r.Certificates = &Certificates{Include: []string{"corp.pem"}} }, "[certificates] is for Ubuntu recipes so far"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			broken, err := Load(testdataPath("fedora.toml"))
			if err != nil {
				t.Fatal(err)
			}
			testCase.breakRecipe(&broken)
			if problems := strings.Join(Validate(broken), "\n"); !strings.Contains(problems, testCase.wantMessage) {
				t.Errorf("Validate = %q, want a problem mentioning %q", problems, testCase.wantMessage)
			}
		})
	}
	// Ubuntu keeps Debian's rule: no capitals in an apt package name.
	ubuntu := loadValidRecipe(t)
	ubuntu.Packages.Include = []string{"NetworkManager"}
	if problems := strings.Join(Validate(ubuntu), "\n"); !strings.Contains(problems, "apt package names only") {
		t.Errorf("an Ubuntu recipe with a capital in a package name: %q", problems)
	}
}
