#!/usr/bin/env bash
# proves: frostroot gui's pages, driven in a real headless browser through their own controls as a person clicks them: home ready, the new image form (ticks, the host's timezone, every fold, Fedora and back), a build whose screen moves and survives a reload while a second page is told a job runs, vendor and two exact rebuilds of one SHA-256, a changed image with a package nobody has and the button that removes it, a cancelled build that writes nothing, a certificate through the picker and a file refused, an image in a folder of one's choice, a 400-pixel window, no console error, failed request or request off the origin, the policy on every response, and Quit
# needs: the network, mmdebstrap, ubuntu-keyring, user namespaces, openssl, python3 with playwright and its chromium and firefox (E2E_PYTHON names that python; E2E_BROWSER chromium or firefox)
# takes: about 75 minutes: three online builds, vendor, two offline builds, a failed build and a cancelled one, all through the pages
#
# gui drives the API with curl; this drives the pages, in Chromium or
# Firefox under Playwright, as a person would: every control is found by
# its role and the words on it, and every wait is for what the page shows.
# gui-pages.py beside this is the driver. It prints one line per check,
# "ok WHAT" or "FAIL WHAT: WHY", which become this scenario's checks, and on
# a failure saves the page as fail-NN.png and fail-NN.txt in the lab.
#
# The server is started as gui does it, with --no-browser and the address
# read from gui.json, and with HOME at a folder of the lab, so that the
# picker starts in the lab: the certificate, the file that is no
# certificate and the empty folder for a second image are there. The host's
# timezone is the one init --plain writes with every default, which is how
# the form reads it too.
#
# E2E_GUI_PAGES_NO_BUILD=1 leaves out every step that builds, for a host
# that cannot build: the verdict then says it was a reduced run.
# E2E_GUI_PAGES_JOB_TIMEOUT (seconds, 3600) bounds each job's wait.
# Ubuntu and a tarball only.
# shellcheck source=scripts/e2e/lib.sh
source "$(dirname "$0")/lib.sh"

# Where "playwright install" put the browsers, read before e2e_begin points
# XDG_CACHE_HOME at the lab's cache, where Playwright would look instead.
export PLAYWRIGHT_BROWSERS_PATH=${PLAYWRIGHT_BROWSERS_PATH:-${XDG_CACHE_HOME:-$HOME/.cache}/ms-playwright}
e2e_begin gui-pages
e2e_require_ubuntu
e2e_require_wsl_target
reduced=${E2E_GUI_PAGES_NO_BUILD:-0}
if [ "$reduced" != 1 ]; then
	e2e_require_bootstrap
fi
python=${E2E_PYTHON:-python3}
browser=${E2E_BROWSER:-chromium}
case "$browser" in
chromium | firefox) ;;
*)
	echo "E2E_BROWSER=$browser is not a browser this drives: chromium or firefox" >&2
	exit 2
	;;
esac
e2e_require openssl "$python"
if ! "$python" -I -c 'import playwright.sync_api' > /dev/null 2>&1; then
	echo "SKIP gui-pages: needs playwright for Python in $python (python3 -m venv DIR && DIR/bin/pip install playwright, then E2E_PYTHON=DIR/bin/python)"
	exit 4
fi
if ! "$python" -I "$e2eRepo/scripts/e2e/gui-pages.py" --probe --browser "$browser" > /dev/null 2> "$LAB/probe.err"; then
	echo "SKIP gui-pages: playwright's $browser does not start ($(head -c 300 "$LAB/probe.err")); install it with: $python -m playwright install --with-deps $browser"
	exit 4
fi
e2e_build_frostroot
if [ "$reduced" = 1 ]; then
	# The verdict line names the run for what it is.
	e2eName="gui-pages (reduced: E2E_GUI_PAGES_NO_BUILD=1, nothing built, $browser)"
else
	e2eName="gui-pages ($browser)"
fi

name=e2e-pages
home=$LAB/home
runtime=$LAB/run
data=$LAB/data
mkdir -p "$home/new-place" "$runtime" "$data" && chmod 700 "$runtime"
e2e_certificate "frostroot e2e pages CA" "$LAB/ca.key" "$home/e2e-ca.pem" || e2e_abort "openssl could not make the certificate"
printf 'this is not a certificate\n' > "$home/not-a-cert.pem"

# The host's timezone as init reads it: every question of init --plain
# answered with its default.
mkdir -p "$LAB/timezone"
yes '' | head -n 60 > "$LAB/timezone-answers.txt"
E2E_STDIN=$LAB/timezone-answers.txt e2e_run timezone "$LAB/timezone" "$FROSTROOT" init --plain
e2e_expect_status 0 timezone
timezone=$(sed -n 's/^timezone = "\([^"]*\)".*$/\1/p' "$LAB/timezone/frostroot.toml")
[ -n "$timezone" ] || e2e_abort "init --plain wrote no timezone; see $LAB/timezone/frostroot.toml"
echo "  the host's timezone, as init reads it: $timezone"

HOME=$home XDG_RUNTIME_DIR=$runtime XDG_DATA_HOME=$data "$FROSTROOT" gui --no-browser > "$LAB/gui.out" 2> "$LAB/gui.err" &
guiPID=$!
trap 'kill "$guiPID" 2> /dev/null' EXIT
for _ in $(seq 60); do
	[ -s "$runtime/frostroot-gui.json" ] && break
	sleep 1
done
url=$("$python" -I -c 'import json, sys; print(json.load(open(sys.argv[1]))["url"])' "$runtime/frostroot-gui.json" 2> /dev/null)
if [ -z "$url" ]; then
	e2e_abort "frostroot gui wrote no address to $runtime/frostroot-gui.json; see $LAB/gui.err"
fi
e2e_check "gui.json's address is the one --no-browser printed" e2e_has_line "$LAB/gui.out" "$url"

driverArgs=(--browser "$browser" --url "$url" --lab "$LAB" --home "$home" --images "$data/frostroot/images"
	--name "$name" --release "$E2E_RELEASE" --timezone "$timezone" --tarball "$(e2e_tarball "$name")"
	--job-timeout "${E2E_GUI_PAGES_JOB_TIMEOUT:-3600}")
if [ "$reduced" = 1 ]; then
	driverArgs+=(--no-build)
fi
echo "--- driver: $browser through the pages (logs: $LAB/driver.out, .err)"
"$python" -I "$e2eRepo/scripts/e2e/gui-pages.py" "${driverArgs[@]}" > "$LAB/driver.out" 2> "$LAB/driver.err"
driverStatus=$?
echo "--- driver: exit $driverStatus"

# Each line of the driver's is a check of this scenario's.
checked=0
while IFS= read -r line; do
	case "$line" in
	"ok "*)
		e2e_check "${line#ok }" true
		checked=$((checked + 1))
		;;
	"FAIL "*)
		e2e_check "${line#FAIL }" false
		checked=$((checked + 1))
		;;
	"note "*) echo "  note  ${line#note }" ;;
	esac
done < "$LAB/driver.out"
if [ "$checked" -eq 0 ] || { [ "$driverStatus" -ne 0 ] && [ "$driverStatus" -ne 1 ]; }; then
	tail -n 15 "$LAB/driver.err" | sed 's/^/        /'
	e2e_abort "the driver ended with exit $driverStatus after $checked checks; see $LAB/driver.err"
fi

# The page asked the server to stop; it must have, on its own.
for _ in $(seq 30); do
	kill -0 "$guiPID" 2> /dev/null || break
	sleep 1
done
guiStatus=0
if kill -0 "$guiPID" 2> /dev/null; then
	guiStatus=running
else
	wait "$guiPID" || guiStatus=$?
fi
trap - EXIT
kill "$guiPID" 2> /dev/null
e2e_check "the server stopped on the page's Quit, with exit 0" test "$guiStatus" = 0
e2e_check "and removed gui.json" test ! -e "$runtime/frostroot-gui.json"
e2e_check "its log quotes no token" e2e_lacks "$LAB/gui.err" "${url##*token=}"
e2e_end
