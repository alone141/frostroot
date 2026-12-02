//go:build integration

package builder

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"frostroot/internal/deb/debtest"
	"frostroot/internal/recipe"
)

// localPackageName is the one package the test's own repository offers.
const localPackageName = "frostroot-hello"

// TestIntegrationSourceFromALocalRepository builds a real image with one
// package from an apt repository of the test's own, signed with a key made
// for it and served on loopback, as an organisation's internal repository
// is on a network with no route out. It is the only test that builds from a
// [[sources]] entry: the lock must name the repository with its key's
// digest, and the package with the repository it came from; the image must
// hold the package, the key and the line that names both.
//
// Needs what TestIntegrationNobleTiny needs, plus gpg.
func TestIntegrationSourceFromALocalRepository(t *testing.T) {
	skipUnlessMmdebstrapAvailable(t)
	if _, err := exec.LookPath("gpg"); err != nil {
		t.Skip("gpg not installed")
	}
	// apt sends even a loopback request through a proxy the environment
	// names unless no_proxy says otherwise (the mirrors spec's spike 4), and
	// mmdebstrap's apt has the host's environment.
	for _, name := range []string{"no_proxy", "NO_PROXY"} {
		t.Setenv(name, strings.TrimPrefix(os.Getenv(name)+",127.0.0.1", ","))
	}
	cacheHome, err := os.MkdirTemp("/var/tmp", "frostroot-integration-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cacheHome, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(cacheHome) })

	repositoryDir := t.TempDir()
	debPath, publicKey := writeSignedRepository(t, repositoryDir, "noble")
	server := httptest.NewServer(http.FileServer(http.Dir(repositoryDir)))
	t.Cleanup(server.Close)

	recipeDir := t.TempDir()
	keyPath := filepath.Join(recipeDir, "keys", "local.gpg")
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, publicKey, 0o644); err != nil {
		t.Fatal(err)
	}
	imageRecipe := recipe.Recipe{
		Image:    recipe.Image{Name: "local", Release: "24.04", Arch: "amd64"},
		User:     recipe.User{Name: "student", Sudo: true},
		WSL:      recipe.WSL{Systemd: true, DefaultUser: "student"},
		Locale:   recipe.Locale{Lang: "en_US.UTF-8", Timezone: "UTC"},
		Packages: recipe.Packages{Include: []string{localPackageName}},
		Sources:  []recipe.Source{{Name: "local", URL: server.URL, Key: "keys/local.gpg"}},
	}
	if problems := recipe.Validate(imageRecipe); len(problems) != 0 {
		t.Fatal(problems)
	}
	builder := Builder{Bootstrapper: &Mmdebstrap{}}
	result, err := builder.Build(context.Background(), imageRecipe, Options{
		RecipeDir: recipeDir,
		GOOS:      "linux",
		Getenv:    fakeEnvironment(map[string]string{"XDG_CACHE_HOME": cacheHome}),
		HoldRoot:  t.TempDir(),
		Progress:  &testLogProgress{t: t},
	})
	if err != nil {
		t.Fatal(err)
	}

	lock, err := recipe.LoadLock(result.LockPath)
	if err != nil {
		t.Fatal(err)
	}
	wantRepository := recipe.LockRepository{Name: "local", URL: server.URL, Suite: "noble", Components: []string{"main"}, KeySHA256: sha256Hex(string(publicKey))}
	if len(lock.Repositories) != 1 || !lockRepositoryEqual(lock.Repositories[0], wantRepository) {
		t.Errorf("Repositories = %+v, want %+v", lock.Repositories, wantRepository)
	}
	debBytes, err := os.ReadFile(debPath)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, locked := range lock.Packages {
		if locked.Name != localPackageName {
			if locked.Source != "" {
				t.Errorf("%s is locked from %q, want the archive", locked.Name, locked.Source)
			}
			continue
		}
		found = true
		wantFilename, _ := filepath.Rel(repositoryDir, debPath)
		if locked.Source != "local" || locked.Version != "1.0" || locked.Filename != filepath.ToSlash(wantFilename) || locked.SHA256 != sha256Hex(string(debBytes)) || locked.Size != int64(len(debBytes)) {
			t.Errorf("the lock records %+v, want version 1.0 from source local at %s with the file's digest", locked, wantFilename)
		}
	}
	if !found {
		t.Errorf("the lock has no %s", localPackageName)
	}
	wantLine := "deb [signed-by=/etc/apt/keyrings/frostroot-local.gpg] " + server.URL + " noble main"
	if len(lock.Sources) != 4 || lock.Sources[3] != wantLine {
		t.Errorf("Sources = %q, want the three pockets and %q", lock.Sources, wantLine)
	}

	image := readTarball(t, result.TarballPath)
	if hello := image.entries["usr/bin/"+localPackageName]; hello == nil || hello.Mode&0o111 == 0 {
		t.Errorf("the image lacks the repository's program: %+v", hello)
	}
	if keyring := image.entries["etc/apt/keyrings/frostroot-local.gpg"]; keyring == nil || keyring.Size == 0 {
		t.Errorf("the image lacks the repository's key: %+v", keyring)
	}
	if sourcesList := image.fileContent(t, "etc/apt/sources.list"); !strings.Contains(sourcesList, wantLine+"\n") {
		t.Errorf("the image's sources.list lacks %q:\n%s", wantLine, sourcesList)
	}
}

// lockRepositoryEqual reports whether two locked repositories are the same.
func lockRepositoryEqual(left, right recipe.LockRepository) bool {
	return left.Name == right.Name && left.URL == right.URL && left.Suite == right.Suite && slices.Equal(left.Components, right.Components) && left.KeySHA256 == right.KeySHA256
}

// writeSignedRepository makes repositoryDir an apt repository of suite with
// one component, main, holding localPackageName, its InRelease signed with
// a key made for the test, and returns the package's path and the public
// key, as a binary key file.
func writeSignedRepository(t *testing.T, repositoryDir, suite string) (debPath string, publicKey []byte) {
	t.Helper()
	poolDir := filepath.Join(repositoryDir, "pool", "main", "f", localPackageName)
	if err := os.MkdirAll(poolDir, 0o755); err != nil {
		t.Fatal(err)
	}
	debPath = filepath.Join(poolDir, localPackageName+"_1.0_amd64.deb")
	control := debtest.Control(localPackageName, "1.0", "amd64")
	deb := debtest.WriteAr([]debtest.ArMember{
		{Name: "debian-binary", Data: []byte("2.0\n")},
		{Name: "control.tar.gz", Data: debtest.Compress(t, ".gz", debtest.WriteTar(t, map[string]string{"control": control}))},
		{Name: "data.tar.gz", Data: debtest.Compress(t, ".gz", programTar(t, "usr/bin/"+localPackageName, "#!/bin/sh\necho hello from the local repository\n"))},
	})
	if err := os.WriteFile(debPath, deb, 0o644); err != nil {
		t.Fatal(err)
	}
	relativeDebPath, err := filepath.Rel(repositoryDir, debPath)
	if err != nil {
		t.Fatal(err)
	}
	packages := fmt.Sprintf("%sSection: misc\nFilename: %s\nSize: %d\nSHA256: %s\n\n", control, filepath.ToSlash(relativeDebPath), len(deb), sha256Hex(string(deb)))
	suiteDir := filepath.Join(repositoryDir, "dists", suite)
	packagesPath := filepath.Join(suiteDir, "main", "binary-amd64", "Packages")
	if err := os.MkdirAll(filepath.Dir(packagesPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(packagesPath, []byte(packages), 0o644); err != nil {
		t.Fatal(err)
	}
	release := fmt.Sprintf("Origin: frostroot-test\nLabel: frostroot-test\nSuite: %s\nCodename: %s\nDate: %s\nArchitectures: amd64\nComponents: main\nSHA256:\n %s %d main/binary-amd64/Packages\n",
		suite, suite, time.Now().Add(-time.Hour).UTC().Format(time.RFC1123), sha256Hex(packages), len(packages))
	releasePath := filepath.Join(suiteDir, "Release")
	if err := os.WriteFile(releasePath, []byte(release), 0o644); err != nil {
		t.Fatal(err)
	}
	gnupgHome := t.TempDir()
	runGPG(t, gnupgHome, "--quick-generate-key", "frostroot test <test@frostroot.invalid>", "rsa3072", "sign", "never")
	runGPG(t, gnupgHome, "--clearsign", "--output", filepath.Join(suiteDir, "InRelease"), releasePath)
	return debPath, runGPG(t, gnupgHome, "--export")
}

// runGPG runs gpg without a terminal and with no passphrase in gnupgHome,
// and returns what it wrote to standard output.
func runGPG(t *testing.T, gnupgHome string, args ...string) []byte {
	t.Helper()
	command := exec.Command("gpg", append([]string{"--batch", "--pinentry-mode", "loopback", "--passphrase", ""}, args...)...)
	command.Env = append(os.Environ(), "GNUPGHOME="+gnupgHome)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("gpg %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	t.Cleanup(func() {
		killAgent := exec.Command("gpgconf", "--kill", "gpg-agent")
		killAgent.Env = command.Env
		_ = killAgent.Run() // the agent exits with its directory anyway
	})
	return stdout.Bytes()
}

// programTar is a data.tar holding one executable at path, with the
// directories above it, as dpkg-deb writes one.
func programTar(t *testing.T, path, content string) []byte {
	t.Helper()
	var archive bytes.Buffer
	tarWriter := tar.NewWriter(&archive)
	parts := strings.Split(path, "/")
	for index := range parts[:len(parts)-1] {
		directory := "./" + strings.Join(parts[:index+1], "/") + "/"
		if err := tarWriter.WriteHeader(&tar.Header{Name: directory, Mode: 0o755, Typeflag: tar.TypeDir}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tarWriter.WriteHeader(&tar.Header{Name: "./" + path, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tarWriter.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}
