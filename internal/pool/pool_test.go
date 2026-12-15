package pool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"frostroot/internal/deb"
	"frostroot/internal/deb/debtest"
	"frostroot/internal/recipe"
)

// keepsPermissionBits reports whether files here have the Unix permission
// bits that Stage sets so that apt and pip in the build's user namespace can
// read what is staged. Windows keeps only a read-only flag, and Go reports
// every writable file there as 0666 and every directory as 0777. Nothing
// builds on Windows, so only the bits go unchecked there, never what was
// staged.
const keepsPermissionBits = runtime.GOOS != "windows"

// fileContent is what a fake .deb file in these tests holds; the pool only
// hashes it, except where noted.
func fileContent(name string) []byte { return []byte("deb " + name + " " + strings.Repeat("x", 100)) }

// entryFor returns an Entry for a fake file with fileContent, at the pool
// path Ubuntu would use.
func entryFor(packageName, version string) Entry {
	fileName := packageName + "_" + version + "_amd64.deb"
	content := fileContent(fileName)
	digest := sha256.Sum256(content)
	return Entry{
		Package:  packageName,
		Version:  version,
		Arch:     "amd64",
		FileName: fileName,
		URLPath:  "pool/main/" + packageName[:1] + "/" + packageName + "/" + fileName,
		BaseURL:  sampleMirror,
		Size:     int64(len(content)),
		SHA256:   hex.EncodeToString(digest[:]),
	}
}

// sampleMirror is the archive URL sample locks record.
const sampleMirror = "http://archive.ubuntu.com/ubuntu"

// writeEntry puts the correct file for entry into dir.
func writeEntry(t *testing.T, dir string, entry Entry) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, entry.FileName), fileContent(entry.FileName), 0o644); err != nil {
		t.Fatal(err)
	}
}

// lockFor returns a lock with checksums naming entries.
func lockFor(entries ...Entry) recipe.Lockfile {
	lock := recipe.Lockfile{Version: 1, Distro: "ubuntu", Release: "24.04", Suite: "noble", Arch: "amd64", Mirror: sampleMirror}
	for _, entry := range entries {
		lock.Packages = append(lock.Packages, recipe.LockPackage{Name: entry.Package, Version: entry.Version, Arch: entry.Arch, SHA256: entry.SHA256, Size: entry.Size, Filename: entry.URLPath, Source: entry.Source})
	}
	return lock
}

func TestManifestWithSources(t *testing.T) {
	fromPPA := entryFor("git", "2")
	fromPPA.Source, fromPPA.BaseURL = "ppa-git-core-ppa", "https://ppa.launchpadcontent.net/git-core/ppa/ubuntu"
	fromDocker := entryFor("docker-ce", "3")
	fromDocker.Source, fromDocker.BaseURL = "docker", "https://download.docker.com/linux/ubuntu"
	archive := entryFor("curl", "1")
	lock := lockFor(archive, fromPPA, fromDocker)
	lock.Repositories = []recipe.LockRepository{
		{Name: "docker", URL: "https://download.docker.com/linux/ubuntu", Suite: "noble", Components: []string{"stable"}},
		{Name: "ppa-git-core-ppa", URL: "https://ppa.launchpadcontent.net/git-core/ppa/ubuntu", Suite: "noble", Components: []string{"main"}},
	}
	entries, err := Manifest(lock)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(entries, []Entry{archive, fromPPA, fromDocker}) {
		t.Errorf("Manifest =\n%+v\nwant\n%+v", entries, []Entry{archive, fromPPA, fromDocker})
	}
	fallback := FallbackURL(lock)
	if got := fallback(archive); !strings.HasPrefix(got, "https://launchpad.net/ubuntu/+archive/primary/+files/") {
		t.Errorf("archive fallback = %q", got)
	}
	if got := fallback(fromPPA); got != "https://launchpad.net/~git-core/+archive/ubuntu/ppa/+files/git_2_amd64.deb" {
		t.Errorf("PPA fallback = %q", got)
	}
	if got := fallback(fromDocker); got != "" {
		t.Errorf("Docker has no fallback, got %q", got)
	}
	// A lock that names no family is Ubuntu's, archive and fallback alike.
	unnamed := lock
	unnamed.Distro = ""
	if got := FallbackURL(unnamed)(archive); got != fallback(archive) {
		t.Errorf("archive fallback of a lock that names no family = %q, want %q", got, fallback(archive))
	}

	lock.Repositories = lock.Repositories[:1]
	if _, err := Manifest(lock); !errors.Is(err, ErrBadLock) || !strings.Contains(err.Error(), "ppa-git-core-ppa") {
		t.Errorf("a package from an undescribed source: %v", err)
	}
}

func TestFetchUsesEachEntrysBaseURL(t *testing.T) {
	archive, fromSource := entryFor("curl", "1"), entryFor("docker-ce", "3")
	mirror := newFakeMirror(t, archive)
	vendorServer := newFakeMirror(t, fromSource)
	fromSource.Source, fromSource.BaseURL = "docker", vendorServer.server.URL
	options := fetchOptions(t, mirror, archive, fromSource)
	if _, err := Fetch(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	assertPoolHolds(t, options.Dir, archive, fromSource)
	if mirror.requestCount() != 1 || vendorServer.requestCount() != 1 {
		t.Errorf("requests: mirror %d, source %d; want one each: --mirror must not redirect a source's packages", mirror.requestCount(), vendorServer.requestCount())
	}
}

// fakeMirror serves fake .deb files by URL path and counts requests.
type fakeMirror struct {
	server   *httptest.Server
	mutex    sync.Mutex
	files    map[string][]byte // URL path (without leading slash) to content
	statuses map[string][]int  // URL path to the statuses to answer, in order, before serving normally
	requests []string
}

func newFakeMirror(t *testing.T, entries ...Entry) *fakeMirror {
	t.Helper()
	mirror := &fakeMirror{files: map[string][]byte{}, statuses: map[string][]int{}}
	for _, entry := range entries {
		mirror.files[entry.URLPath] = fileContent(entry.FileName)
	}
	mirror.server = httptest.NewServer(http.HandlerFunc(mirror.serve))
	t.Cleanup(mirror.server.Close)
	return mirror
}

func (m *fakeMirror) serve(writer http.ResponseWriter, request *http.Request) {
	m.mutex.Lock()
	urlPath := strings.TrimPrefix(request.URL.Path, "/")
	m.requests = append(m.requests, urlPath)
	if statuses := m.statuses[urlPath]; len(statuses) > 0 {
		status := statuses[0]
		m.statuses[urlPath] = statuses[1:]
		m.mutex.Unlock()
		writer.WriteHeader(status)
		return
	}
	content, found := m.files[urlPath]
	m.mutex.Unlock()
	if !found {
		http.NotFound(writer, request)
		return
	}
	_, _ = writer.Write(content) // a client that went away is not the test's concern
}

func (m *fakeMirror) requestCount() int {
	m.mutex.Lock()
	defer m.mutex.Unlock()
	return len(m.requests)
}

// noSleep skips retry delays.
func noSleep(ctx context.Context, _ time.Duration) bool { return ctx.Err() == nil }

// fetchOptions returns options fetching entries from mirror into a new pool
// directory. The mirror stands in for the archive, so it overrides the
// entries' recorded archive URL.
func fetchOptions(t *testing.T, mirror *fakeMirror, entries ...Entry) FetchOptions {
	t.Helper()
	return FetchOptions{Dir: filepath.Join(t.TempDir(), "vendor", "debs"), Entries: entries, MirrorURL: mirror.server.URL, Sleep: noSleep}
}

// assertPoolHolds fails unless dir holds exactly the entries' files, correct,
// and no temporary files.
func assertPoolHolds(t *testing.T, dir string, entries ...Entry) {
	t.Helper()
	status, err := Verify(context.Background(), dir, entries, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Complete() || len(status.Extra) != 0 {
		t.Errorf("pool status = %+v, want every entry present and nothing else", status)
	}
	leftovers, err := filepath.Glob(filepath.Join(dir, ".*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Errorf("temporary files left behind: %q", leftovers)
	}
}

func TestManifest(t *testing.T) {
	curl, git := entryFor("curl", "8.5.0-2ubuntu10.13"), entryFor("git", "1%3a2.43.0-1ubuntu7.3")
	entries, err := Manifest(lockFor(curl, git))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(entries, []Entry{curl, git}) {
		t.Errorf("Manifest =\n%+v\nwant\n%+v", entries, []Entry{curl, git})
	}
	if TotalSize(entries) != curl.Size+git.Size {
		t.Errorf("TotalSize = %d", TotalSize(entries))
	}
}

// TestManifestIncludesTheDiskToolsOnce: a disk image's lock names the tools
// tree's packages too, vendored beside the image's; a file both hold is
// fetched once, and one file name with two checksums is an edited lock.
func TestManifestIncludesTheDiskToolsOnce(t *testing.T) {
	curl, e2fsprogs := entryFor("curl", "1"), entryFor("e2fsprogs", "1.47.2-3ubuntu1")
	lock := lockFor(curl)
	lock.Target = recipe.TargetDisk
	shared := lock.Packages[0]
	shared.SHA256 = strings.ToUpper(shared.SHA256) // the same checksum, however spelled
	lock.DiskTools = []recipe.LockPackage{
		{Name: e2fsprogs.Package, Version: e2fsprogs.Version, Arch: e2fsprogs.Arch, SHA256: e2fsprogs.SHA256, Size: e2fsprogs.Size, Filename: e2fsprogs.URLPath},
		shared,
	}
	entries, err := Manifest(lock)
	if err != nil {
		t.Fatal(err)
	}
	if want := []Entry{curl, e2fsprogs}; !slices.Equal(entries, want) {
		t.Errorf("Manifest =\n%+v\nwant\n%+v", entries, want)
	}

	differentChecksum := lock
	differentChecksum.DiskTools = slices.Clone(lock.DiskTools)
	differentChecksum.DiskTools[1].SHA256 = e2fsprogs.SHA256
	noChecksum := lock
	noChecksum.DiskTools = slices.Clone(lock.DiskTools)
	noChecksum.DiskTools[0].SHA256 = ""
	escaping := lock
	escaping.DiskTools = slices.Clone(lock.DiskTools)
	escaping.DiskTools[0].Filename = "../escape.deb"
	unknownSource := lock
	unknownSource.DiskTools = slices.Clone(lock.DiskTools)
	unknownSource.DiskTools[0].Source = "nowhere"
	for _, testCase := range []struct {
		name string
		lock recipe.Lockfile
	}{
		{"one file name, two checksums", differentChecksum},
		{"a tool without a checksum", noChecksum},
		{"a tool whose file name escapes the pool", escaping},
		{"a tool from a source the lock does not describe", unknownSource},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := Manifest(testCase.lock); !errors.Is(err, ErrBadLock) {
				t.Errorf("Manifest error = %v, want ErrBadLock", err)
			}
		})
	}
}

func TestManifestRefusals(t *testing.T) {
	uppercaseDigest := lockFor(entryFor("curl", "1"))
	uppercaseDigest.Packages[0].SHA256 = strings.ToUpper(uppercaseDigest.Packages[0].SHA256)
	if entries, err := Manifest(uppercaseDigest); err != nil || entries[0].SHA256 != strings.ToLower(uppercaseDigest.Packages[0].SHA256) {
		t.Errorf("an uppercase digest should be accepted and lowercased: %v, %+v", err, entries)
	}

	version2 := lockFor(entryFor("curl", "1"))
	version2.Version = 2
	oldLock := lockFor(entryFor("curl", "1"))
	oldLock.Packages[0].SHA256, oldLock.Packages[0].Size, oldLock.Packages[0].Filename = "", 0, ""
	duplicate := lockFor(entryFor("curl", "1"), entryFor("curl", "1"))
	duplicate.Packages[1].Name = "curl-copy"
	// Another family's lock names another family's files.
	otherFamily := lockFor(entryFor("curl", "1"))
	otherFamily.Distro = "debian"
	fedoraLock := lockFor(entryFor("curl", "1"))
	fedoraLock.Distro = "fedora"
	testCases := []struct {
		name      string
		lock      recipe.Lockfile
		wantError error
	}{
		{name: "format version 2", lock: version2, wantError: ErrBadLock},
		{name: "another family", lock: otherFamily, wantError: ErrBadLock},
		{name: "a Fedora lock naming .deb files", lock: fedoraLock, wantError: ErrBadLock},
		{name: "frostroot 0.3 lock", lock: oldLock, wantError: ErrNoChecksums},
		{name: "two packages with one file name", lock: duplicate, wantError: ErrBadLock},
	}
	for _, badFileName := range []string{"/etc/passwd", "../escape.deb", "pool/../../escape.deb", "pool/main/c/curl/notadeb", ".deb", "pool/./x.deb"} {
		lock := lockFor(entryFor("curl", "1"))
		lock.Packages[0].Filename = badFileName
		testCases = append(testCases, struct {
			name      string
			lock      recipe.Lockfile
			wantError error
		}{name: "filename " + badFileName, lock: lock, wantError: ErrBadLock})
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := Manifest(testCase.lock); !errors.Is(err, testCase.wantError) {
				t.Errorf("Manifest error = %v, want %v", err, testCase.wantError)
			}
		})
	}
}

// TestPoolFileNamesRefuseControlCharactersAndWhitespace: a lock's filename
// with a newline in it was accepted and written as it is into the local
// Packages index an offline build installs from. Real names, with their
// "+", "~" and "%3a", still pass.
func TestPoolFileNamesRefuseControlCharactersAndWhitespace(t *testing.T) {
	kinds := map[string]struct {
		poolFileName func(string) (string, error)
		good         []string
		suffix       string
	}{
		"deb": {poolFileName, []string{
			"pool/main/g/glibc/libc6_2.39-0ubuntu8.4_amd64.deb",
			"pool/main/g/git/git_1%3a2.43.0-1ubuntu7.3_amd64.deb",
			"pool/main/g/gcc-14/libstdc++6_14.2.0-4ubuntu2~24.04_amd64.deb",
		}, ".deb"},
		"wheel": {wheelPoolFileName, []string{
			"numpy-2.5.3-cp312-cp312-manylinux_2_27_x86_64.manylinux_2_28_x86_64.whl",
			"six-1.17.0-py2.py3-none-any.whl",
		}, ".whl"},
		"rpm": {rpmPoolFileName, []string{
			"Packages/g/glibc-2.43-2.fc44.x86_64.rpm",
			"Packages/l/libstdc++-15.2.1-1.fc44.x86_64.rpm",
			"Packages/v/vim-enhanced-9.1.1000-1.fc44.x86_64.rpm",
		}, ".rpm"},
	}
	for kind, test := range kinds {
		t.Run(kind, func(t *testing.T) {
			for _, good := range test.good {
				if _, err := test.poolFileName(good); err != nil {
					t.Errorf("a real name is refused: %v", err)
				}
			}
			for _, hidden := range []string{"\n", "\r", "\t", " ", "\x7f", "\x1b", "\u0085", " ", " "} {
				for _, bad := range []string{"x" + hidden + "y" + test.suffix, hidden + "x" + test.suffix} {
					if _, err := test.poolFileName(bad); err == nil || !strings.Contains(err.Error(), "control character or whitespace") {
						t.Errorf("filename %q: error = %v, want a refusal of the character", bad, err)
					}
				}
			}
		})
	}
	// The directory a deb or an rpm lives in is checked as well: the whole
	// filename is joined to the URL the file is fetched from.
	for _, bad := range []string{"pool/main\n/x.deb", "Packages/g\t/x.rpm"} {
		check := poolFileName
		if strings.HasSuffix(bad, ".rpm") {
			check = rpmPoolFileName
		}
		if _, err := check(bad); err == nil {
			t.Errorf("filename %q is accepted", bad)
		}
	}
}

// TestManifestsRefuseCredentials: an edited Ubuntu lock whose mirror, source
// or wheel URL carried a user and password was fetched with them, and vendor
// printed the password in its subtitle and in the error of a failed
// download. A refusal names the URL, never the secret.
func TestManifestsRefuseCredentials(t *testing.T) {
	withRepository := func(repositoryURL string) recipe.Lockfile {
		fromDocker := entryFor("docker-ce", "3")
		fromDocker.Source = "docker"
		lock := lockFor(entryFor("curl", "1"), fromDocker)
		lock.Repositories = []recipe.LockRepository{{Name: "docker", URL: repositoryURL, Suite: "noble", Components: []string{"stable"}}}
		return lock
	}
	withMirror := func(mirrorURL string) recipe.Lockfile {
		lock := lockFor(entryFor("curl", "1"))
		lock.Mirror = mirrorURL
		return lock
	}
	withWheelURL := func(wheelURL string) recipe.Lockfile {
		numpy := wheelEntry("https://files.pythonhosted.org", "numpy", "2.5.3")
		numpy.URL = wheelURL
		return wheelLock(numpy)
	}
	refusals := map[string]func() error{
		"mirror": func() error {
			_, err := Manifest(withMirror("http://buildbot:s3cret@archive.example/ubuntu"))
			return err
		},
		"mirror url.Parse refuses": func() error {
			_, err := Manifest(withMirror("http://deploy:s3cret%t@archive.example/ubuntu"))
			return err
		},
		"repository url": func() error {
			_, err := Manifest(withRepository("https://s3cret@download.example/linux/ubuntu"))
			return err
		},
		"wheel url": func() error {
			_, err := WheelManifest(withWheelURL("https://ci:s3cret@files.example/packages/numpy-2.5.3-py3-none-any.whl"))
			return err
		},
		"wheel url, not https either": func() error {
			_, err := WheelManifest(withWheelURL("http://ci:s3cret@files.example/packages/numpy-2.5.3-py3-none-any.whl"))
			return err
		},
	}
	// Passwords with "?" or "#" in them, which net/url does not read as a
	// userinfo while apt and the downloader's text still carry them.
	for _, shape := range []string{
		"https://deploy:12?s3cret@archive.example/ubuntu",
		"https://deploy:pa?s3cret@archive.example/ubuntu",
		"https://deploy:pa#s3cret@archive.example/ubuntu",
		"user:s3cret@archive.example/ubuntu",
		"https:/user:s3cret@archive.example/ubuntu",
		"https://user:pw@archive.example/ubuntu?token=s3cret",
	} {
		refusals["mirror "+shape] = func() error {
			_, err := Manifest(withMirror(shape))
			return err
		}
		refusals["repository "+shape] = func() error {
			_, err := Manifest(withRepository(shape))
			return err
		}
		refusals["wheel url "+shape] = func() error {
			_, err := WheelManifest(withWheelURL(shape + "/numpy-2.5.3-py3-none-any.whl"))
			return err
		}
	}
	for name, refusal := range refusals {
		t.Run(name, func(t *testing.T) {
			err := refusal()
			if !errors.Is(err, ErrBadLock) {
				t.Fatalf("error = %v, want ErrBadLock", err)
			}
			if strings.Contains(err.Error(), "s3cret") {
				t.Errorf("the refusal quotes the secret: %v", err)
			}
			if !strings.Contains(err.Error(), "REDACTED@") || !strings.Contains(err.Error(), "credentials") {
				t.Errorf("the refusal should name the URL, redacted, and say why: %v", err)
			}
		})
	}
	// A plain http mirror is common and stays allowed, as does a source.
	if _, err := Manifest(withRepository("http://download.example/linux/ubuntu")); err != nil {
		t.Errorf("a plain http source is refused: %v", err)
	}
}

// TestManifestsRefuseAnURLThatIsNotPlain: a hand-edited lock's mirror or
// source with a query, a fragment or no host was taken as it was, and a
// wheel's http URL was quoted whole, so a token in a query reached stderr.
// Each is refused, and the refusal names the URL without the token.
func TestManifestsRefuseAnURLThatIsNotPlain(t *testing.T) {
	withRepository := func(repositoryURL string) recipe.Lockfile {
		fromDocker := entryFor("docker-ce", "3")
		fromDocker.Source = "docker"
		lock := lockFor(entryFor("curl", "1"), fromDocker)
		lock.Repositories = []recipe.LockRepository{{Name: "docker", URL: repositoryURL, Suite: "noble", Components: []string{"stable"}}}
		return lock
	}
	withMirror := func(mirrorURL string) recipe.Lockfile {
		lock := lockFor(entryFor("curl", "1"))
		lock.Mirror = mirrorURL
		return lock
	}
	refusals := map[string]func() error{
		"mirror with a query": func() error {
			_, err := Manifest(withMirror("https://mirror.example/ubuntu?token=s3cret"))
			return err
		},
		"mirror with a fragment": func() error {
			_, err := Manifest(withMirror("http://mirror.example/ubuntu#s3cret"))
			return err
		},
		"mirror with an empty query": func() error {
			_, err := Manifest(withMirror("http://mirror.example/ubuntu?"))
			return err
		},
		"mirror with no host": func() error {
			_, err := Manifest(withMirror("http:///ubuntu"))
			return err
		},
		"mirror of another scheme": func() error {
			_, err := Manifest(withMirror("ftp://mirror.example/ubuntu"))
			return err
		},
		"repository with a query": func() error {
			_, err := Manifest(withRepository("https://download.example/linux/ubuntu?token=s3cret"))
			return err
		},
		"wheel url, not https, with a query": func() error {
			numpy := wheelEntry("https://files.pythonhosted.org", "numpy", "2.5.3")
			numpy.URL = "http://index.example/numpy-2.5.3-py3-none-any.whl?token=s3cret"
			_, err := WheelManifest(wheelLock(numpy))
			return err
		},
	}
	for name, refusal := range refusals {
		t.Run(name, func(t *testing.T) {
			err := refusal()
			if !errors.Is(err, ErrBadLock) {
				t.Fatalf("error = %v, want ErrBadLock", err)
			}
			if strings.Contains(err.Error(), "s3cret") {
				t.Errorf("the refusal quotes the token: %v", err)
			}
		})
	}
	// Every URL a build records still passes: the archive's own over http,
	// a mirror with a port, a source over https, and a lock with no mirror.
	for _, mirrorURL := range []string{"", "http://archive.ubuntu.com/ubuntu", "http://127.0.0.1:8080/ubuntu/", "https://mirror.example/ubuntu"} {
		if _, err := Manifest(withMirror(mirrorURL)); err != nil {
			t.Errorf("the mirror %q is refused: %v", mirrorURL, err)
		}
	}
	if _, err := Manifest(withRepository("https://download.docker.com/linux/ubuntu")); err != nil {
		t.Errorf("an https source is refused: %v", err)
	}
}

func TestVerify(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "debs")
	present, missing, wrongContent, wrongSize := entryFor("present", "1"), entryFor("missing", "1"), entryFor("content", "1"), entryFor("size", "1")
	writeEntry(t, dir, present)
	if err := os.WriteFile(filepath.Join(dir, wrongContent.FileName), []byte(strings.Repeat("y", int(wrongContent.Size))), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, wrongSize.FileName), []byte("short"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A stale package, a download cut short by an abandoned run, and a file
	// that is neither.
	for _, extra := range []string{"stale_0.9_amd64.deb", ".cut_1_amd64.deb.4242.tmp", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, extra), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var checks []int
	status, err := Verify(context.Background(), dir, []Entry{present, missing, wrongContent, wrongSize}, func(checked, total int) {
		if total != 4 {
			t.Errorf("total = %d, want 4", total)
		}
		checks = append(checks, checked)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Present) != 1 || status.Present[0].Package != "present" {
		t.Errorf("Present = %+v", status.Present)
	}
	if len(status.Missing) != 1 || status.Missing[0].Package != "missing" {
		t.Errorf("Missing = %+v", status.Missing)
	}
	if len(status.Corrupt) != 2 {
		t.Errorf("Corrupt = %+v, want the wrong content and the wrong size", status.Corrupt)
	}
	if !slices.Equal(status.Extra, []string{".cut_1_amd64.deb.4242.tmp", "stale_0.9_amd64.deb"}) {
		t.Errorf("Extra = %q, want the stale .deb and the download cut short, not notes.txt", status.Extra)
	}
	if status.Complete() {
		t.Error("Complete() = true with missing and corrupt files")
	}
	if !slices.Equal(checks, []int{1, 2, 3, 4}) {
		t.Errorf("progress = %v", checks)
	}
	description := status.Describe(2)
	if !strings.Contains(description, "and 1 more") || strings.Count(description, ".deb") != 2 {
		t.Errorf("Describe(2) = %q, want two names and a count", description)
	}
	if status.Describe(10) == "" || strings.Contains(status.Describe(10), "more") {
		t.Errorf("Describe(10) = %q", status.Describe(10))
	}
}

// TestVerifyStopsWhenCanceled: Ctrl-C while a pool of gigabytes was checked
// waited for every file to be hashed.
func TestVerifyStopsWhenCanceled(t *testing.T) {
	dir := t.TempDir()
	var entries []Entry
	for _, name := range []string{"curl", "git", "libc6"} {
		entry := entryFor(name, "1")
		if err := os.WriteFile(filepath.Join(dir, entry.FileName), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, entry)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var checks []int
	_, err := Verify(ctx, dir, entries, func(checked, _ int) {
		checks = append(checks, checked)
		cancel()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Verify error = %v, want context.Canceled", err)
	}
	if !slices.Equal(checks, []int{1}) {
		t.Errorf("checked %v, want the first file only", checks)
	}
	if _, err := Prune(ctx, dir, entries[:1]); !errors.Is(err, context.Canceled) {
		t.Errorf("Prune error = %v, want context.Canceled", err)
	}
	for _, entry := range entries {
		if _, err := os.Stat(filepath.Join(dir, entry.FileName)); err != nil {
			t.Errorf("a canceled prune removed %s: %v", entry.FileName, err)
		}
	}
}

// TestAPoolThatCannotBeReadSaysSo: a pool file the check could not read
// came back as the bare error of the file system, which vendor and build
// took for a failed download or build and exited 2. A pool directory that
// is a file stands in for an unreadable one on Unix, where looking a file
// up in it fails with ENOTDIR; on Windows it does not fail, so that part
// runs on Unix only. A directory where a file belongs stands in at
// staging, on both.
func TestAPoolThatCannotBeReadSaysSo(t *testing.T) {
	entry := entryFor("curl", "1")
	if runtime.GOOS != "windows" {
		notADirectory := filepath.Join(t.TempDir(), "debs")
		if err := os.WriteFile(notADirectory, []byte("not a directory"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Verify(context.Background(), notADirectory, []Entry{entry}, nil); !errors.Is(err, ErrPoolRead) {
			t.Errorf("Verify error = %v, want ErrPoolRead", err)
		}
		if _, err := Prune(context.Background(), notADirectory, nil); !errors.Is(err, ErrPoolRead) {
			t.Errorf("Prune error = %v, want ErrPoolRead", err)
		}
	}

	// Staging: a file gone since the check, and a directory where it
	// belongs, which no system reads as a file.
	dir := t.TempDir()
	err := StageFiles(dir, []Entry{entry}, t.TempDir(), nil)
	if !errors.Is(err, ErrPoolRead) || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("staging a file gone: error = %v, want ErrPoolRead and os.ErrNotExist", err)
	}
	if err := os.Mkdir(filepath.Join(dir, entry.FileName), 0o755); err != nil {
		t.Fatal(err)
	}
	err = Stage(dir, []Entry{entry}, t.TempDir(), deb.FlatRelease{Suite: "noble", Arch: "amd64"}, nil)
	if !errors.Is(err, ErrPoolRead) {
		t.Errorf("staging a directory: error = %v, want ErrPoolRead", err)
	}
	// A destination that cannot be written is not the pool's.
	if err := os.Remove(filepath.Join(dir, entry.FileName)); err != nil {
		t.Fatal(err)
	}
	writeEntry(t, dir, entry)
	destination := filepath.Join(t.TempDir(), "staged")
	if err := os.WriteFile(destination, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := StageFiles(dir, []Entry{entry}, destination, nil); err == nil || errors.Is(err, ErrPoolRead) {
		t.Errorf("staging into a file: error = %v, want an error that is not ErrPoolRead", err)
	}
}

// TestAPoolFileThatCannotBeReadSaysSo is the case the test above stands in
// for: a file left readable by root only, by a sudo vendor, say. Neither
// Windows nor root can make one.
func TestAPoolFileThatCannotBeReadSaysSo(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file this user cannot read: chmod does that only on Unix, and not to root")
	}
	dir := t.TempDir()
	entry := entryFor("curl", "1")
	writeEntry(t, dir, entry)
	unreadable := filepath.Join(dir, entry.FileName)
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o644) }) // so that TempDir can remove it
	if _, err := Verify(context.Background(), dir, []Entry{entry}, nil); !errors.Is(err, ErrPoolRead) {
		t.Errorf("Verify error = %v, want ErrPoolRead", err)
	}
	if _, err := Fetch(context.Background(), FetchOptions{Dir: dir, Entries: []Entry{entry}, Sleep: noSleep}); !errors.Is(err, ErrPoolRead) {
		t.Errorf("Fetch error = %v, want ErrPoolRead", err)
	}
	if err := StageFiles(dir, []Entry{entry}, t.TempDir(), nil); !errors.Is(err, ErrPoolRead) {
		t.Errorf("StageFiles error = %v, want ErrPoolRead", err)
	}
}

func TestVerifyMissingDirectory(t *testing.T) {
	entry := entryFor("curl", "1")
	status, err := Verify(context.Background(), filepath.Join(t.TempDir(), "nowhere"), []Entry{entry}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Missing) != 1 || !strings.Contains(status.Describe(10), "curl_1_amd64.deb (missing)") {
		t.Errorf("status = %+v", status)
	}
	if complete, err := Verify(context.Background(), t.TempDir(), nil, nil); err != nil || !complete.Complete() || complete.Describe(10) != "" {
		t.Errorf("an empty pool for an empty manifest is complete: %+v, %v", complete, err)
	}
}

func TestPrune(t *testing.T) {
	dir := t.TempDir()
	keep := entryFor("keep", "1")
	writeEntry(t, dir, keep)
	for _, name := range []string{"old_1_amd64.deb", "older_1_amd64.deb", ".older_1_amd64.deb.4242.tmp", "README"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := Prune(context.Background(), dir, []Entry{keep})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(removed, []string{".older_1_amd64.deb.4242.tmp", "old_1_amd64.deb", "older_1_amd64.deb"}) {
		t.Errorf("removed = %q", removed)
	}
	remaining, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range remaining {
		names = append(names, entry.Name())
	}
	if !slices.Equal(names, []string{"README", keep.FileName}) {
		t.Errorf("remaining = %q, want the kept package and the unrelated file", names)
	}
}

func TestFetchFreshPool(t *testing.T) {
	entries := []Entry{entryFor("curl", "1"), entryFor("git", "2"), entryFor("tzdata", "3")}
	mirror := newFakeMirror(t, entries...)
	options := fetchOptions(t, mirror, entries...)
	var lastDone, lastTotal int64
	var finished []string
	options.OnDownloaded = func(done, total int64) {
		if done < lastDone {
			t.Errorf("progress went backwards: %d after %d", done, lastDone)
		}
		lastDone, lastTotal = done, total
	}
	options.OnFileDone = func(entry Entry, sourceURL string) {
		finished = append(finished, entry.Package)
		if !strings.HasPrefix(sourceURL, mirror.server.URL+"/pool/main/") {
			t.Errorf("source URL = %q, want the mirror", sourceURL)
		}
	}
	summary, err := Fetch(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	assertPoolHolds(t, options.Dir, entries...)
	if summary.Fetched != 3 || summary.Present != 0 || summary.Replaced != 0 || summary.FetchedBytes != TotalSize(entries) {
		t.Errorf("summary = %+v", summary)
	}
	if lastDone != TotalSize(entries) || lastTotal != TotalSize(entries) {
		t.Errorf("final progress = %d / %d, want %d / %d", lastDone, lastTotal, TotalSize(entries), TotalSize(entries))
	}
	slices.Sort(finished)
	if !slices.Equal(finished, []string{"curl", "git", "tzdata"}) {
		t.Errorf("finished = %q", finished)
	}
	if mirror.requestCount() != 3 {
		t.Errorf("requests = %d, want one per file", mirror.requestCount())
	}
}

func TestFetchResumesAndReplacesCorruptFiles(t *testing.T) {
	present, corrupt, missing := entryFor("present", "1"), entryFor("corrupt", "1"), entryFor("missing", "1")
	mirror := newFakeMirror(t, present, corrupt, missing)
	options := fetchOptions(t, mirror, present, corrupt, missing)
	writeEntry(t, options.Dir, present)
	if err := os.WriteFile(filepath.Join(options.Dir, corrupt.FileName), []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(options.Dir, "stale_1_amd64.deb"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	var replaced []string
	options.OnReplaced = func(entry Entry) { replaced = append(replaced, entry.Package) }
	summary, err := Fetch(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Present != 1 || summary.Fetched != 2 || summary.Replaced != 1 || !slices.Equal(summary.Extra, []string{"stale_1_amd64.deb"}) {
		t.Errorf("summary = %+v", summary)
	}
	if !slices.Equal(replaced, []string{"corrupt"}) {
		t.Errorf("replaced = %q", replaced)
	}
	if mirror.requestCount() != 2 {
		t.Errorf("requests = %d, want only the missing and the corrupt file", mirror.requestCount())
	}
	if err := os.Remove(filepath.Join(options.Dir, "stale_1_amd64.deb")); err != nil {
		t.Fatal(err)
	}
	assertPoolHolds(t, options.Dir, present, corrupt, missing)

	// Nothing to do the second time: no request at all.
	summary, err = Fetch(context.Background(), options)
	if err != nil || summary.Fetched != 0 || summary.Present != 3 || mirror.requestCount() != 2 {
		t.Errorf("second fetch: summary %+v, err %v, requests %d", summary, err, mirror.requestCount())
	}
}

func TestFetchFallsBackWhenTheMirrorDroppedAFile(t *testing.T) {
	dropped, kept := entryFor("dropped", "1"), entryFor("kept", "1")
	mirror := newFakeMirror(t, kept)
	librarian := newFakeMirror(t, dropped)
	librarian.files["+files/"+dropped.FileName] = fileContent(dropped.FileName)
	options := fetchOptions(t, mirror, dropped, kept)
	options.Fallback = func(entry Entry) string { return librarian.server.URL + "/+files/" + entry.FileName }
	sources := map[string]string{}
	options.OnFileDone = func(entry Entry, sourceURL string) { sources[entry.Package] = sourceURL }
	if _, err := Fetch(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	assertPoolHolds(t, options.Dir, dropped, kept)
	if !strings.HasPrefix(sources["dropped"], librarian.server.URL) || !strings.HasPrefix(sources["kept"], mirror.server.URL) {
		t.Errorf("sources = %v", sources)
	}
}

// TestFetchGoesOnPastAFileThatFails: one file the mirror has lost does not
// cost the others. It did: the first failure ended the run, and a run from
// another mirror then had nearly every file to fetch again. Every failure
// is returned, by file name, and the second run asks only for those.
func TestFetchGoesOnPastAFileThatFails(t *testing.T) {
	gone, broken := entryFor("agone", "1"), entryFor("broken", "1")
	kept := []Entry{entryFor("curl", "1"), entryFor("git", "1"), entryFor("tzdata", "1"), entryFor("zlib", "1")}
	mirror := newFakeMirror(t, kept...)
	mirror.statuses[broken.URLPath] = []int{http.StatusBadGateway, http.StatusBadGateway}
	options := fetchOptions(t, mirror, append([]Entry{gone, broken}, kept...)...)
	// One at a time, the failing files first: the others come after them.
	options.Workers = 1
	summary, err := Fetch(context.Background(), options)
	var failures *FetchFailuresError
	if !errors.As(err, &failures) || len(failures.Failures) != 2 || failures.Stopped {
		t.Fatalf("err = %v, want both failures and no early stop", err)
	}
	if failures.Failures[0].Entry.Package != "agone" || failures.Failures[1].Entry.Package != "broken" {
		t.Errorf("failures = %v, want agone then broken, by file name", err)
	}
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "2 files could not be fetched") || !strings.Contains(err.Error(), "502") {
		t.Errorf("err = %v, want the count, ErrNotFound and the status", err)
	}
	if summary.Fetched != len(kept) {
		t.Errorf("fetched %d files, want the %d the mirror has", summary.Fetched, len(kept))
	}
	assertPoolHolds(t, options.Dir, kept...)

	// The second run, from a mirror that has them, fetches those two only.
	second := newFakeMirror(t, gone, broken)
	options.MirrorURL = second.server.URL
	summary, err = Fetch(context.Background(), options)
	if err != nil || summary.Fetched != 2 || summary.Present != len(kept) || second.requestCount() != 2 {
		t.Errorf("second fetch: summary %+v, err %v, requests %d; want only the two that failed", summary, err, second.requestCount())
	}
}

// TestFetchGoesOnPastManyFilesAmongOnesThatArrive: an archive that has
// dropped many packages of a lock still has the others, so files that fail
// among files that arrive never stop the fetch, however many. Counting
// every failure stopped the rebuild of the guest image at a tenth of it:
// the archive had dropped 72 of its 662 packages.
func TestFetchGoesOnPastManyFilesAmongOnesThatArrive(t *testing.T) {
	var entries, kept []Entry
	for i := range maxFetchFailures + 10 {
		arrives := entryFor(fmt.Sprintf("pkg%02d-kept", i), "1")
		entries = append(entries, entryFor(fmt.Sprintf("pkg%02d-dropped", i), "1"), arrives)
		kept = append(kept, arrives)
	}
	mirror := newFakeMirror(t, kept...)
	options := fetchOptions(t, mirror, entries...)
	options.Workers = 1
	summary, err := Fetch(context.Background(), options)
	var failures *FetchFailuresError
	if !errors.As(err, &failures) || len(failures.Failures) != len(kept) || failures.Stopped {
		t.Fatalf("err = %v, want %d failures and no early stop", err, len(kept))
	}
	if summary.Fetched != len(kept) {
		t.Errorf("fetched %d files, want the %d the mirror has", summary.Fetched, len(kept))
	}
	assertPoolHolds(t, options.Dir, kept...)
}

// TestFetchStopsAskingAMirrorThatIsDown: after maxFetchFailures files have
// failed in a row the fetch stops, and says the others were not asked for.
func TestFetchStopsAskingAMirrorThatIsDown(t *testing.T) {
	var entries []Entry
	for i := range maxFetchFailures + 15 {
		entries = append(entries, entryFor(fmt.Sprintf("lost%02d", i), "1"))
	}
	mirror := newFakeMirror(t)
	options := fetchOptions(t, mirror, entries...)
	options.Workers = 1
	_, err := Fetch(context.Background(), options)
	var failures *FetchFailuresError
	if !errors.As(err, &failures) || len(failures.Failures) != maxFetchFailures || !failures.Stopped {
		t.Fatalf("err = %v, want %d failures and an early stop", err, maxFetchFailures)
	}
	if mirror.requestCount() != maxFetchFailures || !strings.Contains(err.Error(), "the others were not asked for") {
		t.Errorf("requests = %d, err = %v; want %d requests and the stop said", mirror.requestCount(), err, maxFetchFailures)
	}
}

func TestFetchNotFoundAnywhere(t *testing.T) {
	gone := entryFor("gone", "1")
	mirror := newFakeMirror(t)
	options := fetchOptions(t, mirror, gone)
	options.Fallback = fallbackTo(mirror)
	_, err := Fetch(context.Background(), options)
	var fetchErr *FetchError
	if !errors.Is(err, ErrNotFound) || !errors.As(err, &fetchErr) || fetchErr.Entry.Package != "gone" {
		t.Fatalf("err = %v, want ErrNotFound naming the package", err)
	}
	if !strings.Contains(err.Error(), "nor") || !strings.Contains(err.Error(), "+files/gone_1_amd64.deb") {
		t.Errorf("err = %v, want both URLs", err)
	}
	if mirror.requestCount() != 2 {
		t.Errorf("requests = %d, want the mirror then the fallback, no retries for 404", mirror.requestCount())
	}
	assertPoolHolds(t, options.Dir)
}

// fallbackTo returns a Fallback pointing at mirror's +files path, shaped
// like LaunchpadURL.
func fallbackTo(mirror *fakeMirror) func(Entry) string {
	return func(entry Entry) string { return mirror.server.URL + "/+files/" + entry.FileName }
}

func TestFetchWithoutFallbackReportsTheMirrorOnly(t *testing.T) {
	gone := entryFor("gone", "1")
	mirror := newFakeMirror(t)
	options := fetchOptions(t, mirror, gone)
	_, err := Fetch(context.Background(), options)
	if !errors.Is(err, ErrNotFound) || strings.Contains(err.Error(), "nor") || mirror.requestCount() != 1 {
		t.Fatalf("err = %v, requests = %d", err, mirror.requestCount())
	}
}

func TestFetchMismatchLeavesNothing(t *testing.T) {
	entry := entryFor("curl", "1")
	testCases := []struct {
		name    string
		content []byte
	}{
		{name: "same size, other content", content: []byte(strings.Repeat("z", int(entry.Size)))},
		{name: "other size", content: []byte("tiny")},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			mirror := newFakeMirror(t)
			mirror.files[entry.URLPath] = testCase.content
			options := fetchOptions(t, mirror, entry)
			_, err := Fetch(context.Background(), options)
			if !errors.Is(err, ErrMismatch) || !strings.Contains(err.Error(), "curl 1") {
				t.Fatalf("err = %v, want ErrMismatch naming the package", err)
			}
			if mirror.requestCount() != 1 {
				t.Errorf("requests = %d, want no retry for a mismatch", mirror.requestCount())
			}
			assertPoolHolds(t, options.Dir)
		})
	}
}

// TestFetchDoesNotRetryAPoolItCannotWrite: a full disk or a directory its
// owner cannot write fails every attempt the same way. It was retried,
// then reported as a failed download, which vendor exits 2 for.
func TestFetchDoesNotRetryAPoolItCannotWrite(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a directory without write permission keeps its owner out on Unix only, and never root")
	}
	entry := entryFor("curl", "1")
	mirror := newFakeMirror(t, entry)
	options := fetchOptions(t, mirror, entry)
	if err := os.MkdirAll(options.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(options.Dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(options.Dir, 0o755) })
	_, err := Fetch(context.Background(), options)
	if !errors.Is(err, ErrPoolWrite) || !strings.Contains(err.Error(), "curl 1") {
		t.Fatalf("err = %v, want ErrPoolWrite naming the package", err)
	}
	if mirror.requestCount() != 1 {
		t.Errorf("requests = %d, want no retry for a pool that cannot be written", mirror.requestCount())
	}
}

func TestFetchRetriesServerErrorsOnce(t *testing.T) {
	entry := entryFor("curl", "1")
	t.Run("recovers", func(t *testing.T) {
		mirror := newFakeMirror(t, entry)
		mirror.statuses[entry.URLPath] = []int{http.StatusInternalServerError}
		options := fetchOptions(t, mirror, entry)
		if _, err := Fetch(context.Background(), options); err != nil {
			t.Fatal(err)
		}
		assertPoolHolds(t, options.Dir, entry)
		if mirror.requestCount() != 2 {
			t.Errorf("requests = %d, want a retry", mirror.requestCount())
		}
	})
	t.Run("gives up", func(t *testing.T) {
		mirror := newFakeMirror(t, entry)
		mirror.statuses[entry.URLPath] = []int{http.StatusBadGateway, http.StatusBadGateway}
		options := fetchOptions(t, mirror, entry)
		_, err := Fetch(context.Background(), options)
		if err == nil || !strings.Contains(err.Error(), "502") || !strings.Contains(err.Error(), mirror.server.URL) {
			t.Fatalf("err = %v, want the status and the URL", err)
		}
		if mirror.requestCount() != 2 {
			t.Errorf("requests = %d, want exactly one retry", mirror.requestCount())
		}
		assertPoolHolds(t, options.Dir)
	})
}

func TestFetchCanceledRemovesPartialFiles(t *testing.T) {
	entry := entryFor("big", "1")
	entry.Size = 1 << 20
	entry.SHA256 = strings.Repeat("0", 64)
	released := make(chan struct{})
	started := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Length", "1048576")
		_, _ = writer.Write(make([]byte, 4096)) // half a file, then wait for the cancel
		if flusher, canFlush := writer.(http.Flusher); canFlush {
			flusher.Flush()
		}
		started <- struct{}{}
		<-released
	}))
	t.Cleanup(func() { close(released); server.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	options := FetchOptions{Dir: t.TempDir(), Entries: []Entry{entry}, MirrorURL: server.URL, Sleep: noSleep}
	result := make(chan error, 1)
	go func() {
		_, err := Fetch(ctx, options)
		result <- err
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the download never started")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Fetch did not return after cancel")
	}
	assertPoolHolds(t, options.Dir)
}

// TestFetchFailsADownloadThatStalls: the client's timeout covers the
// headers only, so a server that sent half a file and then nothing, with
// the connection still open, held vendor until someone pressed Ctrl-C.
// A download that receives nothing for the stall timeout fails, after the
// one retry a failed download gets, and leaves no partial file.
func TestFetchFailsADownloadThatStalls(t *testing.T) {
	entry := entryFor("big", "1")
	entry.Size = 1 << 20
	entry.SHA256 = strings.Repeat("0", 64)
	released := make(chan struct{})
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		attempts.Add(1)
		writer.Header().Set("Content-Length", "1048576")
		_, _ = writer.Write(make([]byte, 4096))
		if flusher, canFlush := writer.(http.Flusher); canFlush {
			flusher.Flush()
		}
		select { // half a file, then nothing, until the client gives up
		case <-released:
		case <-request.Context().Done():
		}
	}))
	t.Cleanup(func() { close(released); server.Close() })
	options := FetchOptions{Dir: t.TempDir(), Entries: []Entry{entry}, MirrorURL: server.URL, Sleep: noSleep, StallTimeout: 200 * time.Millisecond}
	result := make(chan error, 1)
	go func() {
		_, err := Fetch(context.Background(), options)
		result <- err
	}()
	select {
	case err := <-result:
		if !errors.Is(err, ErrStalled) {
			t.Errorf("err = %v, want ErrStalled", err)
		}
		if got := attempts.Load(); got != 2 {
			t.Errorf("the file was asked for %d times, want twice: once, and the one retry", got)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Fetch is still waiting on a download that stalled")
	}
	assertPoolHolds(t, options.Dir)
}

func TestFetchManyFilesWithSeveralWorkers(t *testing.T) {
	var entries []Entry
	for i := range 25 {
		entries = append(entries, entryFor("pkg"+strings.Repeat("a", i%5)+string(rune('a'+i)), "1"))
	}
	mirror := newFakeMirror(t, entries...)
	options := fetchOptions(t, mirror, entries...)
	options.Workers = 4
	var progressCalls atomic.Int64
	var lastDone int64
	options.OnDownloaded = func(done, total int64) {
		progressCalls.Add(1)
		if done < lastDone || done > total {
			t.Errorf("progress %d after %d, total %d", done, lastDone, total)
		}
		lastDone = done
	}
	summary, err := Fetch(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	assertPoolHolds(t, options.Dir, entries...)
	if summary.Fetched != 25 || lastDone != TotalSize(entries) {
		t.Errorf("summary = %+v, final progress %d", summary, lastDone)
	}
}

func TestStageBuildsARepository(t *testing.T) {
	poolDir := t.TempDir()
	hello := debtest.Build(t, poolDir, "hello_2.10-3build1_amd64.deb", ".zst", debtest.Control("hello", "2.10-3build1", "amd64"))
	adduser := debtest.Build(t, poolDir, "adduser_3.137ubuntu1_all.deb", ".gz", debtest.Control("adduser", "3.137ubuntu1", "all"))
	var entries []Entry
	for _, path := range []string{hello, adduser} {
		size, digest, err := deb.SHA256File(path)
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, Entry{Package: strings.SplitN(filepath.Base(path), "_", 2)[0], FileName: filepath.Base(path), Size: size, SHA256: digest})
	}
	// A tightened mode must not survive into the repository.
	if err := os.Chmod(hello, 0o600); err != nil {
		t.Fatal(err)
	}
	repositoryDir := filepath.Join(t.TempDir(), "work", "pool")
	var progress []int64
	release := deb.FlatRelease{Suite: "noble", Arch: "amd64", Date: time.Date(2026, 9, 17, 12, 0, 0, 0, time.UTC)}
	if err := Stage(poolDir, entries, repositoryDir, release, func(done, total int64) {
		if total != TotalSize(entries) {
			t.Errorf("total = %d", total)
		}
		progress = append(progress, done)
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(progress, []int64{entries[0].Size, TotalSize(entries)}) {
		t.Errorf("progress = %v", progress)
	}
	for _, entry := range entries {
		info, err := os.Stat(filepath.Join(repositoryDir, entry.FileName))
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() != entry.Size || (keepsPermissionBits && info.Mode().Perm() != 0o644) {
			t.Errorf("%s: mode %v, size %d", entry.FileName, info.Mode().Perm(), info.Size())
		}
	}
	if dirInfo, err := os.Stat(repositoryDir); err != nil || !dirInfo.IsDir() || (keepsPermissionBits && dirInfo.Mode().Perm() != 0o755) {
		t.Errorf("repository dir: %v, %v", dirInfo, err)
	}
	packages, err := os.ReadFile(filepath.Join(repositoryDir, deb.PackagesFileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, wantText := range []string{"Package: adduser\n", "Package: hello\n", "Filename: ./hello_2.10-3build1_amd64.deb\n", "SHA256: " + entries[0].SHA256 + "\n"} {
		if !strings.Contains(string(packages), wantText) {
			t.Errorf("Packages lacks %q:\n%s", wantText, packages)
		}
	}
	releaseText, err := os.ReadFile(filepath.Join(repositoryDir, deb.ReleaseFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(releaseText), "Codename: noble\n") {
		t.Errorf("Release:\n%s", releaseText)
	}
	// Staging again replaces what is there.
	if err := Stage(poolDir, entries, repositoryDir, release, nil); err != nil {
		t.Fatal(err)
	}
}

func TestLaunchpadURL(t *testing.T) {
	entry := entryFor("git", "1%3a2.43.0-1ubuntu7.3")
	if got := LaunchpadURL(entry); got != "https://launchpad.net/ubuntu/+archive/primary/+files/git_1%3a2.43.0-1ubuntu7.3_amd64.deb" {
		t.Errorf("LaunchpadURL = %q", got)
	}
}
