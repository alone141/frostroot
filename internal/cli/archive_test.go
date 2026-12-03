package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"frostroot/internal/form"
	"frostroot/internal/index/indextest"
	"frostroot/internal/recipe"
	"frostroot/internal/sources"
	"frostroot/internal/tui"
)

// commentedArchive and commentedSource are what the template writes in place
// of [archive] and [[sources]] when an Ubuntu recipe has neither, so that
// the way to name a network's own mirror and repository is in the file.
const (
	commentedArchive = "\n# On a network with its own mirror of Ubuntu's archive, name it once, here\n" +
		"# or with frostroot edit --mirror URL, and every command uses it:\n" +
		"# [archive]\n" +
		"# url = \"http://mirror.corp.example/ubuntu\"\n"
	commentedSource = "\n# An apt repository of your own goes in [[sources]], with its signing key\n" +
		"# saved as a file next to this recipe:\n" +
		"# [[sources]]\n" +
		"# name = \"corp\"\n" +
		"# url = \"https://apt.corp.example/internal\"\n" +
		"# key = \"keys/corp.gpg\"\n"
)

// TestRenderRecipeWritesTheArchive: [archive] is written, and the rendered
// recipe parses back to the same one, which writeRecipe insists on.
func TestRenderRecipeWritesTheArchive(t *testing.T) {
	imageRecipe, err := recipe.Load(testdataPath("archive.toml"))
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := renderRecipe(imageRecipe)
	if err != nil {
		t.Fatal(err)
	}
	if want := "\n[archive]\n"; !strings.Contains(rendered, want) || !strings.Contains(rendered, "url = \""+imageRecipe.ArchiveURL()+"\"\n") {
		t.Errorf("the rendered recipe lacks its [archive]:\n%s", rendered)
	}
	if strings.Contains(rendered, "# [archive]") {
		t.Errorf("a recipe that names a mirror needs no commented one:\n%s", rendered)
	}
	recipeDir := t.TempDir()
	if err := writeRecipe(recipeDir+"/frostroot.toml", imageRecipe, false); err != nil {
		t.Fatal(err)
	}
}

// TestRenderRecipeWithoutArchive: a recipe that names no mirror is written
// with no [archive] table, and with the two commented examples after what it
// always had; a Fedora recipe gets neither, and a disk recipe no mirror.
func TestRenderRecipeWithoutArchive(t *testing.T) {
	valid, err := recipe.Load(testdataPath("valid.toml"))
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := renderRecipe(valid)
	if err != nil {
		t.Fatal(err)
	}
	if want := validRecipeRendered + commentedArchive + commentedSource; rendered != want {
		t.Errorf("rendered valid.toml as\n%s\nwant\n%s", rendered, want)
	}
	withSources, err := recipe.Load(testdataPath("sources.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if rendered, err := renderRecipe(withSources); err != nil || !strings.Contains(rendered, commentedArchive) || strings.Contains(rendered, "# [[sources]]") {
		t.Errorf("a recipe with sources gets the commented mirror and no commented source (%v):\n%s", err, rendered)
	}
	for fixture, wantText := range map[string]string{"fedora.toml": "", "disk.toml": commentedSource} {
		imageRecipe, err := recipe.Load(testdataPath(fixture))
		if err != nil {
			t.Fatal(err)
		}
		rendered, err := renderRecipe(imageRecipe)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(rendered, "[archive]") || (wantText == "") != !strings.Contains(rendered, "# [[sources]]") || (wantText != "" && !strings.Contains(rendered, wantText)) {
			t.Errorf("%s rendered as:\n%s", fixture, rendered)
		}
	}
}

// validRecipeRendered is testdata/valid.toml as the template wrote it before
// there was an [archive], byte for byte: the commented examples follow it,
// and nothing in it changes.
const validRecipeRendered = `# frostroot recipe: the image you want. Edit it, then run: frostroot build
#
# Versions do not belong here. frostroot build writes the exact version of
# every installed package to frostroot.lock; commit both files.

[image]
name = "cpp-lab"  # file name of the tarball and name of the WSL distro
# 20.04 | 22.04 | 24.04 | 26.04. 20.04 is past standard support: its
# packages carry known security vulnerabilities that only Ubuntu Pro fixes.
release = "22.04"
arch = "amd64"  # the only architecture in v1

[user]
name = "student"
sudo = true  # passwordless sudo: this is a lab image, not a hardened server

[wsl]
systemd = true
default_user = "student"

[locale]
lang = "en_US.UTF-8"
timezone = "UTC"  # kept under WSL instead of following Windows

[packages]
# apt package names, exactly as you would pass them to apt install.
# Dependencies and Recommends come along automatically.
include = ["git", "build-essential", "cmake"]
`

// TestUsageSaysWhatTheMirrorIs: the commands that write, read and build
// from [archive] say so in their usage, and capture, which writes none,
// does not claim to.
func TestUsageSaysWhatTheMirrorIs(t *testing.T) {
	wantByCommand := map[string][]string{
		"init":    {"as [archive] url", "no signature on it is checked", "save each at the path", "frostroot.toml as [archive] url, which every later command uses"},
		"edit":    {"as [archive] url", "the mirror the recipe's [archive] names"},
		"build":   {"With [archive] in the recipe", "mirror_unverified", "or of the recipe's [archive] url"},
		"capture": {"fetch the package index from this archive"},
	}
	for command, wantTexts := range wantByCommand {
		var usage bytes.Buffer
		app := App{Stdout: io.Discard, Stderr: &usage, RecipeDir: t.TempDir(), ReadFile: noHostFile}
		if exitCode := app.Run([]string{command, "--help"}); exitCode != exitSuccess {
			t.Errorf("%s --help: exit %d", command, exitCode)
		}
		for _, wantText := range wantTexts {
			if !strings.Contains(usage.String(), wantText) {
				t.Errorf("%s --help lacks %q:\n%s", command, wantText, usage.String())
			}
		}
		if command == "capture" && strings.Contains(usage.String(), "[archive]") {
			t.Errorf("capture --help speaks of [archive], which it never writes:\n%s", usage.String())
		}
	}
}

// archiveRecipeDir returns a recipe directory holding testdata/archive.toml
// with its [archive] url replaced by mirrorURL, or without [archive] when
// mirrorURL is "".
func archiveRecipeDir(t *testing.T, mirrorURL string) string {
	t.Helper()
	recipeDir := newRecipeDir(t, "archive.toml")
	recipePath := filepath.Join(recipeDir, "frostroot.toml")
	recipeText, err := os.ReadFile(recipePath)
	if err != nil {
		t.Fatal(err)
	}
	const fixtureLines = "\n[archive]\nurl = \"http://mirror.corp.example:8081/artifactory/ubuntu_remote\"\n"
	replacement := ""
	if mirrorURL != "" {
		replacement = "\n[archive]\nurl = \"" + mirrorURL + "\"\n"
	}
	updatedText := strings.Replace(string(recipeText), fixtureLines, replacement, 1)
	if updatedText == string(recipeText) {
		t.Fatal("fixture has no [archive] to replace")
	}
	if err := os.WriteFile(recipePath, []byte(updatedText), 0o644); err != nil {
		t.Fatal(err)
	}
	return recipeDir
}

// TestInitWritesTheMirrorIntoTheRecipe: init --mirror names the mirror
// once, in the recipe, for a WSL recipe; a disk recipe is not built from
// one yet, and takes only its form's index from it, as before.
func TestInitWritesTheMirrorIntoTheRecipe(t *testing.T) {
	const mirrorURL = "http://mirror.corp.example/ubuntu"
	recipeDir := t.TempDir()
	if exitCode, _, stderr := runInitWithAnswers(recipeDir, nil, "--plain", "--mirror", mirrorURL); exitCode != exitSuccess {
		t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr)
	}
	if got := loadWrittenRecipe(t, recipeDir).ArchiveURL(); got != mirrorURL {
		t.Errorf("archive url = %q, want %q", got, mirrorURL)
	}
	diskDir := t.TempDir()
	if exitCode, _, stderr := runInitWithAnswers(diskDir, nil, "--plain", "--target", "disk", "--mirror", mirrorURL); exitCode != exitSuccess {
		t.Fatalf("disk: exit code = %d; stderr:\n%s", exitCode, stderr)
	}
	if got := loadWrittenRecipe(t, diskDir).Archive; got != nil {
		t.Errorf("a disk recipe has [archive] %+v", got)
	}
}

// TestEditReadsAndWritesTheMirror: edit takes its index from the mirror the
// recipe names, and --mirror names another one in its place; with the
// refusing client, nothing else is asked.
func TestEditReadsAndWritesTheMirror(t *testing.T) {
	recipeMirror := indextest.Serve(t, "noble", noblePackages)
	flagMirror := indextest.Serve(t, "noble", noblePackages)
	testCases := []struct {
		name        string
		inRecipe    string
		flag        string
		wantArchive string
		wantAsked   *indextest.Archive
	}{
		{name: "recipe", inRecipe: recipeMirror.URL, wantArchive: recipeMirror.URL, wantAsked: recipeMirror},
		{name: "flag", flag: flagMirror.URL, wantArchive: flagMirror.URL, wantAsked: flagMirror},
		{name: "both", inRecipe: recipeMirror.URL, flag: flagMirror.URL, wantArchive: flagMirror.URL, wantAsked: flagMirror},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			recipeDir := archiveRecipeDir(t, testCase.inRecipe)
			client, _ := newRefusingClient(t, recipeMirror.URL, flagMirror.URL)
			recipeBefore, flagBefore := recipeMirror.Requests(), flagMirror.Requests()
			var stderr bytes.Buffer
			app := App{
				Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: &stderr, RecipeDir: recipeDir, ReadFile: noHostFile,
				IsTerminal:  terminalChecker(true),
				Getenv:      environmentWith(map[string]string{"TERM": "xterm-256color", "XDG_CACHE_HOME": t.TempDir()}),
				IndexClient: client,
				KeyClient:   sources.HTTPClient{Client: client},
			}
			// The form opens the packages' index, as a person reaching the
			// picker would, and then takes the answers it was given.
			app.runForm = func(ctx context.Context, fields []form.Field, initial form.Values, _ tui.PreviewFunc, _ io.Reader, _ io.Writer) (form.Values, error) {
				for _, field := range fields {
					if field.OpenIndex != nil && field.Key == form.KeyOtherPackages && field.Sourced {
						if _, err := field.OpenIndex(ctx, form.IndexRequestFor(initial), nil); err != nil {
							t.Errorf("opening the index: %v", err)
						}
					}
				}
				return initial, nil
			}
			args := []string{"edit"}
			if testCase.flag != "" {
				args = append(args, "--mirror", testCase.flag)
			}
			if exitCode := app.Run(args); exitCode != exitSuccess {
				t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr.String())
			}
			if got := loadWrittenRecipe(t, recipeDir).ArchiveURL(); got != testCase.wantArchive {
				t.Errorf("archive url = %q, want %q", got, testCase.wantArchive)
			}
			asked := map[*indextest.Archive]int{recipeMirror: recipeMirror.Requests() - recipeBefore, flagMirror: flagMirror.Requests() - flagBefore}
			for archive, requests := range asked {
				if (archive == testCase.wantAsked) != (requests > 0) {
					t.Errorf("%s was asked %d times; want only %s asked", archive.URL, requests, testCase.wantAsked.URL)
				}
			}
		})
	}
}

// TestBuildUsesTheRecipesMirror: build installs from the mirror the recipe
// names, and --mirror replaces it for one build.
func TestBuildUsesTheRecipesMirror(t *testing.T) {
	everyPocket := pocketsAnswering("noble", "noble-updates", "noble-security")
	recipeServer, flagServer := serveMirror(t, everyPocket), serveMirror(t, everyPocket)
	recipeMirror, flagMirror := recipeServer.URL+"/ubuntu", flagServer.URL+"/ubuntu"
	testCases := []struct {
		name, inRecipe, flag, want string
	}{
		{name: "neither", want: "http://archive.ubuntu.com/ubuntu"},
		{name: "recipe", inRecipe: recipeMirror, want: recipeMirror},
		{name: "flag", flag: flagMirror, want: flagMirror},
		{name: "both", inRecipe: recipeMirror, flag: flagMirror, want: flagMirror},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			if testCase.want != "http://archive.ubuntu.com/ubuntu" {
				skipWhereAListFileCannotNameAPort(t)
			}
			var stdout, stderr bytes.Buffer
			bootstrapper := &fakeBootstrapper{}
			app := newBuildApp(t, archiveRecipeDir(t, testCase.inRecipe), bootstrapper, &stdout, &stderr)
			app.IndexClient, _ = newRefusingClient(t, recipeServer.URL, flagServer.URL)
			args := []string{"build", "--plain"}
			if testCase.flag != "" {
				args = append(args, "--mirror", testCase.flag)
			}
			if exitCode := app.Run(args); exitCode != exitSuccess {
				t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr.String())
			}
			if !strings.Contains(stderr.String(), "· "+testCase.want+"\n") {
				t.Errorf("the build does not say it installs from %s:\n%s", testCase.want, stderr.String())
			}
			for _, line := range bootstrapper.lastSpec.SourceLines {
				if !strings.Contains(line, " "+testCase.want+" noble") {
					t.Errorf("source line %q is not %s's", line, testCase.want)
				}
			}
			// The mirror the recipe names is used unverified, and the build
			// says so on stderr, as information: it exits 0.
			unverifiedLine := "frostroot: archive: " + testCase.want + ", used unverified (frostroot.toml names no key for it)\n"
			if said := strings.Contains(stderr.String(), unverifiedLine); said != (testCase.inRecipe != "") {
				t.Errorf("stderr says %q: %v, want %v:\n%s", unverifiedLine, said, testCase.inRecipe != "", stderr.String())
			}
			if strings.Contains(stdout.String(), "unverified") {
				t.Errorf("stdout carries the unverified line:\n%s", stdout.String())
			}
		})
	}
}
