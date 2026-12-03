package cli

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"frostroot/internal/builder"
)

// The end of mmdebstrap's output for each trouble, as the bootstrapper's
// error carries it. The lines of apt's own are those the mirrors spec's
// spike 3 and spike 4 recorded with apt 2.8.3; the URLs are the test's.
const (
	unlocatedOutput = "I: installing remaining packages inside the chroot...\n" +
		"E: Unable to locate package frostroot-spike-absent\n" +
		"E: apt-get --yes -oApt::Get::Download-Only=false install failed\n"
	unreachableOutput = "Ign:1 http://archive.ubuntu.com/ubuntu noble InRelease\n" +
		"E: Failed to fetch http://archive.ubuntu.com/ubuntu/dists/noble/InRelease  Could not connect to archive.ubuntu.com:80 (91.189.91.83). - connect (111: Connection refused)\n" +
		"E: apt-get update -oAPT::Status-Fd=<$fd> -oDpkg::Use-Pty=false failed\n"
)

// failingBuild builds the recipe in recipeDir, its mirror's question going
// through client, with a bootstrapper that fails with tail as mmdebstrap's
// output, and returns the exit code and stderr.
func failingBuild(t *testing.T, recipeDir, tail string, client *http.Client) (int, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	bootstrapper := &fakeBootstrapper{runErr: &builder.BootstrapError{Err: errors.New("exit status 25"), Tail: tail}}
	app := newBuildApp(t, recipeDir, bootstrapper, &stdout, &stderr)
	app.IndexClient = client
	exitCode := app.Run([]string{"build", "--plain"})
	return exitCode, stderr.String()
}

// withInternalSource returns recipeDir with internalSourceRecipe's source,
// and its key, added to its recipe.
func withInternalSource(t *testing.T, recipeDir string) string {
	t.Helper()
	recipePath := filepath.Join(recipeDir, "frostroot.toml")
	recipeText, err := os.ReadFile(recipePath)
	if err != nil {
		t.Fatal(err)
	}
	source := "\n[[sources]]\nname = \"corp\"\nurl = \"https://apt.corp.example/internal\"\nkey = \"keys/corp.asc\"\n"
	if err := os.WriteFile(recipePath, append(recipeText, source...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(recipeDir, "keys"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recipeDir, "keys", "corp.asc"), dockerKeyFixture(t), 0o644); err != nil {
		t.Fatal(err)
	}
	return recipeDir
}

// TestAFailedBuildSaysWhatAptMeant: apt's words for what the person can fix
// get a line of frostroot's after them, and exit 1; with a mirror named, no
// line sends the person to name one.
func TestAFailedBuildSaysWhatAptMeant(t *testing.T) {
	mirror := serveMirror(t, pocketsAnswering("noble", "noble-updates", "noble-security"))
	mirrorURL := mirror.URL + "/ubuntu"
	client, _ := newRefusingClient(t, mirror.URL)
	signatureOutput := "Err:3 " + mirrorURL + " noble-security InRelease\n" +
		"  403  Forbidden [IP: 127.0.0.1 3199]\n" +
		"E: Failed to fetch " + mirrorURL + "/dists/noble-security/InRelease  403  Forbidden [IP: 127.0.0.1 3199]\n" +
		"E: The repository '" + mirrorURL + " noble-security InRelease' is not signed.\n"
	testCases := []struct {
		name       string
		mirrored   bool // the recipe names the mirror in [archive]
		withSource bool // the recipe adds an internal source
		tail       string
		wantExit   int
		wantText   string // a line of frostroot's, after apt's output
		dontWant   []string
	}{
		{
			name:     "a package on no repository",
			tail:     unlocatedOutput,
			wantExit: exitUserError,
			wantText: "frostroot: http://archive.ubuntu.com/ubuntu does not have: frostroot-spike-absent\n",
		},
		{
			name:       "a package on neither the archive nor a source",
			withSource: true,
			tail:       unlocatedOutput,
			wantExit:   exitUserError,
			wantText:   "frostroot: neither http://archive.ubuntu.com/ubuntu nor the recipe's sources have: frostroot-spike-absent\n",
		},
		{
			name:     "a package not on the mirror",
			mirrored: true,
			tail:     unlocatedOutput,
			wantExit: exitUserError,
			wantText: "frostroot: the mirror does not have: frostroot-spike-absent\n",
		},
		{
			name:       "a package on neither the mirror nor a source",
			mirrored:   true,
			withSource: true,
			tail:       unlocatedOutput,
			wantExit:   exitUserError,
			wantText:   "frostroot: neither the mirror nor the recipe's sources have: frostroot-spike-absent\n",
		},
		{
			name:     "no mirror named and the archive unreachable",
			tail:     unreachableOutput,
			wantExit: exitBuildFailed,
			wantText: "frostroot: could not fetch from http://archive.ubuntu.com/ubuntu. If this network has its own mirror of Ubuntu, name it once: frostroot edit --mirror URL\n",
		},
		{
			name:     "a mirror named and a fetch failed",
			mirrored: true,
			tail:     unreachableOutput,
			wantExit: exitBuildFailed,
			dontWant: []string{"--mirror", "could not fetch from"},
		},
		{
			name:     "a failed fetch, then is not signed, for one pocket",
			mirrored: true,
			tail:     signatureOutput,
			wantExit: exitBuildFailed,
			dontWant: []string{"not signed with", "--mirror", "could not fetch from"},
		},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			recipeDir := archiveRecipeDir(t, "")
			if testCase.mirrored {
				recipeDir = archiveRecipeDir(t, mirrorURL)
			}
			if testCase.withSource {
				withInternalSource(t, recipeDir)
			}
			exitCode, stderr := failingBuild(t, recipeDir, testCase.tail, client)
			if exitCode != testCase.wantExit {
				t.Errorf("exit code = %d, want %d", exitCode, testCase.wantExit)
			}
			tailAt := strings.Index(stderr, "--- last lines of mmdebstrap output ---")
			if tailAt < 0 {
				t.Fatalf("apt's own output is not printed:\n%s", stderr)
			}
			if testCase.wantText != "" && !strings.Contains(stderr[tailAt:], testCase.wantText) {
				t.Errorf("stderr lacks %q after apt's output:\n%s", testCase.wantText, stderr)
			}
			for _, unwanted := range testCase.dontWant {
				if strings.Contains(stderr[tailAt+len(testCase.tail):], unwanted) {
					t.Errorf("stderr says %q after apt's output:\n%s", unwanted, stderr)
				}
			}
			if !strings.Contains(stderr, "work directory kept at") {
				t.Errorf("stderr does not name the kept work directory:\n%s", stderr)
			}
		})
	}
}

// TestAFailedDiskBuildIsToldToRetryWithMirror: a disk image is not built
// from the recipe's mirror yet, so naming one in the recipe is no advice for
// it; --mirror with a faithful copy still is.
func TestAFailedDiskBuildIsToldToRetryWithMirror(t *testing.T) {
	exitCode, stderr := failingBuild(t, newRecipeDir(t, "disk.toml"), unreachableOutput, nil)
	if exitCode != exitBuildFailed {
		t.Errorf("exit code = %d, want %d", exitCode, exitBuildFailed)
	}
	if !strings.Contains(stderr, "; check the network, or retry with --mirror URL\n") || strings.Contains(stderr, "edit --mirror") {
		t.Errorf("stderr:\n%s", stderr)
	}
}
