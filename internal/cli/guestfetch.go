package cli

import (
	"context"
	"errors"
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
	guestImage := remote.Guest
	if a.guestImage != nil {
		guestImage = *a.guestImage
	}
	if guestImage == (remote.GuestImage{}) {
		a.stderrf("frostroot guest fetch: %v, so there is nothing to fetch or check; a release's binary pins one\n", remote.ErrGuestUnpinned)
		return exitUserError
	}
	if *fromPath != "" && (*caBundlePath != "" || *insecure) {
		a.stderrf("frostroot guest fetch: --from reads a file and fetches nothing; --ca-bundle and --insecure are for a download\n")
		return exitUserError
	}
	dir := remote.GuestImageDir(a.Getenv, a.GOOS)
	if dir == "" {
		variables := "XDG_CACHE_HOME nor HOME"
		if a.GOOS == "windows" {
			variables = "XDG_CACHE_HOME nor LOCALAPPDATA"
		}
		a.stderrf("frostroot guest fetch: neither %s is an absolute path, and the guest image goes under one of them\n", variables)
		return exitUserError
	}
	options := remote.GuestFetchOptions{
		Dir:          dir,
		UserAgent:    "frostroot/" + builder.Version,
		StallTimeout: a.guestStallTimeout,
		OnProgress:   a.guestProgress(),
	}
	ctx, stopSignalHandling := a.notifyInterrupt()
	defer stopSignalHandling()
	var result remote.GuestResult
	var err error
	if *fromPath != "" {
		a.stderrf("frostroot: checking %s and writing the guest image into %s\n", *fromPath, dir)
		result, err = remote.InstallGuest(ctx, guestImage, *fromPath, options)
	} else {
		client, ok := a.guestFetchClient(*caBundlePath, *insecure)
		if !ok {
			return exitUserError
		}
		options.Client = client
		a.stderrf("frostroot: fetching the guest image, %s, from %s into %s\n", builder.FormatBytes(guestImage.CompressedSize), guestImage.URL, dir)
		result, err = remote.FetchGuest(ctx, guestImage, options)
	}
	if err != nil {
		return a.reportGuestFetchFailure(ctx, err, *fromPath != "")
	}
	if result.AlreadyThere {
		a.stdoutf("The guest image is already in place, with the pinned checksum: %s\n", result.Path)
		return exitSuccess
	}
	a.stdoutf("Fetched the guest image, %s, checked against its pinned checksum: %s\n", builder.FormatBytes(guestImage.Size), result.Path)
	if result.Replaced {
		a.stdoutf("It replaced a file there that was not the pinned image.\n")
	}
	return exitSuccess
}

// guestFetchClient returns the client the guest image is downloaded with:
// the host's roots and --ca-bundle's, or no verification for --insecure,
// through pki.Transport, as vendor downloads. A test's client stands in for
// it, but --ca-bundle is read all the same, so that a bad bundle is refused
// whichever client fetches. ok is false, said already, when the bundle is
// not one.
func (a *App) guestFetchClient(caBundlePath string, insecure bool) (client *http.Client, ok bool) {
	rootCAs, ok := a.printedTrustPool(nil, caBundlePath)
	if !ok {
		return nil, false
	}
	if insecure {
		warnInsecure(a.lines(), insecureGuestDetail)
	}
	if a.guestClient != nil {
		return a.guestClient, true
	}
	return &http.Client{Transport: pki.Transport(rootCAs, insecure)}, true
}

// guestProgress returns the function a fetch tells how far it has read,
// which prints a line on standard error at each step.
func (a *App) guestProgress() func(readBytes, totalBytes int64) {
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
		a.stderrf("frostroot: %d%% of %s\n", step*100/guestProgressSteps, builder.FormatBytes(totalBytes))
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
