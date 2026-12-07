#!/usr/bin/env bash
# The checks CONTRIBUTING.md asks for before a push, as one command. CI runs
# its unit and vulnerability jobs through this script, so a clean run here is
# a clean run there. CI's lint job uses the golangci-lint action instead, at
# the version this script reads out of .github/workflows/ci.yml.
#
# usage: scripts/check.sh [--only STEPS] [--skip STEPS] [-- GO-TEST-ARGS...]
#
#   STEPS is a comma-separated list of:
#     fmt vet test windows windows-test shellcheck lint vuln fuzz
#   The default runs every step but vuln, which needs the network and can
#   turn red on any day a vulnerability is disclosed, so it runs when asked;
#   fuzz, which runs every fuzz target for FROSTROOT_FUZZTIME (10s by
#   default) each, their seed corpora running with the test step anyway;
#   and windows-test, which runs go test ./..., without -race, where go env
#   GOOS is windows, and fails anywhere else, saying so.
#   GO-TEST-ARGS replace ./... for the test and windows-test steps:
#     scripts/check.sh --only test -- -run TestInsecure ./internal/cli/
#
# Every step runs even when an earlier one fails, and the summary names the
# ones that failed. On a Windows checkout, run this through scripts/wsl.sh
# (Git Bash) or scripts/wsl.ps1 (PowerShell): the toolchain lives in WSL.
set -uo pipefail

cd "$(dirname "$0")/.." || exit 2

allSteps=(fmt vet test windows windows-test shellcheck lint vuln fuzz)
defaultSteps=(fmt vet test windows shellcheck lint)
# Bump together with release.yml, which installs the same version.
govulncheckVersion=v1.8.0

usage() {
	sed -n '2,/^set /{/^#/s/^# \{0,1\}//p}' "$0"
}

selected=("${defaultSteps[@]}")
skipped=()
testArgs=()
while [ "$#" -gt 0 ]; do
	case "$1" in
	--only | --skip)
		if [ "$#" -lt 2 ]; then
			usage >&2
			exit 2
		fi
		if [ "$1" = --only ]; then
			IFS=, read -r -a selected <<< "$2"
		else
			IFS=, read -r -a skipped <<< "$2"
		fi
		shift 2
		;;
	--only=*) IFS=, read -r -a selected <<< "${1#--only=}" && shift ;;
	--skip=*) IFS=, read -r -a skipped <<< "${1#--skip=}" && shift ;;
	-h | --help)
		usage
		exit 0
		;;
	--)
		shift
		testArgs=("$@")
		break
		;;
	*)
		echo "scripts/check.sh: unknown argument \"$1\"; go test arguments go after --" >&2
		exit 2
		;;
	esac
done

contains() { # WORD LIST...
	local word=$1 item
	shift
	for item in "$@"; do
		[ "$item" = "$word" ] && return 0
	done
	return 1
}

for step in "${selected[@]}" "${skipped[@]}"; do
	if ! contains "$step" "${allSteps[@]}"; then
		echo "scripts/check.sh: no step \"$step\"; the steps are: ${allSteps[*]}" >&2
		exit 2
	fi
done

if ! command -v go > /dev/null 2>&1; then
	echo "scripts/check.sh: go is not on PATH." >&2
	case "$(uname -s)" in
	MINGW* | MSYS* | CYGWIN*) echo "On Windows the toolchain is in WSL: scripts/wsl.sh scripts/check.sh" >&2 ;;
	esac
	exit 2
fi
# go install puts golangci-lint and govulncheck here, and no profile adds it.
PATH="$PATH:$(go env GOPATH)/bin"

begin() {
	if [ -n "${GITHUB_ACTIONS:-}" ]; then echo "::group::$1"; else echo "=== $1"; fi
}

end() {
	if [ -n "${GITHUB_ACTIONS:-}" ]; then echo "::endgroup::"; fi
}

step_fmt() {
	# The files git would commit, rather than ".": a checkout can hold other
	# checkouts (.claude/worktrees here), and gofmt would walk into them.
	local files=() file
	if git rev-parse --git-dir > /dev/null 2>&1; then
		while IFS= read -r file; do
			[ -f "$file" ] && files+=("$file")
		done < <(git ls-files --cached --others --exclude-standard -- '*.go')
	else
		while IFS= read -r file; do
			files+=("$file")
		done < <(find . -name '*.go' -not -path './.*')
	fi
	local unformatted
	unformatted=$(gofmt -l "${files[@]}") || return 1
	if [ -n "$unformatted" ]; then
		echo "These files need gofmt -w:"
		echo "$unformatted"
		return 1
	fi
	echo "${#files[@]} files formatted"
}

step_vet() {
	# The integration tests compile only with their tag; vet both ways so a
	# change that breaks them is caught without running them.
	go vet ./... && go vet -tags=integration ./...
}

step_test() {
	if [ "${#testArgs[@]}" -eq 0 ]; then
		go test -race ./...
	else
		go test -race "${testArgs[@]}"
	fi
}

step_fuzz() {
	# Every fuzz target, one at a time: go test fuzzes one target of one
	# package per run. A crasher is written under the package's
	# testdata/fuzz, where every go test then runs it as a seed: commit it
	# with the fix.
	local fuzztime=${FROSTROOT_FUZZTIME:-10s} file target status=0
	while IFS= read -r file; do
		while IFS= read -r target; do
			echo "$(dirname "$file") $target"
			go test -run='^$' -fuzz="^${target}\$" -fuzztime="$fuzztime" "./$(dirname "$file")" || status=1
		done < <(sed -n 's/^func \(Fuzz[A-Za-z0-9_]*\)(f \*testing\.F) {$/\1/p' "$file")
	done < <(grep -rl --include='*_test.go' '^func Fuzz' internal | sort)
	return $status
}

step_windows() {
	# The module must still compile off Linux: the CLI explains on Windows
	# that the build needs WSL, which it cannot do if it does not compile,
	# and import runs there, calling wslapi.dll from code only a Windows
	# build compiles. vet reads that code too, and the Windows-only tests
	# with it, which no step here can run.
	GOOS=windows go build ./... && GOOS=windows go vet ./...
}

step_windows_test() {
	# The unit tests on Windows itself, where Go is Windows' own: the
	# windows step compiles them but runs none. Without -race, which on
	# Windows needs cgo and a C compiler. Anywhere else the step fails, as
	# the lint and shellcheck steps do without their tools: a step that
	# passed there would report tests nobody ran.
	local goos
	goos=$(go env GOOS) || return 1
	if [ "$goos" != windows ]; then
		echo "windows-test runs only where go env GOOS is windows, and here it is $goos; elsewhere, cross-compile the test binaries and run them on Windows, as AGENTS.md's \"On a Windows checkout\" says"
		return 1
	fi
	local output status
	output=$(mktemp) || return 1
	if [ "${#testArgs[@]}" -eq 0 ]; then
		go test ./...
	else
		go test "${testArgs[@]}"
	fi 2>&1 | tee "$output"
	status=${PIPESTATUS[0]}
	if [ "$status" -ne 0 ] && [ "${GITHUB_ACTIONS:-}" = true ]; then
		annotate_test_failures "$output"
	fi
	rm -f "$output"
	return "$status"
}

# annotate_test_failures FILE says what failed in go test's output in FILE
# as GitHub Actions error annotations: each failing test with what it
# printed, a panic with its first lines, and the packages that failed. A
# job's log is not always within reach, on a network that resets the
# connection to where GitHub keeps logs for one, and an annotation is read
# from the pull request's page and from the API. GitHub shows ten of a
# step's, so this writes at most nine, the packages last.
annotate_test_failures() {
	awk '
		function flush(   text) {
			if (title != "" && written < 8) {
				text = substr(body, 1, 3000)
				gsub(/%/, "%25", text)
				gsub(/\r/, "", text)
				gsub(/\n/, "%0A", text)
				printf "::error title=%s::%s\n", title, text
				written++
			}
			title = ""
			lines = 0
		}
		/^--- FAIL: / { flush(); title = $3; body = $0; next }
		/^panic: / { flush(); title = "panic"; body = $0; next }
		/^FAIL[ \t]/ {
			flush()
			packages = packages (packages == "" ? "" : "%0A") $0
			next
		}
		title == "panic" && lines < 40 { body = body "\n" $0; lines++; next }
		title != "" && title != "panic" && /^[ \t]/ { body = body "\n" $0; next }
		{ flush() }
		END {
			flush()
			if (packages != "") {
				printf "::error title=packages that failed::%s\n", packages
			}
		}
	' "$1"
}

step_shellcheck() {
	# Every shell script under scripts/, the e2e scenarios among them. The
	# hooks and scripts the builder renders are not files here: a unit test
	# in internal/builder runs shellcheck over them, and the test step runs
	# it whenever shellcheck is installed. Missing, it fails this step, as
	# golangci-lint fails lint: a step that passed without its tool would
	# report a check nobody ran.
	if ! command -v shellcheck > /dev/null 2>&1; then
		echo "shellcheck is not installed; CI installs Ubuntu's:"
		echo "  sudo apt-get install shellcheck"
		return 1
	fi
	local files=() file
	if git rev-parse --git-dir > /dev/null 2>&1; then
		while IFS= read -r file; do
			[ -f "$file" ] && files+=("$file")
		done < <(git ls-files --cached --others --exclude-standard -- 'scripts/*.sh')
	else
		while IFS= read -r file; do
			files+=("$file")
		done < <(find scripts -name '*.sh' | sort)
	fi
	shellcheck --version | sed -n 's/^version: /shellcheck /p'
	# --norc, so that a shellcheckrc in someone's home cannot change the
	# findings; --external-sources follows each scenario's source directive
	# into lib.sh, whose paths are relative to the root this runs from.
	shellcheck --norc --external-sources "${files[@]}" || return 1
	echo "${#files[@]} scripts checked"
}

step_lint() {
	local want have
	want=$(sed -n 's/^ *version: v\([0-9][0-9.]*\)$/\1/p' .github/workflows/ci.yml | head -1)
	if ! command -v golangci-lint > /dev/null 2>&1; then
		echo "golangci-lint is not installed; CI uses v$want:"
		echo "  go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v$want"
		return 1
	fi
	have=$(golangci-lint version 2> /dev/null | sed -n 's/.*version \([0-9][0-9.]*\).*/\1/p' | head -1)
	if [ -n "$want" ] && [ "$have" != "$want" ]; then
		echo "note: golangci-lint $have here and v$want in CI, so the findings may differ"
	fi
	golangci-lint run ./...
}

step_vuln() {
	# The toolchain decides which standard-library vulnerabilities are
	# reachable, so this is only meaningful on the toolchain go.mod pins,
	# which is the one CI and the release build with. When go.mod said
	# 1.24.2, govulncheck reported 32 reachable vulnerabilities in the
	# packages this project's security rests on (crypto/x509, crypto/tls,
	# net/http) and nothing was looking. GOTOOLCHAIN makes go use the pinned
	# toolchain, downloading it if this host has another.
	local pinned running
	pinned=$(sed -n 's/^go \([0-9.]*\)$/\1/p' go.mod)
	running=$(GOTOOLCHAIN="go$pinned" go env GOVERSION) || return 1
	echo "go.mod pins go$pinned; running $running"
	if [ "go$pinned" != "$running" ]; then
		echo "the toolchain is not the pinned one"
		return 1
	fi
	GOTOOLCHAIN="go$pinned" go run "golang.org/x/vuln/cmd/govulncheck@$govulncheckVersion" ./...
}

ran=()
failed=()
for step in "${allSteps[@]}"; do
	contains "$step" "${selected[@]}" || continue
	if [ "${#skipped[@]}" -gt 0 ] && contains "$step" "${skipped[@]}"; then
		continue
	fi
	begin "$step"
	started=$(date +%s)
	if "step_${step//-/_}"; then
		result=ok
	else
		result=FAILED
		failed+=("$step")
	fi
	end
	ran+=("$step")
	echo "--- $step: $result ($(($(date +%s) - started)) s)"
done

if [ "${#ran[@]}" -eq 0 ]; then
	echo "scripts/check.sh: nothing to run" >&2
	exit 2
fi
if [ "${#failed[@]}" -gt 0 ]; then
	echo "FAILED: ${failed[*]} (of: ${ran[*]})"
	if [ -n "${GITHUB_ACTIONS:-}" ]; then
		for step in "${failed[@]}"; do
			echo "::error title=scripts/check.sh::the $step step failed"
		done
	fi
	exit 1
fi
echo "ok: ${ran[*]}"
