package form

import (
	"path/filepath"
	"strings"
	"testing"

	"frostroot/internal/distro"
	"frostroot/internal/recipe"
)

// TestEditKeepsTheArchive: [archive] has no question, so the form carries
// it hidden and gives back what the recipe had, as it does [python]
// index_url.
func TestEditKeepsTheArchive(t *testing.T) {
	imageRecipe, err := recipe.Load(filepath.Join("..", "..", "testdata", "archive.toml"))
	if err != nil {
		t.Fatal(err)
	}
	values := FromRecipe(imageRecipe)
	if got := ToRecipe(values).ArchiveURL(); got != imageRecipe.ArchiveURL() {
		t.Errorf("archive url after a round trip = %q, want %q", got, imageRecipe.ArchiveURL())
	}
	if summary := Summary(values); !strings.Contains(summary, "Archive   "+imageRecipe.ArchiveURL()+", used unverified\n") || !strings.Contains(summary, "Sources   the archive's mirror only") {
		t.Errorf("the summary does not name the mirror:\n%s", summary)
	}
	for _, field := range Fields(noHost) {
		if field.Key == KeyArchiveURL {
			t.Errorf("%s is a question; the mirror is carried, not asked", KeyArchiveURL)
		}
	}
}

// TestARecipeWithoutArchiveGetsNone: answers that name no mirror make a
// recipe without the table, and a summary as it was.
func TestARecipeWithoutArchiveGetsNone(t *testing.T) {
	values := Defaults(noHost)
	if got := ToRecipe(values).Archive; got != nil {
		t.Errorf("Archive = %+v, want none", got)
	}
	if summary := Summary(values); strings.Contains(summary, "Archive") || !strings.Contains(summary, "Sources   Ubuntu's archive only") {
		t.Errorf("summary:\n%s", summary)
	}
}

// TestOnlyAnUbuntuWSLRecipeKeepsTheArchive: a Fedora recipe has no mirror
// of Ubuntu's archive to name, and a disk image is not built from one yet;
// the answer is carried through the switch and comes back with the switch
// back.
func TestOnlyAnUbuntuWSLRecipeKeepsTheArchive(t *testing.T) {
	values := Defaults(noHost)
	values[KeyArchiveURL] = "http://mirror.corp.example/ubuntu"
	fedora := ForFamily(values, distro.Fedora)
	if got := ToRecipe(fedora).Archive; got != nil {
		t.Errorf("a Fedora recipe has [archive] %+v", got)
	}
	disk := values.Clone()
	disk[KeyTarget] = recipe.TargetDisk
	if got := ToRecipe(disk).Archive; got != nil {
		t.Errorf("a disk recipe has [archive] %+v", got)
	}
	back := ForFamily(fedora, distro.Ubuntu)
	if got := ToRecipe(back).ArchiveURL(); got != "http://mirror.corp.example/ubuntu" {
		t.Errorf("after switching back, archive url = %q", got)
	}
}
