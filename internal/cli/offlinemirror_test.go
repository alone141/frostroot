package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"frostroot/internal/recipe"
)

// TestBuildOfflineOfAMirrorsLockSaysItIsUnverified: a lock of the recipe's
// mirror, with the one pocket it had, rebuilds offline, and the build says
// again that the mirror is used unverified, as information.
func TestBuildOfflineOfAMirrorsLockSaysItIsUnverified(t *testing.T) {
	skipWhereAListFileCannotNameAPort(t)
	mirror := serveMirror(t, pocketsAnswering("noble"))
	mirrorURL := mirror.URL + "/ubuntu"
	recipeDir := archiveRecipeDir(t, mirrorURL)
	var stdout, stderr bytes.Buffer
	app := newBuildApp(t, recipeDir, &fakeBootstrapper{}, &stdout, &stderr)
	app.IndexClient, _ = newRefusingClient(t, mirror.URL)
	if exitCode := app.Run([]string{"build", "--plain"}); exitCode != exitSuccess {
		t.Fatalf("online build: exit code = %d; stderr:\n%s", exitCode, stderr.String())
	}
	lock := vendorFakePool(t, recipeDir)
	if !lock.MirrorUnverified || len(lock.Sources) != 1 {
		t.Fatalf("the lock records unverified %v, sources %q", lock.MirrorUnverified, lock.Sources)
	}
	requestsBefore := mirror.requests.Load()

	stdout.Reset()
	stderr.Reset()
	bootstrapper := &fakeBootstrapper{}
	app = newBuildApp(t, recipeDir, bootstrapper, &stdout, &stderr)
	app.IndexClient, _ = newRefusingClient(t)
	if exitCode := app.Run([]string{"build", "--plain", "--offline"}); exitCode != exitSuccess {
		t.Fatalf("offline build: exit code = %d; stderr:\n%s", exitCode, stderr.String())
	}
	if want := "frostroot: archive: " + mirrorURL + ", used unverified (frostroot.toml names no key for it)\n"; !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr lacks %q:\n%s", want, stderr.String())
	}
	if mirror.requests.Load() != requestsBefore {
		t.Error("an offline build asked the mirror")
	}
}

// TestVendorFetchesAnUnverifiedMirrorsLock: vendor needs nothing of the
// mirror's terms: it fetches from the lock's mirror and checks every file
// against the lock, as for any lock.
func TestVendorFetchesAnUnverifiedMirrorsLock(t *testing.T) {
	fixture := newVendorFixture(t)
	fixture.lock.MirrorUnverified = true
	fixture.lock.Sources = []string{"deb [trusted=yes] " + fixture.server.URL + " noble main universe"}
	fixture.saveLock(t)
	var stdout, stderr bytes.Buffer
	if exitCode := newVendorApp(fixture, &stdout, &stderr).Run([]string{"vendor"}); exitCode != exitSuccess {
		t.Fatalf("exit code = %d; stderr:\n%s", exitCode, stderr.String())
	}
	if !strings.Contains(stdout.String(), "into vendor/debs: 2 downloaded.") {
		t.Errorf("stdout:\n%s", stdout.String())
	}
	lock, err := recipe.LoadLock(filepath.Join(fixture.recipeDir, "frostroot.lock"))
	if err != nil || !lock.MirrorUnverified {
		t.Errorf("the lock after vendor: %+v, %v", lock, err)
	}
	if _, err := os.Stat(filepath.Join(fixture.poolDir(), "curl_1_amd64.deb")); err != nil {
		t.Error(err)
	}
}
