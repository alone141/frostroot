#!/usr/bin/env bash
# The Windows jobs of .github/workflows/e2e.yml, in Git Bash on a hosted
# runner: what each step does, here rather than in the workflow, so that
# it can be read, shellchecked and run by hand on a Windows machine with
# RUNNER_TEMP naming a scratch directory.
#
# usage: scripts/e2e/ci-windows.sh binaries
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
#   qemu          QEMU 11.1.0 for Windows, the installer README's "On
#                 Windows" names, checked against the SHA-512 pinned below
#                 and unpacked with 7-Zip into $RUNNER_TEMP/qemu
#   guest         frostroot.exe guest fetch --from the .img.gz the
#                 guest-image job built, under $RUNNER_TEMP/guest
#   scenario      scripts/e2e/ci-report.sh run LABEL NAME with
#                 E2E_FROSTROOT naming frostroot.exe, and with --qemu
#                 FROSTROOT_QEMU naming $RUNNER_TEMP/qemu
#   qemu-beside   one small online build by frostroot.exe with QEMU only in
#                 a qemu folder beside it and FROSTROOT_QEMU unset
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

# QEMU 11.1.0 for 64-bit Windows, the build qemu.weilnetz.de's history
# calls "2026-08-11: New QEMU installer (11.1.0)", in its 2026/ folder (the
# top level holds 12.0 release candidates). The SHA-512 is the one the site
# publishes beside it, https://qemu.weilnetz.de/w64/2026/qemu-w64-setup-20260811.sha512,
# as read on 2026-12-08:
#   5bcf9eed634e8575a37b74f445af41a2fe4106da512d0c30c368301d4c105037fdfab40a5287367a28a957624cddebbc8c07e16c88ab6634f554cdf3d16bf543  qemu-w64-setup-20260811.exe
# The installer is checked against this pin, and the site's file against it
# too, so that a file replaced there is noticed rather than trusted.
qemuInstaller=qemu-w64-setup-20260811.exe
qemuURL=https://qemu.weilnetz.de/w64/2026/$qemuInstaller
qemuSHA512=5bcf9eed634e8575a37b74f445af41a2fe4106da512d0c30c368301d4c105037fdfab40a5287367a28a957624cddebbc8c07e16c88ab6634f554cdf3d16bf543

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

install_qemu() {
	local download=$temp/qemu-download sevenZip published actual
	mkdir -p "$download" || fail "cannot make $download"
	curl -fsSL --retry 3 -o "$download/$qemuInstaller" "$qemuURL" || fail "could not download $qemuURL"
	curl -fsSL --retry 3 -o "$download/${qemuInstaller%.exe}.sha512" "${qemuURL%.exe}.sha512" || fail "could not download ${qemuURL%.exe}.sha512"
	published=$(cut -d' ' -f1 "$download/${qemuInstaller%.exe}.sha512" | tr -d '\r')
	[ "$published" = "$qemuSHA512" ] || fail "the site's ${qemuInstaller%.exe}.sha512 says $published, not the $qemuSHA512 pinned here"
	actual=$(sha512sum "$download/$qemuInstaller" | cut -d' ' -f1)
	[ "$actual" = "$qemuSHA512" ] || fail "$qemuInstaller has SHA-512 $actual, not the $qemuSHA512 pinned here"
	say "$qemuInstaller: SHA-512 as pinned, $(wc -c < "$download/$qemuInstaller") bytes"
	sevenZip=$(command -v 7z || true)
	[ -n "$sevenZip" ] || sevenZip="/c/Program Files/7-Zip/7z.exe"
	[ -x "$sevenZip" ] || fail "no 7-Zip on PATH or in C:\\Program Files\\7-Zip"
	"$sevenZip" x -y "-o$(cygpath -w "$qemuDir")" "$(cygpath -w "$download/$qemuInstaller")" > "$download/7z.log" ||
		fail "7-Zip could not unpack $qemuInstaller: $(tail -n 5 "$download/7z.log")"
	if [ ! -f "$qemuDir/qemu-system-x86_64.exe" ]; then
		fail "no qemu-system-x86_64.exe at the top of what 7-Zip unpacked; it holds $(find "$qemuDir" -maxdepth 2 -name 'qemu-system-x86_64*' | head -n 3)"
	fi
	"$qemuDir/qemu-system-x86_64.exe" --version | tr -d '\r' | head -n 1 > "$download/version.txt"
	cat "$download/version.txt"
	grep -q 'version 11\.1\.0' "$download/version.txt" || fail "this QEMU is not 11.1.0"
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

qemu_beside() {
	local label="build with QEMU beside frostroot.exe" dir=$temp/beside status output
	rm -rf "$dir"
	mkdir -p "$dir/recipe" || fail "cannot make $dir"
	cp "$bin/frostroot.exe" "$bin/frostroot-linux-amd64" "$dir/" || fail "cannot copy the binaries"
	cp -R "$qemuDir" "$dir/qemu" || fail "cannot copy QEMU beside them"
	unset FROSTROOT_QEMU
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
	say "frostroot.exe build in $dir/recipe, QEMU only in $dir/qemu"
	(cd "$dir/recipe" && FROSTROOT_VM_BOOT_TIMEOUT=20m "$dir/frostroot.exe" build --plain) < /dev/null > "$dir/build.out" 2> "$dir/build.err"
	status=$?
	tail -n 20 "$dir/build.err"
	mkdir -p "$E2E_CI_OUT/files/qemu-beside"
	cp "$dir/build.out" "$dir/build.err" "$E2E_CI_OUT/files/qemu-beside/"
	if [ "$status" -eq 0 ] && [ -s "$output" ] && [ -s "$dir/recipe/frostroot.lock" ]; then
		"$report" record "$label" PASS "PASS: built $(basename "$output"), $(sha256sum "$output" | cut -d' ' -f1), with QEMU found in the qemu folder beside frostroot.exe and FROSTROOT_QEMU unset"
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
' "the end of ${file#"$logs"/}" 				"$(tail -c 6000 "$file" | tr -d '' | tail -n 45 | sed -e 's/%/%25/g' | awk 'BEGIN { ORS = "%0A" } { print }')"
		done
	return 0
}

case "${1:-}" in
binaries) "$report" step "build the binaries" "$0" _binaries ;;
_binaries) build_binaries ;;
qemu) "$report" step "install QEMU 11.1.0" "$0" _qemu ;;
_qemu) install_qemu ;;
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
