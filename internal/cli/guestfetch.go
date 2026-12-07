package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"frostroot/internal/builder"
	"frostroot/internal/pki"
	"frostroot/internal/remote"
)

const guestFetchUsageText = `usage: frostroot guest fetch [--from FILE] [--ca-bundle FILE] [--insecure]

Download the Linux guest image this frostroot pins, which build on Windows
runs in, into %LOCALAPPDATA%\frostroot\guest\ on Windows and
~/.cache/frostroot/guest/ elsewhere, or $XDG_CACHE_HOME/frostroot/guest/ where
XDG_CACHE_HOME is set, as for the package index's cache. It is about 1.2 GB
to download and 3 GB on disk. The download is checked against
the size and SHA-256 this frostroot pins for it, and the decompressed image
against its own, before the image takes its name, so a download that fails or
is interrupted leaves nothing behind, and an image there before stays until a
checked one replaces it. An image already there with the pinned checksum is
kept, and nothing is downloaded. build never downloads the image itself.

--from takes the compressed image from FILE instead, the .img.gz the release
publishes, for a machine without the network: the same checks, no download. On
a network that inspects TLS, --ca-bundle names a PEM file of certificate
authorities to trust while fetching, beside the system's, and --insecure
skips certificate verification instead. The image is checked against its
pinned checksums either way.

`

// guestProgressSteps is how many progress lines a fetch prints: one at each
// tenth of the compressed image, which on a slow link is a line every few
// minutes, and in a log is ten lines.
const guestProgressSteps = 10

func (a *App) runGuestFetch(args []string) int {
	flags := a.newFlagSet("guest fetch", guestFetchUsageText)
	fromPath := flags.String("from", "", "take the compressed image from `FILE` instead of downloading it")
	caBundlePath := flags.String("ca-bundle", "", "PEM `FILE` of certificate authorities to trust while fetching, for a network that inspects TLS")
	insecure := flags.Bool("insecure", false, insecureFlagUsage)
	if exitCode, stop := a.parseFlags(flags, args); stop {
		return exitCode
	}
	ctx, stopSignalHandling := a.notifyInterrupt()
	defer stopSignalHandling()
	options := guestFetchOptions{fromPath: *fromPath, caBundlePath: *caBundlePath, insecure: *insecure}
	outcome, err := a.guestFetch(ctx, options, a.lines())
	var fixableErr *fixableError
	switch {
	case err != nil && !outcome.fetching && (errors.Is(err, errCABundle) || errors.As(err, &fixableErr)):
		a.stderrf("frostroot: %v\n", err)
		return exitUserError
	case err != nil && !outcome.fetching:
		a.stderrf("frostroot guest fetch: %v\n", err)
		return exitUserError
	case err != nil:
		return a.reportGuestFetchFailure(ctx, err, *fromPath != "")
	}
	if outcome.result.AlreadyThere {
		a.stdoutf("The guest image is already in place, with the pinned checksum: %s\n", outcome.result.Path)
		return exitSuccess
	}
	a.stdoutf("Fetched the guest image, %s, checked against its pinned checksum: %s\n", builder.FormatBytes(outcome.image.Size), outcome.result.Path)
	if outcome.result.Replaced {
		a.stdoutf("It replaced a file there that was not the pinned image.\n")
	}
	return exitSuccess
}

// guestFetchOptions are guest fetch's flags, parsed.
type guestFetchOptions struct {
	fromPath, caBundlePath string
	insecure               bool
}

// guestFetchOutcome is what a guest fetch did, finished or not.
type guestFetchOutcome struct {
	image  remote.GuestImage // the image this frostroot pins
	result remote.GuestResult
	// fetching is true once the download, or the read of --from's file,
	// began: a failure before it is a refusal, the person's to fix.
	fetching bool
}

// guestFetch puts the guest image this frostroot pins in place, from the
// network or from options.fromPath, unless it is there already. It tells
// out what it is doing, and prints nothing. A done ctx interrupts it.
func (a *App) guestFetch(ctx context.Context, options guestFetchOptions, out sink) (guestFetchOutcome, error) {
	guestImage := remote.Guest
	if a.guestImage != nil {
		guestImage = *a.guestImage
	}
	outcome := guestFetchOutcome{image: guestImage}
	if guestImage == (remote.GuestImage{}) {
		return outcome, fmt.Errorf("%w, so there is nothing to fetch or check; a release's binary pins one", remote.ErrGuestUnpinned)
	}
	if options.fromPath != "" && (options.caBundlePath != "" || options.insecure) {
		return outcome, errors.New("--from reads a file and fetches nothing; --ca-bundle and --insecure are for a download")
	}
	dir := remote.GuestImageDir(a.Getenv, a.GOOS)
	if dir == "" {
		variables := "XDG_CACHE_HOME nor HOME"
		if a.GOOS == "windows" {
			variables = "XDG_CACHE_HOME nor LOCALAPPDATA"
		}
		return outcome, fmt.Errorf("neither %s is an absolute path, and the guest image goes under one of them", variables)
	}
	fetchOptions := remote.GuestFetchOptions{
		Dir:          dir,
		UserAgent:    "frostroot/" + builder.Version,
		StallTimeout: a.guestStallTimeout,
		OnProgress:   guestProgress(out),
	}
	var err error
	if options.fromPath != "" {
		out.Note(fmt.Sprintf("frostroot: checking %s and writing the guest image into %s\n", options.fromPath, dir))
		outcome.fetching = true
		outcome.result, err = remote.InstallGuest(ctx, guestImage, options.fromPath, fetchOptions)
		return outcome, err
	}
	fetchOptions.Client, err = a.guestFetchClient(out, options.caBundlePath, options.insecure)
	if err != nil {
		return outcome, err
	}
	out.Note(fmt.Sprintf("frostroot: fetching the guest image, %s, from %s into %s\n", builder.FormatBytes(guestImage.CompressedSize), guestImage.URL, dir))
	outcome.fetching = true
	outcome.result, err = remote.FetchGuest(ctx, guestImage, fetchOptions)
	return outcome, err
}

// guestFetchClient returns the client the guest image is downloaded with:
// the host's roots and --ca-bundle's, or no verification for --insecure,
// through pki.Transport, as vendor downloads. A test's client stands in for
// it, but --ca-bundle is read all the same, so that a bad bundle is refused
// whichever client fetches.
func (a *App) guestFetchClient(out sink, caBundlePath string, insecure bool) (*http.Client, error) {
	rootCAs, err := trustPool(nil, caBundlePath)
	if err != nil {
		return nil, err
	}
	if insecure {
		warnInsecure(out, insecureGuestDetail)
	}
	if a.guestClient != nil {
		return a.guestClient, nil
	}
	return &http.Client{Transport: pki.Transport(rootCAs, insecure)}, nil
}

// guestProgress returns the function a fetch tells how far it has read,
// which tells out a line at each step.
func guestProgress(out sink) func(readBytes, totalBytes int64) {
	printedSteps := int64(0)
	return func(readBytes, totalBytes int64) {
		if totalBytes <= 0 {
			return
		}
		step := readBytes * guestProgressSteps / totalBytes
		if step <= printedSteps {
			return
		}
		printedSteps = step
		out.Note(fmt.Sprintf("frostroot: %d%% of %s\n", step*100/guestProgressSteps, builder.FormatBytes(totalBytes)))
	}
}

// reportGuestFetchFailure explains a fetch that failed and returns its exit
// code. What the person can change is exit 1: a binary without a pin, a
// directory or a disk the image cannot be written to, a disk without room,
// and a --from file that is not the image. A download that failed or was
// not the pinned image is exit 2, as vendor's are: the server or the
// network sent it.
func (a *App) reportGuestFetchFailure(ctx context.Context, err error, fromFile bool) int {
	if errors.Is(err, context.Canceled) || ctx.Err() != nil {
		a.stderrf("frostroot guest fetch: interrupted; nothing was written\n")
		return exitInterrupted
	}
	a.stderrf("frostroot guest fetch: %v\n", err)
	switch {
	case errors.Is(err, remote.ErrGuestUnpinned), errors.Is(err, remote.ErrGuestWrite), errors.Is(err, remote.ErrGuestNoSpace):
		return exitUserError
	case fromFile:
		a.stderrf("frostroot guest fetch: --from takes the .img.gz the release publishes for this version of frostroot\n")
		return exitUserError
	default:
		return exitBuildFailed
	}
}
