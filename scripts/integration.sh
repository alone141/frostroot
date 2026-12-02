#!/usr/bin/env bash
# The integration tests, run the way CI's integration job runs them: every
# package that has one, real mmdebstrap and apt, real mkosi and dnf, and two
# checks on the log that a green summary alone cannot give.
#
# usage: scripts/integration.sh [GO-TEST-ARGS...]
#
#   With no arguments every integration test runs (six real Ubuntu
#   bootstraps, one of them with a signed repository of its own on loopback,
#   four real Fedora builds, two of them offline, two disk tools trees, one
#   of them offline, and the real index of every release: 15 to 20 minutes),
#   and the run fails unless each
#   test CI requires was seen to pass. Arguments replace ./..., e.g.
#   -run TestIntegrationPython ./internal/builder/; a subset cannot prove the
#   list, so only the skip check applies then.
#
#   The disk integration tests, TestIntegrationResoluteDisk and
#   TestIntegrationDiskOfflineRebuild, build a whole 26.04 disk image with
#   the kernel and its firmware, 1.4 GB of it, and the second vendors it and
#   rebuilds it twice; they run only with FROSTROOT_INTEGRATION_DISK=1, and
#   are not required, so CI never runs them (the owner's choice):
#     FROSTROOT_INTEGRATION_DISK=1 scripts/integration.sh -run 'TestIntegration.*Disk' ./internal/builder/
#   They need the host's e2fsprogs, util-linux, dosfstools and mtools too,
#   which read the disk back.
#
# Needs Linux, mmdebstrap, ubuntu-keyring, gpg, mkosi 20.2 with dnf, rpm,
# createrepo_c and bubblewrap (Ubuntu 24.04's), uidmap unless root, the
# network, and user namespaces or root. The log goes to $FROSTROOT_INTEGRATION_LOG, by default
# /var/tmp/frostroot-integration-<uid>.log. $FROSTROOT_INTEGRATION_TIMEOUT
# is go test's -timeout, 40m by default: plenty on a CI runner, which takes
# about twelve minutes, and not always on a slow link or a busy machine,
# where one bootstrap has taken twenty.
set -uo pipefail

cd "$(dirname "$0")/.." || exit 2

# Every name here must appear as a pass in a full run. The defect this list
# was made for was a test nobody ran, which is indistinguishable from a test
# that passed unless something insists on seeing it: CI once named
# ./internal/builder/ alone, and the integration tests of internal/form and
# internal/index had never run, though the README said they did. A test
# renamed or moved fails the run and is meant to, because the list is how the
# run knows what it is for.
requiredTests=(
	TestIntegrationNobleTiny
	TestIntegrationResoluteTiny
	TestIntegrationOfflineRebuild
	TestIntegrationPython
	TestIntegrationCatalogExistsInEveryRelease
	TestIntegrationOpenEveryRelease
	TestIntegrationHostThatCannotMountFailsFast
	TestIntegrationFedoraTiny
	TestIntegrationFedoraOfflineRebuild
	TestIntegrationFedoraCatalogExistsInEveryRelease
	TestIntegrationDiskToolsTree
	TestIntegrationSourceFromALocalRepository
)

# skipUnlessMmdebstrapAvailable and skipUnlessFedoraToolsAvailable skip when
# one of these is missing, and a skip reads exactly like a pass in the
# summary, so the prerequisites are checked here first and the log is
# searched for the skip messages after.
if ! command -v go > /dev/null 2>&1; then
	echo "scripts/integration.sh: go is not on PATH; on Windows run it through scripts/wsl.sh" >&2
	exit 2
fi
command -v mmdebstrap > /dev/null || {
	echo "mmdebstrap is not installed: sudo apt install mmdebstrap"
	exit 1
}
test -e /usr/share/keyrings/ubuntu-archive-keyring.gpg || {
	echo "the Ubuntu archive keyring is not installed: sudo apt install ubuntu-keyring"
	exit 1
}
# TestIntegrationSourceFromALocalRepository signs its repository with gpg.
command -v gpg > /dev/null || {
	echo "gpg is not installed: sudo apt install gpg"
	exit 1
}
# Fedora's preflight names anything else missing, and its version, in the
# skip message the log is searched for.
command -v mkosi > /dev/null || {
	echo "mkosi is not installed: sudo apt install mkosi dnf rpm createrepo-c bubblewrap uidmap"
	exit 1
}

log=${FROSTROOT_INTEGRATION_LOG:-/var/tmp/frostroot-integration-$(id -u).log}
testArgs=("$@")
full=0
if [ "${#testArgs[@]}" -eq 0 ]; then
	testArgs=(./...)
	full=1
fi

# No -race: these tests spend their time in mmdebstrap and apt, not in Go,
# and scripts/check.sh already runs the race detector over the same
# packages. The default 10m timeout is not enough for five real bootstraps.
timeout=${FROSTROOT_INTEGRATION_TIMEOUT:-40m}
go test -tags=integration -timeout "$timeout" -v "${testArgs[@]}" 2>&1 | tee "$log"
status=${PIPESTATUS[0]}

# Only the reasons skipUnlessMmdebstrapAvailable,
# skipUnlessFedoraToolsAvailable and skipUnlessDiskToolsAvailable give, not
# any skip:
# TestIntegrationUnreachableWorkRootFailsFast skips as root on purpose,
# because root mode has no user namespace to make unreachable, and that is a
# fact about the host rather than a run that did nothing.
skipReasons="needs Linux|mmdebstrap not installed|ubuntu-keyring not installed|gpg not installed|Fedora's build tools are not available|bubblewrap not installed"
if grep -qE -- "$skipReasons" "$log"; then
	echo "The integration tests skipped for want of a prerequisite:"
	grep -E -- "$skipReasons" "$log"
	status=1
fi
if grep -q -- "panic: test timed out after" "$log"; then
	echo "go test ran out of time ($timeout); on a slow link or a busy machine, set FROSTROOT_INTEGRATION_TIMEOUT, e.g. to 90m"
fi

if [ "$full" -eq 1 ]; then
	echo "=== every required integration test passed?"
	for name in "${requiredTests[@]}"; do
		if grep -qE -- "^--- PASS: $name " "$log"; then
			echo "ok        $name"
		else
			echo "MISSING   $name did not run to a pass"
			status=1
		fi
	done
fi
echo "log: $log"
exit "$status"
