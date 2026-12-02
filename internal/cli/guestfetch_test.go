package cli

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
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"frostroot/internal/remote"
)

// guestFetchFixture is a small guest image, its pin, and the server that
// publishes it.
type guestFetchFixture struct {
	pin        remote.GuestImage
	raw        []byte
	compressed []byte
	cacheHome  string // XDG_CACHE_HOME of the apps it makes
	// requests counts what the server was asked.
	requests atomic.Int32
}

// newGuestFetchFixture pins a small image published by a server that answers
// with handle, or with the compressed image when handle is nil.
func newGuestFetchFixture(t *testing.T, handle func(fixture *guestFetchFixture, writer http.ResponseWriter, request *http.Request)) *guestFetchFixture {
	t.Helper()
	fixture := &guestFetchFixture{cacheHome: t.TempDir()}
	fixture.raw = bytes.Repeat([]byte("the guest's raw disk\n"), 4000)
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	if _, err := writer.Write(fixture.raw); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	fixture.compressed = buffer.Bytes()
	if handle == nil {
		handle = func(fixture *guestFetchFixture, writer http.ResponseWriter, _ *http.Request) {
			writer.Header().Set("Content-Length", strconv.Itoa(len(fixture.compressed)))
			_, _ = writer.Write(fixture.compressed) // a client that went away is the test's to see
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		fixture.requests.Add(1)
		handle(fixture, writer, request)
	}))
	t.Cleanup(server.Close)
	fixture.pin = remote.GuestImage{
		URL:              server.URL + "/frostroot-guest.img.gz",
		FileName:         "frostroot-guest.img",
		CompressedSize:   int64(len(fixture.compressed)),
		CompressedSHA256: guestTestSHA256(fixture.compressed),
		Size:             int64(len(fixture.raw)),
		SHA256:           guestTestSHA256(fixture.raw),
	}
	return fixture
}

func guestTestSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// app returns an App that runs guest fetch on goos with fixture's pin,
// its server's client, and the cache under fixture's directory.
func (f *guestFetchFixture) app(stdout, stderr *bytes.Buffer, goos string) *App {
	pin := f.pin
	return &App{
		Stdin:  strings.NewReader(""),
		Stdout: stdout,
		Stderr: stderr,
		GOOS:   goos,
		Getenv: func(name string) string {
			switch {
			case goos == "windows" && name == "LOCALAPPDATA":
				return f.cacheHome
			case goos != "windows" && name == "XDG_CACHE_HOME":
				return f.cacheHome
			}
			return ""
		},
		guestImage:        &pin,
		guestClient:       &http.Client{},
		guestStallTimeout: 5 * time.Second,
	}
}

// dir is where guest fetch puts the image.
func (f *guestFetchFixture) dir() string {
	return filepath.Join(f.cacheHome, "frostroot", "guest")
}

// entries returns the names in the guest directory, none when it is not
// there.
func (f *guestFetchFixture) entries(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(f.dir())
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

// TestGuestFetchDownloadsThePinnedImage: on Windows and on Linux, guest
// fetch puts the pinned image where build looks for it, says where, and a
// second run finds it there and downloads nothing.
func TestGuestFetchDownloadsThePinnedImage(t *testing.T) {
	for _, goos := range []string{"windows", "linux"} {
		t.Run(goos, func(t *testing.T) {
			fixture := newGuestFetchFixture(t, nil)
			var stdout, stderr bytes.Buffer
			if exitCode := fixture.app(&stdout, &stderr, goos).Run([]string{"guest", "fetch"}); exitCode != exitSuccess {
				t.Fatalf("guest fetch = %d, want %d; stderr:\n%s", exitCode, exitSuccess, stderr.String())
			}
			path := filepath.Join(fixture.dir(), fixture.pin.FileName)
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, fixture.raw) {
				t.Fatalf("the image at %s is not the raw image (%v)", path, err)
			}
			if !strings.Contains(stdout.String(), "Fetched the guest image") || !strings.Contains(stdout.String(), path) {
				t.Errorf("stdout does not say where the image is:\n%s", stdout.String())
			}
			if !strings.Contains(stderr.String(), fixture.pin.URL) || !strings.Contains(stderr.String(), "100%") {
				t.Errorf("stderr does not say where from and how far:\n%s", stderr.String())
			}

			stdout.Reset()
			stderr.Reset()
			if exitCode := fixture.app(&stdout, &stderr, goos).Run([]string{"guest", "fetch"}); exitCode != exitSuccess {
				t.Fatalf("guest fetch again = %d, want %d; stderr:\n%s", exitCode, exitSuccess, stderr.String())
			}
			if !strings.Contains(stdout.String(), "already in place") {
				t.Errorf("a second guest fetch does not say the image is there:\n%s", stdout.String())
			}
			if count := fixture.requests.Load(); count != 1 {
				t.Errorf("the server was asked %d times, want once", count)
			}
		})
	}
}

// TestGuestFetchFailuresLeaveNothing: a download that is not the pinned
// image, or that fails, exits 2 and leaves nothing; a disk without room
// exits 1 before anything is downloaded.
func TestGuestFetchFailuresLeaveNothing(t *testing.T) {
	for _, test := range []struct {
		name     string
		handle   func(*guestFetchFixture, http.ResponseWriter, *http.Request)
		pin      func(*remote.GuestImage)
		wantExit int
		want     string
	}{
		{name: "a wrong checksum", pin: func(pin *remote.GuestImage) {
			pin.SHA256 = guestTestSHA256([]byte("another image"))
		}, wantExit: exitBuildFailed, want: "not the pinned guest image"},
		{name: "a short body", handle: func(fixture *guestFetchFixture, writer http.ResponseWriter, _ *http.Request) {
			_ = http.NewResponseController(writer).Flush() // a client that went away is the test's to see
			_, _ = writer.Write(fixture.compressed[:len(fixture.compressed)/2])
		}, wantExit: exitBuildFailed, want: "not the pinned guest image"},
		{name: "a long body", handle: func(fixture *guestFetchFixture, writer http.ResponseWriter, _ *http.Request) {
			_ = http.NewResponseController(writer).Flush() // a client that went away is the test's to see
			_, _ = writer.Write(append(append([]byte(nil), fixture.compressed...), "and more"...))
		}, wantExit: exitBuildFailed, want: "longer than the pinned"},
		{name: "a server that stalls", handle: func(fixture *guestFetchFixture, writer http.ResponseWriter, request *http.Request) {
			writer.Header().Set("Content-Length", strconv.Itoa(len(fixture.compressed)))
			_, _ = writer.Write(fixture.compressed[:len(fixture.compressed)/2])
			_ = http.NewResponseController(writer).Flush() // a client that went away is the test's to see
			<-request.Context().Done()
		}, wantExit: exitBuildFailed, want: "the download stalled"},
		{name: "an interrupted download", handle: func(fixture *guestFetchFixture, writer http.ResponseWriter, _ *http.Request) {
			connection, buffered, err := http.NewResponseController(writer).Hijack()
			if err != nil {
				return
			}
			defer func() { _ = connection.Close() }() // the cut is the point
			_, _ = buffered.WriteString("HTTP/1.1 200 OK\r\nContent-Length: " + strconv.Itoa(len(fixture.compressed)) + "\r\n\r\n")
			_, _ = buffered.Write(fixture.compressed[:len(fixture.compressed)/2])
			_ = buffered.Flush()
		}, wantExit: exitBuildFailed, want: "reading the compressed image"},
		{name: "no room", pin: func(pin *remote.GuestImage) {
			pin.Size = 1 << 62
		}, wantExit: exitUserError, want: "not enough free disk"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newGuestFetchFixture(t, test.handle)
			if test.pin != nil {
				test.pin(&fixture.pin)
			}
			var stdout, stderr bytes.Buffer
			app := fixture.app(&stdout, &stderr, "linux")
			app.guestStallTimeout = 200 * time.Millisecond
			if exitCode := app.Run([]string{"guest", "fetch"}); exitCode != test.wantExit {
				t.Errorf("guest fetch = %d, want %d; stderr:\n%s", exitCode, test.wantExit, stderr.String())
			}
			if !strings.Contains(stderr.String(), test.want) {
				t.Errorf("stderr does not say %q:\n%s", test.want, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("a failed fetch wrote to stdout: %q", stdout.String())
			}
			if entries := fixture.entries(t); len(entries) != 0 {
				t.Errorf("the guest directory holds %q after a failure, want nothing", entries)
			}
		})
	}
}

// TestGuestFetchFrom: --from installs a good compressed image without the
// network, and refuses with exit 1, leaving nothing, a file that is not it.
func TestGuestFetchFrom(t *testing.T) {
	fixture := newGuestFetchFixture(t, nil)
	corrupt := append([]byte(nil), fixture.compressed...)
	corrupt[len(corrupt)/2] ^= 0xff
	sourceDir := t.TempDir()
	for name, content := range map[string][]byte{"good.img.gz": fixture.compressed, "corrupt.img.gz": corrupt, "raw.img": fixture.raw} {
		if err := os.WriteFile(filepath.Join(sourceDir, name), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		file string
		want string
	}{
		{"corrupt.img.gz", "not the pinned guest image"},
		{"raw.img", "not the pinned guest image"},
		{"missing.img.gz", "missing.img.gz"},
	} {
		var stdout, stderr bytes.Buffer
		if exitCode := fixture.app(&stdout, &stderr, "windows").Run([]string{"guest", "fetch", "--from", filepath.Join(sourceDir, test.file)}); exitCode != exitUserError {
			t.Errorf("guest fetch --from %s = %d, want %d; stderr:\n%s", test.file, exitCode, exitUserError, stderr.String())
		}
		if !strings.Contains(stderr.String(), test.want) || !strings.Contains(stderr.String(), "--from takes the .img.gz") {
			t.Errorf("guest fetch --from %s: stderr does not say %q:\n%s", test.file, test.want, stderr.String())
		}
		if entries := fixture.entries(t); len(entries) != 0 {
			t.Errorf("guest fetch --from %s left %q, want nothing", test.file, entries)
		}
	}

	var stdout, stderr bytes.Buffer
	if exitCode := fixture.app(&stdout, &stderr, "windows").Run([]string{"guest", "fetch", "--from", filepath.Join(sourceDir, "good.img.gz")}); exitCode != exitSuccess {
		t.Fatalf("guest fetch --from = %d, want %d; stderr:\n%s", exitCode, exitSuccess, stderr.String())
	}
	if got, err := os.ReadFile(filepath.Join(fixture.dir(), fixture.pin.FileName)); err != nil || !bytes.Equal(got, fixture.raw) {
		t.Errorf("--from did not install the raw image (%v)", err)
	}
	if count := fixture.requests.Load(); count != 0 {
		t.Errorf("--from asked the server %d times, want none", count)
	}
}

// TestGuestFetchRefusesAnUnpinnedImage: a frostroot whose pin is empty, as
// one is before the guest image is built, says so and exits 1, downloading
// and writing nothing, whatever the flags.
func TestGuestFetchRefusesAnUnpinnedImage(t *testing.T) {
	fixture := newGuestFetchFixture(t, nil)
	from := filepath.Join(t.TempDir(), "guest.img.gz")
	if err := os.WriteFile(from, fixture.compressed, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"guest", "fetch"}, {"guest", "fetch", "--from", from}} {
		var stdout, stderr bytes.Buffer
		app := fixture.app(&stdout, &stderr, "windows")
		app.guestImage = &remote.GuestImage{}
		if exitCode := app.Run(args); exitCode != exitUserError {
			t.Errorf("Run(%q) = %d, want %d; stderr:\n%s", args, exitCode, exitUserError, stderr.String())
		}
		if !strings.Contains(stderr.String(), "this frostroot names no guest image") || stdout.Len() != 0 {
			t.Errorf("Run(%q): stdout %q, stderr %q", args, stdout.String(), stderr.String())
		}
	}
	if count := fixture.requests.Load(); count != 0 {
		t.Errorf("the server was asked %d times, want none", count)
	}
	if entries := fixture.entries(t); len(entries) != 0 {
		t.Errorf("the guest directory holds %q, want nothing", entries)
	}
}

// TestGuestFetchMisuseExits1: arguments, flags --from does not take, a
// bad --ca-bundle and a cache directory nobody named are the user's to fix,
// and none of them asks the server anything.
func TestGuestFetchMisuseExits1(t *testing.T) {
	fixture := newGuestFetchFixture(t, nil)
	notABundle := filepath.Join(t.TempDir(), "bundle.pem")
	if err := os.WriteFile(notABundle, []byte("not a certificate"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"guest", "fetch", "extra"},
		{"guest", "fetch", "--bogus"},
		{"guest", "fetch", "--from", "guest.img.gz", "--insecure"},
		{"guest", "fetch", "--from", "guest.img.gz", "--ca-bundle", notABundle},
		{"guest", "fetch", "--ca-bundle", notABundle},
	} {
		var stdout, stderr bytes.Buffer
		if exitCode := fixture.app(&stdout, &stderr, "linux").Run(args); exitCode != exitUserError {
			t.Errorf("Run(%q) = %d, want %d; stderr:\n%s", args, exitCode, exitUserError, stderr.String())
		}
	}
	var stdout, stderr bytes.Buffer
	app := fixture.app(&stdout, &stderr, "windows")
	app.Getenv = func(string) string { return "" }
	if exitCode := app.Run([]string{"guest", "fetch"}); exitCode != exitUserError || !strings.Contains(stderr.String(), "LOCALAPPDATA") {
		t.Errorf("guest fetch without LOCALAPPDATA = %d, want %d; stderr:\n%s", exitCode, exitUserError, stderr.String())
	}
	if count := fixture.requests.Load(); count != 0 {
		t.Errorf("the server was asked %d times, want none", count)
	}
}

// TestGuestFetchInsecureWarns: --insecure says what it gives up and what is
// still checked, and the image is still the pinned one.
func TestGuestFetchInsecureWarns(t *testing.T) {
	fixture := newGuestFetchFixture(t, nil)
	var stdout, stderr bytes.Buffer
	if exitCode := fixture.app(&stdout, &stderr, "linux").Run([]string{"guest", "fetch", "--insecure"}); exitCode != exitSuccess {
		t.Fatalf("guest fetch --insecure = %d, want %d; stderr:\n%s", exitCode, exitSuccess, stderr.String())
	}
	if !strings.Contains(stderr.String(), insecureWarning) || !strings.Contains(stderr.String(), insecureGuestDetail) {
		t.Errorf("guest fetch --insecure does not warn:\n%s", stderr.String())
	}
}

func TestGuestFetchInterruptedExits130(t *testing.T) {
	fixture := newGuestFetchFixture(t, nil)
	interrupted, interrupt := context.WithCancel(context.Background())
	interrupt()
	var stdout, stderr bytes.Buffer
	app := fixture.app(&stdout, &stderr, "linux")
	app.interruptContext = func() (context.Context, context.CancelFunc) { return interrupted, func() {} }
	if exitCode := app.Run([]string{"guest", "fetch"}); exitCode != exitInterrupted {
		t.Errorf("guest fetch = %d, want %d; stderr:\n%s", exitCode, exitInterrupted, stderr.String())
	}
	if entries := fixture.entries(t); len(entries) != 0 {
		t.Errorf("the guest directory holds %q after an interrupt, want nothing", entries)
	}
}
