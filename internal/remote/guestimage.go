package remote

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"frostroot/internal/export"
)

// The defaults GuestFetchOptions' zero fields take.
const (
	// DefaultGuestTimeout bounds a whole download of the guest image. The
	// image is about 1.2 GB compressed, which takes some 2.7 hours at 1
	// Mbit/s; four hours lets a link of about 0.7 Mbit/s finish, and a
	// slower one is better served by --from than by a download that cannot
	// be resumed.
	DefaultGuestTimeout = 4 * time.Hour
	// DefaultGuestStallTimeout is how long a download may receive nothing,
	// its headers included, before it fails: as long as vendor waits for a
	// package, long enough for a slow link and short enough that a server
	// which went quiet does not hold the command for hours.
	DefaultGuestStallTimeout = time.Minute
)

// guestCopyBufferBytes is how much each read of the image moves: large
// enough that the checksums and the progress calls cost nothing beside the
// bytes, small enough to be a few seconds of a slow link.
const guestCopyBufferBytes = 256 << 10

// Errors of FetchGuest and InstallGuest. Compare with errors.Is.
var (
	// ErrGuestUnpinned means the binary names no guest image: its pin is
	// empty, or not one that could be checked, so there is nothing to fetch.
	ErrGuestUnpinned = errors.New("this frostroot names no guest image")
	// ErrGuestMismatch means the image read, compressed or raw, is not the
	// pinned bytes: another size, another checksum, or not gzip at all.
	ErrGuestMismatch = errors.New("not the pinned guest image")
	// ErrGuestStalled means a download received nothing for the stall
	// timeout.
	ErrGuestStalled = errors.New("the download stalled")
	// ErrGuestTimedOut means a download did not finish within its timeout.
	ErrGuestTimedOut = errors.New("the download did not finish in time")
	// ErrGuestWrite means the image could not be read or written where it
	// goes: a directory that cannot be made or written, a disk that filled
	// up, or a file there that cannot be read or replaced.
	ErrGuestWrite = errors.New("cannot write the guest image")
	// ErrGuestNoSpace means the disk has less free space than the raw image
	// needs, which is found before anything is written.
	ErrGuestNoSpace = errors.New("not enough free disk for the guest image")
)

// GuestFetchOptions configure FetchGuest and InstallGuest.
type GuestFetchOptions struct {
	// Dir is where the raw image lands, as the pin's FileName; it is made
	// if it is missing. GuestImageDir says where that is.
	Dir string
	// Client downloads the image, for FetchGuest; InstallGuest ignores it.
	// Its transport decides whom TLS trusts, so the caller builds it.
	Client *http.Client
	// UserAgent is sent with the download; "" sends Go's own.
	UserAgent string
	// Timeout bounds the whole download; <= 0 means DefaultGuestTimeout.
	Timeout time.Duration
	// StallTimeout fails a download that receives nothing for this long,
	// from the request on; <= 0 means DefaultGuestStallTimeout.
	StallTimeout time.Duration
	// FreeSpace returns the bytes free to this user on the disk that holds
	// a directory; nil means the system's answer. Tests set it.
	FreeSpace func(dir string) (int64, error)
	// OnProgress is told, after each read, how many compressed bytes have
	// been read of how many; nil tells nothing.
	OnProgress func(readBytes, totalBytes int64)
}

// GuestResult is what FetchGuest or InstallGuest did.
type GuestResult struct {
	Path string // the raw image: Dir joined with the pin's FileName
	// AlreadyThere means the file at Path already had the pinned size and
	// SHA-256, so nothing else was read and nothing was written.
	AlreadyThere bool
	// Replaced means a file at Path that was not the pinned image was
	// replaced by one that is.
	Replaced bool
}

// GuestImageDir returns the directory the guest image is fetched into and
// looked for in, placed as the package index's cache is: under
// XDG_CACHE_HOME when that is an absolute path, else on Windows under
// LOCALAPPDATA and elsewhere under ~/.cache, each as getenv reads it. It
// returns "" when none of those is an absolute path.
func GuestImageDir(getenv func(string) string, goos string) string {
	if cacheHome := getenv("XDG_CACHE_HOME"); filepath.IsAbs(cacheHome) {
		return filepath.Join(cacheHome, "frostroot", "guest")
	}
	if goos == "windows" {
		if localAppData := getenv("LOCALAPPDATA"); filepath.IsAbs(localAppData) {
			return filepath.Join(localAppData, "frostroot", "guest")
		}
		return ""
	}
	if home := getenv("HOME"); filepath.IsAbs(home) {
		return filepath.Join(home, ".cache", "frostroot", "guest")
	}
	return ""
}

// validSHA256 is a SHA-256 as a pin writes one: 64 lower-case hex digits.
var validSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// check returns ErrGuestUnpinned unless image pins something that can be
// checked: a file name that is a name and nothing more, both sizes and both
// checksums. The URL is FetchGuest's alone to need.
func (image GuestImage) check() error {
	switch {
	case image == GuestImage{}:
		return ErrGuestUnpinned
	case image.FileName == "" || image.FileName == "." || image.FileName == ".." || strings.ContainsAny(image.FileName, `/\:`):
		return fmt.Errorf("%w: the file name %q", ErrGuestUnpinned, image.FileName)
	case image.CompressedSize <= 0 || image.Size <= 0:
		return fmt.Errorf("%w: no size", ErrGuestUnpinned)
	case !validSHA256.MatchString(image.CompressedSHA256) || !validSHA256.MatchString(image.SHA256):
		return fmt.Errorf("%w: no SHA-256", ErrGuestUnpinned)
	}
	return nil
}

// FetchGuest makes options.Dir hold the pinned raw image. It downloads
// image.URL through options.Client, decompresses it as it arrives into a
// temporary file beside the image, checks the compressed bytes and the raw
// ones against their pinned sizes and SHA-256s, and only then renames the
// temporary file to image.FileName. A file already there with the pinned
// size and SHA-256 is left as it is, and nothing is requested; another file
// there is replaced only by a download that passed every check. Every
// failure removes the temporary file, so a failed or interrupted fetch
// leaves the directory as it found it, but for making it.
//
// The download reads at most one byte past the pinned compressed size and
// decompresses at most one byte past the pinned raw size, so neither a
// body nor a stream that never ends can fill the disk; a Content-Length
// other than the pinned size is refused before anything is written. It
// ends with ctx, with ErrGuestStalled when nothing arrives for the stall
// timeout, and with ErrGuestTimedOut at the timeout.
func FetchGuest(ctx context.Context, image GuestImage, options GuestFetchOptions) (GuestResult, error) {
	if image.URL == "" {
		return GuestResult{}, ErrGuestUnpinned
	}
	if err := image.check(); err != nil {
		return GuestResult{}, err
	}
	if options.Client == nil {
		return GuestResult{}, errors.New("no HTTP client to download the guest image with")
	}
	result, err := guestPresent(ctx, image, options.Dir)
	if err != nil || result.AlreadyThere {
		return result, err
	}
	if err := makeRoom(image, options); err != nil {
		return GuestResult{}, err
	}

	timeout := options.Timeout
	if timeout <= 0 {
		timeout = DefaultGuestTimeout
	}
	stallTimeout := options.StallTimeout
	if stallTimeout <= 0 {
		stallTimeout = DefaultGuestStallTimeout
	}
	// The request has a context of its own, which ends at the timeout and
	// which a watchdog ends when nothing has arrived for the stall timeout,
	// the wait for the headers included: the read that waits then fails,
	// and the cause says which of the two ended it.
	timeoutCtx, cancelTimeout := context.WithTimeoutCause(ctx, timeout, ErrGuestTimedOut)
	defer cancelTimeout()
	requestCtx, cancelRequest := context.WithCancelCause(timeoutCtx)
	defer cancelRequest(nil)
	watchdog := time.AfterFunc(stallTimeout, func() { cancelRequest(ErrGuestStalled) })
	defer watchdog.Stop()

	err = downloadGuest(requestCtx, image, options, func() { watchdog.Reset(stallTimeout) }, result.Path)
	if err == nil {
		return result, nil
	}
	if ctx.Err() != nil {
		return GuestResult{}, ctx.Err()
	}
	switch cause := context.Cause(requestCtx); {
	case errors.Is(cause, ErrGuestStalled):
		return GuestResult{}, fmt.Errorf("%w: nothing received for %s", ErrGuestStalled, stallTimeout)
	case errors.Is(cause, ErrGuestTimedOut):
		return GuestResult{}, fmt.Errorf("%w: not finished after %s", ErrGuestTimedOut, timeout)
	}
	return GuestResult{}, err
}

// downloadGuest requests image.URL under requestCtx and installs the body
// at path. received is called after every read that brought bytes.
func downloadGuest(requestCtx context.Context, image GuestImage, options GuestFetchOptions, received func(), path string) error {
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, image.URL, nil)
	if err != nil {
		return err
	}
	if options.UserAgent != "" {
		request.Header.Set("User-Agent", options.UserAgent)
	}
	// The image is gzip already, and is checked as the bytes the release
	// published. Asked for no encoding, a server sends it as it is, and
	// Go's transport, which unpacks a gzip encoding it asked for itself,
	// hands it over as it was sent.
	request.Header.Set("Accept-Encoding", "identity")
	response, err := options.Client.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }() // read to its end, or failed already; nothing is lost
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %s", image.URL, response.Status)
	}
	// A server's length can only end the download early, never let it read
	// more: the pinned size is the bound whatever the server says.
	if response.ContentLength >= 0 && response.ContentLength != image.CompressedSize {
		return fmt.Errorf("%w: the server offers %d bytes, the pin says %d", ErrGuestMismatch, response.ContentLength, image.CompressedSize)
	}
	return installCompressed(image, response.Body, received, options.OnProgress, path)
}

// InstallGuest does what FetchGuest does with the compressed image at
// compressedPath instead of a download, for a machine without the network:
// the same bounds, the same checks, the rename last. A file that is not
// gzip, as a raw image is not, is not the pinned image.
func InstallGuest(ctx context.Context, image GuestImage, compressedPath string, options GuestFetchOptions) (GuestResult, error) {
	if err := image.check(); err != nil {
		return GuestResult{}, err
	}
	result, err := guestPresent(ctx, image, options.Dir)
	if err != nil || result.AlreadyThere {
		return result, err
	}
	compressed, err := os.Open(compressedPath)
	if err != nil {
		return GuestResult{}, err
	}
	defer func() { _ = compressed.Close() }() // read only; nothing is lost
	info, err := compressed.Stat()
	if err != nil {
		return GuestResult{}, err
	}
	if !info.Mode().IsRegular() {
		return GuestResult{}, fmt.Errorf("%s is not a file", compressedPath)
	}
	// Refused before anything is written, as a download's Content-Length
	// is: the size of a file is known before it is read.
	if info.Size() != image.CompressedSize {
		return GuestResult{}, fmt.Errorf("%w: %s is %d bytes, the pin says %d", ErrGuestMismatch, compressedPath, info.Size(), image.CompressedSize)
	}
	if err := makeRoom(image, options); err != nil {
		return GuestResult{}, err
	}
	err = installCompressed(image, contextReader{done: ctx.Err, reader: compressed}, nil, options.OnProgress, result.Path)
	if err == nil {
		return result, nil
	}
	if ctx.Err() != nil {
		return GuestResult{}, ctx.Err()
	}
	return GuestResult{}, err
}

// guestPresent returns where the image goes in dir, and whether the file
// there already has the pinned size and SHA-256, or is another file that
// the image will replace. A file that cannot be read is an error, since
// neither answer would be true of it.
func guestPresent(ctx context.Context, image GuestImage, dir string) (GuestResult, error) {
	if dir == "" {
		return GuestResult{}, fmt.Errorf("%w: no directory to put it in", ErrGuestWrite)
	}
	result := GuestResult{Path: filepath.Join(dir, image.FileName)}
	info, err := os.Lstat(result.Path)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return GuestResult{}, fmt.Errorf("%w: %w", ErrGuestWrite, err)
	}
	result.Replaced = true
	if !info.Mode().IsRegular() || info.Size() != image.Size {
		return result, nil
	}
	file, err := os.Open(result.Path)
	if err != nil {
		return GuestResult{}, fmt.Errorf("%w: %w", ErrGuestWrite, err)
	}
	defer func() { _ = file.Close() }() // read only; nothing is lost
	digest := sha256.New()
	if _, err := io.CopyBuffer(digest, contextReader{done: ctx.Err, reader: file}, make([]byte, guestCopyBufferBytes)); err != nil {
		if ctx.Err() != nil {
			return GuestResult{}, ctx.Err()
		}
		return GuestResult{}, fmt.Errorf("%w: reading %s: %w", ErrGuestWrite, result.Path, err)
	}
	if hex.EncodeToString(digest.Sum(nil)) == image.SHA256 {
		return GuestResult{Path: result.Path, AlreadyThere: true}, nil
	}
	return result, nil
}

// makeRoom makes options.Dir and checks that its disk has room for the raw
// image. A disk whose free space cannot be read is tried all the same: one
// that fills up fails the write, and the temporary file goes with it.
func makeRoom(image GuestImage, options GuestFetchOptions) error {
	if err := os.MkdirAll(options.Dir, 0o755); err != nil {
		return fmt.Errorf("%w: %w", ErrGuestWrite, err)
	}
	freeSpace := options.FreeSpace
	if freeSpace == nil {
		freeSpace = diskFreeBytes
	}
	if free, err := freeSpace(options.Dir); err == nil && free < image.Size {
		return fmt.Errorf("%w: %s free in %s, and the image is %s", ErrGuestNoSpace, formatGuestBytes(free), options.Dir, formatGuestBytes(image.Size))
	}
	return nil
}

// installCompressed decompresses compressed into a temporary file beside
// path, checks both sizes and both checksums against image, and renames the
// file to path. received, which may be nil, is called after every read of
// compressed that brought bytes. Every failure removes the temporary file.
func installCompressed(image GuestImage, compressed io.Reader, received func(), onProgress func(readBytes, totalBytes int64), path string) (err error) {
	temporary, err := export.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrGuestWrite, err)
	}
	temporaryPath := temporary.Name()
	defer func() {
		if err != nil {
			// Best effort: the install has failed already, and that error is
			// the one returned.
			_ = temporary.Close()
			_ = os.Remove(temporaryPath)
		}
	}()

	source := &guestSource{
		reader: io.LimitReader(compressed, image.CompressedSize+1),
		digest: sha256.New(),
		onRead: func(readBytes int64) {
			if received != nil {
				received()
			}
			if onProgress != nil {
				onProgress(min(readBytes, image.CompressedSize), image.CompressedSize)
			}
		},
	}
	rawDigest := sha256.New()
	rawBytes, decompressErr := decompress(io.MultiWriter(guestFileWriter{temporary}, rawDigest), source, image.Size+1)
	if errors.Is(decompressErr, ErrGuestWrite) {
		return decompressErr
	}
	if source.readErr != nil {
		return fmt.Errorf("reading the compressed image: %w", source.readErr)
	}
	if source.count > image.CompressedSize {
		return fmt.Errorf("%w: the compressed image is longer than the pinned %d bytes", ErrGuestMismatch, image.CompressedSize)
	}
	if decompressErr != nil {
		return fmt.Errorf("%w: decompressing after %d of %d compressed bytes: %w", ErrGuestMismatch, source.count, image.CompressedSize, decompressErr)
	}
	if rawBytes > image.Size {
		return fmt.Errorf("%w: the image decompresses to more than the pinned %d bytes", ErrGuestMismatch, image.Size)
	}
	// The gzip stream has ended. Whatever follows it is still under the
	// compressed checksum, so it is read too, within the bound, and counts.
	if _, err := io.Copy(io.Discard, source); err != nil {
		return fmt.Errorf("reading the compressed image: %w", err)
	}
	if source.count != image.CompressedSize {
		return fmt.Errorf("%w: the compressed image is %d bytes, the pin says %d", ErrGuestMismatch, source.count, image.CompressedSize)
	}
	if got := hex.EncodeToString(source.digest.Sum(nil)); got != image.CompressedSHA256 {
		return fmt.Errorf("%w: the compressed image's SHA-256 is %s, the pin says %s", ErrGuestMismatch, got, image.CompressedSHA256)
	}
	if rawBytes != image.Size {
		return fmt.Errorf("%w: the image is %d bytes, the pin says %d", ErrGuestMismatch, rawBytes, image.Size)
	}
	if got := hex.EncodeToString(rawDigest.Sum(nil)); got != image.SHA256 {
		return fmt.Errorf("%w: the image's SHA-256 is %s, the pin says %s", ErrGuestMismatch, got, image.SHA256)
	}
	if err = temporary.Sync(); err != nil {
		return fmt.Errorf("%w: %w", ErrGuestWrite, err)
	}
	if err = temporary.Close(); err != nil {
		return fmt.Errorf("%w: %w", ErrGuestWrite, err)
	}
	// Last, and over whatever file had the name. Windows refuses to replace
	// a file that is open, as by a QEMU that runs from it; the error says
	// so, and the temporary file goes.
	if err = os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("%w: %w", ErrGuestWrite, err)
	}
	return nil
}

// decompress writes the gzip stream read from compressed to raw, at most
// limit bytes of it, and returns how many it wrote. A stream read to its
// end has had its own checksum checked by the reader.
func decompress(raw io.Writer, compressed io.Reader, limit int64) (int64, error) {
	stream, err := gzip.NewReader(compressed)
	if err != nil {
		return 0, err
	}
	return io.CopyBuffer(raw, io.LimitReader(stream, limit), make([]byte, guestCopyBufferBytes))
}

// guestSource is the compressed image as it is read: counted and hashed,
// with the first failure of the reader itself kept apart from what the
// decompressor makes of it.
type guestSource struct {
	reader  io.Reader
	digest  hash.Hash
	count   int64
	readErr error
	onRead  func(readBytes int64)
}

func (s *guestSource) Read(buffer []byte) (int, error) {
	count, err := s.reader.Read(buffer)
	if count > 0 {
		_, _ = s.digest.Write(buffer[:count]) // a hash.Hash never fails a write
		s.count += int64(count)
		s.onRead(s.count)
	}
	if err != nil && !errors.Is(err, io.EOF) && s.readErr == nil {
		s.readErr = err
	}
	return count, err
}

// guestFileWriter writes the raw image into its temporary file, and says
// that a failure is the disk's, not the image's.
type guestFileWriter struct {
	file *os.File
}

func (w guestFileWriter) Write(data []byte) (int, error) {
	count, err := w.file.Write(data)
	if err != nil {
		err = fmt.Errorf("%w: %w", ErrGuestWrite, err)
	}
	return count, err
}

// contextReader fails the first read after done returns an error, a
// context's Err, so that reading gigabytes from a file stops at the next
// chunk rather than at the end.
type contextReader struct {
	done   func() error
	reader io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.done(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

// formatGuestBytes renders a size in mebibytes, as a file manager shows the
// free space it is compared with, or in bytes below one.
func formatGuestBytes(count int64) string {
	if count < 1<<20 {
		return fmt.Sprintf("%d bytes", count)
	}
	return fmt.Sprintf("%d MiB", count>>20)
}
