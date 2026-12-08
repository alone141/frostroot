#!/usr/bin/env bash
# Zip a directory as frostroot's Windows release zip is zipped, so that the
# zip of one tree is the same bytes whenever and wherever it is made:
# release.yml makes the release's zip with it, and the E2E workflow the zip
# its Windows job unzips and builds from.
#
# usage: scripts/windows-zip.sh --epoch SECONDS ZIP DIR
#
#   DIR     the tree to zip: frostroot.exe, frostroot-linux-amd64 and the
#           qemu folder scripts/qemu-bundle.sh makes. Its files are dated
#           SECONDS, the tagged commit's time, and given mode 0755 for the
#           programs and 0644 for every other file, in place.
#   ZIP     the zip to write; it must not exist
#
# The names go in in byte order, without directory entries (unzipping
# makes the directories), and zip -X stores no owner and no time but each
# file's. Needs Info-ZIP's zip, which Ubuntu has and Git for Windows lacks.
set -euo pipefail

usage() {
	sed -n '2,/^set /{/^#/s/^# \{0,1\}//p}' "$0" >&2
	exit 2
}
fail() {
	echo "windows-zip.sh: $*" >&2
	exit 1
}

if [ "$#" -ne 4 ] || [ "$1" != --epoch ]; then
	usage
fi
epoch=$2 zip=$3 dir=$4
[[ "$epoch" =~ ^[0-9]+$ ]] || fail "--epoch $epoch is not a number of seconds"
[ -d "$dir" ] || fail "no directory $dir"
[ ! -e "$zip" ] || fail "$zip is there already"
command -v zip > /dev/null || fail "no zip on PATH; on Ubuntu, apt-get install zip"
for program in frostroot.exe frostroot-linux-amd64 qemu/qemu-system-x86_64.exe; do
	[ -f "$dir/$program" ] || fail "$dir has no $program"
done

zipPath=$(cd "$(dirname "$zip")" && pwd)/$(basename "$zip")
cd "$dir"
find . -type d -exec chmod 0755 {} +
find . -type f -exec chmod 0644 {} +
find . -type f \( -name '*.exe' -o -name 'frostroot-linux-amd64' \) -exec chmod 0755 {} +
find . -exec touch -h -d "@$epoch" {} +
find . -type f | sed 's|^\./||' | LC_ALL=C sort | TZ=UTC zip -X -D -9 -q "$zipPath" -@
unzip -l "$zipPath" | tail -n 1
