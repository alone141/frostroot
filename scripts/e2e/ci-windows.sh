#!/usr/bin/env bash
# The Windows jobs of .github/workflows/e2e.yml, in Git Bash on a hosted
# runner: what each step does, here rather than in the workflow, so that
# it can be read, shellchecked and run by hand on a Windows machine with
# RUNNER_TEMP naming a scratch directory. qemu-build alone runs in MSYS2's
# UCRT64 shell, and release.yml's qemu job runs it too.
#
# usage: scripts/e2e/ci-windows.sh binaries
#        scripts/e2e/ci-windows.sh qemu-build
#        scripts/e2e/ci-windows.sh qemu
#        scripts/e2e/ci-windows.sh guest
#        scripts/e2e/ci-windows.sh scenario [--qemu] LABEL NAME
#        scripts/e2e/ci-windows.sh qemu-beside
#        scripts/e2e/ci-windows.sh import-boot
#        scripts/e2e/ci-windows.sh setup-failed LABEL OUTCOMES
#        scripts/e2e/ci-windows.sh gather
#
#   binaries      frostroot-linux-amd64, then frostroot.exe with its
#                 SHA-256 compiled in, as release.yml builds them, into
#                 $RUNNER_TEMP/frostroot
#   qemu-build    scripts/qemu-build.sh, in MSYS2's UCRT64 shell: QEMU
#                 built from the release tarball internal/vm/qemupin.go
#                 pins, the zip's qemu folder made of it at
#                 $RUNNER_TEMP/qemu, and the sources of everything in it
#                 downloaded to $RUNNER_TEMP/qemu-sources. The folder is
#                 the artifact every other job takes its QEMU from.
#   qemu          checks the folder the qemu job built, downloaded to
#                 $RUNNER_TEMP/qemu: both programs are there, run, and say
#                 the pinned version. It downloads nothing.
#   guest         frostroot.exe guest fetch --from the .img.gz the
#                 guest-image job built, under $RUNNER_TEMP/guest
#   scenario      scripts/e2e/ci-report.sh run LABEL NAME with
#                 E2E_FROSTROOT naming frostroot.exe, and with --qemu
#                 FROSTROOT_QEMU naming $RUNNER_TEMP/qemu
#   qemu-beside   the Windows zip at $RUNNER_TEMP/zip, made as the
#                 release makes it, unzipped into an empty directory, and
#                 one small online build by its frostroot.exe with QEMU only
#                 in the zip's qemu folder and FROSTROOT_QEMU unset
#   import-boot   import-boot of each tarball under $RUNNER_TEMP/tarballs,
#                 where this runner has WSL; where it has none, a SKIP is
#                 the one allowed and is reported as not run
#   setup-failed  records LABEL as failed before it reported, when nothing
#                 else did, with the setup steps' OUTCOMES
#   gather        copies the guest's logs frostroot.exe brought back from
#                 %LOCALAPPDATA%\frostroot\logs to the files the workflow
#                 uploads when a job fails
#
# Results go where ci-report.sh puts them, with E2E_CI_OUT at
# $RUNNER_TEMP/ci and FROSTROOT_E2E_ROOT at $RUNNER_TEMP/frostroot-e2e.
set -uo pipefail

case "$(uname -s)" in
MINGW* | MSYS*) ;;
*)
	echo "scripts/e2e/ci-windows.sh: runs in Git Bash on Windows, and this is $(uname -s)" >&2
	exit 2
	;;
esac
here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../.." && pwd)
temp=$(cygpath -u "${RUNNER_TEMP:?RUNNER_TEMP names no directory; the e2e workflow sets it}")
export FROSTROOT_E2E_ROOT=$temp/frostroot-e2e
export E2E_CI_OUT=$temp/ci
report=$here/ci-report.sh
bin=$temp/frostroot
qemuDir=$temp/qemu

say() { echo "ci-windows.sh: $*"; }
fail() {
	echo "ci-windows.sh: $*" >&2
	exit 1
}

build_binaries() {
	mkdir -p "$bin" || fail "cannot make $bin"
	cd "$repo" || fail "cannot enter $repo"
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$(cygpath -w "$bin/frostroot-linux-amd64")" ./cmd/frostroot ||
		fail "go build of frostroot-linux-amd64 failed"
	local sum
	sum=$(sha256sum "$bin/frostroot-linux-amd64" | cut -d' ' -f1)
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -X frostroot/internal/cli.linuxBinarySHA256=$sum" -o "$(cygpath -w "$bin/frostroot.exe")" ./cmd/frostroot ||
		fail "go build of frostroot.exe failed"
	# A misspelled -X is ignored without a word.
	grep -qaF "$sum" "$bin/frostroot.exe" || fail "frostroot.exe does not hold the Linux binary's SHA-256 $sum"
	say "frostroot-linux-amd64 $sum"
	"$bin/frostroot.exe" version | tr -d '\r'
}

# pinned_qemu_version prints qemuVersion of internal/vm/qemupin.go.
pinned_qemu_version() {
	sed -n 's/^const qemuVersion = "\(.*\)"$/\1/p' "$repo/internal/vm/qemupin.go"
}

# build_qemu runs in MSYS2's UCRT64 shell, which has the pacman and the
# compiler scripts/qemu-build.sh needs; Git Bash has neither.
build_qemu() {
	local label="QEMU, built for the Windows zip" sources=$temp/qemu-sources work=/c/qb line
	# A short path of its own: QEMU's tree is deep, and Windows' limit is
	# 260 characters.
	mkdir -p "$work" || fail "cannot make $work"
	cd "$repo" || fail "cannot enter $repo"
	if ! QEMU_BUILD_TEMP=$work "$report" step "build QEMU" "$repo/scripts/qemu-build.sh" --sources "$sources" "$temp"; then
		"$report" record "$label" FAIL "FAIL: scripts/qemu-build.sh failed; the annotation \"build QEMU failed\" holds the end of what it said"
		return 1
	fi
	line="$(find "$qemuDir" -maxdepth 1 -iname '*.dll' | wc -l) DLLs, $(du -sk "$qemuDir" | cut -f1) KiB; $(find "$sources" -maxdepth 1 -type f | wc -l) source archives, $(du -sk "$sources" | cut -f1) KiB"
	if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
		{
			echo "## The QEMU built on this runner"
			echo
			echo "$line"
			echo
			echo '```'
			cat "$qemuDir/PACKAGES.txt"
			echo '```'
		} >> "$GITHUB_STEP_SUMMARY"
	fi
	"$report" record "$label" PASS "PASS: QEMU $(pinned_qemu_version) built from its release tarball: $line"
}

check_qemu() {
	local version program line
	version=$(pinned_qemu_version)
	[ -n "$version" ] || fail "internal/vm/qemupin.go gives no qemuVersion"
	for program in qemu-system-x86_64 qemu-img; do
		[ -f "$qemuDir/$program.exe" ] ||
			fail "no $program.exe in $qemuDir, where the folder the qemu job built is downloaded to; it holds: $(find "$qemuDir" -maxdepth 1 2> /dev/null | head -n 30 | paste -s -d' ')"
		line=$("$qemuDir/$program.exe" --version 2>&1) ||
			fail "$qemuDir/$program.exe --version failed: $(printf '%s' "$line" | tr -d '\r' | tail -n 3)"
		line=$(printf '%s\n' "$line" | tr -d '\r' | sed -n 1p)
		say "$program: $line"
		# QEMU's own build says the version and nothing after it; another
		# build may add its commit in brackets.
		case "$line" in
		"QEMU emulator version $version" | "QEMU emulator version $version "* | "qemu-img version $version" | "qemu-img version $version "*) ;;
		*) fail "$qemuDir/$program.exe is not QEMU $version: it says \"$line\"" ;;
		esac
	done
	say "$(find "$qemuDir" -maxdepth 1 -iname '*.dll' | wc -l) DLLs beside them, $(du -sk "$qemuDir" | cut -f1) KiB in all"
}

fetch_guest() {
	local image
	image=$(find "$temp/guest" -name '*.img.gz' 2> /dev/null | head -n 1)
	[ -n "$image" ] || fail "no .img.gz under $temp/guest: the guest-image job left none"
	"$bin/frostroot.exe" guest fetch --from "$(cygpath -w "$image")"
}

run_scenario() {
	if [ "${1:-}" = --qemu ]; then
		export FROSTROOT_QEMU
		FROSTROOT_QEMU=$(cygpath -w "$qemuDir")
		# Under emulation the guest takes longer than the 10 minutes a
		# PC with a hypervisor is given to answer.
		export FROSTROOT_VM_BOOT_TIMEOUT=${FROSTROOT_VM_BOOT_TIMEOUT:-20m}
		shift
	fi
	[ "$#" -eq 2 ] || fail "scenario needs LABEL NAME"
	export E2E_FROSTROOT=$bin/frostroot.exe
	exec "$report" run "$1" "$2"
}

# missing_dlls DIR prints each DLL that a program or DLL in DIR imports and
# that is neither in DIR nor in Windows' System32, as "FILE imports NAME".
missing_dlls() {
	local file name system32
	system32=$(cygpath -u "${SYSTEMROOT:-C:\\Windows}")/System32
	for file in "$1"/*.exe "$1"/*.dll; do
		python -I "$(cygpath -w "$repo/scripts/pe-imports.py")" "$(cygpath -w "$file")" | tr -d '\r' |
			while IFS= read -r name; do
				case "$name" in
				api-ms-win-* | ext-ms-* | API-MS-WIN-*) continue ;;
				esac
				# Windows' file names ignore case, and so does -e here.
				[ -e "$1/$name" ] || [ -e "$system32/$name" ] || echo "${file##*/} imports $name"
			done
	done
}

qemu_beside() {
	local label="build from the unzipped Windows zip, with its own QEMU" dir=$temp/beside zip status output missing program line
	rm -rf "$dir"
	mkdir -p "$dir/recipe" || fail "cannot make $dir"
	zip=$temp/zip/frostroot-windows-amd64.zip
	if [ ! -f "$zip" ]; then
		"$report" record "$label" FAIL "no $zip: the windows-zip job made none"
		return 1
	fi
	# Unzipped as a person's PowerShell does it, into an empty directory.
	if ! powershell.exe -NoProfile -NonInteractive -Command "Expand-Archive -LiteralPath '$(cygpath -w "$zip")' -DestinationPath '$(cygpath -w "$dir/unzipped")'"; then
		"$report" record "$label" FAIL "Expand-Archive could not unzip $zip"
		return 1
	fi
	say "the zip holds $(find "$dir/unzipped" -type f | wc -l) files, $(du -sk "$dir/unzipped" | cut -f1) KiB unzipped"
	unset FROSTROOT_QEMU
	# A DLL the zip lacks stops a program before it says a word, so the
	# import tables name it first.
	missing=$(missing_dlls "$dir/unzipped/qemu")
	if [ -n "$missing" ]; then
		mapfile -t lines <<< "$missing"
		"$report" record "$label" FAIL "FAIL: the zip's qemu folder lacks DLLs its programs import" "${lines[@]}"
		return 1
	fi
	for program in qemu-system-x86_64 qemu-img; do
		if ! line=$("$dir/unzipped/qemu/$program.exe" --version 2>&1); then
			"$report" record "$label" FAIL "FAIL: the zip's qemu/$program.exe --version failed: $(printf '%s' "$line" | tr -d '\r' | tail -n 3)"
			return 1
		fi
		line=$(printf '%s\n' "$line" | tr -d '\r' | sed -n 1p)
		say "$program: $line"
	done
	# Nowhere else frostroot.exe looks may hold a QEMU, or the build would
	# prove nothing of the folder beside it.
	if command -v qemu-system-x86_64.exe > /dev/null 2>&1 || [ -e "/c/Program Files/qemu/qemu-system-x86_64.exe" ]; then
		"$report" record "$label" FAIL "a QEMU is on PATH or in C:\\Program Files\\qemu too, so this build would not show that the one beside frostroot.exe is found"
		return 1
	fi
	cat > "$dir/recipe/frostroot.toml" << 'EOF'
[image]
name = "e2e-beside"
release = "24.04"
arch = "amd64"

[user]
name = "student"
sudo = true

[wsl]
systemd = true
default_user = "student"

[locale]
lang = "en_US.UTF-8"
timezone = "UTC"

[packages]
include = ["git"]
EOF
	output=$dir/recipe/dist/e2e-beside-ubuntu-24.04-amd64.tar.gz
	say "the zip's frostroot.exe build in $dir/recipe, QEMU only in $dir/unzipped/qemu"
	(cd "$dir/recipe" && FROSTROOT_VM_BOOT_TIMEOUT=20m "$dir/unzipped/frostroot.exe" build --plain) < /dev/null > "$dir/build.out" 2> "$dir/build.err"
	status=$?
	tail -n 20 "$dir/build.err"
	mkdir -p "$E2E_CI_OUT/files/qemu-beside"
	cp "$dir/build.out" "$dir/build.err" "$E2E_CI_OUT/files/qemu-beside/"
	if [ "$status" -eq 0 ] && [ -s "$output" ] && [ -s "$dir/recipe/frostroot.lock" ]; then
		"$report" record "$label" PASS "PASS: built $(basename "$output"), $(sha256sum "$output" | cut -d' ' -f1), with the zip's frostroot.exe and QEMU found in its qemu folder, FROSTROOT_QEMU unset"
		return 0
	fi
	mapfile -t lines < <(tail -n 8 "$dir/build.err" | tr -d '\r')
	"$report" record "$label" FAIL "FAIL: frostroot.exe build exited $status; the tarball is $([ -s "$output" ] && echo there || echo missing)" "${lines[@]}"
}

import_boot() {
	local wsl=1 why="" status release tarball label worst=0
	wsl.exe --status > "$temp/wsl-status.txt" 2>&1
	status=$?
	tr -d '\0\r' < "$temp/wsl-status.txt" | head -n 20
	if [ "$status" -ne 0 ]; then
		wsl=0
		why="wsl.exe --status exited $status"
	fi
	if [ ! -f "$(cygpath -u "${SYSTEMROOT:-C:\\Windows}")/System32/wslapi.dll" ]; then
		wsl=0
		why="${why:+$why; }there is no wslapi.dll in System32"
	fi
	if [ "$wsl" = 1 ]; then
		# No nested virtualization on a hosted runner, so no WSL 2: the
		# imports are made WSL 1 distributions, as on the Windows 10 1809
		# machines import is for. A guess about the runner, said here.
		wsl.exe --set-default-version 1 > "$temp/wsl-version.txt" 2>&1 ||
			echo "::warning title=wsl --set-default-version 1 failed::$(tr -d '\0\r' < "$temp/wsl-version.txt" | tr '\n' ' ')"
	else
		echo "::warning title=import-boot NOT RUN on this runner::$why"
	fi
	for release in 24.04 26.04; do
		label="import-boot E2E_TARBALL=capture-roundtrip $release"
		tarball=$temp/tarballs/e2e-tarball-$release/e2e-capture-ubuntu-$release-amd64.tar.gz
		if [ ! -f "$tarball" ]; then
			"$report" record "$label" FAIL "no tarball to import: capture-roundtrip E2E_RELEASE=$release did not pass, so it uploaded none" || worst=1
			continue
		fi
		if [ "$wsl" = 1 ]; then
			E2E_TARBALL=$tarball E2E_FROSTROOT_WINDOWS=$bin/frostroot.exe E2E_IMPORT_NAME=frostroot-e2e-import-${release//./} \
				"$report" run "$label" import-boot || worst=1
		else
			E2E_TARBALL=$tarball E2E_FROSTROOT_WINDOWS=$bin/frostroot.exe E2E_IMPORT_NAME=frostroot-e2e-import-${release//./} \
				"$report" run --allow-skip "WSL is not on this runner ($why)" "$label" import-boot || worst=1
		fi
	done
	return "$worst"
}

setup_failed() {
	[ "$#" -eq 2 ] || fail "setup-failed needs LABEL OUTCOMES"
	if [ -n "$(ls "$E2E_CI_OUT/results" 2> /dev/null)" ]; then
		return 0
	fi
	"$report" record "$1" FAIL "the job failed before the scenario reported: $2; the first failed step's annotation says why"
	return 0
}

gather() {
	local logs file dest=$E2E_CI_OUT/files/localappdata-logs
	logs=$(cygpath -u "${LOCALAPPDATA:-}")/frostroot/logs
	[ -d "$logs" ] || return 0
	while IFS= read -r -d '' file; do
		mkdir -p "$dest/$(dirname "${file#"$logs"/}")"
		cp "$file" "$dest/${file#"$logs"/}"
	done < <(find "$logs" -type f -size -1024k -print0 2> /dev/null)
	# A job's log and its artifacts are not always within reach, and a
	# guest that did not start says why only on its console: the end of
	# each of the newest logs goes out as an annotation too.
	find "$logs" -type f -printf '%T@ %p
' 2> /dev/null | sort -rn | head -n 4 | cut -d' ' -f2- |
		while IFS= read -r file; do
			printf '::warning title=%s::%s
' "the end of ${file#"$logs"/}" 				"$(tail -c 6000 "$file" | tr -d '
' | tail -n 45 | sed -e 's/%/%25/g' | awk 'BEGIN { ORS = "%0A" } { print }')"
		done
	return 0
}

case "${1:-}" in
binaries) "$report" step "build the binaries" "$0" _binaries ;;
_binaries) build_binaries ;;
qemu-build) build_qemu ;;
qemu) "$report" step "the QEMU the qemu job built" "$0" _qemu ;;
_qemu) check_qemu ;;
guest) "$report" step "guest fetch --from" "$0" _guest ;;
_guest) fetch_guest ;;
scenario)
	shift
	run_scenario "$@"
	;;
qemu-beside) qemu_beside ;;
import-boot) import_boot ;;
setup-failed)
	shift
	setup_failed "$@"
	;;
gather) gather ;;
*)
	sed -n '2,/^set /{/^#/s/^# \{0,1\}//p}' "$0" >&2
	exit 2
	;;
esac
