package remote

// The pin changes in the commit that changes guest/frostroot.lock, and only
// there. scripts/guest-image.sh rebuilds the image from that lock offline,
// prints these values for it, and fails unless they are the ones below; it
// reads them out of this file with sed, so each stays a literal on a line
// of its own.

// guestReleaseTag is the release that publishes the guest image. The
// version is chosen at release: until the owner names it, this is the
// minor version after builder.Version. A release whose guest has not
// changed publishes no new image and keeps this tag, so that its URL still
// names the release that does.
const guestReleaseTag = "v0.17.0"

// guestImageFileName is the raw guest image's file name, the one
// export.ImageRelPath gives the image of guest/frostroot.toml. The release
// asset is the same name with .gz.
const guestImageFileName = "frostroot-guest-ubuntu-24.04-amd64.img"

// GuestImage pins one guest image: where the release publishes it and what
// its bytes are, compressed and raw, and the lock it was built from.
type GuestImage struct {
	URL              string // the gzip-compressed image, a release asset
	FileName         string // the raw image's file name once fetched
	CompressedSize   int64
	CompressedSHA256 string // lower-case hex
	Size             int64
	SHA256           string // lower-case hex
	LockSHA256       string // of guest/frostroot.lock, lower-case hex
}

// Guest is the guest image this frostroot runs its Windows builds in: the
// offline build of guest/frostroot.lock, compressed with gzip -n -9.
//
// The image's sizes and checksums are not measured yet: they are empty
// until scripts/guest-image.sh has run, and until then guest fetch refuses
// with ErrGuestUnpinned rather than fetch anything.
var Guest = GuestImage{
	URL:              "https://github.com/alone141/frostroot/releases/download/" + guestReleaseTag + "/" + guestImageFileName + ".gz",
	FileName:         guestImageFileName,
	CompressedSize:   0,
	CompressedSHA256: "",
	Size:             0,
	SHA256:           "",
	LockSHA256:       "c5cf66e45bac6b0cd7490d4bdb74b0ea4bb4912f196c1654c1c645bfcfc7209f",
}
