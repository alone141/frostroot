package remote

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testImageName is the file name the tests' pins give the raw image.
const testImageName = "guest.img"

// testGuestImage returns a small raw image, its gzip-compressed form, and a
// pin of both, with the URL left for the caller to fill.
func testGuestImage(t *testing.T) (pin GuestImage, raw, compressed []byte) {
	t.Helper()
	raw = bytes.Repeat([]byte("frostroot guest image\n"), 5000)
	raw = append(raw, "\x00\x01\x02 the end"...)
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	if _, err := writer.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	compressed = buffer.Bytes()
	return GuestImage{
		FileName:         testImageName,
		CompressedSize:   int64(len(compressed)),
		CompressedSHA256: sha256Hex(compressed),
		Size:             int64(len(raw)),
		SHA256:           sha256Hex(raw),
	}, raw, compressed
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// serveGuest starts a server whose every request handle answers, and
// returns its URL and a count of the requests it took. A handler that waits
// should also wait for release, which is closed before the server, so that
// closing the server never waits on it.
func serveGuest(t *testing.T, handle func(writer http.ResponseWriter, request *http.Request, release <-chan struct{})) (string, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		handle(writer, request, release)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	return server.URL + "/guest.img.gz", &requests
}

// serveBytes answers with body and its length.
func serveBytes(body []byte) func(http.ResponseWriter, *http.Request, <-chan struct{}) {
	return func(writer http.ResponseWriter, _ *http.Request, _ <-chan struct{}) {
		writer.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = writer.Write(body) // a client that went away is the test's to see
	}
}

// flush sends the headers and what writer holds now.
func flush(writer http.ResponseWriter) {
	_ = http.NewResponseController(writer).Flush() // a client that went away is the test's to see
}

// serveChunked answers with body and no length, as a server that does not
// say how long its answer is: the client reads until the body ends.
func serveChunked(body []byte) func(http.ResponseWriter, *http.Request, <-chan struct{}) {
	return func(writer http.ResponseWriter, _ *http.Request, _ <-chan struct{}) {
		flush(writer)
		_, _ = writer.Write(body) // a client that went away is the test's to see
	}
}

// guestDirEntries returns the names in dir, or none when there is no dir.
func guestDirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// testFetchOptions fetches into dir with a short stall timeout and plenty
// of room.
func testFetchOptions(dir string) GuestFetchOptions {
	return GuestFetchOptions{
		Dir:          dir,
		Client:       &http.Client{},
		StallTimeout: 5 * time.Second,
		FreeSpace:    func(string) (int64, error) { return 1 << 40, nil },
	}
}

func TestFetchGuestInstallsThePinnedImage(t *testing.T) {
	pin, raw, compressed := testGuestImage(t)
	var userAgent atomic.Value
	pin.URL, _ = serveGuest(t, func(writer http.ResponseWriter, request *http.Request, release <-chan struct{}) {
		userAgent.Store(request.Header.Get("User-Agent"))
		serveBytes(compressed)(writer, request, release)
	})
	dir := filepath.Join(t.TempDir(), "frostroot", "guest")
	options := testFetchOptions(dir)
	options.UserAgent = "frostroot/test"
	var lastRead, lastTotal int64
	options.OnProgress = func(readBytes, totalBytes int64) { lastRead, lastTotal = readBytes, totalBytes }

	result, err := FetchGuest(context.Background(), pin, options)
	if err != nil {
		t.Fatalf("FetchGuest: %v", err)
	}
	want := GuestResult{Path: filepath.Join(dir, testImageName)}
	if result != want {
		t.Errorf("FetchGuest = %+v, want %+v", result, want)
	}
	got, err := os.ReadFile(want.Path)
	if err != nil || !bytes.Equal(got, raw) {
		t.Errorf("the image landed as %d bytes (%v), want the %d raw bytes", len(got), err, len(raw))
	}
	if entries := guestDirEntries(t, dir); !slices.Equal(entries, []string{testImageName}) {
		t.Errorf("the directory holds %q, want the image alone", entries)
	}
	if userAgent.Load() != "frostroot/test" {
		t.Errorf("User-Agent = %q, want frostroot/test", userAgent.Load())
	}
	if lastRead != pin.CompressedSize || lastTotal != pin.CompressedSize {
		t.Errorf("the last progress was %d of %d, want %d of %d", lastRead, lastTotal, pin.CompressedSize, pin.CompressedSize)
	}
}

// TestFetchGuestTakesTheBytesAsServed: a server that labels the .gz as a
// gzip encoding of something, as some do, still hands over the bytes the
// pin names, not what Go's transport would unpack them to.
func TestFetchGuestTakesTheBytesAsServed(t *testing.T) {
	pin, raw, compressed := testGuestImage(t)
	pin.URL, _ = serveGuest(t, func(writer http.ResponseWriter, request *http.Request, release <-chan struct{}) {
		writer.Header().Set("Content-Encoding", "gzip")
		serveBytes(compressed)(writer, request, release)
	})
	dir := t.TempDir()
	result, err := FetchGuest(context.Background(), pin, testFetchOptions(dir))
	if err != nil {
		t.Fatalf("FetchGuest: %v", err)
	}
	if got, err := os.ReadFile(result.Path); err != nil || !bytes.Equal(got, raw) {
		t.Errorf("the image landed as %d bytes (%v), want the %d raw bytes", len(got), err, len(raw))
	}
}

// TestFetchGuestLeavesNothingOnFailure: every way a download can be wrong
// fails it with the reason, and leaves no image and no temporary file.
func TestFetchGuestLeavesNothingOnFailure(t *testing.T) {
	pin, _, compressed := testGuestImage(t)
	half := compressed[:len(compressed)/2]
	notGzip := bytes.Repeat([]byte{'x'}, len(compressed))
	for _, test := range []struct {
		name    string
		handle  func(http.ResponseWriter, *http.Request, <-chan struct{})
		pin     func(GuestImage) GuestImage
		wantErr error
		want    string
	}{
		{name: "a short body, by its length", handle: serveBytes(half), wantErr: ErrGuestMismatch, want: "the server offers"},
		{name: "a long body, by its length", handle: serveBytes(append(slices.Clip(compressed), "more"...)), wantErr: ErrGuestMismatch, want: "the server offers"},
		{name: "a short body", handle: serveChunked(half), wantErr: ErrGuestMismatch, want: "decompressing after"},
		{name: "a long body", handle: serveChunked(append(slices.Clip(compressed), "more"...)), wantErr: ErrGuestMismatch, want: "longer than the pinned"},
		{name: "an endless body", handle: func(writer http.ResponseWriter, request *http.Request, _ <-chan struct{}) {
			flush(writer)
			if _, err := writer.Write(compressed); err != nil {
				return
			}
			filler := make([]byte, 64<<10)
			for request.Context().Err() == nil {
				if _, err := writer.Write(filler); err != nil {
					return
				}
			}
		}, wantErr: ErrGuestMismatch, want: "longer than the pinned"},
		{name: "a wrong compressed checksum", handle: serveBytes(compressed), pin: func(pin GuestImage) GuestImage {
			pin.CompressedSHA256 = sha256Hex([]byte("another"))
			return pin
		}, wantErr: ErrGuestMismatch, want: "the compressed image's SHA-256"},
		{name: "a wrong checksum", handle: serveBytes(compressed), pin: func(pin GuestImage) GuestImage {
			pin.SHA256 = sha256Hex([]byte("another"))
			return pin
		}, wantErr: ErrGuestMismatch, want: "the image's SHA-256"},
		{name: "a raw image larger than the pin", handle: serveBytes(compressed), pin: func(pin GuestImage) GuestImage {
			pin.Size--
			return pin
		}, wantErr: ErrGuestMismatch, want: "decompresses to more"},
		{name: "a raw image smaller than the pin", handle: serveBytes(compressed), pin: func(pin GuestImage) GuestImage {
			pin.Size++
			return pin
		}, wantErr: ErrGuestMismatch, want: "the image is"},
		{name: "not gzip", handle: serveBytes(notGzip), pin: func(pin GuestImage) GuestImage {
			pin.CompressedSHA256 = sha256Hex(notGzip)
			return pin
		}, wantErr: ErrGuestMismatch, want: "decompressing after"},
		{name: "not found", handle: func(writer http.ResponseWriter, _ *http.Request, _ <-chan struct{}) {
			http.Error(writer, "no such asset", http.StatusNotFound)
		}, want: "404"},
		{name: "an interrupted download", handle: func(writer http.ResponseWriter, _ *http.Request, _ <-chan struct{}) {
			connection, buffered, err := http.NewResponseController(writer).Hijack()
			if err != nil {
				return
			}
			defer func() { _ = connection.Close() }() // the cut is the point
			_, _ = buffered.WriteString("HTTP/1.1 200 OK\r\nContent-Length: " + strconv.Itoa(len(compressed)) + "\r\n\r\n")
			_, _ = buffered.Write(half)
			_ = buffered.Flush()
		}, want: "reading the compressed image"},
		{name: "a server that stalls in the body", handle: func(writer http.ResponseWriter, request *http.Request, release <-chan struct{}) {
			writer.Header().Set("Content-Length", strconv.Itoa(len(compressed)))
			_, _ = writer.Write(half)
			flush(writer)
			select {
			case <-request.Context().Done():
			case <-release:
			}
		}, wantErr: ErrGuestStalled, want: "nothing received for"},
		{name: "a server that stalls before its headers", handle: func(_ http.ResponseWriter, request *http.Request, release <-chan struct{}) {
			select {
			case <-request.Context().Done():
			case <-release:
			}
		}, wantErr: ErrGuestStalled, want: "nothing received for"},
	} {
		t.Run(test.name, func(t *testing.T) {
			testPin := pin
			if test.pin != nil {
				testPin = test.pin(testPin)
			}
			testPin.URL, _ = serveGuest(t, test.handle)
			dir := filepath.Join(t.TempDir(), "guest")
			options := testFetchOptions(dir)
			if errors.Is(test.wantErr, ErrGuestStalled) {
				// Short only where a stall is the point: under -race on a
				// loaded machine a healthy test server can pause longer
				// than this, which turned the other cases into stalls.
				options.StallTimeout = 200 * time.Millisecond
			}
			started := time.Now()
			result, err := FetchGuest(context.Background(), testPin, options)
			if err == nil {
				t.Fatalf("FetchGuest = %+v, want an error", result)
			}
			if test.wantErr != nil && !errors.Is(err, test.wantErr) {
				t.Errorf("FetchGuest: %v, want %v", err, test.wantErr)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("FetchGuest: %v, want it to say %q", err, test.want)
			}
			if entries := guestDirEntries(t, dir); len(entries) != 0 {
				t.Errorf("the directory holds %q after a failure, want nothing", entries)
			}
			if elapsed := time.Since(started); elapsed > 10*time.Second {
				t.Errorf("FetchGuest took %s", elapsed)
			}
		})
	}
}

func TestFetchGuestTimesOutASlowDownload(t *testing.T) {
	pin, _, compressed := testGuestImage(t)
	pin.URL, _ = serveGuest(t, func(writer http.ResponseWriter, request *http.Request, release <-chan struct{}) {
		writer.Header().Set("Content-Length", strconv.Itoa(len(compressed)))
		// A byte at a time, often enough that it never stalls.
		for _, b := range compressed {
			if _, err := writer.Write([]byte{b}); err != nil {
				return
			}
			flush(writer)
			select {
			case <-request.Context().Done():
				return
			case <-release:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	})
	dir := filepath.Join(t.TempDir(), "guest")
	options := testFetchOptions(dir)
	options.StallTimeout = 2 * time.Second
	options.Timeout = 300 * time.Millisecond
	_, err := FetchGuest(context.Background(), pin, options)
	if !errors.Is(err, ErrGuestTimedOut) {
		t.Fatalf("FetchGuest: %v, want %v", err, ErrGuestTimedOut)
	}
	if entries := guestDirEntries(t, dir); len(entries) != 0 {
		t.Errorf("the directory holds %q after a timeout, want nothing", entries)
	}
}

func TestFetchGuestStopsWhenTheContextEnds(t *testing.T) {
	pin, _, compressed := testGuestImage(t)
	sent := make(chan struct{})
	pin.URL, _ = serveGuest(t, func(writer http.ResponseWriter, request *http.Request, release <-chan struct{}) {
		writer.Header().Set("Content-Length", strconv.Itoa(len(compressed)))
		_, _ = writer.Write(compressed[:len(compressed)/2])
		flush(writer)
		close(sent)
		select {
		case <-request.Context().Done():
		case <-release:
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-sent
		cancel()
	}()
	dir := filepath.Join(t.TempDir(), "guest")
	_, err := FetchGuest(ctx, pin, testFetchOptions(dir))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("FetchGuest: %v, want %v", err, context.Canceled)
	}
	if entries := guestDirEntries(t, dir); len(entries) != 0 {
		t.Errorf("the directory holds %q after an interrupt, want nothing", entries)
	}
}

func TestFetchGuestKeepsTheImageAlreadyThere(t *testing.T) {
	pin, raw, _ := testGuestImage(t)
	var requests *atomic.Int32
	pin.URL, requests = serveGuest(t, func(writer http.ResponseWriter, _ *http.Request, _ <-chan struct{}) {
		http.Error(writer, "not asked", http.StatusTeapot)
	})
	dir := t.TempDir()
	path := filepath.Join(dir, testImageName)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := FetchGuest(context.Background(), pin, testFetchOptions(dir))
	if err != nil {
		t.Fatalf("FetchGuest: %v", err)
	}
	if want := (GuestResult{Path: path, AlreadyThere: true}); result != want {
		t.Errorf("FetchGuest = %+v, want %+v", result, want)
	}
	if count := requests.Load(); count != 0 {
		t.Errorf("FetchGuest made %d requests, want none", count)
	}
}

// TestFetchGuestReplacesAnotherFileOnlyWithTheImage: a file at the image's
// name that is not the pinned image stays through a failed download, and
// is replaced by one that passed.
func TestFetchGuestReplacesAnotherFileOnlyWithTheImage(t *testing.T) {
	pin, raw, compressed := testGuestImage(t)
	dir := t.TempDir()
	path := filepath.Join(dir, testImageName)
	other := bytes.Repeat([]byte{'o'}, len(raw)) // the pinned size, another checksum
	if err := os.WriteFile(path, other, 0o644); err != nil {
		t.Fatal(err)
	}

	bad := pin
	bad.URL, _ = serveGuest(t, serveChunked(compressed[:len(compressed)/2]))
	if _, err := FetchGuest(context.Background(), bad, testFetchOptions(dir)); !errors.Is(err, ErrGuestMismatch) {
		t.Fatalf("FetchGuest of a short body: %v, want %v", err, ErrGuestMismatch)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, other) {
		t.Fatalf("a failed download changed the file there (%v)", err)
	}

	pin.URL, _ = serveGuest(t, serveBytes(compressed))
	result, err := FetchGuest(context.Background(), pin, testFetchOptions(dir))
	if err != nil {
		t.Fatalf("FetchGuest: %v", err)
	}
	if want := (GuestResult{Path: path, Replaced: true}); result != want {
		t.Errorf("FetchGuest = %+v, want %+v", result, want)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, raw) {
		t.Errorf("the file there is not the image after the download (%v)", err)
	}
	if entries := guestDirEntries(t, dir); !slices.Equal(entries, []string{testImageName}) {
		t.Errorf("the directory holds %q, want the image alone", entries)
	}
}

func TestFetchGuestRefusesWithoutRoom(t *testing.T) {
	pin, _, compressed := testGuestImage(t)
	var requests *atomic.Int32
	pin.URL, requests = serveGuest(t, serveBytes(compressed))
	dir := filepath.Join(t.TempDir(), "guest")
	options := testFetchOptions(dir)
	options.FreeSpace = func(string) (int64, error) { return pin.Size - 1, nil }
	if _, err := FetchGuest(context.Background(), pin, options); !errors.Is(err, ErrGuestNoSpace) {
		t.Fatalf("FetchGuest: %v, want %v", err, ErrGuestNoSpace)
	}
	if count := requests.Load(); count != 0 {
		t.Errorf("FetchGuest made %d requests without room, want none", count)
	}
	if entries := guestDirEntries(t, dir); len(entries) != 0 {
		t.Errorf("the directory holds %q, want nothing", entries)
	}
}

// TestGuestRefusesAnUnpinnedImage: a binary whose pin is empty, as before
// the guest image is built, or not a pin at all, fetches nothing and says
// so, whatever the source.
func TestGuestRefusesAnUnpinnedImage(t *testing.T) {
	pin, _, compressed := testGuestImage(t)
	url, requests := serveGuest(t, serveBytes(compressed))
	compressedPath := filepath.Join(t.TempDir(), "guest.img.gz")
	if err := os.WriteFile(compressedPath, compressed, 0o644); err != nil {
		t.Fatal(err)
	}
	withURL := func(image GuestImage) GuestImage {
		image.URL = url
		return image
	}
	for _, test := range []struct {
		name string
		pin  GuestImage
		// fetchOnly is a pin --from can use, which names no URL only.
		fetchOnly bool
	}{
		{"empty", GuestImage{}, false},
		{"no URL", pin, true},
		{"no file name", withURL(GuestImage{CompressedSize: pin.CompressedSize, CompressedSHA256: pin.CompressedSHA256, Size: pin.Size, SHA256: pin.SHA256}), false},
		{"a path for a file name", withURL(GuestImage{FileName: "../guest.img", CompressedSize: pin.CompressedSize, CompressedSHA256: pin.CompressedSHA256, Size: pin.Size, SHA256: pin.SHA256}), false},
		{"no size", withURL(GuestImage{FileName: testImageName, CompressedSHA256: pin.CompressedSHA256, SHA256: pin.SHA256}), false},
		{"an upper-case checksum", withURL(GuestImage{FileName: testImageName, CompressedSize: pin.CompressedSize, CompressedSHA256: strings.ToUpper(pin.CompressedSHA256), Size: pin.Size, SHA256: pin.SHA256}), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "guest")
			if _, err := FetchGuest(context.Background(), test.pin, testFetchOptions(dir)); !errors.Is(err, ErrGuestUnpinned) {
				t.Errorf("FetchGuest: %v, want %v", err, ErrGuestUnpinned)
			}
			if !test.fetchOnly {
				if _, err := InstallGuest(context.Background(), test.pin, compressedPath, testFetchOptions(dir)); !errors.Is(err, ErrGuestUnpinned) {
					t.Errorf("InstallGuest: %v, want %v", err, ErrGuestUnpinned)
				}
			}
			if entries := guestDirEntries(t, dir); len(entries) != 0 {
				t.Errorf("the directory holds %q, want nothing", entries)
			}
		})
	}
	if count := requests.Load(); count != 0 {
		t.Errorf("%d requests for an unpinned image, want none", count)
	}
}

func TestInstallGuestInstallsTheFile(t *testing.T) {
	pin, raw, compressed := testGuestImage(t)
	compressedPath := filepath.Join(t.TempDir(), "guest.img.gz")
	if err := os.WriteFile(compressedPath, compressed, 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "guest")
	result, err := InstallGuest(context.Background(), pin, compressedPath, testFetchOptions(dir))
	if err != nil {
		t.Fatalf("InstallGuest: %v", err)
	}
	if want := (GuestResult{Path: filepath.Join(dir, testImageName)}); result != want {
		t.Errorf("InstallGuest = %+v, want %+v", result, want)
	}
	if got, err := os.ReadFile(result.Path); err != nil || !bytes.Equal(got, raw) {
		t.Errorf("the image landed as %d bytes (%v), want the %d raw bytes", len(got), err, len(raw))
	}
	again, err := InstallGuest(context.Background(), pin, compressedPath, testFetchOptions(dir))
	if err != nil || !again.AlreadyThere {
		t.Errorf("InstallGuest again = %+v, %v, want the image already there", again, err)
	}
}

// TestInstallGuestRefusesABadFile: a file that is not the pinned
// compressed image is refused, and leaves nothing.
func TestInstallGuestRefusesABadFile(t *testing.T) {
	pin, raw, compressed := testGuestImage(t)
	corrupt := slices.Clone(compressed)
	corrupt[len(corrupt)/2] ^= 0xff
	for _, test := range []struct {
		name    string
		content []byte
		wantErr error
	}{
		{"another size", compressed[:len(compressed)-1], ErrGuestMismatch},
		{"a changed byte", corrupt, ErrGuestMismatch},
		{"the raw image", raw, ErrGuestMismatch},
		{"missing", nil, os.ErrNotExist},
	} {
		t.Run(test.name, func(t *testing.T) {
			compressedPath := filepath.Join(t.TempDir(), "guest.img.gz")
			if test.content != nil {
				if err := os.WriteFile(compressedPath, test.content, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			dir := filepath.Join(t.TempDir(), "guest")
			if _, err := InstallGuest(context.Background(), pin, compressedPath, testFetchOptions(dir)); !errors.Is(err, test.wantErr) {
				t.Errorf("InstallGuest: %v, want %v", err, test.wantErr)
			}
			if entries := guestDirEntries(t, dir); len(entries) != 0 {
				t.Errorf("the directory holds %q, want nothing", entries)
			}
		})
	}
}

func TestInstallGuestStopsWhenTheContextEnds(t *testing.T) {
	pin, _, compressed := testGuestImage(t)
	compressedPath := filepath.Join(t.TempDir(), "guest.img.gz")
	if err := os.WriteFile(compressedPath, compressed, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dir := filepath.Join(t.TempDir(), "guest")
	if _, err := InstallGuest(ctx, pin, compressedPath, testFetchOptions(dir)); !errors.Is(err, context.Canceled) {
		t.Errorf("InstallGuest: %v, want %v", err, context.Canceled)
	}
	if entries := guestDirEntries(t, dir); len(entries) != 0 {
		t.Errorf("the directory holds %q, want nothing", entries)
	}
}

func TestGuestImageDir(t *testing.T) {
	cacheHome := filepath.Join(t.TempDir(), "cache")
	localAppData := filepath.Join(t.TempDir(), "AppData", "Local")
	home := filepath.Join(t.TempDir(), "home")
	for _, test := range []struct {
		name string
		goos string
		env  map[string]string
		want string
	}{
		{"XDG_CACHE_HOME", "linux", map[string]string{"XDG_CACHE_HOME": cacheHome, "HOME": home}, filepath.Join(cacheHome, "frostroot", "guest")},
		{"HOME", "linux", map[string]string{"XDG_CACHE_HOME": "relative", "HOME": home}, filepath.Join(home, ".cache", "frostroot", "guest")},
		{"nothing on Linux", "linux", map[string]string{"HOME": "relative"}, ""},
		{"LOCALAPPDATA", "windows", map[string]string{"LOCALAPPDATA": localAppData, "HOME": home}, filepath.Join(localAppData, "frostroot", "guest")},
		{"XDG_CACHE_HOME on Windows", "windows", map[string]string{"XDG_CACHE_HOME": cacheHome, "LOCALAPPDATA": localAppData}, filepath.Join(cacheHome, "frostroot", "guest")},
		{"nothing on Windows", "windows", map[string]string{"HOME": home}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			getenv := func(name string) string { return test.env[name] }
			if got := GuestImageDir(getenv, test.goos); got != test.want {
				t.Errorf("GuestImageDir = %q, want %q", got, test.want)
			}
		})
	}
}

func TestDiskFreeBytes(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("free disk space is read on Linux and Windows only")
	}
	free, err := diskFreeBytes(t.TempDir())
	if err != nil || free <= 0 {
		t.Errorf("diskFreeBytes = %d, %v, want a positive count", free, err)
	}
	if _, err := diskFreeBytes(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("diskFreeBytes of a missing directory succeeded")
	}
}
