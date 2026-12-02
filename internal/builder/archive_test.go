package builder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"frostroot/internal/recipe"
)

// sampleMirrorURL is the mirror the archive tests' recipe names.
const sampleMirrorURL = "http://mirror.corp.example/ubuntu"

// sampleArchiveRecipe is sampleRecipe with [archive] naming sampleMirrorURL.
func sampleArchiveRecipe() recipe.Recipe {
	imageRecipe := sampleRecipe()
	imageRecipe.Archive = &recipe.Archive{URL: sampleMirrorURL}
	return imageRecipe
}

// buildRecipeWith builds imageRecipe with bootstrapper and options.
func buildRecipeWith(imageRecipe recipe.Recipe, bootstrapper Bootstrapper, options Options) (Result, error) {
	return (&Builder{Bootstrapper: bootstrapper}).Build(context.Background(), imageRecipe, options)
}

// frozenTestOptions are newTestOptions frozen at sampleEpoch, so that the
// lock a build writes is the same bytes every run.
func frozenTestOptions(t *testing.T) Options {
	t.Helper()
	options, workRoot := newTestOptions(t)
	options.Getenv = fakeEnvironment(map[string]string{"XDG_CACHE_HOME": filepath.Dir(workRoot), SourceDateEpochVariable: sampleEpoch})
	return options
}

// renderedCommandLine is what mmdebstrap would be given for spec, its
// arguments and then the variables added to its environment, with the work
// directory written as <work> and, where the tests run on Windows, the
// paths below it with forward slashes, as they are on the Linux that builds.
func renderedCommandLine(spec BootstrapSpec) []string {
	args, environment := (&Mmdebstrap{Mode: "unshare"}).commandLine(spec)
	rendered := make([]string, 0, len(args)+len(environment))
	for _, arg := range slices.Concat(args, environment) {
		rendered = append(rendered, filepath.ToSlash(strings.ReplaceAll(arg, spec.WorkDir, "<work>")))
	}
	return rendered
}

// todaysCommandLine is mmdebstrap's command line for sampleRecipe as it was
// before there was an [archive], with the archive at archiveURL.
func todaysCommandLine(archiveURL string) []string {
	return []string{
		"--verbose",
		"--mode=unshare",
		"--variant=important",
		"--architectures=amd64",
		"--keyring=/usr/share/keyrings/ubuntu-archive-keyring.gpg",
		`--aptopt=Apt::Install-Recommends "true"`,
		"--include=git,build-essential,cmake,systemd,systemd-sysv,dbus,sudo,locales,tzdata,passwd,ca-certificates",
		"--customize-hook=upload '<work>/stage/wsl.conf' /etc/wsl.conf",
		"--customize-hook=upload '<work>/stage/sudoers' /etc/sudoers.d/90-frostroot",
		"--customize-hook=upload '<work>/stage/sources.list' /etc/apt/sources.list",
		`--customize-hook=script=$(cat '<work>/stage/provision.sh') && chroot "$1" /bin/sh -c "$script" frostroot-provision`,
		`--customize-hook=rm -f "$1/etc/resolv.conf" "$1/etc/hostname"`,
		"--customize-hook=copy-out /var/lib/apt/lists '<work>/stage'",
		`--customize-hook=test -e "$1/var/lib/apt/extended_states" || touch "$1/var/lib/apt/extended_states"`,
		"--customize-hook=download /var/lib/apt/extended_states '<work>/stage/extended-states'",
		"--customize-hook=download /var/lib/dpkg/status '<work>/stage/dpkg-status'",
		"jammy",
		"<work>/image.tar.gz",
		"deb " + archiveURL + " jammy main restricted universe multiverse",
		"deb " + archiveURL + " jammy-updates main restricted universe multiverse",
		"deb " + archiveURL + " jammy-security main restricted universe multiverse",
		"TMPDIR=<work>/tmp",
		"SOURCE_DATE_EPOCH=1758067200",
	}
}

// todaysLock is the lock a build of sampleRecipe wrote before there was an
// [archive], with the archive at archiveURL.
func todaysLock(archiveURL string) string {
	return "version = 1\n" +
		"distro = 'ubuntu'\n" +
		"release = '22.04'\n" +
		"suite = 'jammy'\n" +
		"arch = 'amd64'\n" +
		"mirror = '" + archiveURL + "'\n" +
		"sources = [\n" +
		"  'deb " + archiveURL + " jammy main restricted universe multiverse',\n" +
		"  'deb " + archiveURL + " jammy-updates main restricted universe multiverse',\n" +
		"  'deb " + archiveURL + " jammy-security main restricted universe multiverse'\n" +
		"]\n" +
		"frostroot_version = '" + Version + "'\n" +
		"requested = [\n" +
		"  'git',\n" +
		"  'build-essential',\n" +
		"  'cmake'\n" +
		"]\n" +
		"source_date_epoch = 1758067200\n" +
		"\n" +
		"[[packages]]\n" +
		"name = 'git'\n" +
		"version = '1:2.34.1-1ubuntu1.11'\n" +
		"arch = 'amd64'\n" +
		"sha256 = '" + sampleGitSHA256 + "'\n" +
		"size = 3165964\n" +
		"filename = 'pool/main/g/git/git_1%3a2.34.1-1ubuntu1.11_amd64.deb'\n" +
		"\n" +
		"[[packages]]\n" +
		"name = 'libc6'\n" +
		"version = '2.35-0ubuntu3.8'\n" +
		"arch = 'amd64'\n" +
		"auto = true\n" +
		"sha256 = '" + sampleLibc6SHA256 + "'\n" +
		"size = 3235712\n" +
		"filename = 'pool/main/g/glibc/libc6_2.35-0ubuntu3.8_amd64.deb'\n"
}

// TestBuildWithoutArchiveIsTodays: a recipe that names no mirror, with and
// without --mirror, gives mmdebstrap the arguments it always did, the image
// the lines it always had and the lock the bytes it always was.
func TestBuildWithoutArchiveIsTodays(t *testing.T) {
	for _, mirrorURL := range []string{"", "http://mirror.example/ubuntu"} {
		t.Run("mirror "+mirrorURL, func(t *testing.T) {
			options := frozenTestOptions(t)
			options.MirrorURL = mirrorURL
			archiveURL := "http://archive.ubuntu.com/ubuntu"
			if mirrorURL != "" {
				archiveURL = mirrorURL
			}
			bootstrapper := &fakeBootstrapper{}
			if _, err := buildWith(bootstrapper, options); err != nil {
				t.Fatal(err)
			}
			if got, want := renderedCommandLine(bootstrapper.lastSpec), todaysCommandLine(archiveURL); !slices.Equal(got, want) {
				t.Errorf("mmdebstrap's command line =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			wantLines := todaysCommandLine(archiveURL)[18:21]
			if want := strings.Join(wantLines, "\n") + "\n"; bootstrapper.stagedSourcesList != want {
				t.Errorf("the image's sources.list =\n%s\nwant\n%s", bootstrapper.stagedSourcesList, want)
			}
			lock, err := os.ReadFile(filepath.Join(options.RecipeDir, LockFileName))
			if err != nil {
				t.Fatal(err)
			}
			if want := todaysLock(archiveURL); string(lock) != want {
				t.Errorf("the lock =\n%s\nwant\n%s", lock, want)
			}
		})
	}
}

// TestBuildFromTheRecipesArchive: the build installs from the mirror the
// recipe names, and --mirror replaces it for one build.
func TestBuildFromTheRecipesArchive(t *testing.T) {
	for flag, wantURL := range map[string]string{"": sampleMirrorURL, "http://other.corp.example/ubuntu": "http://other.corp.example/ubuntu"} {
		t.Run("flag "+flag, func(t *testing.T) {
			options := frozenTestOptions(t)
			options.MirrorURL = flag
			bootstrapper := &fakeBootstrapper{}
			if _, err := buildRecipeWith(sampleArchiveRecipe(), bootstrapper, options); err != nil {
				t.Fatal(err)
			}
			for _, line := range bootstrapper.lastSpec.SourceLines {
				if !strings.Contains(line, " "+wantURL+" jammy") {
					t.Errorf("source line %q does not install from %s", line, wantURL)
				}
			}
			lock, err := recipe.LoadLock(filepath.Join(options.RecipeDir, LockFileName))
			if err != nil {
				t.Fatal(err)
			}
			if lock.Mirror != wantURL {
				t.Errorf("the lock's mirror = %q, want %q", lock.Mirror, wantURL)
			}
		})
	}
}

// TestBuildOfflineComparesTheArchiveWithTheLock: a lock built from another
// mirror than the recipe's [archive] names is another set of packages.
func TestBuildOfflineComparesTheArchiveWithTheLock(t *testing.T) {
	options, _ := newTestOptions(t)
	options.MirrorURL = "http://other.corp.example/ubuntu"
	writeVendoredLock(t, options)
	options.MirrorURL = ""
	options.Offline = true
	bootstrapper := &offlineFakeBootstrapper{}
	_, err := buildRecipeWith(sampleArchiveRecipe(), bootstrapper, options)
	if !errors.Is(err, ErrLockMismatch) || !strings.Contains(err.Error(), "[archive] url is "+sampleMirrorURL+", the lock was built from http://other.corp.example/ubuntu") {
		t.Fatalf("Build error = %v, want ErrLockMismatch naming both mirrors", err)
	}
	if bootstrapper.runCount != 0 {
		t.Error("the bootstrap ran")
	}
}
