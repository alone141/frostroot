#!/usr/bin/env bash
# Build the QEMU that frostroot's Windows zip carries, from QEMU's own
# release tarball pinned in internal/vm/qemupin.go, with only what
# frostroot's command line uses, and make the zip's qemu folder from it.
#
# usage: scripts/qemu-build.sh [--sources DIR] OUT
#
#   OUT            writes OUT/qemu, which must not exist: the two programs,
#                  the DLLs they load, the firmware frostroot's machine
#                  loads, the licence texts of QEMU and of every package a
#                  DLL comes from, PACKAGES.txt and SOURCE.txt (see "What
#                  the folder holds" below)
#   --sources DIR  also writes into DIR the source of everything in the
#                  folder: QEMU's release tarball, and MSYS2's source
#                  package of each package a DLL comes from, at the version
#                  built with. The release attaches them.
#
# It runs on Windows, in MSYS2's UCRT64 shell (MSYSTEM=UCRT64), and installs
# the packages it builds with by pacman, without updating the ones that are
# there: update MSYS2 first (pacman -Syuu) where it is old. A GitHub Windows
# runner has MSYS2 in C:\msys64.
#
# Why frostroot builds QEMU itself: the installers of QEMU for Windows link
# about a hundred libraries for a display, sound, USB and network protocols
# frostroot never asks for, and say neither their versions nor where their
# sources are. This build links what the command line of internal/vm
# needs, and every library in the folder is named with its package, its
# version, its licence text and its source.
#
# What is built (internal/vm/command.go says what frostroot runs):
#   the x86_64 system emulator alone, with TCG and WHPX (-accel whpx, -accel
#   tcg), user-mode networking (-netdev user, libslirp), pixman for the
#   standard VGA card a q35 machine has (-display none does not remove it),
#   libfdt, which the x86_64 emulator does not build without,
#   and the tools, for qemu-img. Every other optional feature is off
#   (--without-default-features): no GTK, SDL, sound, SPICE, VNC, USB
#   passthrough, curl, SSH, GnuTLS or guest agent.
#
# The build is not promised to be the same bytes twice: MSYS2's compiler
# and libraries move. PACKAGES.txt says which ones a folder was built with.
#
# Exit status: 0 when the folder is made, 1 otherwise.
#
# What the folder holds, and why each part:
#   qemu-system-x86_64.exe   runs the guest
#   qemu-img.exe             makes the guest's overlay (vm/credentials.go),
#                            and Find requires it
#   *.dll                    every DLL of MSYS2 that either program
#                            imports, and what those import, followed to
#                            the end; the Windows loader refuses to start a
#                            program that lacks one
#   share/edk2-x86_64-code.fd, share/edk2-i386-vars.fd
#                            the UEFI firmware and its variable store
#                            template, the two -drive if=pflash
#   share/efi-virtio.rom     the option ROM of -device virtio-net-pci
#   share/vgabios-stdvga.bin the VGA BIOS of the standard VGA card
#   share/kvmvapic.bin       the APIC's option ROM, which QEMU loads on a
#                            PC machine
#   COPYING, COPYING.LIB, LICENSE, share/edk2-licenses.txt
#                            QEMU's licence texts, from its tarball
#   licenses/PACKAGE/        the licence texts MSYS2 ships with each
#                            package a DLL comes from
#   PACKAGES.txt             each DLL with its package, version, licence
#                            and the name of its source package
#   SOURCE.txt               what this is, and where its source is
set -euo pipefail

usage() {
	sed -n '2,/^set /{/^#/s/^# \{0,1\}//p}' "$0" >&2
	exit 2
}

say() { echo "qemu-build.sh: $*"; }
fail() {
	echo "qemu-build.sh: $*" >&2
	exit 1
}

sourcesDir=""
while [ "$#" -gt 0 ]; do
	case "$1" in
	--sources)
		[ "$#" -ge 2 ] || usage
		sourcesDir=$2
		shift 2
		;;
	-h | --help) usage ;;
	-*) usage ;;
	*) break ;;
	esac
done
[ "$#" -eq 1 ] || usage
out=$1

[ "${MSYSTEM:-}" = UCRT64 ] || fail "this runs in MSYS2's UCRT64 shell (MSYSTEM=UCRT64), and MSYSTEM is \"${MSYSTEM:-}\""
command -v pacman > /dev/null || fail "no pacman: this needs MSYS2"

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
sourceURL=$(pin qemuReleaseSourceURL)
sourceSHA256=$(pin qemuReleaseSourceSHA256)
sourceName=${sourceURL##*/}
# Where MSYS2 keeps the source package of each package it has built.
msysSources=https://repo.msys2.org/mingw/sources

folder=$out/qemu
[ ! -e "$folder" ] || fail "$folder is there already; this makes it, and does not add to one"
mkdir -p "$out" || fail "cannot make $out"
out=$(cd "$out" && pwd)
folder=$out/qemu
if [ -n "$sourcesDir" ]; then
	mkdir -p "$sourcesDir" || fail "cannot make $sourcesDir"
	sourcesDir=$(cd "$sourcesDir" && pwd)
fi

# A short path: QEMU's tree is deep, and Windows' limit is 260 characters.
work=$(mktemp -d "${QEMU_BUILD_TEMP:-/tmp}/qb.XXXXXX") || fail "cannot make a work directory"
trap 'rm -rf "$work"' EXIT

prefix=mingw-w64-ucrt-x86_64
say "installing what the build needs"
pacman -S --needed --noconfirm \
	make diffutils tar xz bzip2 patch bison flex findutils \
	"$prefix-gcc" "$prefix-pkgconf" "$prefix-ninja" "$prefix-meson" \
	"$prefix-python" "$prefix-python-pip" "$prefix-python-setuptools" \
	"$prefix-glib2" "$prefix-pixman" "$prefix-libslirp" "$prefix-zlib" "$prefix-dtc" \
	> "$work/pacman.log" 2>&1 || fail "pacman could not install the packages: $(tail -n 15 "$work/pacman.log")"

# download URL FILE fetches URL into FILE, or fails saying which.
download() {
	curl -fsSL --retry 3 --connect-timeout 30 --max-time 1800 -o "$2" "$1" || fail "could not download $1"
}

tarball=$work/$sourceName
download "$sourceURL" "$tarball"
actual=$(sha256sum "$tarball" | cut -d' ' -f1)
[ "$actual" = "$sourceSHA256" ] ||
	fail "$sourceURL gave SHA-256 $actual, not the $sourceSHA256 pinned in internal/vm/qemupin.go"
say "$sourceName: SHA-256 as pinned, $(wc -c < "$tarball") bytes"

# The tarball holds symbolic links, some to files that come later in it.
# As native links they may dangle for a moment, which needs the right to
# make them (an administrator has it, and so has a GitHub runner); as the
# copies MSYS2 makes by default, tar fails on the first such link.
say "unpacking"
mkdir "$work/src"
if ! MSYS=winsymlinks:native tar -xf "$tarball" -C "$work/src" --strip-components=1 2> "$work/tar.err"; then
	say "tar with native links said: $(tail -n 3 "$work/tar.err")"
	say "unpacking again, with links as copies"
	# The second pass finds the files the first one made.
	tar -xf "$tarball" -C "$work/src" --strip-components=1 2> "$work/tar.err" ||
		fail "tar could not unpack $sourceName: $(tail -n 5 "$work/tar.err")"
fi
[ -f "$work/src/configure" ] || fail "no configure at the top of $sourceName"

install=$work/install
mkdir "$work/build"
say "configuring"
(
	cd "$work/build"
	../src/configure \
		--prefix="$(cygpath -m "$install")" \
		--target-list=x86_64-softmmu \
		--without-default-features \
		--enable-tcg \
		--enable-whpx \
		--enable-slirp \
		--enable-pixman \
		--enable-fdt=system \
		--enable-tools \
		--enable-strip \
		--disable-docs \
		--disable-werror
) > "$work/configure.log" 2>&1 || {
	tail -n 60 "$work/configure.log" >&2
	[ ! -f "$work/build/meson-logs/meson-log.txt" ] || tail -n 40 "$work/build/meson-logs/meson-log.txt" >&2
	fail "configure failed"
}
# What configure decided, for the job's log.
sed -n '/^  *\(TCG support\|WHPX support\|slirp support\|pixman\|Install blobs\|target list\|host CPU\|C compiler\)/p' "$work/configure.log"

say "building, with $(nproc) jobs"
make -C "$work/build" -j"$(nproc)" > "$work/make.log" 2>&1 || {
	tail -n 80 "$work/make.log" >&2
	fail "make failed"
}
make -C "$work/build" install > "$work/install.log" 2>&1 || {
	tail -n 40 "$work/install.log" >&2
	fail "make install failed"
}
[ -f "$install/qemu-system-x86_64.exe" ] ||
	fail "make install left no qemu-system-x86_64.exe in its prefix; it holds: $(find "$install" -maxdepth 2 | head -n 30 | paste -s -d' ')"

python=""
for candidate in python3 python; do
	if "$candidate" -c '' > /dev/null 2>&1; then
		python=$candidate
		break
	fi
done
[ -n "$python" ] || fail "no Python 3 to read the programs' import tables"

mkdir -p "$work/bundle/share" "$work/bundle/licenses"
programs=(qemu-system-x86_64.exe qemu-img.exe)
shareFiles=(edk2-x86_64-code.fd edk2-i386-vars.fd efi-virtio.rom vgabios-stdvga.bin kvmvapic.bin)

# MSYS2's DLLs, by lower-case name, since Windows matches names without
# case and an import table need not spell one as its file.
dllDir=/ucrt64/bin
declare -A beside=()
while IFS= read -r -d '' path; do
	name=${path##*/}
	beside[${name,,}]=$name
done < <(find "$dllDir" -maxdepth 1 -type f -iname '*.dll' -print0)

declare -A kept=()
queue=()
for program in "${programs[@]}"; do
	[ -f "$install/$program" ] || fail "make install left no $program"
	cp "$install/$program" "$work/bundle/$program"
	queue+=("$install/$program")
done
while [ "${#queue[@]}" -gt 0 ]; do
	file=${queue[0]}
	queue=("${queue[@]:1}")
	imports=$("$python" -I "$(cygpath -w "$here/pe-imports.py")" "$(cygpath -w "$file")" | tr -d '\r') ||
		fail "could not read the import tables of $file"
	while IFS= read -r name; do
		[ -n "$name" ] || continue
		besideName=${beside[${name,,}]:-}
		# A DLL MSYS2 does not have is Windows' own: kernel32.dll,
		# ws2_32.dll and the like.
		if [ -n "$besideName" ] && [ -z "${kept[$besideName]:-}" ]; then
			kept[$besideName]=1
			queue+=("$dllDir/$besideName")
		fi
	done <<< "$imports"
done
mapfile -t dlls < <(printf '%s\n' "${!kept[@]}" | LC_ALL=C sort)
[ "${#dlls[@]}" -gt 0 ] || fail "the programs import no DLL of $dllDir, which cannot be: glib is one"

for file in "${shareFiles[@]}"; do
	cp "$install/share/$file" "$work/bundle/share/$file" ||
		fail "make install left no share/$file; share holds: $(find "$install/share" -maxdepth 1 -type f -printf '%f ' | head -c 2000)"
done
for file in COPYING COPYING.LIB LICENSE; do
	cp "$work/src/$file" "$work/bundle/$file" || fail "$sourceName has no $file"
done
cp "$work/src/pc-bios/edk2-licenses.txt" "$work/bundle/share/edk2-licenses.txt" || fail "$sourceName has no pc-bios/edk2-licenses.txt"

# field FILE NAME prints the value of the field NAME of a package's desc
# file in pacman's database: the line after %NAME%.
field() {
	sed -n "/^%$2%\$/{n;p;q}" "$1"
}

# Each DLL's package, with its licence texts and its source package.
{
	echo "The DLLs of this folder, and the MSYS2 package each one is of."
	echo "A source package is ${msysSources}/NAME; see SOURCE.txt."
	echo
} > "$work/bundle/PACKAGES.txt"
declare -A packageSource=()
for dll in "${dlls[@]}"; do
	cp "$dllDir/$dll" "$work/bundle/$dll"
	package=$(pacman -Qoq "$dllDir/$dll" 2> /dev/null) || fail "pacman knows no package that owns $dllDir/$dll"
	packageVersion=$(pacman -Q "$package" | cut -d' ' -f2)
	desc=/var/lib/pacman/local/$package-$packageVersion/desc
	[ -f "$desc" ] || fail "no $desc, pacman's record of $package"
	base=$(field "$desc" BASE)
	[ -n "$base" ] || fail "$desc names no base package, so no source package"
	licence=$(sed -n '/^%LICENSE%$/,/^$/{/^%/d;/^$/d;p}' "$desc" | paste -s -d';' | sed 's/;/; /g')
	packageSource[$package]=$base-$packageVersion.src.tar.zst
	printf '%s\n    package  %s %s\n    licence  %s\n    source   %s\n' \
		"$dll" "$package" "$packageVersion" "${licence:-not said}" "${packageSource[$package]}" >> "$work/bundle/PACKAGES.txt"
	if [ ! -d "$work/bundle/licenses/$package" ]; then
		mapfile -t texts < <(pacman -Qlq "$package" | grep '/share/licenses/' | grep -v '/$' || true)
		[ "${#texts[@]}" -gt 0 ] || fail "the package $package of $dll ships no licence text under share/licenses"
		mkdir "$work/bundle/licenses/$package"
		for text in "${texts[@]}"; do
			# Two texts of one name in different folders keep both names.
			relative=${text#*/share/licenses/}
			cp "$text" "$work/bundle/licenses/$package/${relative//\//_}" || fail "cannot copy $text"
		done
	fi
done
mapfile -t packages < <(printf '%s\n' "${!packageSource[@]}" | LC_ALL=C sort)

cat > "$work/bundle/SOURCE.txt" << EOF
QEMU $version for Windows, as frostroot uses it
==============================================

This folder is QEMU $version for 64-bit Windows, built for frostroot from
QEMU's own release, unchanged:

    $sourceURL
    SHA-256 $sourceSHA256

frostroot runs it to build Linux images on Windows. It is built by
scripts/qemu-build.sh of frostroot, in MSYS2's UCRT64 environment, as the
x86_64 system emulator alone with TCG, WHPX, user-mode networking and
qemu-img; every other optional feature of QEMU is left out. It holds:

- qemu-system-x86_64.exe and qemu-img.exe;
- the ${#dlls[@]} DLLs of MSYS2 that those two programs load, unchanged;
- from QEMU's share/, the UEFI firmware (edk2-x86_64-code.fd and
  edk2-i386-vars.fd) and the option ROMs QEMU loads for frostroot's
  machine (efi-virtio.rom, vgabios-stdvga.bin, kvmvapic.bin), which are
  the prebuilt files of QEMU's release, unchanged;
- licence texts, PACKAGES.txt and this file.

Licences
--------

QEMU is free software under the GNU General Public License, version 2
(COPYING); parts of it are under the GNU Lesser General Public License,
version 2.1 (COPYING.LIB), or other licences compatible with the GPL, as
LICENSE says. The UEFI firmware is EDK II's, under the licences
share/edk2-licenses.txt names. vgabios-stdvga.bin is built from SeaBIOS
(GNU LGPL, version 3), efi-virtio.rom from iPXE (GNU GPL, version 2) and
EDK II.

Each DLL is a library of an MSYS2 package, under its own licence.
PACKAGES.txt names the package and the version of each, and
licenses/PACKAGE/ holds the licence texts MSYS2 ships with it.

The source
----------

QEMU's source is the release tarball named above. It holds the sources of
the firmware too, under roms/.

The source of each DLL is MSYS2's source package of its package, which
holds the library's own source and what MSYS2 changed in it:

$(for package in "${packages[@]}"; do printf '    %s/%s\n' "$msysSources" "${packageSource[$package]}"; done)

The GitHub release of frostroot that published this folder attaches all
of them, and $sourceName, under these names.
EOF

if [ -n "$sourcesDir" ]; then
	cp "$tarball" "$sourcesDir/$sourceName" || fail "cannot write $sourcesDir/$sourceName"
	for package in "${packages[@]}"; do
		name=${packageSource[$package]}
		download "$msysSources/$name" "$sourcesDir/$name.part"
		mv "$sourcesDir/$name.part" "$sourcesDir/$name"
		say "source of $package: $name, $(wc -c < "$sourcesDir/$name") bytes"
	done
fi

mv "$work/bundle" "$folder" || fail "cannot move the folder to $folder"
say "$folder: ${#programs[@]} programs, ${#dlls[@]} DLLs of ${#packages[@]} packages, ${#shareFiles[@]} files of share/, $(du -sk "$folder" | cut -f1) KiB"
say "the DLLs: ${dlls[*]}"

for program in qemu-system-x86_64 qemu-img; do
	# All of the output first: head would close the pipe early. PATH has
	# MSYS2's DLLs, so the folder's own are shown to be enough by running
	# the program with only Windows on PATH.
	output=$(PATH=/c/Windows/System32:/c/Windows "$folder/$program.exe" --version 2> "$work/version.err") ||
		fail "$folder/$program.exe --version failed: $(tr -d '\r' < "$work/version.err" | tail -n 5)"
	line=$(printf '%s\n' "$output" | tr -d '\r' | sed -n 1p)
	say "$program: $line"
	case "$line" in
	"QEMU emulator version $version" | "QEMU emulator version $version "* | "qemu-img version $version" | "qemu-img version $version "*) ;;
	*) fail "$folder/$program.exe is not QEMU $version: it says \"$line\"" ;;
	esac
done
# The accelerators frostroot asks for are in the program.
accelerators=$(PATH=/c/Windows/System32:/c/Windows "$folder/qemu-system-x86_64.exe" -accel help 2>&1 | tr -d '\r' | paste -s -d' ')
say "accelerators: $accelerators"
for accelerator in tcg whpx; do
	case " $accelerators " in
	*" $accelerator "*) ;;
	*) fail "the QEMU built has no $accelerator accelerator" ;;
	esac
done
