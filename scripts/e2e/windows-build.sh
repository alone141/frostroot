#!/usr/bin/env bash
# proves: frostroot.exe builds in its Linux guest on Windows: an online build, vendor, two offline builds of one SHA-256 that leave the lock as it was, a build of a package that does not exist that writes nothing and brings its log back, and a build interrupted by a real console Ctrl-C that exits 130, says so once and writes nothing; no guest, overlay or temporary file outlives a build, and the online build's overlay and output fit the free-disk floor; for Ubuntu, Fedora with E2E_DISTRO=fedora, or a disk image with E2E_TARGET=disk
# needs: Windows: Git Bash, E2E_FROSTROOT naming frostroot.exe with frostroot-linux-amd64 beside it, FROSTROOT_QEMU or QEMU 11.1.0 where frostroot.exe looks, the guest image frostroot guest fetch installs, FROSTROOT_E2E_ROOT, the network
# takes: about 40 minutes without the Windows Hypervisor Platform, 80 for Fedora, 120 for a disk: an online build, vendor, two offline builds, a failed build and an interrupted one, each in a fresh guest
#
# Run it in Git Bash on the Windows machine, as AGENTS.md says when:
#
#   FROSTROOT_E2E_ROOT=/tmp/frostroot-e2e E2E_FROSTROOT=/c/path/to/frostroot.exe scripts/e2e/run.sh windows-build
#
# Everything frostroot.exe does in between is the guest's: the launcher
# never reads inside an image, so neither does this, beyond listing a
# tarball's entries with Git Bash's tar. What it checks is the launcher's
# side: the exit codes passed through, the files that come back and those
# that must not, and that each build's guest is gone when it returns, its
# QEMU ended and its overlay under %LOCALAPPDATA%\frostroot\vm removed.
#
# The free-disk floor. While the online build runs, the size of its guest's
# work directory, the qcow2 overlay over the guest image and what lies
# beside it, is sampled every five seconds. Its largest size plus the
# output must stay under the floor frostroot.exe asks for before QEMU
# starts, internal/remote's minFreeBytesTarball or minFreeBytesDisk, which
# are repeated below; the overlay grows on NTFS as the guest writes and
# never shrinks, so the floor is what a build can take.
#
# The interrupted build is sent a real console Ctrl-C, by
# e2e_run_interrupted in lib.sh: frostroot.exe runs in a hidden console of
# its own, and GenerateConsoleCtrlEvent sends that console the event a
# keyboard's Ctrl-C does, once the guest's build says it downloads
# packages, so that its log has something to bring back (at the line that
# says where the log goes, it held nothing yet). It interrupts an online build in the
# directory the offline builds left their lock and output in, which must
# come out as they went in.
# shellcheck source=scripts/e2e/lib.sh
source "$(dirname "$0")/lib.sh"

# The floors internal/remote holds, in bytes: keep them equal.
floorTarball=$((4 << 30))
floorDisk=$((16 << 30))

e2e_begin windows-build
e2e_require_windows_build
e2e_windows_frostroot
e2e_windows_trust_flags
lab=$LAB/lab
lock=$lab/frostroot.lock
output=$lab/$(e2e_output e2e-windows)
e2e_recipe "$lab" e2e-windows "$E2E_RELEASE" "git"
log=mmdebstrap.log
explanation="Unable to locate package ninja-buld"
if [ "$E2E_DISTRO" = fedora ]; then
	log=mkosi.log
	explanation="No match for argument: ninja-buld"
fi
floor=$floorTarball
if [ "$E2E_TARGET" = disk ]; then
	floor=$floorDisk
fi
guestsBefore=$(e2e_qemu_processes)
overlaysBefore=$(e2e_overlays)

# Predicates for e2e_check, which calls them by name: shellcheck sees no
# call and takes them for unreachable.
# shellcheck disable=SC2317
nothing_left() { # DIR: no file the launcher stages is left in DIR or DIR/dist
	[ -d "$1" ] && [ -z "$(find "$1" -maxdepth 2 \( -name '.frostroot-*' -o -name '*.tmp' \))" ]
}
# shellcheck disable=SC2317
no_guest_left() { # no QEMU and no overlay a build in this scenario left
	[ "$(e2e_qemu_processes)" = "$guestsBefore" ] && [ "$(e2e_overlays)" = "$overlaysBefore" ]
}
# shellcheck disable=SC2317
logs_came_back() { # LABEL: the directory its stderr names holds the build's log and the console
	local dir
	dir=$(sed -n "s/^frostroot: the build's logs and the guest's console are in //p" "$LAB/$1.err" | tr -d '\r' | tail -n 1)
	[ -n "$dir" ] || return 1
	dir=$(cygpath -u "$dir")
	[ -s "$dir/serial.log" ] && [ -s "$dir/$log" ]
}
# shellcheck disable=SC2317
said_once() { # FILE TEXT: TEXT is in FILE exactly once
	[ "$(grep -cF -- "$2" "$1")" -eq 1 ]
}
# shellcheck disable=SC2317
logged_explanation() { # LABEL
	local dir
	dir=$(sed -n "s/^frostroot: the build's logs and the guest's console are in //p" "$LAB/$1.err" | tr -d '\r' | tail -n 1)
	[ -n "$dir" ] && grep -qF -- "$explanation" "$(cygpath -u "$dir")/$log"
}

# watch_overlays FILE writes into FILE the largest size, in bytes, that a
# guest's work directory reached, until it is killed.
watch_overlays() {
	local peak=0 size dir
	while :; do
		for dir in "$e2eWindowsData"/vm/frostroot-vm-*; do
			[ -d "$dir" ] || continue
			size=$(du -sb "$dir" 2> /dev/null | cut -f1)
			if [ -n "$size" ] && [ "$size" -gt "$peak" ]; then
				peak=$size
				echo "$peak" > "$1"
			fi
		done
		sleep 5
	done
}

# The online build.
watch_overlays "$LAB/overlay-peak" &
watcher=$!
e2e_run build "$lab" "$FROSTROOT" build "${e2eTrustFlags[@]}"
kill "$watcher" 2> /dev/null
wait "$watcher" 2> /dev/null
e2e_expect_status 0 build
e2e_check "it built in the guest" e2e_contains "$LAB/build.err" "frostroot: building in the guest"
e2e_check "the lock records the instant the image is frozen at" e2e_matches "$lock" '^source_date_epoch = [1-9]'
e2e_check "the output is in dist/" test -s "$output"
if [ "$E2E_TARGET" = wsl ]; then
	e2e_check "the image has git" e2e_has_line "$(e2e_entries "$output")" "./usr/bin/git"
else
	e2e_check "the lock records the disk's seed" e2e_matches "$lock" "^seed = '[0-9a-f-]{36}'"
fi
e2e_check "nothing staged is left in the recipe directory" nothing_left "$lab"
e2e_check "no guest and no overlay outlived the build" no_guest_left
peak=$(cat "$LAB/overlay-peak" 2> /dev/null || echo 0)
outputBytes=$(stat -c %s "$output" 2> /dev/null || echo 0)
echo "  overlay at its largest: $peak bytes ($((peak >> 20)) MiB); output: $outputBytes bytes ($((outputBytes >> 20)) MiB); floor: $((floor >> 30)) GiB"
e2e_check "the overlay was seen as the guest wrote it" test "$peak" -gt 0
e2e_check "the overlay at its largest and the output fit the floor" test $((peak + outputBytes)) -le "$floor"
lockBefore=$(e2e_sha "$lock")

e2e_run vendor "$lab" "$FROSTROOT" vendor --plain "${e2eTrustFlags[@]}"
e2e_expect_status 0 vendor

e2e_run offline1 "$lab" "$FROSTROOT" build --offline
e2e_expect_status 0 offline1
e2e_check "the pool was checked before the guest started" e2e_contains "$LAB/offline1.err" "frostroot: checking the vendored files against frostroot.lock"
e2e_check "the rebuild says it is reproducible" e2e_contains "$LAB/offline1.out" "byte for byte"
first=$(e2e_sha "$output")
mv "$output" "$LAB/offline1.output"

e2e_run offline2 "$lab" "$FROSTROOT" build --offline
e2e_expect_status 0 offline2
second=$(e2e_sha "$output")
echo "  offline 1: $first"
echo "  offline 2: $second"
e2e_check "two offline builds in the guest are byte-identical" test "$first" = "$second"
e2e_check "the offline builds left the lock as it was" test "$lockBefore" = "$(e2e_sha "$lock")"
e2e_check "nothing staged is left in the recipe directory" nothing_left "$lab"
e2e_check "no guest and no overlay outlived the offline builds" no_guest_left

# A build that fails in the guest.
broken=$LAB/broken
e2e_recipe "$broken" e2e-broken "$E2E_RELEASE" "ninja-buld"
e2e_run failed "$broken" "$FROSTROOT" build "${e2eTrustFlags[@]}"
e2e_check "a package that does not exist fails the build (exit $e2eStatus, as the guest's)" test "$e2eStatus" -eq 1 -o "$e2eStatus" -eq 2
e2e_check "the guest's explanation is relayed" e2e_contains "$LAB/failed.err" "ninja-buld"
e2e_check "the build's log and the guest's console came back" logs_came_back failed
e2e_check "and the log holds the package manager's explanation" logged_explanation failed
e2e_check "no lock was written" test ! -e "$broken/frostroot.lock"
e2e_check "and no file of any kind in dist/" test ! -e "$broken/dist"
e2e_check "nothing staged is left in the recipe directory" nothing_left "$broken"
e2e_check "no guest and no overlay outlived the failed build" no_guest_left

# A build interrupted by a console Ctrl-C, over the lock and the output
# of the offline builds.
outputBefore=$(e2e_sha "$output")
e2e_run_interrupted interrupted "$lab" '^frostroot: Download packages' "$FROSTROOT" build "${e2eTrustFlags[@]}"
e2e_check "a console Ctrl-C was sent once the guest's build had started" e2e_contains "$LAB/interrupted.ctrlc" "sent the console Ctrl-C"
e2e_check "frostroot.exe exited 130 of its own (exit $e2eStatus)" e2e_contains "$LAB/interrupted.ctrlc" "process exited 130"
e2e_check "it waited for the guest's build to clean up" e2e_contains "$LAB/interrupted.err" "frostroot: interrupted; waiting for the build in the guest to clean up"
e2e_check "it says the build was interrupted, once" said_once "$LAB/interrupted.err" "build interrupted"
e2e_check "the build's log and the guest's console came back" logs_came_back interrupted
e2e_check "the lock is as it was" test "$lockBefore" = "$(e2e_sha "$lock")"
e2e_check "the output is as it was" test "$outputBefore" = "$(e2e_sha "$output")"
e2e_check "nothing staged is left in the recipe directory" nothing_left "$lab"
e2e_check "no guest and no overlay outlived the interrupted build" no_guest_left
e2e_end
