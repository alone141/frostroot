#!/usr/bin/env bash
# Rebuild the guest image the Windows build boots, from guest/frostroot.lock,
# and check it against the pin in internal/remote/guestpin.go. The release
# runs this before it publishes the image, and anyone can run it to check
# that the published image is the one the source names.
#
# usage: scripts/guest-image.sh [--frostroot FILE] [--ca-bundle FILE] [--mirror URL] [--pool DIR] [--keep-raw] [OUTPUT-DIR]
#
#   guest/ is copied to a new work directory under /var/tmp, and there
#   frostroot vendor fetches every package the lock names, frostroot build
#   --offline rebuilds the disk image, and gzip -n -9 compresses it. The
#   sizes and SHA-256s of both, and the lock's SHA-256, are printed in the
#   pin's form, then compared with the pin. guest/ itself gains no vendor/
#   or dist/.
#
#   --frostroot FILE  the frostroot to build with, such as a release's
#                     Linux binary; by default one is built from this
#                     checkout with go build
#   --ca-bundle FILE  passed to vendor, for a network that re-signs TLS
#   --mirror URL      passed to vendor: where to fetch the packages from
#                     when the lock's mirror no longer has them, such as a
#                     snapshot of the archive
#   --pool DIR        keep what vendor downloaded in DIR when vendor fails,
#                     and start from what DIR holds: a second run, from
#                     another --mirror perhaps, then fetches only what the
#                     first lacked. vendor checks every file it finds there
#                     against the lock, as it does a pool of its own. DIR
#                     is on the file system of /var/tmp, and is gone once
#                     vendor has succeeded
#   --keep-raw        put the raw image beside the compressed one
#   OUTPUT-DIR        where the image goes when it matches the pin, by
#                     default the current directory; a file of the same
#                     name already there is never replaced
#
# On a match the work directory is removed. On anything else, Ctrl-C
# included, it is kept, with the images and the logs, and its path is
# printed. Every run makes its own, so a second run never meets the first's
# files, but the downloads --pool carries over.
#
# Exit status: 0 when the image, its compressed copy and the lock all match
# the pin; 1 when any of them differs, after printing both values; 2 when a
# step failed or the command was wrong; 130 when interrupted. Needs Linux
# and what a frostroot disk build needs (mmdebstrap, ubuntu-keyring,
# bubblewrap, uidmap unless root), the network for vendor, and room under
# /var/tmp for the pool, the build and the image twice, raw and compressed.
set -euo pipefail

callerDir=$(pwd)
work=""

usage() {
	sed -n '2,/^set /{/^#/s/^# \{0,1\}//p}' "$0"
}

# fail MESSAGE ends the run with status 2, naming the work directory once
# there is one.
fail() {
	echo "scripts/guest-image.sh: $*" >&2
	if [ -n "$work" ]; then
		echo "scripts/guest-image.sh: the work directory is kept: $work" >&2
	fi
	exit 2
}

frostroot=""
vendorFlags=()
pool=""
keepRaw=0
outputDir=$callerDir
while [ "$#" -gt 0 ]; do
	case "$1" in
	--frostroot)
		[ "$#" -ge 2 ] || fail "--frostroot needs a file"
		[ -f "$2" ] || fail "--frostroot $2 is not a file"
		frostroot=$(realpath -- "$2")
		shift 2
		;;
	--ca-bundle)
		[ "$#" -ge 2 ] || fail "--ca-bundle needs a file"
		[ -f "$2" ] || fail "--ca-bundle $2 is not a file"
		vendorFlags+=(--ca-bundle "$(realpath -- "$2")")
		shift 2
		;;
	--mirror)
		[ "$#" -ge 2 ] || fail "--mirror needs a URL"
		vendorFlags+=(--mirror "$2")
		shift 2
		;;
	--pool)
		[ "$#" -ge 2 ] || fail "--pool needs a directory"
		pool=$(realpath -m -- "$2")
		shift 2
		;;
	--keep-raw)
		keepRaw=1
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	-*)
		usage >&2
		exit 2
		;;
	*)
		[ "$#" -eq 1 ] || fail "one OUTPUT-DIR at most"
		[ -d "$1" ] || fail "$1 is not a directory"
		outputDir=$(realpath -- "$1")
		shift
		;;
	esac
done

cd "$(dirname "$0")/.."
repo=$(pwd)
if [ -z "$frostroot" ] && ! command -v go > /dev/null 2>&1; then
	fail "go is not on PATH; build frostroot elsewhere and pass --frostroot"
fi

pinFile=$repo/internal/remote/guestpin.go
# pinValue NAME prints the value guestpin.go gives NAME, a field of the
# Guest literal or a constant, without quotes; gofmt aligns the literal, so
# the spaces vary.
pinValue() {
	local lines
	# Each match is printed after "=", so that a value not measured yet, an
	# empty string, still counts as the one line it is.
	lines=$(sed -n -E "s/^[[:space:]]*(const[[:space:]]+)?$1[[:space:]]*[:=][[:space:]]*\"?([^\",[:space:]]*)\"?,?([[:space:]]*\/\/.*)?\$/=\2/p" "$pinFile")
	if [ -z "$lines" ] || [ "$(printf '%s\n' "$lines" | wc -l)" -ne 1 ]; then
		fail "$pinFile does not give $1 one value"
	fi
	echo "${lines#=}"
}
fileName=$(pinValue guestImageFileName)
[ -n "$fileName" ] || fail "$pinFile gives guestImageFileName no value"
pinCompressedSize=$(pinValue CompressedSize)
pinCompressedSHA256=$(pinValue CompressedSHA256)
pinSize=$(pinValue Size)
pinSHA256=$(pinValue SHA256)
pinLockSHA256=$(pinValue LockSHA256)

work=$(mktemp -d /var/tmp/frostroot-guest-image.XXXXXX)
# mktemp makes it 0700, and the build's user namespace, whose root is not
# this user, has to pass through it to reach the recipe and the pool.
chmod 755 "$work"
trap 'fail "a step failed"' ERR
trap 'echo; echo "scripts/guest-image.sh: interrupted; the work directory is kept: $work" >&2; exit 130' INT
echo "work directory: $work"

if [ -n "$frostroot" ]; then
	cp -- "$frostroot" "$work/frostroot"
else
	go build -o "$work/frostroot" ./cmd/frostroot
fi
echo "frostroot: $("$work/frostroot" version | head -1)"

cp -R -- "$repo/guest" "$work/guest"
recipeDir=$work/guest
lockSHA256=$(sha256sum "$recipeDir/frostroot.lock" | cut -d' ' -f1)
# The work root, the package-index cache and every other file a run writes
# stay in the work directory, so that removing it removes the run.
export XDG_CACHE_HOME=$work/cache

if [ -n "$pool" ] && [ -d "$pool" ]; then
	mv -- "$pool" "$recipeDir/vendor"
	echo "pool: starting from the $(find "$recipeDir/vendor" -type f | wc -l) files of $pool"
fi
started=$SECONDS
vendorStatus=0
(cd "$recipeDir" && "$work/frostroot" vendor --plain "${vendorFlags[@]}") 2>&1 | tee "$work/vendor.log" || vendorStatus=$?
if [ "$vendorStatus" -ne 0 ]; then
	if [ -n "$pool" ] && [ -d "$recipeDir/vendor" ]; then
		mkdir -p -- "$(dirname "$pool")"
		mv -- "$recipeDir/vendor" "$pool"
		echo "pool: kept the $(find "$pool" -type f | wc -l) files vendor has in $pool"
	fi
	fail "frostroot vendor exited $vendorStatus"
fi
echo "vendor: $((SECONDS - started)) s"
started=$SECONDS
(cd "$recipeDir" && "$work/frostroot" build --offline --plain) 2>&1 | tee "$work/build.log"
echo "build --offline: $((SECONDS - started)) s"

raw=$recipeDir/dist/$fileName
[ -f "$raw" ] || fail "the build wrote no $raw, the name the pin gives the image"
# The pool is a gigabyte nobody needs once the image is built, and the
# compressed copy needs the room.
rm -rf -- "$recipeDir/vendor" "$XDG_CACHE_HOME"

size=$(stat -c %s "$raw")
sha256=$(sha256sum "$raw" | cut -d' ' -f1)
compressed=$work/$fileName.gz
started=$SECONDS
gzip -n -9 -c "$raw" > "$compressed"
echo "gzip -n -9: $((SECONDS - started)) s"
compressedSize=$(stat -c %s "$compressed")
compressedSHA256=$(sha256sum "$compressed" | cut -d' ' -f1)

cat << EOF

This build, in the pin's form:
	CompressedSize:   $compressedSize,
	CompressedSHA256: "$compressedSHA256",
	Size:             $size,
	SHA256:           "$sha256",
	LockSHA256:       "$lockSHA256",

EOF

mismatches=0
# compare WHAT BUILT PINNED says whether the two agree, and prints both
# when they do not.
compare() {
	if [ "$2" = "$3" ]; then
		echo "ok        $1 $2"
	else
		echo "DIFFERS   $1: built $2, pinned $3"
		mismatches=$((mismatches + 1))
	fi
}
compare "lock SHA-256" "$lockSHA256" "$pinLockSHA256"
compare "image size" "$size" "$pinSize"
compare "image SHA-256" "$sha256" "$pinSHA256"
compare "compressed size" "$compressedSize" "$pinCompressedSize"
compare "compressed SHA-256" "$compressedSHA256" "$pinCompressedSHA256"
if [ "$mismatches" -ne 0 ]; then
	echo "FAIL: this is not the guest image internal/remote/guestpin.go pins; the work directory is kept: $work" >&2
	exit 1
fi

outputs=("$compressed")
if [ "$keepRaw" -eq 1 ]; then
	outputs+=("$raw")
fi
for file in "${outputs[@]}"; do
	if [ -e "$outputDir/$(basename "$file")" ]; then
		fail "the image matches the pin, but $outputDir/$(basename "$file") is already there and is left alone"
	fi
done
for file in "${outputs[@]}"; do
	mv -- "$file" "$outputDir/"
	echo "wrote $outputDir/$(basename "$file")"
done
rm -rf -- "$work"
echo "PASS: this is the guest image the pin names"
