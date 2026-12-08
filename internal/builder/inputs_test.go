package builder

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"frostroot/internal/distro"
	"frostroot/internal/pool"
	"frostroot/internal/recipe"
)

// inputsDigest stands for every package file's checksum: InputFiles reads
// no pool file, so none has to match.
var inputsDigest = strings.Repeat("ab", 32)

// unnamedRecipeDirFiles are files a recipe directory may hold that no
// recipe or lock of these tests names, in every place a named one could be.
var unnamedRecipeDirFiles = []string{
	"notes.txt",
	"keys/unnamed.asc",
	"certs/unnamed.pem",
	"vendor/debs/unnamed_1.0_amd64.deb",
	"vendor/wheels/unnamed-1.0-py3-none-any.whl",
	"vendor/rpms/unnamed-1.0-1.fc44.x86_64.rpm",
	"dist/old-ubuntu-24.04-amd64.tar.gz",
}

// writeInputsRecipeDir returns a new recipe directory filled as
// fillInputsRecipeDir fills one.
func writeInputsRecipeDir(t *testing.T, recipeText []byte, imageRecipe recipe.Recipe) string {
	t.Helper()
	recipeDir := t.TempDir()
	fillInputsRecipeDir(t, recipeDir, recipeText, imageRecipe)
	return recipeDir
}

// fillInputsRecipeDir writes recipeText as recipeDir's recipe, a key file
// for each of imageRecipe's sources, a certificate file for each
// certificate it names, and unnamedRecipeDirFiles.
func fillInputsRecipeDir(t *testing.T, recipeDir string, recipeText []byte, imageRecipe recipe.Recipe) {
	t.Helper()
	writeRecipeFile(t, recipeDir, RecipeFileName, recipeText)
	for _, source := range imageRecipe.Sources {
		writeRecipeFile(t, recipeDir, source.Key, fakeKeyPacket)
	}
	for index, certificatePath := range imageRecipe.CertificatePaths() {
		writeRecipeFile(t, recipeDir, certificatePath, certificatePEM(t, "Root CA "+string(rune('A'+index))))
	}
	for _, unnamed := range unnamedRecipeDirFiles {
		writeRecipeFile(t, recipeDir, unnamed, []byte("not named\n"))
	}
}

// recipeNamedFiles is what InputFiles lists of imageRecipe's own files
// after the recipe and the lock: its key files, then its certificate files.
func recipeNamedFiles(imageRecipe recipe.Recipe) []string {
	var names []string
	for _, source := range imageRecipe.Sources {
		names = append(names, source.Key)
	}
	return append(names, imageRecipe.CertificatePaths()...)
}

// matchingLock returns a lock an offline build of imageRecipe in recipeDir
// accepts, naming a few package files and, for a recipe with Python
// packages, a wheel; and the pool files it names, as InputFiles lists
// them.
func matchingLock(t *testing.T, recipeDir string, imageRecipe recipe.Recipe) (recipe.Lockfile, []string) {
	t.Helper()
	family, err := distro.FamilyOf(imageRecipe.Image.Distro)
	if err != nil {
		t.Fatal(err)
	}
	lock := recipe.Lockfile{
		Version:          1,
		Distro:           imageRecipe.Image.Distro,
		Release:          imageRecipe.Image.Release,
		Arch:             imageRecipe.Image.Arch,
		FrostrootVersion: Version,
		Requested:        slices.Clone(imageRecipe.Packages.Include),
	}
	if imageRecipe.Target() == recipe.TargetDisk {
		lock.Target = recipe.TargetDisk
	}
	if family == distro.Fedora {
		return matchingFedoraLock(t, imageRecipe, lock)
	}
	release, err := distro.Lookup(imageRecipe.Image.Release, imageRecipe.Image.Arch)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := readSourceKeys(recipeDir, imageRecipe.Sources)
	if err != nil {
		t.Fatal(err)
	}
	certificates, err := ReadCertificates(recipeDir, imageRecipe.CertificatePaths())
	if err != nil {
		t.Fatal(err)
	}
	lock.Suite = release.Suite
	lock.Mirror = imageRecipe.ArchiveURL()
	lock.Sources = SourceLines(release, "", imageRecipe.Sources, ImageKeyringDir)
	if imageRecipe.Archive != nil {
		lock.MirrorUnverified = true
		lock.Sources = UnverifiedSourceLines(release, imageRecipe.ArchiveURL(), release.Pockets(), imageRecipe.Sources, ImageKeyringDir)
	}
	lock.Repositories = lockRepositories(release, imageRecipe.Sources, keys)
	lock.Certificates = certificates.Locked
	lock.Packages = []recipe.LockPackage{
		{Name: "git", Version: "1:2.43.0-1ubuntu7", Arch: "amd64", SHA256: inputsDigest, Size: 1, Filename: "pool/main/g/git/git_2.43.0-1ubuntu7_amd64.deb"},
	}
	poolFiles := []string{"vendor/debs/git_2.43.0-1ubuntu7_amd64.deb"}
	if len(imageRecipe.Sources) > 0 {
		lock.Packages = append(lock.Packages, recipe.LockPackage{
			Name: "docker-ce", Version: "5:27.3.1-1~ubuntu.24.04~noble", Arch: "amd64", SHA256: inputsDigest, Size: 1,
			Filename: "dists/noble/pool/stable/amd64/docker-ce_27.3.1-1~ubuntu.24.04~noble_amd64.deb", Source: imageRecipe.Sources[0].Name,
		})
		poolFiles = append(poolFiles, "vendor/debs/docker-ce_27.3.1-1~ubuntu.24.04~noble_amd64.deb")
	}
	if lock.Target == recipe.TargetDisk {
		// git again, as one file both trees install: listed once.
		lock.DiskTools = []recipe.LockPackage{
			{Name: "mtools", Version: "4.0.43-1build1", Arch: "amd64", SHA256: inputsDigest, Size: 1, Filename: "pool/main/m/mtools/mtools_4.0.43-1build1_amd64.deb"},
			lock.Packages[0],
		}
		poolFiles = append(poolFiles, "vendor/debs/mtools_4.0.43-1build1_amd64.deb")
	}
	if pythonPackages := imageRecipe.PythonPackages(); len(pythonPackages) > 0 {
		lock.Python = &recipe.LockPython{Requested: slices.Clone(pythonPackages), Venv: "/opt/venv", Interpreter: "Python 3.12.3", PipVersion: "24.0", IndexURL: imageRecipe.PythonIndexURL()}
		lock.PyPI = []recipe.LockPyPI{
			{Name: "requests", Version: "2.32.3", SHA256: inputsDigest, Filename: "requests-2.32.3-py3-none-any.whl", URL: "https://files.pythonhosted.org/packages/requests-2.32.3-py3-none-any.whl"},
		}
		poolFiles = append(poolFiles, "vendor/wheels/requests-2.32.3-py3-none-any.whl")
	}
	return lock, poolFiles
}

// matchingFedoraLock is matchingLock for a Fedora recipe, from lock's
// fields every family has.
func matchingFedoraLock(t *testing.T, imageRecipe recipe.Recipe, lock recipe.Lockfile) (recipe.Lockfile, []string) {
	t.Helper()
	release, err := distro.LookupFedora(imageRecipe.Image.Release, imageRecipe.Image.Arch)
	if err != nil {
		t.Fatal(err)
	}
	keyDigest := sha256.Sum256(release.Key)
	for _, repository := range release.Repositories {
		lock.Repositories = append(lock.Repositories, recipe.LockRepository{Name: repository.ID, URL: repository.BaseURL, KeySHA256: hex.EncodeToString(keyDigest[:])})
	}
	git := recipe.LockPackage{Name: "git", Version: "2.47.1-1.fc44", Arch: "x86_64", Reason: "User", SHA256: inputsDigest, Size: 1,
		Filename: "Packages/g/git-2.47.1-1.fc44.x86_64.rpm", Source: release.Repositories[0].ID}
	langpack := fedoraLangpack(imageRecipe)
	lock.Packages = []recipe.LockPackage{git, {Name: langpack, Version: "2.43-2.fc44", Arch: "x86_64", Reason: "Dependency", SHA256: inputsDigest, Size: 1,
		Filename: "Packages/g/" + langpack + "-2.43-2.fc44.x86_64.rpm", Source: release.Repositories[0].ID}}
	// git again, as one file both trees install: listed once.
	lock.Tools = []recipe.LockPackage{{Name: "dnf5", Version: "5.2.8.1-1.fc44", Arch: "x86_64", SHA256: inputsDigest, Size: 1,
		Filename: "Packages/d/dnf5-5.2.8.1-1.fc44.x86_64.rpm", Source: release.Repositories[0].ID}, git}
	return lock, []string{
		"vendor/rpms/git-2.47.1-1.fc44.x86_64.rpm",
		"vendor/rpms/" + langpack + "-2.43-2.fc44.x86_64.rpm",
		"vendor/rpms/dnf5-5.2.8.1-1.fc44.x86_64.rpm",
	}
}

// saveInputsLock writes lock as recipeDir's frostroot.lock.
func saveInputsLock(t *testing.T, recipeDir string, lock recipe.Lockfile) {
	t.Helper()
	if err := recipe.SaveLock(filepath.Join(recipeDir, LockFileName), lock); err != nil {
		t.Fatal(err)
	}
}

// wantInputFiles fails unless InputFiles returned exactly want, in order.
func wantInputFiles(t *testing.T, got []string, err error, want []string) {
	t.Helper()
	if err != nil {
		t.Fatalf("InputFiles: %v", err)
	}
	if !slices.Equal(got, want) {
		t.Errorf("InputFiles = %q, want %q", got, want)
	}
}

// invalidFixtures are the fixture recipes recipe.Validate refuses, or
// recipe.Load: no build reads anything of them past the recipe.
var invalidFixtures = []string{"bad-distro.toml", "bad-locale.toml", "bad-release.toml", "bad-user.toml", "fedora-disk.toml", "unknown-field.toml"}

func TestInputFilesOfEveryFixtureRecipe(t *testing.T) {
	fixturePaths, err := filepath.Glob(filepath.Join("..", "..", "testdata", "*.toml"))
	if err != nil {
		t.Fatal(err)
	}
	validFixtureCount := 0
	for _, fixturePath := range fixturePaths {
		fixtureName := filepath.Base(fixturePath)
		imageRecipe, err := recipe.Load(fixturePath)
		if err == nil {
			if problems := recipe.Validate(imageRecipe); len(problems) > 0 {
				err = errors.New(strings.Join(problems, "; "))
			}
		}
		if slices.Contains(invalidFixtures, fixtureName) {
			if err == nil {
				t.Errorf("%s loads and validates; it is listed as invalid", fixtureName)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", fixtureName, err)
			continue
		}
		validFixtureCount++
		recipeText, err := os.ReadFile(fixturePath)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(fixtureName, func(t *testing.T) {
			recipeDir := writeInputsRecipeDir(t, recipeText, imageRecipe)
			named := recipeNamedFiles(imageRecipe)

			files, err := InputFiles(recipeDir, imageRecipe, false)
			wantInputFiles(t, files, err, slices.Concat([]string{RecipeFileName}, named))

			lock, poolFiles := matchingLock(t, recipeDir, imageRecipe)
			saveInputsLock(t, recipeDir, lock)
			files, err = InputFiles(recipeDir, imageRecipe, false)
			wantInputFiles(t, files, err, slices.Concat([]string{RecipeFileName, LockFileName}, named))

			files, err = InputFiles(recipeDir, imageRecipe, true)
			wantInputFiles(t, files, err, slices.Concat([]string{RecipeFileName, LockFileName}, named, poolFiles))
		})
	}
	if validFixtureCount < 7 {
		t.Errorf("%d valid fixture recipes in ../../testdata, want at least 7", validFixtureCount)
	}
}

// TestInputFilesRefuseAFedoraDisk: Build refuses a Fedora disk recipe
// before it reads anything but the recipe, which recipe.Validate refuses
// too, and so does the list.
func TestInputFilesRefuseAFedoraDisk(t *testing.T) {
	imageRecipe := sampleFedoraRecipe()
	imageRecipe.Image.Target = recipe.TargetDisk
	recipeDir := writeInputsRecipeDir(t, []byte("# the recipe\n"), imageRecipe)
	for _, offline := range []bool{false, true} {
		if files, err := InputFiles(recipeDir, imageRecipe, offline); !errors.Is(err, ErrFedoraOption) || files != nil {
			t.Errorf("InputFiles(offline %t) = %q, %v, want no files and ErrFedoraOption", offline, files, err)
		}
	}
}

func TestInputFilesListNoFileTheRecipeDoesNotName(t *testing.T) {
	imageRecipe := sampleRecipe()
	imageRecipe.Sources = sampleSources()[:1]
	imageRecipe.Certificates = &recipe.Certificates{Include: []string{"certs/corp.pem"}}
	recipeDir := writeInputsRecipeDir(t, []byte("# the recipe\n"), imageRecipe)
	// Another source's key and another certificate, beside the named ones.
	writeRecipeFile(t, recipeDir, sampleSources()[1].Key, fakeKeyPacket)
	writeRecipeFile(t, recipeDir, "certs/other.pem", certificatePEM(t, "Other CA"))

	files, err := InputFiles(recipeDir, imageRecipe, false)
	wantInputFiles(t, files, err, []string{RecipeFileName, "keys/docker.asc", "certs/corp.pem"})
}

func TestInputFilesListNoPoolFileTheLockDoesNotName(t *testing.T) {
	imageRecipe := sampleRecipe()
	imageRecipe.Python = &recipe.Python{Include: []string{"requests"}}
	recipeDir := writeInputsRecipeDir(t, []byte("# the recipe\n"), imageRecipe)
	lock, poolFiles := matchingLock(t, recipeDir, imageRecipe)
	saveInputsLock(t, recipeDir, lock)
	// What the lock names, and more of each kind beside it: an older
	// version, another wheel, an .rpm in an Ubuntu recipe's pool.
	for _, poolFile := range append(slices.Clone(poolFiles),
		"vendor/debs/git_2.34.1-1ubuntu1_amd64.deb", "vendor/wheels/urllib3-2.2.3-py3-none-any.whl", "vendor/rpms/git-2.47.1-1.fc44.x86_64.rpm") {
		writeRecipeFile(t, recipeDir, poolFile, []byte("package\n"))
	}

	files, err := InputFiles(recipeDir, imageRecipe, true)
	wantInputFiles(t, files, err, slices.Concat([]string{RecipeFileName, LockFileName}, poolFiles))
}

func TestInputFilesRefuseALockNamingAFileOutsideThePool(t *testing.T) {
	pythonRecipe := sampleRecipe()
	pythonRecipe.Python = &recipe.Python{Include: []string{"requests"}}
	diskRecipe := sampleRecipe()
	diskRecipe.Image.Target = recipe.TargetDisk
	fedoraRecipe := sampleFedoraRecipe()
	testCases := []struct {
		name        string
		imageRecipe recipe.Recipe
		edit        func(lock *recipe.Lockfile)
	}{
		{"deb up and out", pythonRecipe, func(lock *recipe.Lockfile) { lock.Packages[0].Filename = "../../outside.deb" }},
		{"deb absolute", pythonRecipe, func(lock *recipe.Lockfile) { lock.Packages[0].Filename = "/etc/outside.deb" }},
		{"deb out from inside", pythonRecipe, func(lock *recipe.Lockfile) { lock.Packages[0].Filename = "pool/../../outside.deb" }},
		{"deb with backslashes", pythonRecipe, func(lock *recipe.Lockfile) { lock.Packages[0].Filename = `pool\..\..\outside.deb` }},
		{"wheel up and out", pythonRecipe, func(lock *recipe.Lockfile) { lock.PyPI[0].Filename = "../outside.whl" }},
		{"wheel absolute", pythonRecipe, func(lock *recipe.Lockfile) { lock.PyPI[0].Filename = "/outside.whl" }},
		{"wheel in a directory", pythonRecipe, func(lock *recipe.Lockfile) { lock.PyPI[0].Filename = "sub/outside.whl" }},
		{"wheel with a drive", pythonRecipe, func(lock *recipe.Lockfile) { lock.PyPI[0].Filename = `C:\outside.whl` }},
		{"disk tool up and out", diskRecipe, func(lock *recipe.Lockfile) { lock.DiskTools[0].Filename = "../outside.deb" }},
		{"rpm up and out", fedoraRecipe, func(lock *recipe.Lockfile) { lock.Packages[0].Filename = "../outside.rpm" }},
		{"rpm absolute", fedoraRecipe, func(lock *recipe.Lockfile) { lock.Tools[0].Filename = "/outside.rpm" }},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			recipeDir := writeInputsRecipeDir(t, []byte("# the recipe\n"), testCase.imageRecipe)
			lock, _ := matchingLock(t, recipeDir, testCase.imageRecipe)
			testCase.edit(&lock)
			saveInputsLock(t, recipeDir, lock)

			files, err := InputFiles(recipeDir, testCase.imageRecipe, true)
			if !errors.Is(err, pool.ErrBadLock) || files != nil {
				t.Errorf("InputFiles = %q, %v, want no files and ErrBadLock", files, err)
			}
		})
	}
}

func TestInputFilesOfflineWithoutALock(t *testing.T) {
	recipeDir := writeInputsRecipeDir(t, []byte("# the recipe\n"), sampleRecipe())

	files, err := InputFiles(recipeDir, sampleRecipe(), true)
	if !errors.Is(err, ErrNoLock) || files != nil {
		t.Errorf("InputFiles = %q, %v, want no files and ErrNoLock", files, err)
	}
}

func TestInputFilesRefuseAKeyOrCertificateOutsideTheRecipeDirectory(t *testing.T) {
	// The lock is of the same recipe with its files inside, so that an
	// offline build gets as far as reading them.
	insideRecipe := sampleRecipe()
	insideRecipe.Sources = vendorSource
	insideRecipe.Certificates = &recipe.Certificates{Include: []string{"certs/corp.pem"}}
	keyRecipe := insideRecipe
	keyRecipe.Sources = []recipe.Source{vendorSource[0]}
	keyRecipe.Sources[0].Key = "../outside.asc"
	certificateRecipe := insideRecipe
	certificateRecipe.Certificates = &recipe.Certificates{Include: []string{"../outside.pem"}}
	for _, offline := range []bool{false, true} {
		recipeDir := filepath.Join(t.TempDir(), "recipe")
		writeRecipeFile(t, recipeDir, "../outside.asc", fakeKeyPacket)
		writeRecipeFile(t, recipeDir, "../outside.pem", certificatePEM(t, "Outside CA"))
		fillInputsRecipeDir(t, recipeDir, []byte("# the recipe\n"), insideRecipe)
		lock, _ := matchingLock(t, recipeDir, insideRecipe)
		saveInputsLock(t, recipeDir, lock)

		if files, err := InputFiles(recipeDir, keyRecipe, offline); !errors.Is(err, ErrSourceKey) || files != nil {
			t.Errorf("InputFiles(offline %t) of a key outside = %q, %v, want no files and ErrSourceKey", offline, files, err)
		}
		if files, err := InputFiles(recipeDir, certificateRecipe, offline); !errors.Is(err, ErrCertificate) || files != nil {
			t.Errorf("InputFiles(offline %t) of a certificate outside = %q, %v, want no files and ErrCertificate", offline, files, err)
		}
	}
}

func TestInputFilesRefuseALinkOutOfTheRecipeDirectory(t *testing.T) {
	outside := t.TempDir()
	writeRecipeFile(t, outside, "vendor.asc", fakeKeyPacket)
	recipeDir := t.TempDir()
	writeRecipeFile(t, recipeDir, RecipeFileName, []byte("# the recipe\n"))
	linkOrSkip(t, filepath.Join(outside, "vendor.asc"), filepath.Join(recipeDir, "keys", "vendor.asc"))
	imageRecipe := sampleRecipe()
	imageRecipe.Sources = vendorSource

	files, err := InputFiles(recipeDir, imageRecipe, false)
	if !errors.Is(err, ErrSourceKey) || !strings.Contains(err.Error(), "outside the recipe directory") || files != nil {
		t.Errorf("InputFiles = %q, %v, want no files and ErrSourceKey for a link outside the recipe directory", files, err)
	}
}

func TestInputFilesNameEachFileOnceAsItIsCleaned(t *testing.T) {
	imageRecipe := sampleRecipe()
	imageRecipe.Sources = []recipe.Source{
		{Name: "one", URL: "https://one.example.com/ubuntu", Key: "keys/./shared.asc"},
		{Name: "two", URL: "https://two.example.com/ubuntu", Key: "keys/shared.asc"},
	}
	recipeDir := writeInputsRecipeDir(t, []byte("# the recipe\n"), imageRecipe)

	files, err := InputFiles(recipeDir, imageRecipe, false)
	wantInputFiles(t, files, err, []string{RecipeFileName, "keys/shared.asc"})
}

func TestInputFilesRefuseADirectoryWhereTheLockGoes(t *testing.T) {
	recipeDir := writeInputsRecipeDir(t, []byte("# the recipe\n"), sampleRecipe())
	if err := os.Mkdir(filepath.Join(recipeDir, LockFileName), 0o755); err != nil {
		t.Fatal(err)
	}

	files, err := InputFiles(recipeDir, sampleRecipe(), false)
	if !errors.Is(err, ErrUnwritableOutput) || files != nil {
		t.Errorf("InputFiles = %q, %v, want no files and ErrUnwritableOutput", files, err)
	}
}

// fillMatchingPool writes a file into recipeDir's pool for each package
// and wheel of lock, and records each one's size and SHA-256 in lock.
func fillMatchingPool(t *testing.T, recipeDir string, lock *recipe.Lockfile) {
	t.Helper()
	poolDirName := pool.DirName(*lock)
	fill := func(poolFile string) (int64, string) {
		content := []byte("package " + poolFile + "\n")
		writeRecipeFile(t, recipeDir, poolFile, content)
		digest := sha256.Sum256(content)
		return int64(len(content)), hex.EncodeToString(digest[:])
	}
	for _, packages := range [][]recipe.LockPackage{lock.Packages, lock.DiskTools, lock.Tools} {
		for index := range packages {
			packages[index].Size, packages[index].SHA256 = fill(path.Join(poolDirName, path.Base(packages[index].Filename)))
		}
	}
	for index := range lock.PyPI {
		lock.PyPI[index].Size, lock.PyPI[index].SHA256 = fill(path.Join(pool.WheelsDirName, lock.PyPI[index].Filename))
	}
}

// TestVerifyPool: an offline build that runs elsewhere, as on Windows in
// the guest, finds a pool file missing or changed before it starts, as
// Build would there, named with frostroot vendor; a pool as vendor left it
// passes. Each family, a disk's tools tree and the wheels.
func TestVerifyPool(t *testing.T) {
	pythonRecipe := sampleRecipe()
	pythonRecipe.Python = &recipe.Python{Include: []string{"requests"}}
	diskRecipe := sampleRecipe()
	diskRecipe.Image.Target = recipe.TargetDisk
	recipes := map[string]recipe.Recipe{"ubuntu with wheels": pythonRecipe, "disk": diskRecipe, "fedora": sampleFedoraRecipe()}
	for name, imageRecipe := range recipes {
		t.Run(name, func(t *testing.T) {
			recipeDir := writeInputsRecipeDir(t, []byte("# the recipe\n"), imageRecipe)
			lock, poolFiles := matchingLock(t, recipeDir, imageRecipe)
			fillMatchingPool(t, recipeDir, &lock)
			saveInputsLock(t, recipeDir, lock)
			if err := VerifyPool(t.Context(), recipeDir, imageRecipe); err != nil {
				t.Fatalf("VerifyPool of a pool as vendor left it: %v", err)
			}
			for _, poolFile := range poolFiles {
				poolPath := filepath.Join(recipeDir, filepath.FromSlash(poolFile))
				content, err := os.ReadFile(poolPath)
				if err != nil {
					t.Fatal(err)
				}
				changed := slices.Clone(content)
				changed[0] ^= 0xff
				writeRecipeFile(t, recipeDir, poolFile, changed)
				err = VerifyPool(t.Context(), recipeDir, imageRecipe)
				if !errors.Is(err, ErrPoolIncomplete) || !strings.Contains(err.Error(), path.Base(poolFile)+" (wrong size or checksum)") || !strings.Contains(err.Error(), "run frostroot vendor") {
					t.Errorf("%s changed: VerifyPool = %v, want ErrPoolIncomplete naming it and frostroot vendor", poolFile, err)
				}
				if err := os.Remove(poolPath); err != nil {
					t.Fatal(err)
				}
				err = VerifyPool(t.Context(), recipeDir, imageRecipe)
				if !errors.Is(err, ErrPoolIncomplete) || !strings.Contains(err.Error(), path.Base(poolFile)+" (missing)") || !strings.Contains(err.Error(), "run frostroot vendor") {
					t.Errorf("%s missing: VerifyPool = %v, want ErrPoolIncomplete naming it and frostroot vendor", poolFile, err)
				}
				writeRecipeFile(t, recipeDir, poolFile, content)
			}
		})
	}
}

// TestVerifyPoolChecksTheLockFirst: without a lock there is no pool to
// check, and a canceled context stops the check.
func TestVerifyPoolChecksTheLockFirst(t *testing.T) {
	recipeDir := writeInputsRecipeDir(t, []byte("# the recipe\n"), sampleRecipe())
	if err := VerifyPool(t.Context(), recipeDir, sampleRecipe()); !errors.Is(err, ErrNoLock) {
		t.Errorf("VerifyPool without a lock = %v, want ErrNoLock", err)
	}
	lock, _ := matchingLock(t, recipeDir, sampleRecipe())
	fillMatchingPool(t, recipeDir, &lock)
	saveInputsLock(t, recipeDir, lock)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := VerifyPool(ctx, recipeDir, sampleRecipe()); !errors.Is(err, context.Canceled) {
		t.Errorf("VerifyPool with a canceled context = %v, want context.Canceled", err)
	}
}

// TestCheckLockMatches: the lock of a recipe as it was built matches; one
// whose recipe gained a package since is ErrLockMismatch, naming it, as
// build --offline refuses it; and with no lock it is ErrNoLock.
func TestCheckLockMatches(t *testing.T) {
	for name, imageRecipe := range map[string]recipe.Recipe{"ubuntu": sampleRecipe(), "fedora": sampleFedoraRecipe()} {
		t.Run(name, func(t *testing.T) {
			recipeDir := writeInputsRecipeDir(t, []byte("# the recipe\n"), imageRecipe)
			if err := CheckLockMatches(recipeDir, imageRecipe); !errors.Is(err, ErrNoLock) {
				t.Errorf("CheckLockMatches without a lock = %v, want ErrNoLock", err)
			}
			lock, _ := matchingLock(t, recipeDir, imageRecipe)
			saveInputsLock(t, recipeDir, lock)
			if err := CheckLockMatches(recipeDir, imageRecipe); err != nil {
				t.Fatalf("CheckLockMatches of the recipe the lock was made from = %v, want nil", err)
			}
			changed := imageRecipe
			changed.Packages.Include = append(slices.Clone(imageRecipe.Packages.Include), "htop")
			err := CheckLockMatches(recipeDir, changed)
			if !errors.Is(err, ErrLockMismatch) || !strings.Contains(err.Error(), "htop") {
				t.Errorf("CheckLockMatches of a recipe that gained htop = %v, want ErrLockMismatch naming it", err)
			}
		})
	}
}
