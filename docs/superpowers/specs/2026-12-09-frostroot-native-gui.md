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

## The toolkit

Three ways to make a native window from a Go program that is cross-compiled
with `CGO_ENABLED=0`:

| | Pure Win32 through `syscall` | lxn/walk | Gio |
|---|---|---|---|
| Dependency | none: the standard library's `syscall` (`LoadDLL`, `NewCallback`, `SyscallN`) | `github.com/lxn/walk`, `github.com/lxn/win`, `golang.org/x/sys`, and a manifest resource linked in as a `.syso` | `gioui.org` and about ten modules under it |
| Maintained | by us | no: its last release is from 2020 and its last commits from 2021, with hundreds of open issues | yes |
| Controls | Windows' own | Windows' own | drawn by Gio: nothing on screen is a Windows control |
| Look on 1809 | the system's, with visual styles | the system's | Gio's own, the same everywhere |
| Accessibility | Windows' controls answer UI Automation and screen readers by themselves | the same | none on Windows: UI Automation sees one empty window, so neither Narrator nor a test can read it |
| DPI | ours to do: `WM_DPICHANGED`, sizes computed from the window's DPI | per-monitor in recent commits, with known gaps | its own |
| Testability | plain Go view models; the window itself through UI Automation | the same | pixels only |
| Binary size | about 60 KB of code | about 2 MB | about 6 MB |
| Cost | the bindings and a small layout engine are ours to write and keep: about 2000 lines | someone else's abandoned code to own the day it breaks | not what was asked for: it is not a native control |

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
bindings and a layout engine. They are small because the window is built
from a short list of blocks (see "How it is built"), not from arbitrary
layouts.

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
when the job ends. Stopped, the job is cancelled as Cancel does and the
window closes when it has cleaned up.

## The developer's switch

`FROSTROOT_WINDOW_DEMO` makes `frostroot window` run against a fake
`gui.Commands` (`internal/wingui/demo.go`) instead of frostroot's own, so
that every screen, each failure kind and a long log can be shown without a
build: `FROSTROOT_WINDOW_DEMO=screen=fail-package`. `dpi=144` lays the
window out as at 150%. It is for screenshots and for looking at a screen
while changing it; the README does not mention it.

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
   scenario as the real program. It is about 400 lines.
