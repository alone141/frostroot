#!/usr/bin/env bash
# proves: one lock and its pool, rebuilt offline in the Windows guest through frostroot.exe, give the very bytes an offline build of them on a Linux host gives, and the lock stays as it was; in two halves, Linux then Windows, that meet in a directory; for Ubuntu, or a disk image with E2E_TARGET=disk; for Fedora, with E2E_DISTRO=fedora, the same entries with the same modes, owners and times, not the same bytes, which Fedora is not promised
# needs: the Linux half: the network, user namespaces, and mmdebstrap and ubuntu-keyring, or for Fedora mkosi with dnf, rpm, createrepo_c and bubblewrap; the Windows half: Git Bash, E2E_FROSTROOT naming frostroot.exe, E2E_CROSS_HOST_FROM naming the Linux half's directory, QEMU and the guest image, FROSTROOT_E2E_ROOT
# takes: the Linux half about 25 minutes, 10 for Fedora, 50 for a disk: an online build, vendor, an offline build; the Windows half about 10 minutes, 25 for a disk: one offline build in the guest
#
# The promise of the Windows builder's decision 5: an offline build is the
# same bytes whether it ran in the Windows guest or on a Linux host. One
# machine cannot be both, so the scenario runs twice.
#
# The Linux half, scripts/e2e/run.sh cross-host-identical on Linux, builds
# a recipe online, vendors it and rebuilds it offline, and leaves in
# $LAB/carry what the other half needs: recipe/, holding frostroot.toml,
# frostroot.lock and the pool under vendor/, and about.txt, which says the
# family, the release, the target, where the output goes, the SHA-256 of
# the Linux offline build's output, and which frostroot made it.
#
# The Windows half runs in Git Bash, with that directory carried over:
#
#   FROSTROOT_E2E_ROOT=/tmp/frostroot-e2e E2E_FROSTROOT=/c/path/to/frostroot.exe \
#     E2E_CROSS_HOST_FROM=/c/path/to/carry scripts/e2e/run.sh cross-host-identical
#
# It rebuilds the recipe offline in the guest and passes only if its output
# has the SHA-256 the Linux half wrote, printing both. The two halves must
# run one release of frostroot: the Windows half checks that frostroot.exe
# says the version the Linux half's binary said, and says whether the
# Linux frostroot beside frostroot.exe, which the guest runs, is the very
# binary the Linux half ran. The family and the target are the Linux
# half's, whatever E2E_DISTRO and E2E_TARGET say on Windows.
#
# Fedora is the exception the owner allowed on 2026-12-05: its offline
# build in the guest holds the same files with the same contents, owners
# and times as on Linux, but is not promised the same bytes, since the
# order of the tarball's members and which name of a hardlink group is
# stored as the file follow the directory order of the file system mkosi
# assembled the image on. For Fedora the Linux half also carries
# entries.txt, the tarball's listing, and the Windows half requires its
# own listing to be that one and prints whether the bytes matched too.
# shellcheck source=scripts/e2e/lib.sh
source "$(dirname "$0")/lib.sh"

# listing TARBALL prints the tarball's entries as tar lists them, sorted:
# mode, owner, time to the second and name, without what follows from
# which name of a hardlink group was stored as the file, the type letter,
# the size and the link's target. In UTC and with numeric owners, so that
# the two hosts print one listing.
listing() {
	LC_ALL=C TZ=UTC tar --numeric-owner --full-time -tvzf "$1" |
		sed -E 's/^.([^[:space:]]+)[[:space:]]+([^[:space:]]+)[[:space:]]+[^[:space:]]+[[:space:]]+/\1 \2 /; s/ link to .*$//' |
		LC_ALL=C sort
}

e2e_begin cross-host-identical

if [ -z "${E2E_CROSS_HOST_FROM:-}" ]; then
	# The Linux half.
	e2e_require_bootstrap
	e2e_build_frostroot
	carry=$LAB/carry
	recipeDir=$carry/recipe
	outputName=$(e2e_output e2e-cross)
	output=$recipeDir/$outputName
	e2e_recipe "$recipeDir" e2e-cross "$E2E_RELEASE" "git"

	e2e_run build "$recipeDir" "$FROSTROOT" build --plain "${e2eTrustFlags[@]}"
	e2e_expect_status 0 build
	e2e_run vendor "$recipeDir" "$FROSTROOT" vendor --plain "${e2eTrustFlags[@]}"
	e2e_expect_status 0 vendor
	lockBefore=$(e2e_sha "$recipeDir/frostroot.lock")
	rm -f "$output"
	e2e_run offline "$recipeDir" "$FROSTROOT" build --offline --plain
	e2e_expect_status 0 offline
	e2e_check "the rebuild says it is reproducible" e2e_contains "$LAB/offline.out" "byte for byte"
	e2e_check "the rebuild left the lock as it was" test "$lockBefore" = "$(e2e_sha "$recipeDir/frostroot.lock")"
	linuxSHA=$(e2e_sha "$output")
	e2e_check "the offline build wrote its output" test -n "$linuxSHA"
	if [ "$E2E_DISTRO" = fedora ]; then
		listing "$output" > "$carry/entries.txt"
		e2e_check "the tarball's listing is carried" test -s "$carry/entries.txt"
	fi
	# The output stays here; the other half needs only its checksum, and
	# for Fedora its listing.
	mv "$output" "$LAB/linux-offline.output"
	rm -rf "$recipeDir/dist"
	{
		echo "distro=$E2E_DISTRO"
		echo "release=$E2E_RELEASE"
		echo "target=$E2E_TARGET"
		echo "output=$outputName"
		echo "sha256=$linuxSHA"
		echo "frostroot=$("$FROSTROOT" version | head -n 1)"
		echo "frostroot_sha256=$(e2e_sha "$FROSTROOT")"
	} > "$carry/about.txt"
	echo "  Linux offline build: $linuxSHA"
	echo "  carry $carry to the Windows machine, and run the Windows half there with E2E_CROSS_HOST_FROM naming it"
	e2e_end
fi

# The Windows half.
e2e_require_windows_build
from=$(cygpath -u "$E2E_CROSS_HOST_FROM")
about=$from/about.txt
if ! { [ -f "$about" ] && [ -f "$from/recipe/frostroot.toml" ] && [ -f "$from/recipe/frostroot.lock" ]; }; then
	e2e_abort "E2E_CROSS_HOST_FROM=$E2E_CROSS_HOST_FROM holds no about.txt and recipe/ of the Linux half"
fi
[ -d "$from/recipe/vendor" ] || e2e_abort "$from/recipe holds no vendor/, the pool the Linux half vendored"
# about VALUE prints the line about.txt has for VALUE.
about() { sed -n "s/^$1=//p" "$about" | tr -d '\r' | head -n 1; }
linuxSHA=$(about sha256)
outputName=$(about output)
if [ "$(about distro)" = fedora ] && [ ! -s "$from/entries.txt" ]; then
	e2e_abort "$from holds no entries.txt, which the Linux half writes for Fedora"
fi
echo "  the Linux half built $(about distro) $(about release), target $(about target), with $(about frostroot)"
e2e_windows_frostroot
lab=$LAB/lab
if ! { mkdir -p "$lab" && cp -R "$from/recipe/." "$lab/"; }; then
	e2e_abort "could not copy $from/recipe"
fi
lockBefore=$(e2e_sha "$lab/frostroot.lock")
e2e_check "frostroot.exe is the release the Linux half ran" test "$("$FROSTROOT" version | tr -d '\r' | head -n 1)" = "$(about frostroot)"
if [ "$(e2e_sha "$LAB/bin/frostroot-linux-amd64")" = "$(about frostroot_sha256)" ]; then
	echo "  note  the guest runs the very Linux binary the Linux half ran"
else
	echo "  note  the guest's Linux binary is not the one the Linux half ran, only the same release"
fi

e2e_run offline "$lab" "$FROSTROOT" build --offline
e2e_expect_status 0 offline
windowsSHA=$(e2e_sha "$lab/$outputName")
echo "  Linux offline build:            $linuxSHA"
echo "  Windows offline build in guest: $windowsSHA"
e2e_check "the Linux half recorded a checksum" test -n "$linuxSHA"
if [ "$(about distro)" = fedora ]; then
	listing "$lab/$outputName" > "$LAB/windows-entries.txt"
	echo "  entries: $(wc -l < "$from/entries.txt") on Linux, $(wc -l < "$LAB/windows-entries.txt") in the guest"
	e2e_check "the build in the Windows guest lists the Linux build's entries, modes, owners and times" e2e_same_file "$from/entries.txt" "$LAB/windows-entries.txt"
	if [ "$windowsSHA" = "$linuxSHA" ]; then
		echo "  note  the same bytes too, which a Fedora build is not promised"
	else
		echo "  note  not the same bytes, as a Fedora build in the guest may not be: member order and hardlinks follow the file system it was assembled on"
	fi
else
	e2e_check "the build in the Windows guest is the bytes of the Linux build" test "$windowsSHA" = "$linuxSHA"
fi
e2e_check "the rebuild left the lock as it was" test "$lockBefore" = "$(e2e_sha "$lab/frostroot.lock")"
e2e_end
