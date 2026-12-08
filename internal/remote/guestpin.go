package remote

// The pin changes in the commit that changes guest/frostroot.lock, and only
// there. scripts/guest-image.sh rebuilds the image from that lock offline,
// prints these values for it, and fails unless they are the ones below; it
// reads them out of this file with sed, so each stays a literal on a line
// of its own.

// guestReleaseTag is the release that publishes the guest image: v0.17.0,
// the tag builder.Version 0.17.0 is released under. When it is the tag
// being released, release.yml rebuilds the image and publishes it. A
// release whose guest has not changed publishes no new image and keeps
// this tag, so that its URL still names the release that does; one that
// changes the guest names its own tag here, in the commit that changes the
// pin.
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
// The sizes and checksums are what scripts/guest-image.sh measured for
// that lock, built by frostroot 0.16.0 and compressed by Ubuntu 24.04's
// gzip 1.12, and got again from a second run.
var Guest = GuestImage{
	URL:              "https://github.com/alone141/frostroot/releases/download/" + guestReleaseTag + "/" + guestImageFileName + ".gz",
	FileName:         guestImageFileName,
	CompressedSize:   1208380709,
	CompressedSHA256: "13f25f8704a80edaa661df76d902d002b0a1be3021152eaeaa0b8e5b28ac23d6",
	Size:             3038773248,
	SHA256:           "ea1e701c7e9f2f15d5c3aa98d12490ec69ae9ec43d126fda8d793a28497d4a2d",
	LockSHA256:       "c5cf66e45bac6b0cd7490d4bdb74b0ea4bb4912f196c1654c1c645bfcfc7209f",
}
