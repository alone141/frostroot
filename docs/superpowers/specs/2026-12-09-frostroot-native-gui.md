# frostroot's native window on Windows (`frostroot window`)

Status: built on the branch `claude/native-windows-gui-d93b9d`, not pushed,
not reviewed. The owner asked for it on 2026-12-08 ("if we have an
independent executable, I don't want the GUI to be a web page") and was
away while it was made, so every choice below was made without them and is
theirs to overturn. The decisions log at the end is the part to read first.

## What it is

`frostroot window` opens frostroot in a window of Windows' own: a Win32
window with Windows' controls (buttons, edit boxes, list views, a tab
control, a progress bar), drawn by Windows in the system font and colors.
No browser, no web view, no HTML, no server, no port. It runs what
`frostroot gui` runs, through the same `gui.Commands` that `internal/cli`
implements with the commands' own bodies, in the same process.

`frostroot gui` stays as it is: it is what Linux has, what an SSH tunnel
reaches, and what the browser tests drive. The native window is an
addition for Windows.

Since the owner's decision of 2026-12-09, `frostroot gui` is deprecated
and a later release removes it (see
[the GUI spec](2026-12-04-frostroot-gui.md#the-owners-decision-2026-12-09)).
"Where it does less than `frostroot gui`" below is then what is lost with
it, unless it is closed first.

## The toolkit

Three ways to make a native window from a Go program that is cross-compiled
with `CGO_ENABLED=0`:

| | Pure Win32 through `syscall` | lxn/walk | Gio |
|---|---|---|---|
| Dependency | none: the standard library's `syscall` (`LoadDLL`, `NewCallback`, `SyscallN`) | `github.com/lxn/walk`, `github.com/lxn/win`, `golang.org/x/sys`, and a manifest resource linked in as a `.syso` | `gioui.org` and about ten modules under it |
| Maintained | by us | not that I know of: I recall its last commits as being from 2021, with hundreds of open issues. This was not checked against the network in this session; check it before relying on it | yes |
| Controls | Windows' own | Windows' own | drawn by Gio: nothing on screen is a Windows control |
| Look on 1809 | the system's, with visual styles | the system's | Gio's own, the same everywhere |
| Accessibility | Windows' controls answer UI Automation and screen readers by themselves | the same | none on Windows: UI Automation sees one empty window, so neither Narrator nor a test can read it |
| DPI | ours to do: `WM_DPICHANGED`, sizes computed from the window's DPI | per-monitor in recent commits, with known gaps | its own |
| Testability | plain Go view models; the window itself through UI Automation | the same | pixels only |
| Cost | the bindings, a renderer and a layout engine are ours to write and keep: about 2300 lines of `_windows.go` | someone else's code to own the day it breaks | not what was asked for: it is not a native control |

**Chosen: pure Win32 through the standard library's `syscall`.** The
project's rule is standard library first, and here the standard library is
enough: every call the window needs is a `user32`, `gdi32`, `comctl32`,
`comdlg32`, `shell32`, `ole32`, `uxtheme` or `kernel32` export. walk would
be the only unmaintained dependency in go.mod, pulled in to save code that
is not hard; Gio is not a Windows program in the sense the owner meant, and
its windows cannot be read by UI Automation, which is what the scenario and
a screen reader need. Not considered further: Fyne and the Qt and GTK
bindings need cgo; WebView2 and Wails are web technology.

What the choice costs, said plainly: `internal/wingui` holds its own Win32
bindings, a renderer and a layout engine, about 2300 lines that only
Windows compiles. They stay that small because the window is built from a
short list of blocks (see "How it is built"), not from arbitrary layouts.
The other 4000 lines of the package are plain Go, and so are most of its
tests.

Every DLL is loaded by its full path in the system directory with
`LOAD_LIBRARY_SEARCH_SYSTEM32`, as `internal/wslapi` and
`internal/cli/console_windows.go` do. `kernel32.dll` alone is loaded by
name: it is a known DLL and is in the process already.

Two things a manifest would usually do are done at run time, so that the
binary needs no resource and `go build` stays the whole build:

- **Visual styles** (comctl32 version 6). The process activates the
  activation context of the manifest Windows ships in `shell32.dll`
  (resource 124), which names comctl32 6, before it creates a window.
  Without it the controls are Windows 95's.
- **DPI awareness.** `SetProcessDpiAwarenessContext` with per-monitor V2,
  then per-monitor, then system, whichever this Windows has, before any
  window exists.

## How it is built

`internal/wingui` has two halves.

**Plain Go, every platform, tested on Linux with `-race`:**

- `Page`: what a screen shows, as a list of blocks (heading, text, banner,
  read-only text, input, choice, checklist, check box, list, progress bar,
  key and value rows, buttons) and, for the form, tabs of blocks. A page
  may have a side list: the images.
- `Controller`: every screen and every decision of the window. It asks
  `gui.Commands`, builds pages, and answers what the person does (an
  action pressed, an answer changed, a row chosen). It talks to the window
  through `Host`, an interface: show this page, change this block, pick a
  folder, pick a file, run this off the UI thread and come back. In tests
  `Host` is a fake that records pages, and `gui.Commands` is a fake too, so
  the tests walk whole flows: a new image saved, a build that fails on a
  missing package and is fixed, an import whose name is taken.
- The job: one at a time, as the server enforces. Its events are applied
  to a plain model (phases, steps, progress, log lines) that the running
  page is drawn from.
- Settings (size and position), the scale arithmetic, the words.

**Windows only (`*_windows.go`), with an `_other.go` so every platform
compiles:** the bindings, the window and its message loop, a renderer that
turns a `Page` into controls and lays them out for the window's DPI, the
folder and file dialogs (`IFileOpenDialog`, `IFileSaveDialog`), the single
instance, the icon.

The window decides nothing: it draws pages and reports what was pressed.

### Threads

The window and all its controls belong to one OS thread, locked with
`runtime.LockOSThread`. Nothing else touches a control. Work that can take
time (every `gui.Commands` call but the cheapest, and every job) runs in
its own goroutine; what it has to say comes back as a function queued for
the UI thread and a `WM_APP` message that wakes it. A job's events are
queued the same way and applied in batches, so that a build that prints
thousands of lines does not flood the message queue, and the window can be
moved, resized and repainted throughout.

## The screens

One window. Home is a list of the images on the left and the chosen image
on the right; every other task takes the window over until it is finished
or left, as a wizard page does, with the way back among its buttons.

| Screen | What it shows |
|---|---|
| Home | The images, with their state in the list. Right: the chosen image's system, user, packages, built file, offline copy, and its buttons (Build; Rebuild exactly; Make it rebuildable offline; Import into WSL; Change; Show in folder). Above, when this PC lacks something a build needs: what, in frostroot's words, and Get the guest image or Check again. Below, while a job runs or after one ended: which, and Show. |
| New image, Change | The questions from `form.Fields`, one tab per page of the form, a tab of its own for each search field, and a last tab with what frostroot.toml will say. Problems are listed under the tabs as they are found. |
| A job | Its title, a progress bar, the step or phase it is in, the checklist of steps and phases, the log as it arrives, Cancel. |
| How it ended | Done, stopped, or failed by kind, each with the fix the web pages offer. |
| Guest image | Download it, or choose the file. |
| Import | The name, checked as it is typed; where the files go; Import. |

## Windows manners

- Per-monitor DPI: sizes are computed in 96-DPI units and scaled by the
  window's DPI; `WM_DPICHANGED` rebuilds the font and lays out again.
- Keyboard: Tab order is the order of the blocks; the default button is the
  page's primary action and Enter presses it; Esc presses the page's cancel
  action; buttons carry accelerators (Alt and the underlined letter).
  Dialog navigation is `IsDialogMessageW`'s.
- The system's message font (`SystemParametersInfoW`) and system colors,
  so high contrast is the system's; nothing is drawn in a color of our own
  except the banner's stripe, which is left out in high contrast.
- A title that names the screen, and an icon made at run time.
- Size and position are kept in `%LOCALAPPDATA%\frostroot\window.json`,
  written to a temporary file and renamed. A position that is on no
  monitor any more is not used.
- One instance for one data directory: a named mutex; a second start asks
  the first to show itself and exits 0. It shares nothing with a running
  `frostroot gui` but the images on disk, which frostroot's own locks
  guard as they do between two command lines.

## Closing the window while a job runs

The window asks: keep it running in the background, stop it and close, or
stay. Kept running, the window is hidden and the process stays; starting
frostroot again shows it, and it shows itself (without taking the focus)
when the job ends. Stopped, the job is canceled as Cancel does and the
window closes when it has cleaned up.

## The developer's switch

`FROSTROOT_WINDOW_DEMO` makes `frostroot window` run against a fake
`gui.Commands` (`internal/wingui/demo.go`) instead of frostroot's own, so
that every screen, each failure kind and a long log can be shown without a
build: `FROSTROOT_WINDOW_DEMO=screen=fail-package`. `tab=Packages` opens
the form on that tab, and `dpi=144` lays the window out as at 150%. A demo
window takes no focus when it opens and remembers no position. It is for
screenshots and for looking at a screen while changing it; the README does
not mention it. The screens:

`home`, `home-empty`, `setup-guest`, `setup-qemu`, `new`, `edit`, `build`
(a build that runs until canceled, with a long log), `stopping`, `done`,
`canceled`, `vendor-done`, `offline-done`, `guest`, `guest-fetch`,
`guest-done`, `import`, `import-taken`, `import-done`, and a failure of
each kind the window has a screen for: `fail-package`, `fail-guest`,
`fail-qemu`, `fail-disk`, `fail-archive`, `fail-mirror`,
`fail-certificate`, `fail-certificate-store`, `fail-build`,
`fail-in-guest`, `fail-lock`, `fail-pool`, `fail-recipe`, `fail-fixable`.

## What was verified, and how

All of it on 2026-12-08, on the machine the window is for: Windows 10
Enterprise LTSC 2019 (1809, build 17763), an ordinary user, one 1920 by
1080 monitor at 100%. Go ran in the Ubuntu test VM, which cross-compiled
the Windows binaries.

- **The checks.** `scripts/check.sh --only fmt,vet,windows,shellcheck,lint`
  in the VM: all five pass, lint with 0 issues.
- **The unit tests, on Linux, with `-race`:** `internal/wingui` (the
  Controller against a Host that records pages: every screen, every
  failure kind and its fix, the job model, the settings, the icon, the
  package boundary) and `internal/cli`'s tests of `window` and of the
  double-click pass.
- **The Windows tests, on this machine:** `internal/wingui`'s test binary,
  cross-compiled, passes all of its tests, the nine that open the real
  window among them. Those open it hidden, so nothing appeared on the
  desktop: home and a new image saved through the controls' own messages;
  a refused name; a job followed from its own goroutine and canceled; the
  layout at 96 and at 144 DPI; every control inside the window on seven
  screens; a second `Run` for the same data directory returning without a
  window; the form's tabs turned; a log left where it was scrolled and
  followed at its end; Esc. `internal/cli`'s tests pass on Windows too:
  302 pass and 8 skip themselves.
- **Every platform.** `CGO_ENABLED=0 go build ./...` in the VM builds for
  windows/amd64, windows/arm64, linux/amd64, linux/arm64 and darwin/arm64.
  For windows/386 the module does not build, and did not before this
  work: `internal/pool/fetch.go` passes a constant of 2 GiB where an `int`
  is taken. `internal/wingui` itself vets for windows/386.
- **The scenario, on this machine:** `windows-window` passes, 39 checks:
  the real `frostroot.exe`, started as a double-click starts it, against
  frostroot's real commands in a data directory of the scenario's own. It
  opens Windows' folder dialog from the window, gives it a folder and
  presses its button, so the COM calls behind the dialogs have run for
  the folder dialog; the file and save dialogs are the same code with
  other options, and have not been opened.
- **By eye, in screenshots** taken with `PrintWindow` and read back: at
  100%, home, home with the guest image missing, the form's Image,
  Packages and Other packages tabs, a running build, the failure for a
  missing package, the certificate offered from the store, and the import
  page with a name that is taken; at 150%, laid out with `dpi=144`, home,
  the Packages and Other packages tabs, a running build and the import
  page. Three things seen there were fixed: a sideways scroll bar in the
  steps list, a first window taller than the monitor at 150%, and a
  search field's button far from its field.

What was **not** verified, and why:

- **A real build through the window.** None was run. The window uses the
  guest image where frostroot keeps it, under `%LOCALAPPDATA%\frostroot`,
  and the owner's own is there and was not to be touched; pointing
  `LOCALAPPDATA` at a scratch directory means fetching the guest image
  again and a 40-minute build under emulation in a VM another session was
  using. The window calls the same `gui.Commands.Build` the web pages
  call, and its handling of a build's events is tested against scripted
  events, but no real build's events have gone through it.
- **150% for real.** The scale of this machine's monitor was not changed.
  `dpi=144` scales everything the window computes (fonts, sizes, the
  window itself); what Windows draws at the system's DPI, such as the
  check boxes in a list and the title bar, stays at 100% in those
  screenshots. `WM_DPICHANGED`, which a move between monitors of
  different scales sends, has no test and was never received here.
- **High contrast.** The theme was not switched. The window uses system
  colors only, and leaves its one colored bar to the text color in high
  contrast, but nobody has looked at it there.
- **The keyboard by hand.** Esc is tested. Tab order, Enter on the
  default button and Alt with a letter are `IsDialogMessageW`'s, and no
  key was pressed in the visible window: sending keys would have typed
  into whatever the person at the desk had in front.
- **The file and save dialogs, the message boxes, and Show in folder.**
  They are modal windows that wait for a person. The folder dialog is
  opened by the scenario; the file dialog (a certificate, the guest
  image) and the save dialog (the log) go through the same function with
  other options and were never opened, and no message box was shown.
- **Import, vendor and guest fetch for real**, and the certificate found
  in Windows' store: only against scripted commands.
- **Hiding the window under a running job and its coming back**: tested
  against the fake Host only.

So: the screens, the layout and the flows through `gui.Commands` are
checked; the pieces that need a person at the desk, or a real build, are
not. A person should try a dialog, a real build with Cancel, and the
keyboard before this is released.

## Where it does less than `frostroot gui`

- No notification outside the window when a job ends: it flashes in the
  task bar, and comes back if it was hidden.
- The questions are on tabs, not one page with folded sections and their
  summaries. A tab does not say what its answers are until it is opened.
- Package search shows the first 50 names and does not narrow by archive
  section.
- A tab's content does not scroll. At the smallest window the form's tabs
  fit; a failure page with a very long text shows it in a box that
  scrolls, but a page with many blocks on a small window is cut at the
  bottom, above the buttons, which always stay in sight.
- The chosen names of a search field are text in a field, not chips.
- The steps of a job say "done" and "now" in words, not marks.
- Explorer shows the default program icon for `frostroot.exe`.

## Decisions log

Appended as the work went. Each line: the choice, the alternatives, why.

1. **Toolkit: pure Win32 through `syscall`.** Alternatives and reasons
   are in "The toolkit" above.
2. **No resource file (`.syso`), so no manifest and no icon in the
   `.exe` itself.** The alternative was to commit a generated `.syso` or to
   write a resource compiler in Go. Visual styles and DPI awareness are
   done at run time instead, and the window's icon is made at run time; the
   cost is that Explorer shows the default program icon for `frostroot.exe`.
   A `.syso` would be the one binary file in the repository and would need
   a tool to regenerate; that is the owner's call.
3. **Package `internal/wingui` imports `internal/gui` and `internal/form`.**
   `gui` holds `Commands` and its types, which is the interface the brief
   names. It also holds an HTTP server, which `wingui` never touches. The
   alternative was to move the types to a third package, which would change
   the web GUI's code for no behavior. A boundary test holds `wingui` to
   those two and the standard library.
4. **The command is `frostroot window`; a double-click opens it.**
   Alternatives: a flag of `gui` (`gui --native`), which would make one
   command two programs; leaving the double-click on the web window, which
   is what the owner said they do not want. `frostroot gui` is unchanged.
5. **One window with pages, home as list and details.** Alternatives: a
   dialog per task (more windows to place and to remember), tabs for
   everything (a build is not a tab). The pages map onto the web screens
   one to one, so the view models can be checked against
   `internal/gui/pages/frostroot.js`.
6. **The form is tabs by the form's own pages, not the web GUI's folds.**
   The folds need a scrolling page, which Win32 does not give; tabs are
   what a Windows dialog uses for the same thing. A search field gets a tab
   of its own so that its list has room. Tabs are made from `Field.Page`,
   so a new field shows up on its page's tab, and a field of a kind the
   window cannot draw is shown with its answer and kept.
7. **The demo's fake `gui.Commands` is compiled into the binary.** The
   alternative, a test binary, cannot be double-clicked or driven by the
   scenario as the real program. It is about 600 lines.
8. **`FROSTROOT_DOUBLE_CLICK=gui`, and one line added to
   `scripts/e2e/windows-gui.sh`.** The brief said not to change the web
   GUI's tests, and also recommended that a double-click open the native
   window; the two meet in that scenario, which starts frostroot by a
   double-click to prove `gui`'s window. The variable lets a double-click
   still open `gui`, and the scenario sets it: what it proves is unchanged,
   and it now says so in a comment. `internal/cli`'s double-click tests
   call `runDoubleClicked` directly and were not touched. The alternative,
   leaving the double-click on `gui`, is one line in
   `App.doubleClickOpensWindow` if the owner prefers it.
9. **Every control is a child of the one window; the tab control is only
   its strip of tabs.** The alternative, a child window per tab page, needs
   a second window class and makes Tab order and background colors harder.
   The tab strip is created before its pages' controls, so Tab reaches it
   first, and its pages lie on the window itself, not on a tab's body.
10. **A page is rebuilt, not patched, when its structure changes.** `Show`
    destroys every control and makes the new page's, with redrawing off
    meanwhile; the control that had the keyboard keeps it when the new
    page has a block of the same ID. Only what changes many times a second
    (a job's log, bar and label) or under the person's fingers (the form's
    problems and preview) is changed in place. The alternative, diffing
    pages, was not worth its code.
11. **The window's background is the system's window color, not the
    dialog color.** Read-only text boxes, lists and the page then share one
    background, and high contrast needs nothing special.
12. **Closing the window under a job hides it rather than ending the
    process**, when the person says the job should go on. The web GUI's
    server does the same when its window is closed. There is no tray
    icon: starting frostroot again is how the window comes back, and it
    comes back by itself when the job ends. A tray icon is more code and
    more Win32 surface; it is the natural next step if a hidden build
    turns out to confuse people.
13. **Ctrl-C in the console `frostroot window` was started from stops the
    job and closes the window**, exit 130, as `gui` does. A double-click
    has no console.
14. **The scenario drives the window through COM UI Automation, from C#
    compiled by PowerShell** (`scripts/e2e/windows_window_uia.cs`). .NET's
    managed UI Automation client was tried first and called every Win32
    control a pane on this machine, Notepad's edit box included: its
    client-side providers fail to register in that PowerShell. The COM
    interface is what Narrator uses, and through it the window's buttons,
    fields ("Image name"), tabs and list rows have their kinds and names.
15. **No real build was run** (see "What was verified").
16. **The E2E workflow on hosted runners was not given `windows-window`.**
    Nothing was pushed, so a job there could not be tried, and whether a
    hosted runner's session shows a window that UI Automation can read is
    not known. It runs by hand, as `windows-gui` did before it had a job.
17. **`docs/VERIFICATION.md` has a paragraph for this work**, under no
    version: it is not released.
18. **CONTRIBUTING.md's list of dependencies is unchanged**: there is no
    new dependency to list. The package boundary is in AGENTS.md.

19. **The log stays where it was scrolled.** While its last line is in
    sight it follows new lines; scrolled back, it adds them without moving.
    `TestALogStaysWhereItWasScrolled` holds both on Windows, in the hidden
    window; nobody has watched it in a visible one.
20. **Ctrl+Tab and Ctrl+Shift+Tab turn the form's tabs.** The turning is
    tested; the key itself is read with `GetKeyState` and was not pressed.

## What I would do next

1. Have a person try it: a real build with Cancel, a folder dialog, the
   keyboard, high contrast, a monitor at 150%.
2. A scrolling page, so that small windows and long pages are not cut.
3. A manifest and an icon in the `.exe` (a `.syso`), if the owner accepts
   a generated binary file in the repository: Explorer's icon, and DPI
   awareness and visual styles without the run-time calls.
4. `windows-window` on the E2E workflow's Windows runner.
5. A tray icon while a job runs with the window hidden.
