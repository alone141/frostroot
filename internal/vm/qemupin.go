package vm

// The pin of the QEMU that the Windows release zip carries in its qemu
// folder. frostroot builds that QEMU itself, by the owner's decision of
// 2026-12-09: scripts/qemu-build.sh builds it from QEMU's own release
// tarball, named here, for the release and for the E2E workflow. The
// script and scripts/e2e/ci-windows.sh read these values out of this file
// with sed, and so does release.yml, so each stays a literal on a line of
// its own; nothing else writes them down.

// qemuVersion is the version the zip's programs say they are, and the one
// measuredQEMU accepts: frostroot runs the QEMU it ships.
const qemuVersion = "11.1.0"

// qemuReleaseSourceURL is QEMU's own 11.1.0 release tarball, which the
// zip's QEMU is built from, unchanged. It holds the sources of the
// firmware too, under roms/ (edk2, SeaBIOS, iPXE); the firmware files the
// zip carries are the prebuilt pc-bios blobs of the same tarball.
const qemuReleaseSourceURL = "https://download.qemu.org/qemu-11.1.0.tar.xz"

// qemuReleaseSourceSHA256 is the release tarball's SHA-256, measured on
// 2026-12-08. scripts/qemu-build.sh refuses a download that has another.
const qemuReleaseSourceSHA256 = "6ee1d1a61f68212476b27108c26da5f449dc09b626d42f8279ba0dc2e08fa858"

// qemuInstallerURL is only a hint for a person who does not use the zip:
// Find's error names it as a place to get QEMU 11.1.0 for Windows by hand.
// It is Stefan Weil's build for qemu.weilnetz.de, the one frostroot's
// first builds on Windows were measured with. Nothing downloads it, and
// the zip's QEMU is not made from it.
const qemuInstallerURL = "https://qemu.weilnetz.de/w64/2026/qemu-w64-setup-20260811.exe"
