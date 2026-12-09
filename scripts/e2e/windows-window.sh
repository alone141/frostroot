#!/usr/bin/env bash
# proves: on Windows, frostroot.exe started as Explorer's double-click starts it (ShellExecute, no arguments, a console of its own) opens frostroot's own window, a Win32 window with Windows' controls, with no console window and no conhost left, no gui.json and no server; that Windows UI Automation, which is what a screen reader reads, finds the window, its title, the images list, what this PC lacks for a build and the buttons by their names; that New image, a name typed into the field UI Automation calls "Image name" and Only save it write that image's frostroot.toml under LOCALAPPDATA with init's answers and the GUI's three packages; that Open an image folder opens Windows' own folder dialog, and the folder given there is opened and remembered; that a second double-click opens no second window and exits 0; and that the window's own Close ends the process with exit 0, its size and position kept in window.json and nothing left running
# needs: Windows: Git Bash, E2E_FROSTROOT naming frostroot.exe, FROSTROOT_E2E_ROOT, powershell.exe (Windows PowerShell 5.1, which compiles the C# beside this file), a desktop to show a window on
# takes: about 1 minute
#
# What a person checked by hand on a Windows PC: that double-clicking
# frostroot.exe opens a window that is a Windows program and not a browser,
# that it says what the PC lacks, and that an image can be made in it. Run
# it in Git Bash, as windows-gui is run:
#
#   FROSTROOT_E2E_ROOT=/tmp/frostroot-e2e E2E_FROSTROOT=/c/path/to/frostroot.exe scripts/e2e/run.sh windows-window
#
# The window is driven as a person with a screen reader drives it: through
# UI Automation, which finds each control by its kind and its name, presses
# a button with the pattern a button has, and sets a field's value. A
# control that UI Automation cannot find by name is one Narrator cannot
# read, so the names are part of what is checked. Nothing is clicked at a
# place on the screen, and the window does not have to be in front.
#
# LOCALAPPDATA is the lab's, so the image, window.json and the one-window
# mutex are the lab's own: a frostroot the person has open is another
# program's window and is left alone. No build runs: the lab has no guest
# image, which is what the window is expected to say. That a build runs
# through the window, a person checks by hand, or windows-build's body is
# trusted for, since the window calls the same body.
#
# The window appears on the desktop for the length of the scenario.
# shellcheck source=scripts/e2e/lib.sh
source "$(dirname "$0")/lib.sh"

e2e_begin windows-window
case "$(uname -s)" in
MINGW* | MSYS*) ;;
*)
	echo "SKIP windows-window: runs in Git Bash on Windows, and this is $(uname -s)"
	exit 4
	;;
esac
if [ -z "${E2E_FROSTROOT:-}" ]; then
	echo "SKIP windows-window: needs E2E_FROSTROOT naming frostroot.exe"
	exit 4
fi
e2e_require cygpath powershell.exe
case "$E2E_ROOT" in
/var/tmp/*) e2e_abort "Git Bash has no /var/tmp of its own; name the root with FROSTROOT_E2E_ROOT, such as /tmp/frostroot-e2e" ;;
esac
export MSYS_NO_PATHCONV=1
unset XDG_CACHE_HOME
win() { cygpath -w "$1"; }

mkdir -p "$LAB/bin" "$LAB/appdata" "$LAB/work"
cp "$(cygpath -u "$E2E_FROSTROOT")" "$LAB/bin/frostroot.exe" || e2e_abort "could not copy $E2E_FROSTROOT"
FROSTROOT=$LAB/bin/frostroot.exe
echo "binary: $("$FROSTROOT" version | tr -d '\r' | head -n 1)"
imageName=e2e-window
recipe=$LAB/appdata/frostroot/images/$imageName/frostroot.toml

# powershell SCRIPT runs PowerShell code with no profile, given as UTF-16,
# as windows-gui does, so that no execution policy and no quoting stands in
# the way. What it needs comes in E2E_* variables.
powershell() {
	powershell.exe -NoProfile -NonInteractive -EncodedCommand "$(printf '%s' "$1" | iconv -f UTF-8 -t UTF-16LE | base64 -w 0)" < /dev/null
}

# The driver is windows_window.ps1, beside this file, and what it asks of
# UI Automation is windows_window_uia.cs. Its text is read and run, rather
# than the file, so that no execution policy stands in the way.
# shellcheck disable=SC2016
driver='Invoke-Expression (Get-Content -Raw -Encoding UTF8 $env:E2E_WW_DRIVER)'

: > "$LAB/facts.txt"
here=$(cd "$(dirname "$0")" && pwd)
export E2E_WW_FACTS E2E_WW_APPDATA E2E_WW_EXE E2E_WW_DIR E2E_WW_IMAGE E2E_WW_DRIVER E2E_WW_UIA E2E_WW_RECIPE E2E_WW_SHARED
mkdir -p "$LAB/elsewhere"
E2E_WW_RECIPE=$(win "$recipe") E2E_WW_SHARED=$(win "$LAB/elsewhere/shared-image")
E2E_WW_FACTS=$(win "$LAB/facts.txt") E2E_WW_APPDATA=$(win "$LAB/appdata") E2E_WW_EXE=$(win "$FROSTROOT") E2E_WW_DIR=$(win "$LAB/work") E2E_WW_IMAGE=$imageName
E2E_WW_DRIVER=$(win "$here/windows_window.ps1") E2E_WW_UIA=$(win "$here/windows_window_uia.cs")
powershell "$driver" > "$LAB/driver.out" 2> "$LAB/driver.err"
driverStatus=$?
tr -d '\r' < "$LAB/facts.txt" | sed 's/^\xef\xbb\xbf//' > "$LAB/facts"
echo "  what the driver found:"
sed 's/^/    /' "$LAB/facts"
# fact NAME VALUE: the driver wrote that line.
fact() { e2e_has_line "$LAB/facts" "$1=$2"; }
pid=$(sed -n 's/^pid=//p' "$LAB/facts")
# Whatever happened, nothing this scenario started is left running.
trap '[ -n "${pid:-}" ] && taskkill.exe /F /PID "$pid" > /dev/null 2>&1' EXIT

e2e_check "the driver ran to its end (see $LAB/driver.err)" test "$driverStatus" = 0
fact window found || e2e_abort "no window of frostroot's own appeared in 60 s after the double-click; see $LAB/driver.err"

# ---- The window ----
e2e_check "a double-click opens a window of frostroot's own class" e2e_matches "$LAB/facts" '^class=frostroot\.window\.[0-9a-f]{16}$'
e2e_check "which UI Automation calls a window" fact kind Window
e2e_check "its title is frostroot" fact title frostroot
e2e_check "no conhost.exe of its own is left: the console Windows made is gone" fact conhosts 0
e2e_check "it writes no gui.json: there is no server" fact gui-json False

# ---- Home ----
e2e_check "home says Your images" fact home-says-your-images True
e2e_check "it has a list for them" fact home-has-list True
e2e_check "which says there are none yet" fact home-has-no-images True
e2e_check "it says what this PC lacks for a build: Get ready to build" fact home-says-get-ready True
e2e_check "and offers to open an image folder" fact home-open-folder-button True

# ---- A second double-click ----
e2e_check "a second double-click exits" fact second-exited True
e2e_check "with 0" fact second-exit-code 0
e2e_check "and opens no window of its own" fact second-windows 0
e2e_check "while the first has its one window" fact first-windows 1

# ---- A new image ----
e2e_check "New image is a button UI Automation presses by its name" fact pressed-new-image True
e2e_check "the form's title names the screen" fact form-title "New image – frostroot"
e2e_check "the form has tabs, Packages among them" fact form-tab-packages True
e2e_check "and its default button, Create and build" fact form-create-button True
e2e_check "its name field is called Image name" fact form-name-field True
e2e_check "Only save it is a button UI Automation presses by its name" fact pressed-save True
e2e_check "home then shows the image, not built yet" fact saved-says-not-built True
e2e_check "lists it by its name" fact saved-lists-image True
e2e_check "and offers Build" fact saved-build-button True
e2e_check "its frostroot.toml is under LOCALAPPDATA\\frostroot\\images" test -s "$recipe"
if [ -s "$recipe" ]; then
	tr -d '\r' < "$recipe" > "$LAB/recipe.toml"
	e2e_check "and names the image" e2e_matches "$LAB/recipe.toml" "^name = \"$imageName\""
	e2e_check "with the GUI's three packages" e2e_matches "$LAB/recipe.toml" 'build-essential.*python3.*git|"build-essential"'
	e2e_run validate "$(dirname "$recipe")" "$FROSTROOT" validate
	e2e_check "frostroot validate accepts it" test "$e2eStatus" = 0
fi

# ---- An image folder, opened through Windows' folder dialog ----
e2e_check "Open an image folder is a button UI Automation presses by its name" fact pressed-open-folder True
e2e_check "it opens a dialog of Windows' own" fact dialog True
e2e_check "titled with what to choose" e2e_matches "$LAB/facts" '^dialog-title=Open an image folder'
e2e_check "which has Windows' field for a folder's name" fact dialog-folder-field True
e2e_check "the folder given there is opened: home lists its image" fact opened-lists-image True
e2e_check "and the dialog is gone" fact dialog-closed True
e2e_check "the folder is remembered in opened.json" e2e_contains "$LAB/appdata/frostroot/opened.json" "shared-image"

# ---- Quit ----
e2e_check "the window's own Close ends the process" fact closed True
e2e_check "with exit 0" fact exit-code 0
e2e_check "its size and position are kept in window.json" e2e_matches "$LAB/appdata/frostroot/window.json" '"width": [0-9]+'
e2e_check "and no temporary file is left beside it" e2e_not ls "$LAB"/appdata/frostroot/.window.json.*
if fact closed True; then pid=""; fi
e2e_end
