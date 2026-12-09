package pool

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"frostroot/internal/export"
	"frostroot/internal/pki"
)

// Defaults of Fetch.
const (
	DefaultWorkers        = 4
	defaultUserAgent      = "frostroot"
	retryDelay            = time.Second
	responseHeaderTimeout = 30 * time.Second
	// DefaultStallTimeout is how long a download may receive nothing
	// before it fails: long enough for a slow link, short enough that a
	// server which sent half a file and went quiet does not hold vendor
	// for good.
	DefaultStallTimeout = time.Minute
	copyBufferBytes     = 256 << 10
	// maxUnknownFileBytes bounds a download whose size the lock does not
	// record. The largest wheel on PyPI is a few hundred megabytes.
	maxUnknownFileBytes = 2 << 30
	// maxFetchFailures is how many files may fail one after another, with
	// none fetched between them, before a fetch stops asking: a mirror
	// that is down must not be asked for every file in turn. Files that
	// fail here and there among files that arrive never stop it, however
	// many: an archive that has dropped seventy packages of a lock still
	// has the other six hundred.
	maxFetchFailures = 20
)

// Errors of a fetch. Compare with errors.Is; a *FetchError wraps them and
// names the file.
var (
	// ErrNotFound means every source answered 404 for the file.
	ErrNotFound = errors.New("not found")
	// ErrMismatch means a source served a file with another size or
	// checksum than the lock records.
	ErrMismatch = errors.New("size or checksum differs from the lock")
	// ErrStalled means a download received nothing for the stall timeout.
	ErrStalled = errors.New("the download stalled")
	// ErrPoolWrite means a download could not be written into the pool: a
	// full disk, or a directory its owner cannot write to. Trying again
	// would fail the same way, so it is not retried.
	ErrPoolWrite = errors.New("cannot write the pool")
	// ErrPoolRead means a file of the pool, or the pool directory, is there
	// but cannot be read: a file a sudo run left readable by root only, or
	// a directory where a file belongs. Verify, Prune and staging return it;
	// a file that is not there is missing instead, except at staging, which
	// the caller verified the pool for.
	ErrPoolRead = errors.New("cannot read the pool")
)

// FetchError says which file could not be fetched, from where, and why.
type FetchError struct {
	Entry Entry
	URL   string
	Err   error
}

func (e *FetchError) Error() string {
	return fmt.Sprintf("%s %s: %s: %v", e.Entry.Package, e.Entry.Version, e.URL, e.Err)
}

func (e *FetchError) Unwrap() error { return e.Err }

// FetchFailuresError is what a fetch returns when more than one file failed: each
// failure, in the order of the files' names. errors.Is and errors.As see
// every one of them.
type FetchFailuresError struct {
	Failures []*FetchError
	// Stopped means the fetch stopped asking after these, so other files
	// may be missing too.
	Stopped bool
}

func (e *FetchFailuresError) Error() string {
	var message strings.Builder
	fmt.Fprintf(&message, "%d files could not be fetched", len(e.Failures))
	if e.Stopped {
		message.WriteString(", and the others were not asked for after that")
	}
	message.WriteString(":")
	for _, failure := range e.Failures {
		message.WriteString("\n  " + failure.Error())
	}
	return message.String()
}

// Unwrap returns every failure, for errors.Is and errors.As.
func (e *FetchFailuresError) Unwrap() []error {
	failures := make([]error, len(e.Failures))
	for i, failure := range e.Failures {
		failures[i] = failure
	}
	return failures
}

// FetchOptions configure Fetch. Callbacks may be nil; they are called from
// several goroutines but never concurrently with each other.
type FetchOptions struct {
	Dir     string  // the pool directory; created if missing
	Entries []Entry // what the pool must hold
	// MirrorURL, when set, replaces the base URL of the archive's entries
	// (those without a Source); other entries keep their own base URL.
	MirrorURL string
	// Fallback returns another URL to try for an entry the mirror does not
	// have (404), or "" for none. nil means no fallback.
	Fallback func(Entry) string
	Client   *http.Client // nil: a default client honoring the proxy environment
	// RootCAs is what the default client verifies HTTPS against; nil means
	// the host's own roots. A network that inspects TLS needs its authority
	// here, and Launchpad and PyPI are both HTTPS. Ignored when Client is set.
	RootCAs *x509.CertPool
	// Insecure makes the default client verify no certificate at all, from
	// --insecure. Every file is still checked against the lock's SHA-256, so
	// what a fetch trusts is the lock, not the server. Ignored when Client
	// is set.
	Insecure  bool
	Workers   int    // concurrent downloads; <= 0 means DefaultWorkers
	UserAgent string // "" means defaultUserAgent
	// StallTimeout fails a download that receives nothing for this long,
	// after its headers; <= 0 means DefaultStallTimeout. The client's own
	// timeout covers only the headers, and a body can stop mid-file.
	StallTimeout time.Duration

	OnChecked    func(checked, total int)                  // Verify progress
	OnDownloaded func(doneBytes, totalBytes int64)         // download progress, in bytes still to fetch
	OnFileDone   func(entry Entry, sourceURL string)       // a file landed
	OnReplaced   func(entry Entry)                         // a corrupt file is about to be replaced
	OnVerified   func(status Status)                       // what the check found, before downloading
	Sleep        func(context.Context, time.Duration) bool // waits before a retry; nil means time.Sleep honoring ctx
}

// Summary is what a fetch did.
type Summary struct {
	Present      int      // files already there and correct
	Fetched      int      // files downloaded, replacements included
	Replaced     int      // corrupt files replaced
	FetchedBytes int64    // bytes downloaded
	Extra        []string // files in the pool that the lock does not name; see Status.Extra
}

// Fetch makes options.Dir hold every entry: it verifies what is there,
// downloads what is missing or corrupt, and checks each download against
// the lock's size and SHA-256 before renaming it into place. Partial
// downloads never keep the final name. A file that fails does not stop the
// others: the fetch goes on and returns the failure at the end, as a
// *FetchError, or every failure as a *FetchFailuresError when there are several,
// so that a later run, from another mirror perhaps, has only those left to
// fetch. It stops early at a pool it cannot write, when ctx is done, and
// after maxFetchFailures files have failed in a row.
func Fetch(ctx context.Context, options FetchOptions) (Summary, error) {
	if err := os.MkdirAll(options.Dir, 0o755); err != nil {
		return Summary{}, err
	}
	status, err := Verify(ctx, options.Dir, options.Entries, options.OnChecked)
	if err != nil {
		return Summary{}, err
	}
	if options.OnVerified != nil {
		options.OnVerified(status)
	}
	summary := Summary{Present: len(status.Present), Replaced: len(status.Corrupt), Extra: status.Extra}
	needed := append(append([]Entry(nil), status.Missing...), status.Corrupt...)
	if len(needed) == 0 {
		return summary, ctx.Err()
	}
	for _, corrupt := range status.Corrupt {
		if options.OnReplaced != nil {
			options.OnReplaced(corrupt)
		}
	}

	fetcher := newFetcher(options, TotalSize(needed))
	caller := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan Entry)
	var workers sync.WaitGroup
	for range fetcher.workers {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for entry := range jobs {
				if ctx.Err() != nil {
					continue // drain: Ctrl-C or a failure that stops the run ended it
				}
				if err := fetcher.fetchOne(ctx, entry); err != nil && fetcher.fail(caller, err) {
					cancel()
				}
			}
		}()
	}
	for _, entry := range needed {
		select {
		case jobs <- entry:
		case <-ctx.Done():
		}
	}
	close(jobs)
	workers.Wait()

	summary.Fetched = fetcher.fetched
	summary.FetchedBytes = fetcher.doneBytes
	return summary, fetcher.failure(caller)
}

// fetcher is the shared state of one Fetch.
type fetcher struct {
	options    FetchOptions
	client     *http.Client
	workers    int
	totalBytes int64

	mutex     sync.Mutex // guards everything below and the callbacks
	doneBytes int64
	fetched   int
	failures  []*FetchError // in the order they happened
	inARow    int           // failures since the last file that arrived
	stopped   bool          // the run was ended before every file was asked for
}

func newFetcher(options FetchOptions, totalBytes int64) *fetcher {
	f := &fetcher{options: options, client: options.Client, workers: options.Workers, totalBytes: totalBytes}
	if f.client == nil {
		transport := pki.Transport(options.RootCAs, options.Insecure)
		transport.ResponseHeaderTimeout = responseHeaderTimeout
		f.client = &http.Client{Transport: transport, CheckRedirect: pki.CheckRedirect}
	}
	if f.workers <= 0 {
		f.workers = DefaultWorkers
	}
	if f.options.UserAgent == "" {
		f.options.UserAgent = defaultUserAgent
	}
	if f.options.Sleep == nil {
		f.options.Sleep = sleepUnlessCanceled
	}
	if f.options.StallTimeout <= 0 {
		f.options.StallTimeout = DefaultStallTimeout
	}
	return f
}

// fail records a file's failure and reports whether the run must stop:
// the caller is done, the pool cannot be written, which the next file
// would meet too, or maxFetchFailures files have failed in a row. A download that
// was cut off because the run had already stopped is not a failure of its
// file, and is not recorded.
func (f *fetcher) fail(caller context.Context, err error) (stop bool) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.stopped {
		return true
	}
	var failure *FetchError
	if !errors.As(err, &failure) {
		failure = &FetchError{Err: err}
	}
	f.failures = append(f.failures, failure)
	f.inARow++
	if caller.Err() != nil || errors.Is(err, ErrPoolWrite) || f.inARow >= maxFetchFailures {
		f.stopped = true
	}
	return f.stopped
}

// failure returns what the run returns: nil, the caller's own error when
// it ended the run before any file failed, the one failure, or all of
// them by file name.
func (f *fetcher) failure(caller context.Context) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	switch {
	case len(f.failures) == 0:
		return caller.Err()
	case len(f.failures) == 1 || caller.Err() != nil:
		// Interrupted: the first failure is the interruption or what came
		// before it, as it always was.
		return f.failures[0]
	}
	failures := slices.Clone(f.failures)
	slices.SortStableFunc(failures, func(a, b *FetchError) int { return strings.Compare(a.Entry.FileName, b.Entry.FileName) })
	return &FetchFailuresError{Failures: failures, Stopped: f.stopped}
}

// addProgress accounts for bytes just written and reports the total.
func (f *fetcher) addProgress(bytesWritten int64) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.doneBytes += bytesWritten
	if f.options.OnDownloaded != nil {
		f.options.OnDownloaded(f.doneBytes, f.totalBytes)
	}
}

// fetchOne downloads one entry from the mirror, or from the fallback when
// the mirror has dropped it, and puts it in place.
func (f *fetcher) fetchOne(ctx context.Context, entry Entry) error {
	mirrorURL := entry.DownloadURL()
	if entry.URL == "" && entry.Source == "" && f.options.MirrorURL != "" {
		// Only a file named relative to the archive moves with --mirror; a
		// wheel carries its own whole address.
		mirrorURL = strings.TrimRight(f.options.MirrorURL, "/") + "/" + entry.URLPath
	}
	sourceURL := mirrorURL
	err := f.downloadWithRetry(ctx, entry, mirrorURL)
	if errors.Is(err, ErrNotFound) && f.options.Fallback != nil {
		if fallbackURL := f.options.Fallback(entry); fallbackURL != "" {
			sourceURL = fallbackURL
			err = f.downloadWithRetry(ctx, entry, fallbackURL)
			if errors.Is(err, ErrNotFound) {
				return &FetchError{Entry: entry, URL: mirrorURL + " nor " + fallbackURL, Err: ErrNotFound}
			}
		}
	}
	if err != nil {
		return &FetchError{Entry: entry, URL: sourceURL, Err: err}
	}
	f.mutex.Lock()
	f.fetched++
	f.inARow = 0
	if f.options.OnFileDone != nil {
		f.options.OnFileDone(entry, sourceURL)
	}
	f.mutex.Unlock()
	return nil
}

// downloadWithRetry downloads entry from url, trying once more after a
// failure that may be transient: a network error or a server error. A 404,
// a mismatch and a pool that cannot be written are final.
func (f *fetcher) downloadWithRetry(ctx context.Context, entry Entry, url string) error {
	err := f.download(ctx, entry, url)
	if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrMismatch) || errors.Is(err, ErrPoolWrite) || ctx.Err() != nil {
		return err
	}
	if !f.options.Sleep(ctx, retryDelay) {
		return err
	}
	return f.download(ctx, entry, url)
}

// download fetches url into a temporary file in the pool, checks its size and
// SHA-256 against entry, and renames it to the entry's file name. Any
// failure removes the temporary file.
func (f *fetcher) download(ctx context.Context, entry Entry, url string) (err error) {
	// The request has a context of its own, which a watchdog cancels when
	// the body has sent nothing for the stall timeout: the read that
	// waits for it then fails, and the download with it.
	requestCtx, cancelRequest := context.WithCancelCause(ctx)
	defer cancelRequest(nil)
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", f.options.UserAgent)
	response, err := f.client.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }() // the body has been read or the download failed; nothing is lost
	switch {
	case response.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case response.StatusCode != http.StatusOK:
		return fmt.Errorf("HTTP %s", response.Status)
	case entry.Size > 0 && response.ContentLength >= 0 && response.ContentLength != entry.Size:
		return fmt.Errorf("%w: the server offers %d bytes, the lock says %d", ErrMismatch, response.ContentLength, entry.Size)
	}

	temporary, err := export.CreateTemp(f.options.Dir, "."+entry.FileName+".*.tmp")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPoolWrite, err)
	}
	temporaryPath := temporary.Name()
	defer func() {
		if err != nil {
			// Best effort: the download has already failed, and that error is
			// the one returned.
			_ = temporary.Close()
			_ = os.Remove(temporaryPath)
		}
	}()
	digest := sha256.New()
	// A lock that records no size, as it does for a wheel, still bounds the
	// download: nothing frostroot installs is anywhere near the cap, and an
	// endless body would otherwise fill the disk before the checksum could
	// refuse it.
	readLimit := int64(maxUnknownFileBytes)
	if entry.Size > 0 {
		readLimit = entry.Size + 1
	}
	stallTimeout := f.options.StallTimeout
	watchdog := time.AfterFunc(stallTimeout, func() { cancelRequest(ErrStalled) })
	defer watchdog.Stop()
	body := &stallReader{reader: io.LimitReader(response.Body, readLimit), received: func() { watchdog.Reset(stallTimeout) }}
	written, err := io.CopyBuffer(&progressWriter{writer: io.MultiWriter(poolFileWriter{temporary}, digest), report: f.addProgress}, body, make([]byte, copyBufferBytes))
	if err != nil {
		if errors.Is(context.Cause(requestCtx), ErrStalled) && ctx.Err() == nil {
			return fmt.Errorf("%w: nothing received for %s", ErrStalled, stallTimeout)
		}
		return err
	}
	if entry.Size > 0 && written != entry.Size {
		return fmt.Errorf("%w: received %d bytes, the lock says %d", ErrMismatch, written, entry.Size)
	}
	if entry.Size == 0 && written >= maxUnknownFileBytes {
		return fmt.Errorf("%w: the file is larger than %d bytes, which nothing frostroot installs is", ErrMismatch, maxUnknownFileBytes)
	}
	if got := hex.EncodeToString(digest.Sum(nil)); got != entry.SHA256 {
		return fmt.Errorf("%w: SHA-256 %s, the lock says %s", ErrMismatch, got, entry.SHA256)
	}
	if err = temporary.Sync(); err != nil {
		return fmt.Errorf("%w: %w", ErrPoolWrite, err)
	}
	if err = temporary.Close(); err != nil {
		return fmt.Errorf("%w: %w", ErrPoolWrite, err)
	}
	if err = os.Rename(temporaryPath, filepath.Join(f.options.Dir, entry.FileName)); err != nil {
		return fmt.Errorf("%w: %w", ErrPoolWrite, err)
	}
	return nil
}

// poolFileWriter writes a download into its temporary file, and says that
// a failure is the pool's, not the server's: a full disk is not retried.
type poolFileWriter struct {
	file *os.File
}

func (w poolFileWriter) Write(data []byte) (int, error) {
	count, err := w.file.Write(data)
	if err != nil {
		err = fmt.Errorf("%w: %w", ErrPoolWrite, err)
	}
	return count, err
}

// stallReader tells received about every read that brought bytes, which
// is what keeps a download's watchdog from firing.
type stallReader struct {
	reader   io.Reader
	received func()
}

func (s *stallReader) Read(buffer []byte) (int, error) {
	count, err := s.reader.Read(buffer)
	if count > 0 {
		s.received()
	}
	return count, err
}

// progressWriter reports every write to a function.
type progressWriter struct {
	writer io.Writer
	report func(bytesWritten int64)
}

func (w *progressWriter) Write(data []byte) (int, error) {
	written, err := w.writer.Write(data)
	if written > 0 {
		w.report(int64(written))
	}
	return written, err
}

// sleepUnlessCanceled waits for duration and reports whether it waited the
// whole time rather than being canceled.
func sleepUnlessCanceled(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// LaunchpadURL returns where Launchpad's librarian serves an Ubuntu package
// file. Launchpad keeps every file ever published to the Ubuntu archive, so
// it is the fallback for a package the archive has since dropped.
func LaunchpadURL(entry Entry) string {
	return "https://launchpad.net/ubuntu/+archive/primary/+files/" + entry.FileName
}
