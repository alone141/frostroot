package cli

import (
	"strings"
	"testing"

	"frostroot/internal/recipe"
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
