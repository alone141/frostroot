#!/usr/bin/env bash
# Make the qemu folder of frostroot's Windows zip from the QEMU for Windows
# installer pinned in internal/vm/qemupin.go, or fetch the source archives
# the release attaches beside it.
#
# usage: scripts/qemu-bundle.sh [--installer FILE] OUT
#        scripts/qemu-bundle.sh [--installer FILE] --full OUT
#        scripts/qemu-bundle.sh --sources OUT
#
#   OUT               writes OUT/qemu, which must not exist: of the
#                     installer, only what frostroot's command line makes
#                     QEMU load (see "What the folder holds" below), the
#                     licence texts the installer ships, and SOURCE.txt
#   --full            writes OUT/qemu as the whole unpacked installer
#                     instead, for a machine that runs QEMU from it
#   --installer FILE  takes the installer from FILE rather than downloading
#                     it; it is checked against the pin all the same, and
#                     the site's .sha512 is not fetched
#   --sources OUT     writes the two source archives the pin names into
#                     OUT, under the names SOURCE.txt gives them, and
#                     checks each against its SHA-256: QEMU's release
#                     tarball, downloaded, and Weil's tree at the pinned
#                     commit, fetched with git and made with git archive
#                     and gzip -n, which is how repo.or.cz makes the
#                     snapshot it serves to browsers
#
# The installer is downloaded with its published .sha512 and refused unless
# both the file and the site's checksum are the pin's. 7-Zip unpacks it: on
# Windows the 7z on PATH or in C:\Program Files\7-Zip, elsewhere 7z, 7zz or
# 7za (p7zip-full). The DLLs kept are read out of the programs' import
# tables by scripts/pe-imports.py, so Python 3 is needed too. On Windows the
# script ends by running the folder's programs with --version and requires
# the pinned version; elsewhere it says it did not.
#
# The folder's contents depend only on the pin: the same files, whatever
# the order 7-Zip wrote them in. Their times and modes are the zip's to
# fix; scripts/windows-zip.sh does.
#
# Exit status: 0 when the folder or the archives are made, 1 otherwise.
#
# What the folder holds, and why each part (internal/vm/command.go and
# vm.go say what frostroot runs):
#   qemu-system-x86_64.exe   runs the guest
#   qemu-img.exe             makes the guest's overlay (vm/credentials.go),
#                            and Find requires it
#   *.dll                    every DLL beside them that either program
#                            imports, and what those import, followed to
#                            the end; the Windows loader refuses to start a
#                            program that lacks one. The rest of the
#                            installer's DLLs are left out.
#   share/edk2-x86_64-code.fd, share/edk2-i386-vars.fd
#                            the UEFI firmware and its variable store
#                            template, the two -drive if=pflash
#   share/efi-virtio.rom     the option ROM of -device virtio-net-pci; QEMU
#                            refuses to start without it
#   share/vgabios-stdvga.bin the VGA BIOS of the standard VGA card a q35
#                            machine has by default (-display none does not
#                            remove it); QEMU refuses to start without it
#   share/kvmvapic.bin       the APIC's option ROM, which QEMU loads on a
#                            PC machine; without it QEMU says an error on
#                            every boot, and carries on
#   COPYING, COPYING.LIB, share/edk2-licenses.txt
#                            the licence texts the installer ships, where it
#                            puts them
#   SOURCE.txt               what this is, and where its source is
set -euo pipefail

usage() {
	sed -n '2,/^set /{/^#/s/^# \{0,1\}//p}' "$0" >&2
	exit 2
}

say() { echo "qemu-bundle.sh: $*"; }
fail() {
	echo "qemu-bundle.sh: $*" >&2
	exit 1
}

installer="" full=0 sources=0
while [ "$#" -gt 0 ]; do
	case "$1" in
	--installer)
		[ "$#" -ge 2 ] || usage
		installer=$2
		shift 2
		;;
	--full)
		full=1
		shift
		;;
	--sources)
		sources=1
		shift
		;;
	-h | --help) usage ;;
	-*) usage ;;
	*) break ;;
	esac
done
[ "$#" -eq 1 ] || usage
out=$1

here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/.." && pwd)
pinFile=$repo/internal/vm/qemupin.go

# pin NAME prints the value qemupin.go gives the constant NAME.
pin() {
	local value
	value=$(sed -n "s/^const $1 = \"\\(.*\\)\"\$/\\1/p" "$pinFile")
	[ -n "$value" ] || fail "$pinFile gives no $1"
	printf '%s\n' "$value"
}

version=$(pin qemuVersion)
installerURL=$(pin qemuInstallerURL)
installerSHA512=$(pin qemuInstallerSHA512)
sourceRepository=$(pin qemuSourceRepository)
sourceCommit=$(pin qemuSourceCommit)
sourceSHA256=$(pin qemuSourceSHA256)
releaseSourceURL=$(pin qemuReleaseSourceURL)
releaseSourceSHA256=$(pin qemuReleaseSourceSHA256)
installerName=${installerURL##*/}
# The release's names for the two source archives.
sourceName=qemu-$version-windows-build-source-${sourceCommit:0:12}.tar.gz
releaseSourceName=${releaseSourceURL##*/}

case "$(uname -s)" in
MINGW* | MSYS* | CYGWIN*) onWindows=1 ;;
*) onWindows=0 ;;
esac

# native PATH prints PATH as the programs this runs want it: a Windows path
# on Windows, where 7-Zip and Python are Windows programs.
native() {
	if [ "$onWindows" = 1 ]; then
		cygpath -w "$1"
	else
		printf '%s\n' "$1"
	fi
}

# download URL FILE fetches URL into FILE, or fails saying which.
download() {
	curl -fsSL --retry 3 --connect-timeout 30 --max-time 1800 -o "$2" "$1" || fail "could not download $1"
}

# place FILE NAME SHA256 FROM renames FILE to OUT/NAME when its SHA-256 is
# SHA256, and fails saying FROM otherwise.
place() {
	local actual
	actual=$(sha256sum "$1" | cut -d' ' -f1)
	if [ "$actual" != "$3" ]; then
		rm -f "$1"
		fail "$4 gave SHA-256 $actual, not the $3 pinned in internal/vm/qemupin.go"
	fi
	mv "$1" "$out/$2" || fail "cannot place $out/$2"
	say "$2: SHA-256 as pinned, $(wc -c < "$out/$2") bytes, from $4"
}

if [ "$sources" = 1 ]; then
	mkdir -p "$out" || fail "cannot make $out"
	download "$releaseSourceURL" "$out/$releaseSourceName.part"
	place "$out/$releaseSourceName.part" "$releaseSourceName" "$releaseSourceSHA256" "$releaseSourceURL"
	tree=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/qemu-source.XXXXXX") || fail "cannot make a work directory"
	trap 'rm -rf "$tree"' EXIT
	git init -q "$tree" || fail "git init failed"
	# The commit alone, when the server gives a commit by its hash; else
	# every branch, among which it must be.
	if ! git -C "$tree" fetch -q --depth 1 "$sourceRepository" "$sourceCommit" 2> "$tree/fetch.err"; then
		say "fetching $sourceCommit alone failed ($(tail -n 1 "$tree/fetch.err")); fetching every branch of $sourceRepository"
		git -C "$tree" fetch -q "$sourceRepository" '+refs/heads/*:refs/remotes/source/*' ||
			fail "could not fetch $sourceRepository"
	fi
	rm -f "$tree/fetch.err"
	[ "$(git -C "$tree" cat-file -t "$sourceCommit" 2> /dev/null)" = commit ] ||
		fail "$sourceRepository has no commit $sourceCommit"
	git -C "$tree" archive --format=tar "--prefix=ar7-${sourceCommit:0:7}/" "$sourceCommit" | gzip -n > "$out/$sourceName.part" ||
		fail "git archive of $sourceCommit failed"
	place "$out/$sourceName.part" "$sourceName" "$sourceSHA256" "git archive of $sourceCommit from $sourceRepository"
	exit 0
fi

folder=$out/qemu
[ ! -e "$folder" ] || fail "$folder is there already; this makes it, and does not add to one"
mkdir -p "$out" || fail "cannot make $out"
tempRoot=${RUNNER_TEMP:-${TMPDIR:-/tmp}}
if [ "$onWindows" = 1 ]; then
	tempRoot=$(cygpath -u "$tempRoot")
fi
work=$(mktemp -d "$tempRoot/qemu-bundle.XXXXXX") || fail "cannot make a work directory"
trap 'rm -rf "$work"' EXIT

if [ -z "$installer" ]; then
	installer=$work/$installerName
	download "$installerURL" "$installer"
	download "${installerURL%.exe}.sha512" "$work/published.sha512"
	published=$(cut -d' ' -f1 "$work/published.sha512" | tr -d '\r')
	[ "$published" = "$installerSHA512" ] ||
		fail "the site's ${installerName%.exe}.sha512 says $published, not the $installerSHA512 pinned in internal/vm/qemupin.go"
fi
[ -f "$installer" ] || fail "no installer at $installer"
actual=$(sha512sum "$installer" | cut -d' ' -f1)
[ "$actual" = "$installerSHA512" ] ||
	fail "${installer##*/} has SHA-512 $actual, not the $installerSHA512 of $installerName pinned in internal/vm/qemupin.go"
say "${installer##*/}: SHA-512 as pinned, $(wc -c < "$installer") bytes"

sevenZip=""
for candidate in 7z 7zz 7za; do
	if command -v "$candidate" > /dev/null 2>&1; then
		sevenZip=$(command -v "$candidate")
		break
	fi
done
if [ -z "$sevenZip" ] && [ "$onWindows" = 1 ] && [ -x "/c/Program Files/7-Zip/7z.exe" ]; then
	sevenZip="/c/Program Files/7-Zip/7z.exe"
fi
[ -n "$sevenZip" ] || fail "no 7-Zip: 7z, 7zz or 7za on PATH, or C:\\Program Files\\7-Zip on Windows; on Ubuntu, apt-get install p7zip-full"

if [ "$full" = 1 ]; then
	unpacked=$folder
else
	unpacked=$work/unpacked
fi
"$sevenZip" x -y "-o$(native "$unpacked")" "$(native "$installer")" > "$work/7z.log" ||
	fail "7-Zip could not unpack $installerName: $(tail -n 5 "$work/7z.log")"
if [ ! -f "$unpacked/qemu-system-x86_64.exe" ]; then
	fail "no qemu-system-x86_64.exe at the top of what 7-Zip unpacked; it holds $(find "$unpacked" -maxdepth 2 -name 'qemu-system-x86_64*' | head -n 3)"
fi

# checkVersion DIR runs DIR's two programs with --version, on Windows, and
# requires the pinned version of both.
checkVersion() {
	local program output line
	if [ "$onWindows" = 0 ]; then
		say "not run: $1's programs' --version, which needs Windows, and this is $(uname -s)"
		return 0
	fi
	for program in qemu-system-x86_64 qemu-img; do
		# All of the output first: head would close the pipe early.
		output=$("$1/$program.exe" --version 2> "$work/version.err") ||
			fail "$1/$program.exe --version failed: $(tr -d '\r' < "$work/version.err" | tail -n 5)"
		line=$(printf '%s\n' "$output" | tr -d '\r' | sed -n 1p)
		say "$program: $line"
		case "$line" in
		"QEMU emulator version $version "* | "qemu-img version $version "*) ;;
		*) fail "$1/$program.exe is not QEMU $version: it says \"$line\"" ;;
		esac
	done
}

if [ "$full" = 1 ]; then
	checkVersion "$folder"
	say "the whole installer, unpacked in $folder"
	exit 0
fi

python=""
for candidate in python3 python; do
	# Windows' python3 may be the Store's stand-in, which runs nothing.
	if "$candidate" -c '' > /dev/null 2>&1; then
		python=$candidate
		break
	fi
done
[ -n "$python" ] || fail "no Python 3 to read the programs' import tables"

mkdir -p "$work/bundle/share"
programs=(qemu-system-x86_64.exe qemu-img.exe)
shareFiles=(edk2-x86_64-code.fd edk2-i386-vars.fd efi-virtio.rom vgabios-stdvga.bin kvmvapic.bin)
licences=(COPYING COPYING.LIB share/edk2-licenses.txt)

# The DLLs beside the programs, by lower-case name, since Windows matches
# names without case and an import table need not spell one as its file.
declare -A beside=()
while IFS= read -r -d '' path; do
	name=${path##*/}
	beside[${name,,}]=$name
done < <(find "$unpacked" -maxdepth 1 -type f -iname '*.dll' -print0)

declare -A kept=()
queue=("${programs[@]}")
while [ "${#queue[@]}" -gt 0 ]; do
	file=${queue[0]}
	queue=("${queue[@]:1}")
	imports=$("$python" -I "$(native "$here/pe-imports.py")" "$(native "$unpacked/$file")" | tr -d '\r') ||
		fail "could not read the import tables of $file"
	while IFS= read -r name; do
		[ -n "$name" ] || continue
		besideName=${beside[${name,,}]:-}
		# A DLL not beside the programs is Windows' own: kernel32.dll,
		# ws2_32.dll and the like.
		if [ -n "$besideName" ] && [ -z "${kept[$besideName]:-}" ]; then
			kept[$besideName]=$file
			queue+=("$besideName")
		fi
	done <<< "$imports"
done
mapfile -t dlls < <(printf '%s\n' "${!kept[@]}" | LC_ALL=C sort)

for file in "${programs[@]}" "${dlls[@]}" "${licences[@]}"; do
	cp "$unpacked/$file" "$work/bundle/$file" || fail "the installer has no $file"
done
for file in "${shareFiles[@]}"; do
	cp "$unpacked/share/$file" "$work/bundle/share/$file" || fail "the installer has no share/$file"
done

left=$(comm -23 <(printf '%s\n' "${beside[@]}" | LC_ALL=C sort) <(printf '%s\n' "${dlls[@]}"))
cat > "$work/bundle/SOURCE.txt" << EOF
QEMU $version for Windows, as frostroot uses it
==============================================

This folder is part of QEMU $version for 64-bit Windows, built by Stefan
Weil and published at qemu.weilnetz.de as the installer

    $installerURL
    SHA-512 $installerSHA512

frostroot runs it to build Linux images on Windows. It is not the whole
installer: only what frostroot's command line makes QEMU load is here.

- qemu-system-x86_64.exe and qemu-img.exe, unchanged;
- the ${#dlls[@]} DLLs of the installer that those two programs load, unchanged;
- from share/, the UEFI firmware (edk2-x86_64-code.fd and
  edk2-i386-vars.fd) and the option ROMs QEMU loads for frostroot's
  machine (efi-virtio.rom, vgabios-stdvga.bin, kvmvapic.bin), unchanged;
- the licence texts the installer ships: COPYING, COPYING.LIB and
  share/edk2-licenses.txt.

Every other program, the other DLLs, the other firmware, the keymaps and
the documentation of the installer are left out.

Licences
--------

QEMU is free software under the GNU General Public License, version 2
(COPYING); parts of it are under the GNU Lesser General Public License,
version 2.1 (COPYING.LIB), or other licences compatible with the GPL. The
UEFI firmware is EDK II's, under the licences share/edk2-licenses.txt
names. vgabios-stdvga.bin is built from SeaBIOS (GNU LGPL, version 3),
efi-virtio.rom from iPXE (GNU GPL, version 2) and EDK II.

The DLLs are libraries the installer carries beside QEMU, from MSYS2's
mingw-w64 packages, each under its own licence: GNU LGPL and GNU GPL
libraries (GLib, GTK, GnuTLS, Nettle, GMP, libssh and others) and
libraries under the MIT, BSD, zlib, Apache and Mozilla Public Licenses
among them. The installer ships no licence texts for them, and neither
does this folder. MSYS2 publishes each package's licence and source at
https://packages.msys2.org/; the installer does not record which
package version each DLL came from.

The source
----------

The programs were built from the commit their --version names, of
Stefan Weil's QEMU tree, which merges QEMU's v$version release into his
own changes for Windows:

    $sourceCommit

in $sourceRepository. Its source, as a tarball made with
\`git archive --format=tar --prefix=ar7-${sourceCommit:0:7}/\` and \`gzip -n\`:

    SHA-256 $sourceSHA256

It holds no git submodule, so not the firmware's sources. Those are in
QEMU's own $version release, whose firmware blobs are byte for byte the ones
here:

    $releaseSourceURL
    SHA-256 $releaseSourceSHA256

The GitHub release of frostroot that published this folder attaches both
archives, as $sourceName
and $releaseSourceName.
EOF

mv "$work/bundle" "$folder" || fail "cannot move the folder to $folder"
say "$folder: ${#programs[@]} programs, ${#dlls[@]} DLLs, ${#shareFiles[@]} files of share/, $(du -sk "$folder" | cut -f1) KiB"
say "left out, of the installer's DLLs: $(paste -s -d' ' <<< "$left")"
checkVersion "$folder"
