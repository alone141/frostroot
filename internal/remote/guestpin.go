package remote

// The pin changes in the commit that changes guest/frostroot.lock, and only
// there. scripts/guest-image.sh rebuilds the image from that lock offline,
// prints these values for it, and fails unless they are the ones below; it
// reads them out of this file with sed, so each stays a literal on a line
// of its own.

// guestReleaseTag is the release that publishes the guest image: v0.17.1,
// the tag builder.Version 0.17.1 is released under; the tag v0.17.0 was
// pushed and published nothing, its release having failed. When it is the tag
// being released, release.yml rebuilds the image and publishes it. A
// release whose guest has not changed publishes no new image and keeps
// this tag, so that its URL still names the release that does; one that
// changes the guest names its own tag here, in the commit that changes the
// pin.
const guestReleaseTag = "v0.17.1"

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
// that lock, built by frostroot 0.17.0 and compressed by Ubuntu 24.04's
// gzip 1.12. They were measured again on 2026-12-08, once and on one host,
// after the build stopped leaving the build host's resolv.conf in the
// image (/etc/.resolv.conf.systemd-resolved.bak): the earlier values were
// of an image only the machine that measured them could build. The image
// differs from that one in the one file. A second host has not yet built
// it; until one has, "any host builds these bytes" is expected, not seen.
var Guest = GuestImage{
	URL:              "https://github.com/alone141/frostroot/releases/download/" + guestReleaseTag + "/" + guestImageFileName + ".gz",
	FileName:         guestImageFileName,
	CompressedSize:   1208387158,
	CompressedSHA256: "e2af2b5cfca155125a312c41f31881f9283229a15c53ff14c473634dcc2a6a4a",
	Size:             3038773248,
	SHA256:           "4628f69ddd991159f7499bdc07cfea4a93c1261fd87525c7de3d6b02e9794e34",
	LockSHA256:       "c5cf66e45bac6b0cd7490d4bdb74b0ea4bb4912f196c1654c1c645bfcfc7209f",
}
