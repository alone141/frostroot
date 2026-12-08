package vm

// The pin of the QEMU for Windows that frostroot is measured with and that
// the Windows release zip carries in its qemu folder. scripts/qemu-bundle.sh
// reads these values out of this file with sed, for the release, for the
// E2E workflow and for scripts/e2e/ci-windows.sh, so each stays a literal
// on a line of its own; nothing else writes them down.

// qemuVersion is the version the pinned installer's programs say they are,
// and the one measuredQEMU accepts: frostroot runs the QEMU it ships.
const qemuVersion = "11.1.0"

// qemuInstallerURL is QEMU 11.1.0 for 64-bit Windows, built by Stefan Weil:
// the build qemu.weilnetz.de's history calls "2026-08-11: New QEMU
// installer (11.1.0)", in its 2026/ folder. It is the one the windows-build
// scenario and the spikes ran.
const qemuInstallerURL = "https://qemu.weilnetz.de/w64/2026/qemu-w64-setup-20260811.exe"

// qemuInstallerSHA512 is the installer's SHA-512, as the site publishes it
// beside the installer (the same URL with .sha512) and as read on
// 2026-12-08. The installer is checked against it, and the site's file too,
// so that a file replaced there is noticed rather than trusted.
const qemuInstallerSHA512 = "5bcf9eed634e8575a37b74f445af41a2fe4106da512d0c30c368301d4c105037fdfab40a5287367a28a957624cddebbc8c07e16c88ab6634f554cdf3d16bf543"

// qemuSourceRepository is Stefan Weil's QEMU tree, which qemu.weilnetz.de
// builds from, not from QEMU's release tarball; the two differ.
const qemuSourceRepository = "https://repo.or.cz/qemu/ar7.git"

// qemuSourceCommit is the commit the installer's programs name in their
// --version, e470268ff4, "Merge tag 'v11.1.0'" in that tree.
const qemuSourceCommit = "e470268ff446ec56728215a987ed166d5ed8fb64"

// qemuSourceSHA256 is the SHA-256 of that commit as a tarball: `git
// archive --format=tar --prefix=ar7-e470268/` through `gzip -n`, git 2.43
// and gzip 1.12, the bytes repo.or.cz's snapshot link served on
// 2026-12-08. The link itself is not pinned: the site now answers
// programs with a bot check, while git fetches pass. The tarball holds no
// submodule, so not the firmware's sources.
const qemuSourceSHA256 = "3b340d5e9b540927b00bd7422fa8bda3ad513b0304d234bd76a9d4ba6f85173f"

// qemuReleaseSourceURL is QEMU's own 11.1.0 release tarball, which holds
// what the snapshot lacks: the sources of the firmware under roms/ (edk2,
// SeaBIOS, iPXE) and of the subprojects, at the commits 11.1.0 names. The
// firmware files the zip carries are byte for byte the pc-bios blobs of
// both trees.
const qemuReleaseSourceURL = "https://download.qemu.org/qemu-11.1.0.tar.xz"

// qemuReleaseSourceSHA256 is the release tarball's SHA-256, measured on
// 2026-12-08.
const qemuReleaseSourceSHA256 = "6ee1d1a61f68212476b27108c26da5f449dc09b626d42f8279ba0dc2e08fa858"
