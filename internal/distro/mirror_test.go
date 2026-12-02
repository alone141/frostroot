package distro

import (
	"slices"
	"testing"
)

func TestUnverifiedSourceLines(t *testing.T) {
	noble, err := Lookup("24.04", SupportedArch)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := noble.Pockets(), []string{"noble", "noble-updates", "noble-security"}; !slices.Equal(got, want) {
		t.Errorf("Pockets() = %q, want %q", got, want)
	}
	const mirrorURL = "http://mirror.corp.example/ubuntu"
	testCases := []struct {
		name    string
		pockets []string
		want    []string
	}{
		{name: "three pockets", pockets: noble.Pockets(), want: []string{
			"deb [trusted=yes] http://mirror.corp.example/ubuntu noble main restricted universe multiverse",
			"deb [trusted=yes] http://mirror.corp.example/ubuntu noble-updates main restricted universe multiverse",
			"deb [trusted=yes] http://mirror.corp.example/ubuntu noble-security main restricted universe multiverse",
		}},
		{name: "the release's own only", pockets: []string{"noble"}, want: []string{
			"deb [trusted=yes] http://mirror.corp.example/ubuntu noble main restricted universe multiverse",
		}},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := noble.UnverifiedSourceLines(mirrorURL, testCase.pockets); !slices.Equal(got, testCase.want) {
				t.Errorf("UnverifiedSourceLines = %q, want %q", got, testCase.want)
			}
		})
	}
	// The lines of an archive the keyring checks are what they were.
	if got, want := noble.SourceLines(mirrorURL)[2], "deb http://mirror.corp.example/ubuntu noble-security main restricted universe multiverse"; got != want {
		t.Errorf("SourceLines()[2] = %q, want %q", got, want)
	}
}
