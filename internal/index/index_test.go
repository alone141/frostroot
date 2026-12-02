package index

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"

	"frostroot/internal/deb"
	"frostroot/internal/distro"
	"frostroot/internal/index/indextest"
)

// testNow is when every test runs.
var testNow = time.Date(2026, time.September, 18, 12, 0, 0, 0, time.UTC)

// archive is a fake Ubuntu archive serving the excerpts in testdata, which
// are real paragraphs of noble's Packages files.
type archive struct {
	t      *testing.T
	server *httptest.Server
	mutex  sync.Mutex
	// files by URL path, such as /dists/noble/main/binary-amd64/Packages.xz
	files map[string][]byte
	// served counts requests by URL path.
	served map[string]int
	// intercept, when set, may answer a request itself.
	intercept func(writer http.ResponseWriter, request *http.Request) bool
}

// newArchive serves noble and noble-updates. extension chooses how the
// indexes are compressed: ".xz", ".gz" or "".
func newArchive(t *testing.T, extension string) *archive {
	t.Helper()
	served := &archive{t: t, files: map[string][]byte{}, served: map[string]int{}}
	served.publish("noble", extension, map[string]string{
		"main": "noble.main.Packages", "universe": "noble.universe.Packages", "multiverse": "noble.multiverse.Packages",
	})
	served.publish("noble-updates", extension, map[string]string{"main": "noble-updates.main.Packages"})
	served.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		served.mutex.Lock()
		served.served[request.URL.Path]++
		content, isServed := served.files[request.URL.Path]
		intercept := served.intercept
		served.mutex.Unlock()
		if intercept != nil && intercept(writer, request) {
			return
		}
		if !isServed {
			http.NotFound(writer, request)
			return
		}
		_, _ = writer.Write(content)
	}))
	t.Cleanup(served.server.Close)
	return served
}

// publish puts a pocket's indexes and the InRelease that lists them in place,
// with the size of each uncompressed, as Ubuntu's InRelease lists them.
func (a *archive) publish(pocket, extension string, excerptByComponent map[string]string) {
	a.t.Helper()
	textByComponent := map[string][]byte{}
	for component, excerpt := range excerptByComponent {
		text, err := os.ReadFile(filepath.Join("testdata", excerpt))
		if err != nil {
			a.t.Fatal(err)
		}
		textByComponent[component] = text
	}
	a.publishTexts(pocket, extension, textByComponent, func(text []byte) int64 { return int64(len(text)) })
}

// publishTexts is publish of texts given as they are. openSize says what
// InRelease lists as each one's uncompressed size, or -1 for it to list none.
func (a *archive) publishTexts(pocket, extension string, textByComponent map[string][]byte, openSize func(text []byte) int64) {
	a.t.Helper()
	var release strings.Builder
	release.WriteString("-----BEGIN PGP SIGNED MESSAGE-----\nHash: SHA512\n\nOrigin: Ubuntu\nSuite: " + pocket + "\nMD5Sum:\n 00000000000000000000000000000000 1 main/binary-amd64/Packages.xz\nSHA256:\n")
	files := map[string][]byte{}
	for component, text := range textByComponent {
		content := compress(a.t, extension, text)
		path := component + "/binary-amd64/Packages" + extension
		files["/dists/"+pocket+"/"+path] = content
		digest := sha256.Sum256(content)
		fmt.Fprintf(&release, " %s %d %s\n", hex.EncodeToString(digest[:]), len(content), path)
		if size := openSize(text); extension != "" && size >= 0 {
			openDigest := sha256.Sum256(text)
			fmt.Fprintf(&release, " %s %d %s\n", hex.EncodeToString(openDigest[:]), size, component+"/binary-amd64/Packages")
		}
	}
	release.WriteString("-----BEGIN PGP SIGNATURE-----\n\niQIzBAEBCgAdFiEE\n-----END PGP SIGNATURE-----\n")
	files["/dists/"+pocket+"/InRelease"] = []byte(release.String())
	a.mutex.Lock()
	defer a.mutex.Unlock()
	maps.Copy(a.files, files)
}

func compress(t *testing.T, extension string, text []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	switch extension {
	case ".xz":
		writer, err := xz.NewWriter(&buffer)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(text); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	case ".gz":
		writer := gzip.NewWriter(&buffer)
		if _, err := writer.Write(text); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	case ".zst":
		writer, err := zstd.NewWriter(&buffer)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(text); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	default:
		buffer.Write(text)
	}
	return buffer.Bytes()
}

// requests returns how many requests the archive has answered.
func (a *archive) requests() int {
	a.mutex.Lock()
	defer a.mutex.Unlock()
	total := 0
	for _, count := range a.served {
		total += count
	}
	return total
}

// optionsFor opens noble from served, caching in a directory of the test's.
func optionsFor(t *testing.T, served *archive) Options {
	t.Helper()
	return Options{
		Release:  distro.Release{Suite: "noble", ArchiveURL: served.server.URL, Components: []string{"main", "restricted", "universe", "multiverse"}},
		CacheDir: t.TempDir(),
		Now:      func() time.Time { return testNow },
	}
}

func names(entries []Entry) []string {
	var result []string
	for _, entry := range entries {
		result = append(result, entry.Name)
	}
	return result
}

func TestOpenFetchesReducesAndCaches(t *testing.T) {
	for _, extension := range []string{".xz", ".gz", ""} {
		t.Run("Packages"+extension, func(t *testing.T) {
			served := newArchive(t, extension)
			options := optionsFor(t, served)
			var lastDone, lastTotal int64
			options.Progress = func(done, total int64) { lastDone, lastTotal = done, total }

			opened, err := Open(context.Background(), options)
			if err != nil {
				t.Fatal(err)
			}
			if opened.Len() != 17 {
				t.Errorf("Len = %d, want the 17 packages of the excerpts: %v", opened.Len(), names(opened.entries))
			}
			if lastTotal == 0 || lastDone != lastTotal {
				t.Errorf("progress ended at %d of %d, want all of a known total", lastDone, lastTotal)
			}
			matches, _ := opened.Search("git", "", 10)
			if len(matches) == 0 || matches[0].Name != "git" || matches[0].Version != "1:2.43.0-1ubuntu7.3" {
				t.Errorf("git = %+v, want the version -updates has", matches)
			}
			unrar, _ := opened.Search("unrar", "", 1)
			if len(unrar) != 1 || unrar[0].Component != "multiverse" || unrar[0].Section != "utils" {
				t.Errorf("unrar = %+v, want multiverse, and the section without its component", unrar)
			}
			if got := opened.Describe(); got != "noble · 17 packages · fetched just now" {
				t.Errorf("Describe = %q", got)
			}

			// The second Open reads the cache and asks the archive nothing.
			before := served.requests()
			again, err := Open(context.Background(), options)
			if err != nil {
				t.Fatal(err)
			}
			if served.requests() != before {
				t.Errorf("a fresh cache still cost %d requests", served.requests()-before)
			}
			if !slices.Equal(again.entries, opened.entries) {
				t.Errorf("the cached index differs from the fetched one:\n%v\n%v", again.entries, opened.entries)
			}
		})
	}
}

func TestOpenRefetchesAStaleCacheAndFallsBackToIt(t *testing.T) {
	served := newArchive(t, ".gz")
	options := optionsFor(t, served)
	if _, err := Open(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	before := served.requests()

	// Six days on, the cache serves; eight days on, the archive is asked.
	options.Now = func() time.Time { return testNow.Add(6 * 24 * time.Hour) }
	if _, err := Open(context.Background(), options); err != nil || served.requests() != before {
		t.Fatalf("a six-day-old cache: err %v, %d new requests", err, served.requests()-before)
	}
	options.Refresh = true
	if _, err := Open(context.Background(), options); err != nil || served.requests() == before {
		t.Fatalf("--refresh-index: err %v, %d new requests, want a fetch", err, served.requests()-before)
	}
	options.Refresh = false
	before = served.requests()
	options.Now = func() time.Time { return testNow.Add(14 * 24 * time.Hour) }
	refreshed, err := Open(context.Background(), options)
	if err != nil || served.requests() == before {
		t.Fatalf("an old cache: err %v, %d new requests, want a fetch", err, served.requests()-before)
	}
	if got := refreshed.Describe(); !strings.HasSuffix(got, "fetched just now") {
		t.Errorf("Describe = %q after a refetch", got)
	}

	// With the archive gone, the old cache is better than nothing, and says so.
	served.server.Close()
	options.Now = func() time.Time { return testNow.Add(30 * 24 * time.Hour) }
	stale, err := Open(context.Background(), options)
	if err != nil {
		t.Fatalf("a stale cache and no archive: %v", err)
	}
	if got := stale.Describe(); got != "noble · 17 packages · fetched 16 days ago · archive not reachable" {
		t.Errorf("Describe = %q", got)
	}
}

func TestOpenWithoutCacheOrArchiveIsUnavailable(t *testing.T) {
	served := newArchive(t, ".gz")
	options := optionsFor(t, served)
	served.server.Close()
	if _, err := Open(context.Background(), options); !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
}

func TestOpenOfflineNeverFetches(t *testing.T) {
	served := newArchive(t, ".gz")
	options := optionsFor(t, served)
	options.Offline = true
	if _, err := Open(context.Background(), options); !errors.Is(err, ErrUnavailable) {
		t.Errorf("offline without a cache: err = %v, want ErrUnavailable", err)
	}
	options.Offline = false
	if _, err := Open(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	before := served.requests()
	options.Offline = true
	options.Now = func() time.Time { return testNow.Add(365 * 24 * time.Hour) }
	if _, err := Open(context.Background(), options); err != nil || served.requests() != before {
		t.Errorf("offline with a year-old cache: err %v, %d requests; want the cache and none", err, served.requests()-before)
	}
}

func TestOpenDeletesACorruptCache(t *testing.T) {
	served := newArchive(t, ".gz")
	options := optionsFor(t, served)
	path := cachePath(options, archiveTarget(options))
	for name, content := range map[string][]byte{
		"not gzip":       []byte("Package: git\n"),
		"another format": compress(t, ".gz", []byte("frostroot-index 0\tnoble\n")),
		"unsorted":       compress(t, ".gz", []byte(headerFor(archiveTarget(options), testNow).line()+"\nzip\t1\tmain\tutils\tArchiver\ngit\t1\tmain\tvcs\tfast\n")),
		"short entry":    compress(t, ".gz", []byte(headerFor(archiveTarget(options), testNow).line()+"\ngit\t1\tmain\n")),
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, content, 0o644); err != nil {
				t.Fatal(err)
			}
			before := served.requests()
			opened, err := Open(context.Background(), options)
			if err != nil || opened.Len() != 17 {
				t.Fatalf("Open = %v, %v; want the fetched index", opened, err)
			}
			if served.requests() == before {
				t.Error("a corrupt cache was trusted")
			}
		})
	}
	// Offline there is nothing to replace it with, and it still goes.
	if err := os.WriteFile(path, []byte("rubbish"), 0o644); err != nil {
		t.Fatal(err)
	}
	options.Offline = true
	if _, err := Open(context.Background(), options); !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the corrupt file is still there: %v", err)
	}
}

func TestOpenIgnoresACacheOfAnotherSource(t *testing.T) {
	served := newArchive(t, ".gz")
	options := optionsFor(t, served)
	if _, err := Open(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	mirror := newArchive(t, ".gz")
	for name, change := range map[string]func(*Options){
		"another mirror":   func(o *Options) { o.Mirror = mirror.server.URL },
		"other components": func(o *Options) { o.Release.Components = []string{"main"} },
	} {
		t.Run(name, func(t *testing.T) {
			changed := options
			change(&changed)
			before := served.requests() + mirror.requests()
			if _, err := Open(context.Background(), changed); err != nil {
				t.Fatal(err)
			}
			if served.requests()+mirror.requests() == before {
				t.Error("the cache of another source was used")
			}
		})
	}
}

func TestOpenTriesAChangedPocketOnceMore(t *testing.T) {
	served := newArchive(t, ".gz")
	options := optionsFor(t, served)
	universe := "/dists/noble/universe/binary-amd64/Packages.gz"
	good := served.files[universe]

	// The first answer is cut short, as a mirror mid-publication or a
	// dropped connection would leave it; the second is whole.
	failures := 1
	served.intercept = func(writer http.ResponseWriter, request *http.Request) bool {
		served.mutex.Lock()
		defer served.mutex.Unlock()
		if request.URL.Path != universe || failures == 0 {
			return false
		}
		failures--
		_, _ = writer.Write(good[:len(good)/2])
		return true
	}
	opened, err := Open(context.Background(), options)
	if err != nil || opened.Len() != 17 {
		t.Fatalf("Open = %v, %v; want the index after a second try", opened, err)
	}

	// A file that stays wrong is given up on, and nothing is cached.
	options.CacheDir = t.TempDir()
	served.intercept = func(writer http.ResponseWriter, request *http.Request) bool {
		if request.URL.Path != universe {
			return false
		}
		_, _ = writer.Write(compress(t, ".gz", []byte("Package: evil\nVersion: 1\n")))
		return true
	}
	if _, err := Open(context.Background(), options); !errors.Is(err, ErrUnavailable) || !errors.Is(err, errChanged) {
		t.Errorf("err = %v, want ErrUnavailable wrapping the mismatch", err)
	}
	if _, err := os.Stat(cachePath(options, archiveTarget(options))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an index that failed its check was cached: %v", err)
	}
}

func TestOpenToleratesAMirrorWithoutUpdates(t *testing.T) {
	served := newArchive(t, ".gz")
	delete(served.files, "/dists/noble-updates/InRelease")
	opened, err := Open(context.Background(), optionsFor(t, served))
	if err != nil {
		t.Fatal(err)
	}
	git, _ := opened.Search("git", "", 1)
	if len(git) != 1 || git[0].Version != "1:2.43.0-1ubuntu7" {
		t.Errorf("git = %+v, want the release pocket's version", git)
	}
}

func TestOpenReadsReleaseWhenThereIsNoInRelease(t *testing.T) {
	served := newArchive(t, ".gz")
	for _, pocket := range []string{"noble", "noble-updates"} {
		served.files["/dists/"+pocket+"/Release"] = served.files["/dists/"+pocket+"/InRelease"]
		delete(served.files, "/dists/"+pocket+"/InRelease")
	}
	if opened, err := Open(context.Background(), optionsFor(t, served)); err != nil || opened.Len() != 17 {
		t.Errorf("Open = %v, %v", opened, err)
	}
}

func TestOpenStopsWhenTheContextEnds(t *testing.T) {
	served := newArchive(t, ".gz")
	ctx, cancel := context.WithCancel(context.Background())
	served.intercept = func(http.ResponseWriter, *http.Request) bool { cancel(); return false }
	if _, err := Open(ctx, optionsFor(t, served)); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled, not a claim that the archive is down", err)
	}
}

func TestCacheDir(t *testing.T) {
	environment := func(variables map[string]string) func(string) string {
		return func(name string) string { return variables[name] }
	}
	// Each system has its own absolute paths, and its own place for a
	// cache: Windows keeps one in the local application data and has no
	// HOME of its own, so on Windows a HOME is no reason to cache.
	root := "/"
	if runtime.GOOS == "windows" {
		root = `C:\`
	}
	cacheHome := filepath.Join(root, "x", "cache")
	home := filepath.Join(root, "home", "u")
	localAppData := filepath.Join(root, "Users", "u", "AppData", "Local")
	onWindows := func(windows, elsewhere string) string {
		if runtime.GOOS == "windows" {
			return windows
		}
		return elsewhere
	}
	tests := []struct {
		variables map[string]string
		want      string
	}{
		{map[string]string{"XDG_CACHE_HOME": cacheHome, "HOME": home, "LOCALAPPDATA": localAppData}, filepath.Join(cacheHome, "frostroot", "index")},
		{map[string]string{"XDG_CACHE_HOME": "relative", "HOME": home, "LOCALAPPDATA": localAppData}, onWindows(filepath.Join(localAppData, "frostroot", "index"), filepath.Join(home, ".cache", "frostroot", "index"))},
		{map[string]string{"HOME": home}, onWindows("", filepath.Join(home, ".cache", "frostroot", "index"))},
		{map[string]string{"LOCALAPPDATA": localAppData}, onWindows(filepath.Join(localAppData, "frostroot", "index"), "")},
		{map[string]string{"LOCALAPPDATA": "relative", "HOME": "relative"}, ""},
		{map[string]string{}, ""},
	}
	for _, test := range tests {
		if got := CacheDir(environment(test.variables)); got != test.want {
			t.Errorf("CacheDir(%v) = %q, want %q", test.variables, got, test.want)
		}
	}
	// Without a cache directory Open still works; it just fetches each time.
	served := newArchive(t, ".gz")
	options := optionsFor(t, served)
	options.CacheDir = ""
	if opened, err := Open(context.Background(), options); err != nil || opened.Len() != 17 {
		t.Errorf("Open without a cache directory = %v, %v", opened, err)
	}
}

// TestOpenRefusesAnIndexLongerThanReleaseDeclares: the size Release lists
// bounds the download before anything is parsed. A body that keeps coming
// past it is refused at that byte, however much it would expand to, so a
// repository cannot end the process where it should only fail its own
// source. The tail here would expand to about 200 MB of stanzas if it were
// ever read; the read stops at the declared size plus one byte.
func TestOpenRefusesAnIndexLongerThanReleaseDeclares(t *testing.T) {
	served := newArchive(t, ".gz")
	options := optionsFor(t, served)
	universe := "/dists/noble/universe/binary-amd64/Packages.gz"
	good := served.files[universe]
	// A gzip member of one hugely repetitive stanza, appended after the
	// genuine member: gzip readers concatenate members, so a reader that
	// ignored the declared size would decompress and keep it all.
	stanza := "Package: filler\nVersion: 1\nDescription: " + strings.Repeat("x", 4000) + "\n\n"
	tail := compress(t, ".gz", []byte(strings.Repeat(stanza, 20_000)))
	served.intercept = func(writer http.ResponseWriter, request *http.Request) bool {
		if request.URL.Path != universe {
			return false
		}
		_, _ = writer.Write(append(append([]byte(nil), good...), tail...))
		return true
	}

	var heapBefore, heapAfter runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&heapBefore)
	_, err := Open(context.Background(), options)
	runtime.ReadMemStats(&heapAfter)
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, errTooLarge) {
		t.Fatalf("Open = %v, want ErrUnavailable wrapping errTooLarge", err)
	}
	if errors.Is(err, errChanged) {
		t.Errorf("err = %v; a body that is too long is not a body that changed", err)
	}
	// The tail is 80 MB decompressed; a bounded read allocates a small
	// multiple of the declared size and no more.
	if allocated := heapAfter.TotalAlloc - heapBefore.TotalAlloc; allocated > 32<<20 {
		t.Errorf("Open allocated %d MB reading a body it should have cut off at %d bytes", allocated>>20, len(good)+1)
	}
	if _, err := os.Stat(cachePath(options, archiveTarget(options))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an index that was too long was cached: %v", err)
	}
}

// TestOpenKeepsTheNewestVersionOfAName: a vendor's repository lists every
// version of a package in one Packages file, in whatever order it likes,
// and the entry kept was the last stanza of the name, not the newest.
func TestOpenKeepsTheNewestVersionOfAName(t *testing.T) {
	served := newArchive(t, ".xz")
	versions := []string{"5:29.10.0-1~ubuntu.24.04~noble", "5:29.8.1-1~ubuntu.24.04~noble", "5:27.0.0-1~ubuntu.24.04~noble"}
	var text strings.Builder
	for _, version := range versions {
		fmt.Fprintf(&text, "Package: docker-ce\nVersion: %s\nArchitecture: amd64\nSection: admin\nDescription: Docker: the open-source application container engine\n\n", version)
	}
	served.publishTexts("noble", ".xz", map[string][]byte{"universe": []byte(text.String())}, func(text []byte) int64 { return int64(len(text)) })
	opened, err := Open(context.Background(), optionsFor(t, served))
	if err != nil {
		t.Fatal(err)
	}
	if entry, found := opened.Lookup("docker-ce"); !found || entry.Version != versions[0] {
		t.Errorf("Lookup = %+v, %v; want version %s, the newest", entry, found, versions[0])
	}
}

// TestOpenFailsAnIndexThatStalls: the client's timeout covers the headers
// only, so an archive that sent half an index and then nothing, with the
// connection open, held the form's field for as long as the person waited.
func TestOpenFailsAnIndexThatStalls(t *testing.T) {
	served := newArchive(t, ".gz")
	universe := "/dists/noble/universe/binary-amd64/Packages.gz"
	// Closed before the server's own cleanup, which waits for the handler:
	// if the client never gives up, the test still ends.
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	served.intercept = func(writer http.ResponseWriter, request *http.Request) bool {
		if request.URL.Path != universe {
			return false
		}
		served.mutex.Lock()
		content := served.files[universe]
		served.mutex.Unlock()
		_, _ = writer.Write(content[:len(content)/2])
		if flusher, canFlush := writer.(http.Flusher); canFlush {
			flusher.Flush()
		}
		select { // then nothing, until the client gives up
		case <-request.Context().Done():
		case <-done:
		}
		return true
	}
	options := optionsFor(t, served)
	options.StallTimeout = 200 * time.Millisecond
	result := make(chan error, 1)
	go func() {
		_, err := Open(context.Background(), options)
		result <- err
	}()
	select {
	case err := <-result:
		if !errors.Is(err, ErrUnavailable) || !errors.Is(err, errStalled) {
			t.Errorf("Open = %v, want ErrUnavailable wrapping errStalled", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Open is still waiting on an index that stalled")
	}
}

// TestOpenRefusesAnEndlessRelease: nothing declares the size of an
// InRelease, and one that kept sending well-formed checksum lines was read
// to its end, every line kept, until the form ran out of memory. The
// server here stops at four times the ceiling, so that a reader with no
// ceiling ends too, with no packages, instead of hanging the test.
func TestOpenRefusesAnEndlessRelease(t *testing.T) {
	served := newArchive(t, ".gz")
	options := optionsFor(t, served)
	served.intercept = func(writer http.ResponseWriter, request *http.Request) bool {
		if request.URL.Path != "/dists/noble/InRelease" {
			return false
		}
		written, err := io.WriteString(writer, "Origin: Ubuntu\nSuite: noble\nSHA256:\n")
		for line := 0; err == nil && written < 4*maxReleaseBytes; line++ {
			var count int
			count, err = fmt.Fprintf(writer, " %064x %d main/binary-amd64/Packages.%d\n", line, line, line)
			written += count
		}
		return true
	}
	_, err := Open(context.Background(), options)
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, errTooLarge) {
		t.Fatalf("Open = %v, want ErrUnavailable wrapping errTooLarge", err)
	}
	if !strings.Contains(err.Error(), "InRelease") {
		t.Errorf("err = %v, want it to name the InRelease", err)
	}
}

// TestOpenRefusesAnIndexThatExpandsPastItsSize: the size Release declares
// bounds a compressed index on the wire, and nothing bounded what it
// expanded to. It is bounded by the uncompressed size Release lists, or,
// when it lists none, by maxExpansion times the compressed size.
func TestOpenRefusesAnIndexThatExpandsPastItsSize(t *testing.T) {
	universe, err := os.ReadFile(filepath.Join("testdata", "noble.universe.Packages"))
	if err != nil {
		t.Fatal(err)
	}
	// One stanza a hundred thousand times compresses hundreds of times
	// over, as nothing real does.
	repetitive := []byte(strings.Repeat("Package: filler\nVersion: 1\n\n", 100_000))
	tests := map[string]struct {
		extension string
		text      []byte
		openSize  func(text []byte) int64
	}{
		"longer than the uncompressed size listed": {".xz", universe, func(text []byte) int64 { return int64(len(text)) / 2 }},
		"no uncompressed size listed, gzip":        {".gz", repetitive, func([]byte) int64 { return -1 }},
		"no uncompressed size listed, xz":          {".xz", repetitive, func([]byte) int64 { return -1 }},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			served := newArchive(t, test.extension)
			served.publishTexts("noble", test.extension, map[string][]byte{"universe": test.text}, test.openSize)
			_, err := Open(context.Background(), optionsFor(t, served))
			if !errors.Is(err, ErrUnavailable) || !errors.Is(err, errTooLarge) {
				t.Fatalf("Open = %v, want ErrUnavailable wrapping errTooLarge", err)
			}
			if errors.Is(err, errChanged) {
				t.Errorf("err = %v; an index that expands too far is not one that changed", err)
			}
		})
	}
	// The same index, its true size listed or none, opens: the bound is of
	// what the archive says, and a real index compresses far less.
	for name, openSize := range map[string]func([]byte) int64{
		"its true size":  func(text []byte) int64 { return int64(len(text)) },
		"no size at all": func([]byte) int64 { return -1 },
	} {
		served := newArchive(t, ".xz")
		served.publishTexts("noble", ".xz", map[string][]byte{"universe": universe}, openSize)
		if _, err := Open(context.Background(), optionsFor(t, served)); err != nil {
			t.Errorf("%s listed: Open = %v, want the index", name, err)
		}
	}
}

// A source that overruns its declared size fails alone, and is not asked
// again: a changed file is worth a second request, because the mirror may
// have finished publishing, but a file that is too long stays too long.
func TestOpenSourceThatOverrunsItsSizeFailsAlone(t *testing.T) {
	served := indextest.Serve(t, "noble", dockerPackages)
	served.Overrun = strings.Repeat("Package: filler\nVersion: 1\n\n", 100_000)
	docker := Source{Name: "docker", URL: served.URL, Suite: "noble", Components: []string{"main"}}

	_, err := OpenSource(context.Background(), sourceOptionsFor(t), docker)
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, errTooLarge) {
		t.Fatalf("OpenSource = %v, want ErrUnavailable wrapping errTooLarge", err)
	}
	if served.Requests() != 2 {
		t.Errorf("requests = %d, want the InRelease and one Packages file: a body that is too long is not fetched twice", served.Requests())
	}
}

// TestOpenKeepsAFoldedFieldOnOneCacheLine: deb.ReadStanzas joins a
// continuation line to its field with a newline, and a vendor's stanza may
// fold Section or Version that way. The cache is a line per package, so a
// newline inside a field wrote a line the next run could not parse, which
// deleted the cache and fetched the repository again, for ever.
// TestOpenDropsControlCharacters: an index is read unsigned, often over
// plain http, and the picker draws its fields on the terminal, where an
// escape sequence is a command. Only tab, CR and LF used to be handled.
func TestOpenDropsControlCharacters(t *testing.T) {
	served := indextest.Serve(t, "noble", []indextest.Package{
		{Name: "evil", Version: "1.0\x1b[2J", Section: "admin\x7f", Description: "writes \x1b]52;c;aGk=\x07 the clipboard\u009b"},
	})
	options := Options{
		Release:  distro.Release{Suite: "noble", ArchiveURL: served.URL, Components: []string{"main"}},
		CacheDir: t.TempDir(),
		Now:      func() time.Time { return testNow },
	}
	want := Entry{Name: "evil", Version: "1.0[2J", Component: "main", Section: "admin", Description: "writes ]52;c;aGk= the clipboard"}
	for _, when := range []string{"fetched", "from the cache"} {
		opened, err := Open(context.Background(), options)
		if err != nil {
			t.Fatal(err)
		}
		entry, found := opened.Lookup("evil")
		if !found || entry != want {
			t.Errorf("%s: Lookup = %+v, %v; want %+v", when, entry, found, want)
		}
	}
}

// TestOpenCutsAFieldTheCacheCouldNotReadBack: a stanza may hold a line of
// up to 4 MiB, and an entry kept it whole, so its cache line was longer
// than the cache reader takes: the next run deleted the cache and fetched
// the repository again, every run. Fields are cut, and a name too long
// to be a package's is not kept.
func TestOpenCutsAFieldTheCacheCouldNotReadBack(t *testing.T) {
	// Letters that do not repeat, so that the index compresses as a real
	// one does rather than past the bound on what it may expand to.
	var long strings.Builder
	state := uint32(1)
	for long.Len() < 2<<20 {
		state = state*1664525 + 1013904223
		long.WriteByte(byte('a' + state>>24%26))
	}
	served := indextest.Serve(t, "noble", []indextest.Package{
		{Name: "long", Version: "1.0", Section: "admin", Description: long.String()},
		{Name: "n" + long.String()[:maxNameBytes], Version: "1.0", Section: "admin", Description: "a name no package has"},
	})
	options := Options{
		Release:  distro.Release{Suite: "noble", ArchiveURL: served.URL, Components: []string{"main"}},
		CacheDir: t.TempDir(),
		Now:      func() time.Time { return testNow },
	}
	requestsBefore := 0
	for _, when := range []string{"fetched", "from the cache"} {
		requestsBefore = served.Requests()
		opened, err := Open(context.Background(), options)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		entry, found := opened.Lookup("long")
		if !found || len(entry.Description) != maxDescriptionBytes || !strings.HasPrefix(long.String(), entry.Description) {
			t.Errorf("%s: the long description kept %d bytes, want its first %d", when, len(entry.Description), maxDescriptionBytes)
		}
		if opened.Len() != 1 {
			t.Errorf("%s: %d entries, want the over-long name left out", when, opened.Len())
		}
	}
	if more := served.Requests() - requestsBefore; more != 0 {
		t.Errorf("opening it again cost %d requests: the cache did not read back", more)
	}
}

func TestOpenKeepsAFoldedFieldOnOneCacheLine(t *testing.T) {
	served := indextest.Serve(t, "noble", []indextest.Package{
		{Name: "folded", Version: "1.0", Section: "admin\n extra", Description: "a stanza whose section runs over two lines"},
	})
	options := Options{
		Release:  distro.Release{Suite: "noble", ArchiveURL: served.URL, Components: []string{"main"}},
		CacheDir: t.TempDir(),
		Now:      func() time.Time { return testNow },
	}
	opened, err := Open(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if entry, found := opened.Lookup("folded"); !found || entry.Section != "admin extra" {
		t.Errorf("Lookup = %+v, %v; want the folded section on one line", entry, found)
	}
	before := served.Requests()
	again, err := Open(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if served.Requests() != before {
		t.Errorf("the cache did not read back: %d more requests", served.Requests()-before)
	}
	if entry, found := again.Lookup("folded"); !found || entry.Section != "admin extra" {
		t.Errorf("from the cache, Lookup = %+v, %v", entry, found)
	}
}

// TestOpenServesTheCacheWhenTheDeadlinePasses: a source gets twenty seconds
// so that one slow vendor does not hold up the rest, and a deadline ended
// the fetch the way a cancellation does, with an error, while a readable
// index sat in the cache directory. A deadline is a fact about the network,
// so the cache is served and marked missing, as it is when the repository
// answers nothing at all; a cancellation still ends everything.
func TestOpenServesTheCacheWhenTheDeadlinePasses(t *testing.T) {
	served := newArchive(t, ".gz")
	options := optionsFor(t, served)
	if _, err := Open(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	// An archive slower than the caller allows. The handler reads intercept
	// under the archive's mutex, so it is set under it too.
	served.mutex.Lock()
	served.intercept = func(http.ResponseWriter, *http.Request) bool {
		time.Sleep(300 * time.Millisecond)
		return false
	}
	served.mutex.Unlock()
	options.Refresh = true
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	opened, err := Open(ctx, options)
	if err != nil {
		t.Fatalf("Open = %v, want the cache served once the deadline passed", err)
	}
	if _, missing := opened.Sources(); !slices.Equal(missing, []string{"archive"}) {
		t.Errorf("missing = %v, want the archive named as not reached", missing)
	}
	if !strings.Contains(opened.Describe(), "not reachable") {
		t.Errorf("Describe = %q, want it to say the archive was not reached", opened.Describe())
	}

	// A caller that gave up gets no cache: nothing it asked for is wanted.
	canceled, cancelNow := context.WithCancel(context.Background())
	served.mutex.Lock()
	served.intercept = func(http.ResponseWriter, *http.Request) bool {
		cancelNow()
		return false
	}
	served.mutex.Unlock()
	if _, err := Open(canceled, options); !errors.Is(err, context.Canceled) {
		t.Errorf("Open after cancel = %v, want context.Canceled even with a cache", err)
	}
}

// publishFile puts one compressed index in place as it is, with an
// InRelease that lists its true size and digest and no uncompressed size.
func (a *archive) publishFile(pocket, component, extension string, content []byte) {
	a.t.Helper()
	path := component + "/binary-amd64/Packages" + extension
	digest := sha256.Sum256(content)
	release := fmt.Sprintf("Origin: Ubuntu\nSuite: %s\nSHA256:\n %s %d %s\n", pocket, hex.EncodeToString(digest[:]), len(content), path)
	a.mutex.Lock()
	defer a.mutex.Unlock()
	a.files["/dists/"+pocket+"/"+path] = content
	a.files["/dists/"+pocket+"/InRelease"] = []byte(release)
}

// xzWithAHugeDictionary returns text compressed with xz in a block whose
// header declares a 256 MiB dictionary, which no xz preset uses.
func xzWithAHugeDictionary(t *testing.T, text []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer, err := xz.WriterConfig{DictCap: 4096}.NewWriter(&buffer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(text); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	// The block header follows the 12-byte stream header: its size, its
	// flags, the LZMA2 filter's ID, the size of its properties and then the
	// dictionary's code, covered by the header's CRC32 at its end.
	forged := buffer.Bytes()
	header := forged[12 : 12+(int(forged[12])+1)*4]
	if header[2] != 0x21 || header[3] != 1 {
		t.Fatalf("block header % x is not the one LZMA2 filter this test expects", header)
	}
	header[4] = 32 // 2 << (32/2 + 11) bytes: 256 MiB
	binary.LittleEndian.PutUint32(header[len(header)-4:], crc32.ChecksumIEEE(header[:len(header)-4]))
	return forged
}

// xzOfManyDictionaries returns an xz file of 64 empty blocks, 16 bytes
// each, that each declare a 64 MiB dictionary: no one block asks for more
// than an xz preset uses, but together they ask for 4 GiB.
func xzOfManyDictionaries() []byte {
	const blockCount = 64
	withCRC32 := func(data []byte) []byte {
		return binary.LittleEndian.AppendUint32(data, crc32.ChecksumIEEE(data))
	}
	// The stream header, with no check.
	file := append([]byte{0xfd, '7', 'z', 'X', 'Z', 0}, withCRC32([]byte{0, 0})...)
	for range blockCount {
		// A block header of the LZMA2 filter with dictionary code 28,
		// 64 MiB, then LZMA2's end marker and the block's padding.
		file = append(file, withCRC32([]byte{2, 0, 0x21, 1, 28, 0, 0, 0})...)
		file = append(file, 0, 0, 0, 0)
	}
	// The index: each record is the unpadded size, 12 + 1, and the
	// uncompressed size, 0, padded to four bytes.
	index := binary.AppendUvarint([]byte{0}, blockCount)
	for range blockCount {
		index = append(index, 13, 0)
	}
	index = withCRC32(append(index, make([]byte, (4-len(index)%4)%4)...))
	file = append(file, index...)
	footerFields := append(binary.LittleEndian.AppendUint32(nil, uint32(len(index)/4-1)), 0, 0)
	file = binary.LittleEndian.AppendUint32(file, crc32.ChecksumIEEE(footerFields))
	return append(append(file, footerFields...), 'Y', 'Z')
}

// TestOpenRefusesAnXZIndexOfManyDictionaries: a file whose blocks together
// declare more dictionary than they hold data is refused by deb's reader,
// and will be refused again, so it is not a file that changed while it was
// fetched, and is not asked for twice.
func TestOpenRefusesAnXZIndexOfManyDictionaries(t *testing.T) {
	served := newArchive(t, ".xz")
	served.publishFile("noble", "main", ".xz", xzOfManyDictionaries())
	delete(served.files, "/dists/noble-updates/InRelease")
	_, err := Open(context.Background(), optionsFor(t, served))
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, deb.ErrXZDictionariesTooLarge) {
		t.Fatalf("Open = %v, want ErrUnavailable wrapping deb.ErrXZDictionariesTooLarge", err)
	}
	if errors.Is(err, errChanged) {
		t.Errorf("err = %v; refused dictionaries are not a file that changed", err)
	}
	if got := served.served["/dists/noble/main/binary-amd64/Packages.xz"]; got != 1 {
		t.Errorf("the index was asked for %d times, want once", got)
	}
}

// TestOpenRefusesAnXZIndexWithAHugeDictionary: the xz library allocates the
// dictionary a block declares, up to 4 GiB, before it decodes a byte, and
// an index whose Release came unsigned over plain http could declare one in
// a file of a few hundred bytes. The file here matches its size and digest
// and declares 256 MiB, which no xz preset uses.
func TestOpenRefusesAnXZIndexWithAHugeDictionary(t *testing.T) {
	served := newArchive(t, ".xz")
	forged := xzWithAHugeDictionary(t, []byte("Package: git\nVersion: 1\n\n"))
	served.publishFile("noble", "main", ".xz", forged)
	delete(served.files, "/dists/noble-updates/InRelease")
	options := optionsFor(t, served)

	var heapBefore, heapAfter runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&heapBefore)
	_, err := Open(context.Background(), options)
	runtime.ReadMemStats(&heapAfter)
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, deb.ErrXZDictionaryTooLarge) {
		t.Fatalf("Open = %v, want ErrUnavailable wrapping deb.ErrXZDictionaryTooLarge", err)
	}
	if !strings.Contains(err.Error(), "dictionary") {
		t.Errorf("err = %v, want it to name the dictionary", err)
	}
	if allocated := heapAfter.TotalAlloc - heapBefore.TotalAlloc; allocated > 32<<20 {
		t.Errorf("Open allocated %d MB for an index of %d bytes", allocated>>20, len(forged))
	}
	// A file that declares too large a dictionary will declare it again: it
	// is not a file that changed while it was fetched.
	if errors.Is(err, errChanged) {
		t.Errorf("err = %v; a refused dictionary is not a file that changed", err)
	}
	if got := served.served["/dists/noble/main/binary-amd64/Packages.xz"]; got != 1 {
		t.Errorf("the index was asked for %d times, want once", got)
	}
}

// TestOpenStopsParsingWhenTheContextEnds: a gzipped index of a million
// stanzas is tens of kilobytes, wholly read before its parse is far along,
// so the parse never read the body again and ended only when the text did:
// a source's twenty seconds, or Ctrl-C, waited for it. The context is
// canceled here once the last byte of the file has arrived, and the parse
// must stop at the next stanza rather than keep every package of the rest.
func TestOpenStopsParsingWhenTheContextEnds(t *testing.T) {
	served := newArchive(t, ".gz")
	text := []byte(strings.Repeat("Package: filler\nVersion: 1\n\n", 1_000_000))
	served.publishTexts("noble", ".gz", map[string][]byte{"main": text}, func(text []byte) int64 { return int64(len(text)) })
	delete(served.files, "/dists/noble-updates/InRelease")
	options := optionsFor(t, served)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	options.Progress = func(done, total int64) {
		if done == total {
			cancel()
		}
	}

	var heapBefore, heapAfter runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&heapBefore)
	_, err := Open(ctx, options)
	runtime.ReadMemStats(&heapAfter)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Open = %v, want context.Canceled", err)
	}
	// A parse that went on kept a million entries, and built a stanza for
	// each, hundreds of megabytes; one that stopped built a few.
	if allocated := heapAfter.TotalAlloc - heapBefore.TotalAlloc; allocated > 64<<20 {
		t.Errorf("Open allocated %d MB after its context ended: the parse went on", allocated>>20)
	}
}

// TestOpenFailsAPocketWhoseReleaseFails: a pocket is missing only when both
// InRelease and Release answer 404. A mirror without InRelease whose
// Release answered 503 was taken for one without -updates: the form offered
// git 1:2.43.0-1ubuntu7 while -updates had 1:2.43.0-1ubuntu7.3, reported
// nothing missing, and cached that index as whole for a week.
func TestOpenFailsAPocketWhoseReleaseFails(t *testing.T) {
	for _, pocket := range []string{"noble", "noble-updates"} {
		for name, failing := range map[string]string{
			"InRelease 404, Release 503": "Release",
			"InRelease 503, Release 404": "InRelease",
		} {
			t.Run(pocket+", "+name, func(t *testing.T) {
				served := newArchive(t, ".gz")
				delete(served.files, "/dists/"+pocket+"/InRelease")
				served.intercept = func(writer http.ResponseWriter, request *http.Request) bool {
					if request.URL.Path != "/dists/"+pocket+"/"+failing {
						return false
					}
					http.Error(writer, "busy", http.StatusServiceUnavailable)
					return true
				}
				options := optionsFor(t, served)
				_, err := Open(context.Background(), options)
				if !errors.Is(err, ErrUnavailable) || errors.Is(err, errNotFound) || !strings.Contains(fmt.Sprint(err), "503") {
					t.Fatalf("Open = %v, want ErrUnavailable naming the 503, not a pocket that is not there", err)
				}
				if _, err := os.Stat(cachePath(options, archiveTarget(options))); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("an index without %s was cached: %v", pocket, err)
				}
			})
		}
	}
}

// TestOpenRefetchesACacheDatedLaterThanTheClock: a cache written while the
// clock was ahead had a negative age, which is less than any MaxAge, so it
// stayed fresh until the clock passed its date and a week besides, and
// Describe said "fetched just now" of it all along.
func TestOpenRefetchesACacheDatedLaterThanTheClock(t *testing.T) {
	served := newArchive(t, ".gz")
	options := optionsFor(t, served)
	if _, err := Open(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	options.Now = func() time.Time { return testNow.Add(-3 * time.Hour) }

	// Offline it is still the only index there is, and it says what is true.
	offline := options
	offline.Offline = true
	opened, err := Open(context.Background(), offline)
	if err != nil {
		t.Fatalf("offline with a cache dated later than the clock: %v", err)
	}
	if got := opened.Describe(); got != "noble · 17 packages · fetched later than this clock's time" {
		t.Errorf("Describe = %q", got)
	}

	before := served.requests()
	refetched, err := Open(context.Background(), options)
	if err != nil || served.requests() == before {
		t.Fatalf("a cache dated later than the clock: err %v, %d new requests, want a fetch", err, served.requests()-before)
	}
	if got := refetched.Describe(); !strings.HasSuffix(got, "fetched just now") {
		t.Errorf("Describe = %q after the refetch", got)
	}
	// The refetch dated the cache by this clock, so it is fresh again.
	before = served.requests()
	if _, err := Open(context.Background(), options); err != nil || served.requests() != before {
		t.Errorf("the refetched cache: err %v, %d new requests, want none", err, served.requests()-before)
	}
}

// TestOpenRefusesAnIndexOfTooManyPackages: the text an index may expand to
// is bounded, but every stanza in it became an entry that was kept, and an
// entry of a stanza that names a package and nothing else costs about
// twenty-five times its text: the bound let one file keep gigabytes. The
// bound on entries is lowered here so that a small index reaches it.
func TestOpenRefusesAnIndexOfTooManyPackages(t *testing.T) {
	stanzas := func(count int) []byte {
		var text strings.Builder
		for number := range count {
			fmt.Fprintf(&text, "Package: p%07d\n\n", number)
		}
		return []byte(text.String())
	}
	served := newArchive(t, ".gz")
	served.publishTexts("noble", ".gz", map[string][]byte{"main": stanzas(11)}, func(text []byte) int64 { return int64(len(text)) })
	delete(served.files, "/dists/noble-updates/InRelease")
	options := optionsFor(t, served)
	options.maxEntries = 10
	_, err := Open(context.Background(), options)
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, errTooLarge) || errors.Is(err, errChanged) {
		t.Fatalf("Open = %v, want ErrUnavailable wrapping errTooLarge alone", err)
	}
	if !strings.Contains(err.Error(), "more than any archive has") {
		t.Errorf("err = %v, want it to say the index lists more packages than any archive has", err)
	}
	if got := served.served["/dists/noble/main/binary-amd64/Packages.gz"]; got != 1 {
		t.Errorf("the index was asked for %d times, want once", got)
	}

	// As many as the bound allows open.
	served.publishTexts("noble", ".gz", map[string][]byte{"main": stanzas(10)}, func(text []byte) int64 { return int64(len(text)) })
	if opened, err := Open(context.Background(), options); err != nil || opened.Len() != 10 {
		t.Errorf("Open of 10 packages with a bound of 10 = %v, %v; want all 10", opened, err)
	}
}
