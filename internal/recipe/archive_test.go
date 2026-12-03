package recipe

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRecipeWithArchive(t *testing.T) {
	imageRecipe, err := Load(testdataPath("archive.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := imageRecipe.ArchiveURL(), "http://mirror.corp.example:8081/artifactory/ubuntu_remote"; got != want {
		t.Errorf("ArchiveURL() = %q, want %q", got, want)
	}
	if problems := Validate(imageRecipe); len(problems) != 0 {
		t.Errorf("Validate = %q, want no problems", problems)
	}
	if (Recipe{}).ArchiveURL() != "" {
		t.Error("a recipe without [archive] names no mirror")
	}
}

// TestArchiveProblems: [archive] url is held to the rule of a source's URL,
// and a recipe that cannot be built from a mirror says so.
func TestArchiveProblems(t *testing.T) {
	base, err := Load(testdataPath("archive.toml"))
	if err != nil {
		t.Fatal(err)
	}
	testCases := []struct {
		name     string
		change   func(imageRecipe *Recipe)
		wantText string
	}{
		{name: "credentials", change: func(r *Recipe) { r.Archive.URL = "http://deploy:s3cret@mirror.corp.example/ubuntu" }, wantText: "archive: invalid source url \"http://REDACTED@mirror.corp.example/ubuntu\" (it carries credentials"},
		{name: "a query", change: func(r *Recipe) { r.Archive.URL = "http://mirror.corp.example/ubuntu?token=s3cret" }, wantText: "archive: invalid source url"},
		{name: "not http", change: func(r *Recipe) { r.Archive.URL = "file:///srv/mirror" }, wantText: "archive: invalid source url"},
		{name: "empty", change: func(r *Recipe) { r.Archive.URL = "" }, wantText: "archive: invalid source url"},
		{name: "fedora", change: func(r *Recipe) { r.Image.Distro, r.Image.Release = "fedora", "44" }, wantText: "[archive] names a mirror of Ubuntu's archive, for Ubuntu recipes"},
		{name: "disk", change: func(r *Recipe) { r.Image.Target, r.WSL, r.Disk = TargetDisk, WSL{}, &Disk{} }, wantText: "[archive] is for WSL recipes so far: a disk image cannot yet be built from the recipe's mirror. Remove [archive], and build with frostroot build --mirror URL"},
		{name: "a source on the mirror", change: func(r *Recipe) {
			r.Sources = []Source{{Name: "again", URL: "http://mirror.corp.example:8081/artifactory/ubuntu_remote/", Suite: "noble-updates", Key: "keys/again.asc"}}
		}, wantText: "sources[0]: http://mirror.corp.example:8081/artifactory/ubuntu_remote noble-updates is the mirror [archive] names"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			imageRecipe := base
			archive := *base.Archive
			imageRecipe.Archive = &archive
			testCase.change(&imageRecipe)
			problems := strings.Join(Validate(imageRecipe), "\n")
			if !strings.Contains(problems, testCase.wantText) {
				t.Errorf("Validate =\n%s\nwant a problem saying %q", problems, testCase.wantText)
			}
			if strings.Contains(problems, "s3cret") {
				t.Errorf("Validate quotes the secret:\n%s", problems)
			}
		})
	}
}

// TestASourceOnUbuntusArchiveIsNotTheMirrors: with [archive], the archive a
// source may not repeat is the mirror, so Ubuntu's own URL is any source's.
func TestASourceOnUbuntusArchiveIsNotTheMirrors(t *testing.T) {
	imageRecipe, err := Load(testdataPath("archive.toml"))
	if err != nil {
		t.Fatal(err)
	}
	imageRecipe.Sources = []Source{{Name: "upstream", URL: "http://archive.ubuntu.com/ubuntu", Suite: "noble-backports", Key: "keys/upstream.asc"}}
	if problems := Validate(imageRecipe); len(problems) != 0 {
		t.Errorf("Validate = %q, want no problems", problems)
	}
}

// TestARecipeWithoutArchiveSavesNoTable: the table is a pointer, so a recipe
// that names no mirror is written without one.
func TestARecipeWithoutArchiveSavesNoTable(t *testing.T) {
	imageRecipe, err := Load(testdataPath("valid.toml"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "frostroot.toml")
	if err := Save(path, imageRecipe); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(saved, []byte("archive")) {
		t.Errorf("a recipe without [archive] was saved with one:\n%s", saved)
	}
}
