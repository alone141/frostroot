#!/usr/bin/env bash
# proves: on Windows, frostroot.exe started as Explorer's double-click starts it (ShellExecute, no arguments, a console of its own) serves the GUI with no console window and no conhost left, starts its browser in app mode (--app= the address with its token, --window-size=) for its window, answers 303 at its token address, sends a second double-click to the running one, which opens a window on it, and stops on Quit with exit 0 and nothing left; from cmd and PowerShell no arguments still prints the usage and exits 1; init --plain writes the IANA zone CLDR gives this Windows zone; and, as an administrator, the GUI's own store lookup finds in LocalMachine\Root the authority a local HTTPS host's certificate was issued by
# needs: Windows: Git Bash, E2E_FROSTROOT naming frostroot.exe, FROSTROOT_E2E_ROOT, curl, powershell.exe, tzutil.exe; for the store part an administrator, certutil.exe, openssl, Python 3, and go or E2E_CLI_E2E_TEST naming internal/cli's test binary built with -tags e2e
# takes: about 2 minutes
#
# What a person checked by hand on a Windows PC: that double-clicking
# frostroot.exe opens the GUI and leaves no black window, that the timezone
# the form offers is this PC's, and that after a certificate failure the
# page offers the authority this PC already trusts. Run it in Git Bash, as
# import-boot is run:
#
#   FROSTROOT_E2E_ROOT=/tmp/frostroot-e2e E2E_FROSTROOT=/c/path/to/frostroot.exe scripts/e2e/run.sh windows-gui
#
# A double-click opens frostroot's own window, which windows-window drives,
# unless FROSTROOT_DOUBLE_CLICK is gui: it is here, so that what is proved
# is still gui's window and its server.
#
# The double-click. Explorer starts a program with ShellExecute, and so does
# PowerShell's Start-Process without -NoNewWindow; Windows makes the
# program a console of its own, which frostroot frees once it sees that no
# other process shares it. It then starts Edge or Chrome in app mode, a
# window of its own; here FROSTROOT_GUI_BROWSER names a recorder in the lab
# instead, a .cmd that writes the arguments it was given and exits, so that
# no window appears and nothing is left of a browser, and the arguments can
# be checked: --app= the address gui.json names, with its token, and
# --window-size=. That a real Edge or Chrome opens the window, and that
# closing it stops frostroot, a person checks by hand. LOCALAPPDATA is the
# lab's for it, so gui.json and any image stay in the lab. A console window
# cannot be asked of another process with GetConsoleWindow; the process's
# main window handle is asked instead, and its conhost.exe children, which
# a control, a PowerShell started the same way that keeps its console, must
# show. The window that says why the GUI stopped after a double-click is a
# message box a person dismisses: no path that shows it is taken here,
# since nothing would dismiss it. A second double-click, while one runs,
# opens that one and exits 0, which shows no box.
#
# The timezone. tzutil /g names this Windows' zone; windowsZones.xml's "001"
# row names its IANA zone, which the form gives by that name or another of
# its names in timezone.xml; the Windows zones whose zone the form does not
# offer, listed in internal/form/windowszones_test.go, fall back to UTC.
#
# The store. Only as an administrator, which a runner is and a PC seldom:
# otherwise the part is left out and the verdict says so. A root made here
# is added to LocalMachine\Root with certutil, and removed again by its
# serial number in a trap, whatever happens; no other certificate is
# touched. python3 serves HTTPS on 127.0.0.1 with a leaf that root signed,
# and TestE2EStoreCertificateFindsTheIssuingRoot, behind the e2e build tag,
# runs the GUI's StoreCertificate against it: once before the root is in
# the store, when it must find nothing, and once after, when it must offer
# that root.
# shellcheck source=scripts/e2e/lib.sh
source "$(dirname "$0")/lib.sh"

e2e_begin windows-gui
case "$(uname -s)" in
MINGW* | MSYS*) ;;
*)
	echo "SKIP windows-gui: runs in Git Bash on Windows, and this is $(uname -s)"
	exit 4
	;;
esac
if [ -z "${E2E_FROSTROOT:-}" ]; then
	echo "SKIP windows-gui: needs E2E_FROSTROOT naming frostroot.exe"
	exit 4
fi
e2e_require cygpath powershell.exe tasklist.exe tzutil.exe cmd.exe curl
case "$E2E_ROOT" in
/var/tmp/*) e2e_abort "Git Bash has no /var/tmp of its own; name the root with FROSTROOT_E2E_ROOT, such as /tmp/frostroot-e2e" ;;
esac
# Arguments reach Windows programs as they are written; paths are given to
# them as Windows names them.
export MSYS_NO_PATHCONV=1
unset XDG_CACHE_HOME
win() { cygpath -w "$1"; }
mixed() { cygpath -m "$1"; }

mkdir -p "$LAB/bin" "$LAB/appdata"
cp "$(cygpath -u "$E2E_FROSTROOT")" "$LAB/bin/frostroot.exe" || e2e_abort "could not copy $E2E_FROSTROOT"
FROSTROOT=$LAB/bin/frostroot.exe
echo "binary: $("$FROSTROOT" version | tr -d '\r' | head -n 1)"
guiJSON=$LAB/appdata/frostroot/gui.json
# The browser the window is opened with: a recorder that appends the
# arguments it was given, one line a start, to browser.log.
browserLog=$LAB/browser.log
printf '@echo off\r\n>>"%s" echo %%*\r\n' "$(win "$browserLog")" > "$LAB/bin/browser.cmd"

# powershell SCRIPT runs PowerShell code with no profile, given as UTF-16,
# as lib.sh's e2e_run_interrupted does, so that no execution policy and no
# quoting stands in the way. What it needs comes in E2E_* variables.
powershell() {
	powershell.exe -NoProfile -NonInteractive -EncodedCommand "$(printf '%s' "$1" | iconv -f UTF-8 -t UTF-16LE | base64 -w 0)" < /dev/null
}

# The double-click: Start-Process, which is ShellExecute, with no
# arguments, LOCALAPPDATA the lab's; it writes the process's ID to
# E2E_DC_PIDFILE at once, then its exit code, or "timeout" after
# E2E_DC_WAIT_MS, to E2E_DC_EXITFILE.
# shellcheck disable=SC2016
doubleClickScript='
$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"
$env:LOCALAPPDATA = $env:E2E_DC_APPDATA
$env:FROSTROOT_GUI_BROWSER = $env:E2E_DC_BROWSER
$env:FROSTROOT_DOUBLE_CLICK = "gui"
$process = Start-Process -FilePath $env:E2E_DC_EXE -WorkingDirectory $env:E2E_DC_DIR -PassThru
[IO.File]::WriteAllText($env:E2E_DC_PIDFILE, [string]$process.Id)
$wait = [int]$env:E2E_DC_WAIT_MS
if ($wait -gt 0) {
    if (-not $process.WaitForExit($wait)) { [IO.File]::WriteAllText($env:E2E_DC_EXITFILE, "timeout"); exit 0 }
} else {
    $process.WaitForExit()
}
[IO.File]::WriteAllText($env:E2E_DC_EXITFILE, [string]$process.ExitCode)
'

# The state of process E2E_DC_PID: whether it runs, its main window
# handle, and how many conhost.exe it is the parent of.
# shellcheck disable=SC2016
inspectScript='
$ProgressPreference = "SilentlyContinue"
$id = [int]$env:E2E_DC_PID
$process = Get-Process -Id $id -ErrorAction SilentlyContinue
$alive = [int]($null -ne $process)
$window = -1
if ($process) { $window = [int64]$process.MainWindowHandle }
$conhost = @(Get-CimInstance Win32_Process -Filter "ParentProcessId=$id" | Where-Object { $_.Name -eq "conhost.exe" }).Count
"alive=$alive window=$window conhost=$conhost"
'

# text_matches TEXT REGEX: an e2e_check predicate for a value, not a file.
# e2e_check calls it by name, which shellcheck does not see.
# shellcheck disable=SC2317
text_matches() { [[ $1 =~ $2 ]]; }

# double_click LABEL WAIT_MS starts frostroot.exe as a double-click, in the
# background when WAIT_MS is 0, and sets $dcPID once it has started.
double_click() {
	local label=$1 wait=$2
	rm -f "$LAB/$label.pid" "$LAB/$label.exit"
	E2E_DC_APPDATA=$(win "$LAB/appdata") E2E_DC_BROWSER=$(win "$LAB/bin/browser.cmd") E2E_DC_EXE=$(win "$FROSTROOT") E2E_DC_DIR=$(win "$LAB") \
		E2E_DC_PIDFILE=$(win "$LAB/$label.pid") E2E_DC_EXITFILE=$(win "$LAB/$label.exit") E2E_DC_WAIT_MS=$wait \
		powershell "$doubleClickScript" > "$LAB/$label.out" 2> "$LAB/$label.err" &

	dcPID=""
	for _ in $(seq 60); do
		[ -s "$LAB/$label.pid" ] && break
		sleep 1
	done
	dcPID=$(tr -dc 0-9 < "$LAB/$label.pid" 2> /dev/null)
}

# inspect PID prints "alive=N window=N conhost=N".
inspect() {
	E2E_DC_PID=$1 powershell "$inspectScript" 2> /dev/null | tr -d '\r' | tail -n 1
}

# wait_for_state PID PATTERN polls inspect for up to 30 s until its answer
# matches PATTERN, and prints the last answer.
wait_for_state() {
	local state=""
	for _ in $(seq 30); do
		state=$(inspect "$1")
		[[ $state =~ $2 ]] && break
		sleep 1
	done
	printf '%s' "$state"
}

# alive PID: whether the process runs. Not "| grep -q" under pipefail.
# shellcheck disable=SC2317
alive() {
	local list
	list=$(tasklist.exe /FO CSV /NH /FI "PID eq $1" 2> /dev/null | tr -d '\r')
	[[ $list == *"\"$1\""* ]]
}

first=""
control=""
# cleanup, the EXIT trap, ends what this started and takes the root out of
# the store again; it is run by the trap, which shellcheck does not see.
# shellcheck disable=SC2317
cleanup() {
	[ -z "$first" ] || taskkill.exe /F /PID "$first" > /dev/null 2>&1
	[ -z "$control" ] || taskkill.exe /F /PID "$control" > /dev/null 2>&1
	[ -z "${server:-}" ] || kill "$server" 2> /dev/null
	if [ -n "${serial:-}" ]; then
		certutil.exe -delstore Root "$serial" > "$LAB/delstore.out" 2>&1
	fi
}
trap cleanup EXIT

# ---- The double-click ----

# The control: a PowerShell started the same way keeps its console, and
# the probe sees it.
# shellcheck disable=SC2016
control=$(powershell '$ProgressPreference = "SilentlyContinue"; (Start-Process -FilePath powershell.exe -ArgumentList "-NoProfile","-Command","Start-Sleep -Seconds 120" -PassThru).Id' 2> "$LAB/control.err" | tr -dc 0-9)
controlState=$(wait_for_state "$control" 'conhost=[1-9]')
echo "  the control, a console program started the same way: $controlState"
e2e_check "the probe sees the conhost of a console program started the same way" text_matches "$controlState" 'alive=1 .*conhost=[1-9]'
taskkill.exe /F /PID "$control" > /dev/null 2>&1
control=""

double_click double-click 0
first=$dcPID
[ -n "$first" ] || e2e_abort "Start-Process did not start frostroot.exe; see $LAB/double-click.err"
echo "  frostroot.exe started as a double-click: process $first"
for _ in $(seq 60); do
	[ -s "$guiJSON" ] && break
	sleep 1
done
e2e_check "gui.json appears in LOCALAPPDATA\\frostroot" test -s "$guiJSON"
[ -s "$guiJSON" ] || e2e_abort "no gui.json after 60 s; the process is $(inspect "$first")"
state=$(wait_for_state "$first" 'window=0 conhost=0')
echo "  after the double-click: $state"
e2e_check "the process runs" text_matches "$state" '^alive=1 '
e2e_check "it has no window, the console's included" text_matches "$state" ' window=0 '
e2e_check "and no conhost.exe of its own is left" text_matches "$state" ' conhost=0$'
url=$(sed -n 's/^ *"url": "\(.*\)",\{0,1\}$/\1/p' "$guiJSON" | tr -d '\r')
statePID=$(sed -n 's/^ *"pid": \([0-9]*\).*$/\1/p' "$guiJSON" | tr -d '\r')
e2e_check "gui.json names the process" test "$statePID" = "$first"
base=${url%%/\?*}
swap=$(curl -s -c "$(mixed "$LAB/cookies.txt")" -o /dev/null -w '%{http_code}' "$url")
e2e_check "the server answers 303 at its token address" test "$swap" = 303
# browser_start N prints the arguments of the Nth start of the browser.
browser_start() {
	sed -n "${1}p" "$browserLog" 2> /dev/null | tr -d '\r' | sed 's/ *$//'
}
for _ in $(seq 10); do
	[ -s "$browserLog" ] && break
	sleep 1
done
e2e_check "the double-click starts its browser once, in app mode at the address gui.json names, at the window's size" \
	text_matches "$(browser_start 1)|$(wc -l < "$browserLog" 2> /dev/null | tr -d ' ')" "^--app=${url//\?/[?]} --window-size=[0-9]+,[0-9]+[|]1$"

double_click second-click 60000
for _ in $(seq 70); do
	[ -s "$LAB/second-click.exit" ] && break
	sleep 1
done
e2e_check "a second double-click opens the running one and exits 0, with no window to dismiss" test "$(cat "$LAB/second-click.exit" 2> /dev/null)" = 0
e2e_check "and the first still runs" alive "$first"
e2e_check "and gui.json still names the first" e2e_matches "$guiJSON" "\"pid\": $first"
e2e_check "and the second double-click opened a window at the first's address" test "$(browser_start 2)" = "$(browser_start 1)"

quit=$(curl -s -b "$(mixed "$LAB/cookies.txt")" -H "Origin: $base" -H 'Content-Type: application/json' --data-binary '{}' -o "$(mixed "$LAB/quit.json")" -w '%{http_code}' "$base/api/quit")
e2e_check "Quit is accepted (202)" test "$quit" = 202
for _ in $(seq 60); do
	[ -s "$LAB/double-click.exit" ] && break
	sleep 1
done
e2e_check "the double-clicked frostroot exits 0 on Quit" test "$(cat "$LAB/double-click.exit" 2> /dev/null)" = 0
e2e_check "and is gone" e2e_not alive "$first"
e2e_check "and removed gui.json" test ! -e "$guiJSON"
e2e_check "and left no conhost.exe" text_matches "$(inspect "$first")" 'conhost=0$'
alive "$first" || first="" # else the trap ends it

# ---- No arguments from a shell ----

e2e_run usage-cmd "$LAB" cmd.exe /c "$(win "$FROSTROOT")"
e2e_check "from cmd, no arguments exits 1" test "$e2eStatus" = 1
e2e_check "and prints the usage" e2e_contains "$LAB/usage-cmd.err" "usage: frostroot <command>"
e2e_run usage-powershell "$LAB" powershell.exe -NoProfile -NonInteractive -Command "& '$(win "$FROSTROOT")'; exit \$LASTEXITCODE"
e2e_check "from PowerShell, no arguments exits 1" test "$e2eStatus" = 1
e2e_check "and prints the usage" e2e_matches "$LAB/usage-powershell.err" "usage: frostroot <command>"
e2e_check "and no gui.json was written by either" test ! -e "$guiJSON"

# ---- The timezone ----

windowsZone=$(tzutil.exe /g | tr -d '\r')
windowsZone=${windowsZone%_dstoff}
zonesXML=$e2eRepo/internal/form/cldr/windowsZones.xml
aliasesXML=$e2eRepo/internal/form/cldr/timezone.xml
iana=$(grep -F "other=\"$windowsZone\" territory=\"001\"" "$zonesXML" | sed -n 's/.*type="\([^"]*\)".*/\1/p' | head -n 1)
mapfile -t fallsBack < <(sed -n '/wantUTC := \[\]string{/,/^\t}/p' "$e2eRepo/internal/form/windowszones_test.go" | grep -o '"[^"]*"' | tr -d '"')
e2e_check "the test names the eight Windows zones that fall back to UTC" test "${#fallsBack[@]}" -eq 8
expected=()
if [ -z "$iana" ]; then
	expected=(UTC)
else
	for zone in "${fallsBack[@]}"; do
		[ "$zone" = "$windowsZone" ] && expected=(UTC)
	done
	if [ "${#expected[@]}" -eq 0 ]; then
		# The zone, and each other name timezone.xml gives it.
		mapfile -t expected < <(sed -n 's/.* alias="\([^"]*\)".*/\1/p' "$aliasesXML" | tr -d '\r' |
			awk -v zone="$iana" '{ for (i = 1; i <= NF; i++) if ($i == zone) { for (j = 1; j <= NF; j++) print $j; found = 1 } } END { if (!found) print zone }')
	fi
fi
mkdir -p "$LAB/timezone"
yes '' | head -n 60 > "$LAB/timezone-answers.txt"
E2E_STDIN=$LAB/timezone-answers.txt e2e_run timezone "$LAB/timezone" "$FROSTROOT" init --plain
e2e_expect_status 0 timezone
written=$(sed -n 's/^timezone = "\([^"]*\)".*$/\1/p' "$LAB/timezone/frostroot.toml")
echo "  Windows zone: $windowsZone; CLDR's 001 row: ${iana:-none}; accepted: ${expected[*]}; init wrote: $written"
matched=0
for zone in "${expected[@]}"; do
	[ "$zone" = "$written" ] && matched=1
done
e2e_check "init --plain writes the zone CLDR gives \"$windowsZone\"" test "$matched" = 1

# ---- The certificate store ----

if ! net.exe session > /dev/null 2>&1; then
	echo "  note  the certificate store part is left out: this is not an administrator, and only one adds to LocalMachine\\Root"
	e2eName="windows-gui (store part not run: not an administrator)"
	e2e_end
fi
e2e_require certutil.exe openssl
python=""
for candidate in python3 python py; do
	if command -v "$candidate" > /dev/null 2>&1 && "$candidate" -c 'import sys; sys.exit(0 if sys.version_info[0] == 3 else 1)' > /dev/null 2>&1; then
		python=$candidate
		break
	fi
done
[ -n "$python" ] || e2e_abort "no Python 3 to serve HTTPS with"
if [ -n "${E2E_CLI_E2E_TEST:-}" ]; then
	storeTest=("$(cygpath -u "$E2E_CLI_E2E_TEST")" -test.count=1 -test.v -test.run '^TestE2EStoreCertificateFindsTheIssuingRoot$')
else
	e2e_require go
	storeTest=(go test -C "$(win "$e2eRepo")" -tags e2e -count=1 -v -run '^TestE2EStoreCertificateFindsTheIssuingRoot$' ./internal/cli/)
fi

mkdir -p "$LAB/store"
e2e_certificate "frostroot e2e store root $(openssl rand -hex 4)" "$(mixed "$LAB/store/root.key")" "$(mixed "$LAB/store/root.crt")" ||
	e2e_abort "openssl could not make the root"
printf '%s\n' "subjectAltName=IP:127.0.0.1" "basicConstraints=CA:FALSE" "keyUsage=critical,digitalSignature,keyEncipherment" "extendedKeyUsage=serverAuth" > "$LAB/store/leaf.ext"
if ! { openssl req -newkey rsa:2048 -nodes -subj "/CN=127.0.0.1" -keyout "$(mixed "$LAB/store/leaf.key")" -out "$(mixed "$LAB/store/leaf.csr")" &&
	openssl x509 -req -in "$(mixed "$LAB/store/leaf.csr")" -CA "$(mixed "$LAB/store/root.crt")" -CAkey "$(mixed "$LAB/store/root.key")" \
		-CAcreateserial -days 2 -extfile "$(mixed "$LAB/store/leaf.ext")" -out "$(mixed "$LAB/store/leaf.crt")"; } > "$LAB/store/openssl.out" 2>&1; then
	e2e_abort "openssl could not make the leaf; see $LAB/store/openssl.out"
fi
openssl x509 -in "$(mixed "$LAB/store/root.crt")" -outform DER -out "$(mixed "$LAB/store/root.der")" || e2e_abort "openssl could not write the root as DER"
rootSHA=$(e2e_sha "$LAB/store/root.der")
rootSerial=$(openssl x509 -in "$(mixed "$LAB/store/root.crt")" -noout -serial | tr -d '\r' | sed 's/^serial=//')
echo "  the root: SHA-256 $rootSHA, serial $rootSerial"

# The server: the leaf on 127.0.0.1, a port of its own, until a file says
# stop or five minutes pass.
"$python" -I -c '
import http.server, os, ssl, sys, time
cert, key, portfile, stopfile = sys.argv[1:5]
class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"ok\n")
    def log_message(self, *args):
        pass
server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
context.load_cert_chain(cert, key)
server.socket = context.wrap_socket(server.socket, server_side=True)
server.timeout = 1
with open(portfile + ".tmp", "w") as file:
    file.write(str(server.server_address[1]))
os.replace(portfile + ".tmp", portfile)
deadline = time.time() + 300
while time.time() < deadline and not os.path.exists(stopfile):
    server.handle_request()
' "$(win "$LAB/store/leaf.crt")" "$(win "$LAB/store/leaf.key")" "$(win "$LAB/store/port")" "$(win "$LAB/store/stop")" > "$LAB/store/server.out" 2> "$LAB/store/server.err" &
server=$!
for _ in $(seq 30); do
	[ -s "$LAB/store/port" ] && break
	sleep 1
done
port=$(tr -dc 0-9 < "$LAB/store/port" 2> /dev/null)
[ -n "$port" ] || e2e_abort "the HTTPS server did not start; see $LAB/store/server.err"
host=127.0.0.1:$port

# Before the root is in the store, the lookup must find nothing: proof
# that what it finds after is the root added, not something else.
e2e_run store-before "$LAB" env E2E_STORE_HOST="$host" E2E_STORE_ROOT_SHA256="$rootSHA" "${storeTest[@]}"
e2e_check "before the root is in the store, the lookup finds no authority" e2e_contains "$LAB/store-before.out" "found no authority"

serial=$rootSerial
e2e_run addstore "$LAB" certutil.exe -addstore Root "$(win "$LAB/store/root.crt")"
e2e_expect_status 0 addstore
e2e_run store-after "$LAB" env E2E_STORE_HOST="$host" E2E_STORE_ROOT_SHA256="$rootSHA" "${storeTest[@]}"
e2e_check "with the root in LocalMachine\\Root, the lookup offers it and writes it as PEM" e2e_contains "$LAB/store-after.out" "--- PASS: TestE2EStoreCertificateFindsTheIssuingRoot"
e2e_check "and the test did not skip" e2e_lacks "$LAB/store-after.out" "--- SKIP"

touch "$LAB/store/stop"
e2e_run delstore "$LAB" certutil.exe -delstore Root "$serial"
e2e_check "the root is removed from the store again" test "$e2eStatus" = 0
serial=""
e2e_run storecheck "$LAB" certutil.exe -store Root "$rootSerial"
e2e_check "and is no longer there" test "$e2eStatus" != 0
e2e_end
