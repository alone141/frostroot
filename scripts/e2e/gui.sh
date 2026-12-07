#!/usr/bin/env bash
# proves: frostroot gui --no-browser, driven through its API with curl, makes an image, builds it, vendors it and rebuilds it offline twice, byte-identical; the recipe is the one init --plain writes from the same answers, and a command-line offline build of the same lock and pool writes the same tarball and leaves the lock as it was
# needs: the network, mmdebstrap, ubuntu-keyring, user namespaces, curl, python3
# takes: about 40 minutes: an online build, vendor and two offline builds through the server, one offline build on the command line
#
# The GUI runs the commands' own bodies in its own process, so what a page
# makes must be what the command line makes from the same answers. This is
# checked where it can be byte for byte: the recipe, written by the server
# from the answers a page sends and by init --plain from the same answers
# on standard input, and the tarball, which an offline build of one lock and
# one pool writes the same through the server and on the command line. An
# online build through the server and one on the command line are not
# compared: each freezes the archive at the instant it runs.
#
# The server is started as a person on a build machine without a desktop
# starts it: --no-browser, with the address and its token read from
# gui.json, which it writes to $XDG_RUNTIME_DIR. Every request carries the
# cookie the token is swapped for, and every POST the server's own Origin,
# as its page's do. Ubuntu and a tarball only.
# shellcheck source=scripts/e2e/lib.sh
source "$(dirname "$0")/lib.sh"

e2e_begin gui
e2e_require_ubuntu
e2e_require_wsl_target
e2e_require_bootstrap
e2e_require curl python3
e2e_build_frostroot

name=e2e-gui
runtime=$LAB/run
data=$LAB/data
image=$data/frostroot/images/$name
cookies=$LAB/cookies.txt
tarballName=$(e2e_tarball "$name")
mkdir -p "$runtime" "$data" && chmod 700 "$runtime"

# json_get FILE KEY... prints the value at KEY... in the JSON in FILE: a
# string as it is, true or false, a number, or nothing when it is absent.
json_get() {
	python3 -I -c '
import json, sys
value = json.load(open(sys.argv[1]))
for key in sys.argv[2:]:
    value = value.get(key) if isinstance(value, dict) else None
if isinstance(value, bool):
    print("true" if value else "false")
elif value is not None:
    print(value)
' "$@"
}

# api METHOD PATH [BODY] asks the server, with the session's cookie and, for
# a POST, the server's own Origin. The body of the answer goes to
# $LAB/api.json and its status to $apiStatus.
api() {
	local method=$1 path=$2 body=${3:-}
	local args=(-s -b "$cookies" -o "$LAB/api.json" -w '%{http_code}' -X "$method")
	if [ "$method" = POST ]; then
		args+=(-H "Origin: $base" -H 'Content-Type: application/json' --data-binary "$body")
	fi
	apiStatus=$(curl "${args[@]}" "$base$path")
}

# wait_for_job LABEL waits for the job the server runs to end, polling
# /api/job, and keeps its last answer in $LAB/LABEL.job.json. It prints the
# state the job ended in.
wait_for_job() {
	local label=$1 state="" started
	started=$(date +%s)
	while :; do
		api GET /api/job
		cp "$LAB/api.json" "$LAB/$label.job.json"
		state=$(json_get "$LAB/$label.job.json" state)
		case "$state" in
		succeeded | failed) break ;;
		esac
		if [ $(($(date +%s) - started)) -gt "${E2E_GUI_JOB_TIMEOUT:-5400}" ]; then
			state=timeout
			break
		fi
		sleep 10
	done
	echo "--- $label: $state after $(($(date +%s) - started)) s (the job: $LAB/$label.job.json)"
	printf '%s' "$state" > "$LAB/$label.state"
}

# run_job LABEL PATH BODY starts a job and waits for it, and ends the
# scenario unless it succeeded: every check after it needs what it made.
run_job() {
	local label=$1 path=$2 body=$3
	api POST "$path" "$body"
	cp "$LAB/api.json" "$LAB/$label.start.json"
	if [ "$apiStatus" != 202 ]; then
		e2e_abort "POST $path answered $apiStatus: $(cat "$LAB/$label.start.json")"
	fi
	wait_for_job "$label"
	if [ "$(cat "$LAB/$label.state")" != succeeded ]; then
		e2e_abort "$label did not succeed: $(cat "$LAB/$label.job.json")"
	fi
}

# The server, as it is started on a machine without a browser.
XDG_RUNTIME_DIR=$runtime XDG_DATA_HOME=$data "$FROSTROOT" gui --no-browser > "$LAB/gui.out" 2> "$LAB/gui.err" &
guiPID=$!
trap 'kill "$guiPID" 2> /dev/null' EXIT
for _ in $(seq 60); do
	[ -s "$runtime/frostroot-gui.json" ] && break
	sleep 1
done
url=$(json_get "$runtime/frostroot-gui.json" url 2> /dev/null)
if [ -z "$url" ]; then
	e2e_abort "frostroot gui wrote no address to $runtime/frostroot-gui.json; see $LAB/gui.err"
fi
base=${url%%/\?*}
e2e_check "gui.json's address is the one --no-browser printed" e2e_has_line "$LAB/gui.out" "$url"

swap=$(curl -s -c "$cookies" -o /dev/null -w '%{http_code}' "$url")
e2e_check "the token is swapped for a cookie (303)" test "$swap" = 303
refused=$(curl -s -o /dev/null -w '%{http_code}' "$base/api/images")
e2e_check "a request without the cookie is refused (403)" test "$refused" = 403
curl -s -b "$cookies" -D "$LAB/page.headers" -o "$LAB/page.html" "$base/"
e2e_check "the page is served with the policy" e2e_contains "$LAB/page.headers" "Content-Security-Policy: default-src 'self'"
e2e_check "the page loads its script from the server" e2e_contains "$LAB/page.html" 'src="/frostroot.js"'
curl -s -b "$cookies" -o "$LAB/frostroot.js" "$base/frostroot.js"
e2e_check "the script is served" e2e_contains "$LAB/frostroot.js" '"use strict"'

# The answers, as a page sends them, and as init --plain takes them in the
# order internal/cli/init_test.go lists its questions: name, release, user,
# sudo, timezone, locale, systemd, catalog sources, PPAs, packages, other
# packages, Python packages, certificates, and whether to write.
answers=$(printf '{"image_name":"%s","release":"%s","user_name":"student","sudo":true,"timezone":"UTC","locale":"en_US.UTF-8","systemd":true,"sources":[],"ppas":"","packages":[],"other_packages":"git","python_packages":"requests","certificates":""}' "$name" "$E2E_RELEASE")
api POST /api/images/new "{\"answers\":$answers}"
cp "$LAB/api.json" "$LAB/new.json"
e2e_check "New image wrote the recipe" test "$apiStatus/$(json_get "$LAB/new.json" wrote)" = 200/true
if [ ! -f "$image/frostroot.toml" ]; then
	e2e_abort "no recipe in $image; see $LAB/new.json"
fi
mkdir -p "$LAB/cli"
printf '%s\n' "$name" "$E2E_RELEASE" student y UTC en_US.UTF-8 y "" "" "" git requests "" y > "$LAB/init-answers.txt"
E2E_STDIN=$LAB/init-answers.txt e2e_run init "$LAB/cli" "$FROSTROOT" init --plain
e2e_expect_status 0 init
e2e_check "the recipe is the one init --plain writes from the same answers" e2e_same_file "$image/frostroot.toml" "$LAB/cli/frostroot.toml"
api GET /api/images
e2e_check "Images lists the new image" e2e_contains "$LAB/api.json" "\"name\":\"$name\""

dirJSON=$(python3 -I -c 'import json, sys; print(json.dumps(sys.argv[1]))' "$image")

run_job build /api/jobs/build "{\"dir\":$dirJSON,\"offline\":false}"
e2e_check "the build wrote the lock" test -f "$image/frostroot.lock"
e2e_check "the build placed the tarball" test -f "$image/$tarballName"
e2e_check "the job says where the tarball is" test "$(json_get "$LAB/build.job.json" outcome result output)" = "$image/$tarballName"
curl -s -N -b "$cookies" --max-time 5 -o "$LAB/events.txt" "$base/api/events"
e2e_check "the event stream gives a page that connects late the build's phases" e2e_contains "$LAB/events.txt" '"kind":"phase-finished"'
e2e_check "and the job as it ended" e2e_contains "$LAB/events.txt" '"state":"succeeded"'
lockBefore=$(e2e_sha "$image/frostroot.lock")

run_job vendor /api/jobs/vendor "{\"dir\":$dirJSON,\"prune\":false}"
api GET "/api/image?dir=$(python3 -I -c 'import sys, urllib.parse; print(urllib.parse.quote(sys.argv[1], safe=""))' "$image")"
cp "$LAB/api.json" "$LAB/image.json"
e2e_check "the image is rebuildable offline after vendor" test "$(json_get "$LAB/image.json" vendored)" = true

run_job offline1 /api/jobs/build "{\"dir\":$dirJSON,\"offline\":true}"
e2e_check "the offline rebuild says it is reproducible" test "$(json_get "$LAB/offline1.job.json" outcome result reproducible)" = true
first=$(e2e_sha "$image/$tarballName")
mv "$image/$tarballName" "$LAB/offline1.tar.gz"

run_job offline2 /api/jobs/build "{\"dir\":$dirJSON,\"offline\":true}"
second=$(e2e_sha "$image/$tarballName")
echo "  offline 1 (gui): $first"
echo "  offline 2 (gui): $second"
e2e_check "two offline rebuilds through the server are byte-identical" test "$first" = "$second"
e2e_check "the rebuilds left the lock as it was" test "$lockBefore" = "$(e2e_sha "$image/frostroot.lock")"

# The same lock and pool, rebuilt offline on the command line.
mkdir -p "$LAB/cli-offline"
cp -R "$image/frostroot.toml" "$image/frostroot.lock" "$image/vendor" "$LAB/cli-offline/"
e2e_run cli-offline "$LAB/cli-offline" "$FROSTROOT" build --offline --plain
e2e_expect_status 0 cli-offline
third=$(e2e_sha "$LAB/cli-offline/$tarballName")
echo "  offline (command line): $third"
e2e_check "the command line's offline build of the same lock is the same tarball" test "$first" = "$third"
e2e_check "and leaves the same lock" e2e_same_file "$image/frostroot.lock" "$LAB/cli-offline/frostroot.lock"

api POST /api/quit '{}'
e2e_check "Quit is accepted with no job running" test "$apiStatus" = 202
for _ in $(seq 30); do
	kill -0 "$guiPID" 2> /dev/null || break
	sleep 1
done
guiStatus=0
wait "$guiPID" || guiStatus=$?
trap - EXIT
e2e_check "the server stopped on Quit, with exit 0" test "$guiStatus" = 0
e2e_check "and removed gui.json" test ! -e "$runtime/frostroot-gui.json"
e2e_check "its log quotes no token" e2e_lacks "$LAB/gui.err" "${url##*token=}"
e2e_end
