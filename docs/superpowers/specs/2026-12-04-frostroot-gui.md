# frostroot: a GUI for someone who has never opened a terminal

Date: 2026-12-04
Status: **the owner has answered eight questions** (below), four on
the mocks and four on this spec's first draft. Two questions are still
open and no code is written. The spike's items that a Windows 10 1809
machine can answer ran on 2026-12-04 ("The spike, first part"); the rest
need other machines and are pull request 0 of the plan,
[`2026-12-04-frostroot-gui.md`](../plans/2026-12-04-frostroot-gui.md). The parts marked **assumed** need the
spike listed in "What stays assumed" before the plan's tasks are final.
Every statement says how it is known: **verified** (run for this spec on
2026-12-04, on Windows 10 Enterprise LTSC 2019, build 17763), **read**
(in this repository's code at `origin/master`, `4b881d4`, which has
#192, the Windows guest build), or **assumed** (neither).
Built from: the clickable mocks in
[`../mocks/gui/`](../mocks/gui/README.md) (33 screens, `477b3d6`), which
are the screens this spec promises; where the two differ, this spec wins
and the mocks are updated.
Extends: [`2026-11-16-frostroot-wsl1.md`](2026-11-16-frostroot-wsl1.md)
(`import`) and the Windows builder (#192: `build` on Windows in the
Linux guest).

## The owner's answers, 2026-12-04

1. Native window or local page:

   > "local page it can work in different scenarios"

2. How the GUI finds frostroot: **part of frostroot.exe**, as
   `frostroot gui`.
3. Defaults that differ from `init`: **all three**. New images start with
   build-essential, python3 and git ticked. The timezone comes from
   Windows. Images live outside Documents, so OneDrive never syncs them.
4. Next: this spec, written from the mocks.

On the first draft's open questions, the same day:

5. `init` on Windows also takes the timezone from Windows: **yes, init
   too**.
6. QEMU: **ship it in a Windows release zip** (see "QEMU in the release").
7. A proxy's certificate: **the Windows certificate store first, then a
   file**.
8. Import: **`frostroot import` on every Windows**, never `wsl --import`.

## The owner's decision, 2026-12-08

Answer 1 was a local page. Once the GUI shipped inside `frostroot.exe`,
the owner revisited it:

> "If we have an independent executable, I don't want the GUI to be a
> web page."

Offered three ways, the owner chose **an app window with the same
screens**: frostroot opens a window of its own, with no tabs and no
address bar, through the Edge or Chrome already installed in its app mode
(`--app=URL`). The pages, the local server and everything tested of them
stay as they are. On a machine with neither browser, a tab of the default
browser opens, as before. Not chosen: embedding WebView2, which Windows 10
1809 does not ship, and a native rewrite. "The browser" below says what
now happens; answer 1 and the sections written from it are kept as they
were decided.

## The owner's decision, 2026-12-09

With `frostroot window`, a Windows program of its own
([its spec](2026-12-09-frostroot-native-gui.md)), on a branch, the owner
said:

> "I want to deprecate the web service."

Asked how far, the owner chose **marking it deprecated**: `frostroot gui`
keeps working, says on standard error each time it starts that it is
deprecated and names `frostroot window`, and its usage and the README say
so; no new feature goes into the pages or the server, and fixes still do.
Not chosen: removing it now, and deprecating it on Windows only.

Removal is a later release's, and waits for what the native window has not
shown yet: a real build and a real import through it. What removal takes
away, since the native window is Windows only: any window on Linux, and
the GUI over `ssh -L`. The types the native window shares with the server
(`gui.Commands`, its requests and events) live in `internal/gui` and move
out of it before the server goes. Everything below is kept as it was
decided.

## Goal

A person who has never opened a terminal gets frostroot's whole
everyday path from one icon:

1. Set the machine up.
2. Answer the questions.
3. Build.
4. Import into WSL.
5. Make the image rebuildable offline.
6. Change it later and rebuild it exactly.

Every step uses frostroot's own rules, words and outputs, and Windows 10
1809 without administrator rights is the hardest case it has to
handle.

## Non-goals

- A second implementation of anything. The GUI asks `internal/form`'s
  questions and runs the same code as `init`, `edit`, `build`, `vendor`,
  `guest fetch` and `import`. It adds no recipe field, no lock field and
  no build behaviour of its own.
- Listening beyond loopback. A headless Linux machine is reached through
  `ssh -L` (see "Where it runs").
- Internet Explorer 11 (see "The browser").
- `capture`. It is Linux-only and reads the machine it runs on, which
  isn't what someone at a Windows desktop means.
- An installer, an auto-update, a tray icon or a Start menu entry.
  The binary is the GUI.
- Several people on one machine sharing one GUI. Each user runs their own.

## The shape

### One binary, one command

`frostroot gui` starts a small HTTP server on `127.0.0.1` at a random
port, opens the default browser at it, and serves the screens. The
screens are embedded in the binary with `go:embed`. There is no
second executable, so the GUI and the CLI are always the same version.

**Double-clicking** `frostroot.exe` today prints the usage into a console
that Windows closes at once (**read**: `Run` with no arguments writes
`usageText` to stderr and returns 1). With no arguments, frostroot will run
`gui` when it is the only process attached to its console, which is the
case when Explorer started it (`GetConsoleProcessList` returns 1). It
then detaches from that console, so no black window stays open
(**assumed**: spike item 1). In a terminal, no arguments still prints
the usage and exits 1, as now. On Linux, `frostroot gui` is typed, or
started from a `.desktop` file the README shows.

### In the process, not through a pipe

The GUI calls frostroot's code in the same process. It does not run
`frostroot build --plain` and read its stderr. That settles five of the
mocks' twelve contract questions without adding anything to the CLI:

| Mocks' question | Settled by |
|---|---|
| Answers piped in order (6) | The page gets `form.FieldsFor` as JSON and sends back `form.Values`; `form.ToRecipe` writes the recipe. The questions come from the code at run time, not a copy. |
| Progress parsed from words (7) | The page gets `builder.ProgressEvent` and `remote.Step` as they happen. |
| Search (8) | The same package index the full-screen form searches (`packageindex.go`), served as JSON. |
| Ctrl-C on Windows (10) | Cancel ends the build's `context.Context`, which is what the first Ctrl-C does now (**read**: `guestInterrupts` calls `cancel()` on the first interrupt). There is no console event to forge and no second interrupt. |
| Errors by kind (12) | The `errors.Is` list in `reportBuildFailure` becomes a classifier that returns a kind. The CLI turns the kind into an exit code and the GUI turns it into a fix screen, so a new error the user can fix reaches both. |

`edit --answers FILE`, `--print-answers` and `--progress=json` are
therefore **not** part of this spec. They stay ideas for scripting, not
something the GUI needs.

The same in-process design lets the GUI change an image's family or
target, which `edit --plain` cannot: `form.ToRecipe` already carries every
answer across the switch (AGENTS.md, "A new recipe field …").

### The packages

- **`internal/gui`** (new): the HTTP server, the embedded pages, the
  session token, and the state of the one running job. It imports `form`
  and the standard library, and nothing else from frostroot.
  - It defines a `Commands` interface: init, edit, build, vendor, guest
    fetch, import, readiness, search.
  - It defines its own event and error-kind types.
  - It never prints and never exits.
- **`internal/cli/gui.go`** (new): `runGui` and the type that implements
  `gui.Commands` by calling what `runInit`, `runEdit`, `runBuild`,
  `runVendor`, `runGuestFetch` and `runImport` call. The work is pulling
  each command's body out of its flag parsing and its printing, so that
  the CLI and the GUI share the body. Only `cli` prints or exits, as now.
- The Charm libraries stay in `tui`. `gui` imports no Charm, no go-toml
  (`form` does the recipe), no zstd or xz, and no `x/crypto/ssh`. The
  package-boundary rules in AGENTS.md gain one line for `gui`.

### One job at a time

The server runs at most one job (build, vendor, guest fetch, import),
since a Windows build takes the guest's memory and a whole CPU budget.
A second Build while a job runs is refused with a screen that names the
running job. `holdRoot` already refuses two builds of one recipe
directory (**read**). The GUI keeps that and adds the global limit of
its own.

## The process's lifetime

- The server keeps running while a job runs, whatever happens to the
  page. Closing the tab doesn't stop a 15-minute build: the server keeps
  it, and opening the GUI again shows it running.
- A second `frostroot gui`, or a second double-click, finds the running
  server and opens the browser at it. The server records its address and
  token in `%LOCALAPPDATA%\frostroot\gui.json` (on Linux,
  `$XDG_RUNTIME_DIR/frostroot-gui.json`), written as every output is:
  to a temporary file, then renamed. There is no `chmod`.
- With no job running and no page connected for 10 minutes, the server
  exits. The page has a Quit link that does the same at once.
- When a job ends with a page open, the page shows a browser notification,
  if the user allowed it. With no page open, the result waits on Home:
  the lock and the tarball are on disk, and the server keeps the last
  job's outcome.

## Where it runs ("it can work in different scenarios")

| Scenario | How | Build runs |
|---|---|---|
| Windows 10 1809 or newer, no admin | double-click `frostroot.exe` | in the Linux guest under QEMU (#192) |
| Windows with a WSL distribution that has frostroot | `frostroot gui` inside WSL, browser on Windows at `localhost` | in WSL, as `build` does there; `/mnt` is still refused |
| Linux desktop | `frostroot gui`, or the `.desktop` file | natively |
| Headless Linux build machine | `ssh -L 8765:127.0.0.1:8765 host frostroot gui --port 8765 --no-browser`, browser on the laptop | on that machine |

The WSL row needs the Windows browser to reach a server inside WSL at
`localhost`. WSL 1 shares the loopback, and WSL 2 forwards it by default
(**assumed**: spike item 4). `--port` and `--no-browser` are the only flags
`gui` has, and the command prints the address on stdout when it can't open
a browser.

"Show in folder" opens Explorer (`explorer.exe /select,PATH`) or the
Linux file manager (`xdg-open DIR`) on the machine the server runs on.
Over `ssh -L`, that machine is the remote one. The page hides the button
unless the server was started without `--no-browser`.

## The local server's security

A page on loopback can still be reached by any other site the user
visits, so:

- **Token.** The opened URL carries a 256-bit random token once. The server
  swaps it for an `HttpOnly`, `SameSite=Strict` cookie and redirects to a
  URL without it. Every request without the cookie gets 403.
- **Host check.** A request whose `Host` is not `127.0.0.1:PORT` or
  `localhost:PORT` gets 403, which defeats DNS rebinding.
- **Origin check.** Every state-changing request is a `POST` whose
  `Origin` must be the server's own. No CORS headers are sent, ever.
- **Content Security Policy:** `Content-Security-Policy: default-src
  'self'` on every page.
- **Embedded assets only.** No asset comes from the network: no fonts,
  no CDN.
- **No paths from the browser.** A path the user picks is checked by the
  same rules as the CLI's. The recipe's relative paths stay inside the
  recipe directory, as `recipe.Validate` already holds them.
- **No credentials in the log.** The server's log and its error pages
  quote no credentials, as the CLI's messages already don't (AGENTS.md,
  Trust).

## The browser

- **Supported browsers:** the pages target current Chrome, Edge and
  Firefox. They are plain HTML, the mocks' CSS custom properties, and
  JavaScript without a framework or a build step. `fetch` carries JSON,
  and `EventSource` (server-sent events) carries a job's progress.
- **Windows 10 LTSC 2019 has no Edge.** It ships Internet Explorer 11,
  which has neither CSS custom properties nor `EventSource` (**assumed**).
  On the machine this spec was written on, a 1809 LTSC, the default
  browser is Firefox and Chrome is installed, but Edge isn't (**verified**:
  the `http` ProgId is `FirefoxURL-…`; `msedge.exe` is absent and
  `chrome.exe` present). The WebView2 runtime is present (**verified**:
  `…\Microsoft\EdgeWebView\Application`), which keeps a native window
  open as a later option without changing the pages.
- **If the default browser is Internet Explorer** (the ProgId is
  `IE.HTTP`), frostroot does not open it. It shows a Windows message
  box: "frostroot needs Chrome, Edge or Firefox. Open this address in
  one of them:" followed by the URL (**assumed**: spike item 2). Every
  page also starts with a short block that IE renders and a modern
  browser hides, saying the same thing.

### Since 2026-12-08: a window of its own

By the owner's decision of 2026-12-08 the pages open in a window, not a
tab (**read**: `internal/cli/gui.go`, `guibrowser.go`).

- **Which browser.** `FROSTROOT_GUI_BROWSER`, the full path of a browser
  built on Chromium, wins; one that is not a file is refused (exit 1).
  Otherwise, on Windows, `msedge.exe` under `%ProgramFiles(x86)%`,
  `%ProgramFiles%` and `%LOCALAPPDATA%` (`Microsoft\Edge\Application`),
  then `chrome.exe` under `%ProgramFiles%`, `%ProgramFiles(x86)%` and
  `%LOCALAPPDATA%` (`Google\Chrome\Application`); the default browser,
  read from the `http` `UserChoice` ProgId (`MSEdgeHTM…`, `ChromeHTML…`),
  wins when it is one of those found, and the first found otherwise. On
  Linux, `microsoft-edge`, `google-chrome`, `google-chrome-stable`,
  `chromium` and `chromium-browser` on `PATH`, in that order.
- **The window.** That browser is started, detached, with `--app=` and
  `--window-size=820,860`, and no `--user-data-dir`: the window belongs to
  the browser's own profile, so frostroot writes no profile and no
  first-run screen appears. On Windows it is given the address with the
  token, as the URL handler was; on Linux the `file://` address of the
  launch page beside `gui.json`, so that the token stays out of every
  process's arguments.
- **No such browser.** A tab of the default browser opens as before, and
  stderr says once that frostroot opens in its own window when Edge or
  Chrome is installed. A browser that does not start falls back the same
  way. `--tab` asks for the tab; `--no-browser` is unchanged. On this
  spec's 1809 machine Chrome is installed and Firefox is the default, so
  Chrome's window opens.
- **Closing the window closes frostroot.** Once a page has followed the
  events, a server whose pages are in a window stops (exit 0) when no
  page, no job and no request has been there for 20 seconds, enough for a
  reload or for `EventSource` to reconnect. A running job keeps it up, and
  the 20 seconds start when the job ends. Before any page has connected,
  and in a tab, the 10 idle minutes of "The process's lifetime" decide, so
  a window that never appeared does not end the server at once.
- **The pages.** With no address bar there is no back button and no
  reload: every screen has its own way back, `document.title` names the
  screen and frostroot, and the page names an icon, `/favicon.svg`, served
  from the binary behind the guard.
- **Internet Explorer** is never the window's browser. On a machine with
  neither Edge nor Chrome the tab still opens in whatever the default
  browser is; the message box above is not in the code (**read**: nothing
  under `internal/` names `IE.HTTP`).

## The screens

The mocks are the screens; `../mocks/gui/README.md` lists them by flow.
The mocks' design rules become requirements:

- One primary button per screen.
- No flag, and no path the user didn't choose.
- Nothing is asked up front that a failure can detect.
- Exit 1's kinds get a fix button. Exit 2 gets the first error, Show log,
  Try again and Save the log. A cancelled job says nothing was written.
- frostroot's own words.

What changes from the mocks:

- **The note under each mock** says "Runs `frostroot …`". In the GUI it
  is the function the screen calls. The README gains a table of screen
  and CLI command, so a reader can do by hand what the GUI does.
- **Picking a file or folder.** A browser gives a page a file's contents
  but not its path. A folder for an image, the guest's `--from` file and
  a `--ca-bundle` file are therefore chosen with a server-side picker:
  the server lists the folders, starting in the user's profile and
  showing the drives. A certificate for `[certificates]` is copied into
  the recipe directory, as the recipe requires, whichever way it was
  picked.
- **Import** is `frostroot import` on every Windows (the owner's
  answer 8). `import.html` and `import-old.html` become one screen, and
  "a taken name is caught before the press" uses the same check `import`
  makes.
- **Setup** has no QEMU step on a complete zip (the owner's answer 6).
- **The certificate screen** first offers the root Windows already
  trusts (the owner's answer 7), and only then asks for a file.
- **The questions are rendered from `form.FieldsFor`** at run time. The
  order, titles, help text and defaults are the form's. The GUI's own
  layout only decides which `Field.Key`s are visible (name, user,
  packages) and which are folded under a summary. A field the GUI
  doesn't know lands in a fold called "More", so a new recipe field
  shows up in the GUI without a GUI change.

## The GUI's defaults (the owner's answer 3)

The packages and the folder apply only to an image made with the GUI's
New image. The timezone is `form`'s, so `init` on Windows uses it too
(the owner's answer 5). The plain interface asks the same question in the
same order; only its default changes, and the README and `init`'s usage
say so.

- **Packages.** build-essential, python3 and git start ticked. The GUI
  adds them to `form.Defaults`'s values before the first screen, and the
  user can untick each one.
- **Timezone from Windows.** The Windows zone name (the registry's
  `TimeZoneKeyName` under
  `HKLM\SYSTEM\CurrentControlSet\Control\TimeZoneInformation`, readable
  without admin, **assumed**) is mapped to an IANA zone by CLDR's
  `windowsZones.xml`. The table is embedded the way `zone1970.tab` is,
  and its licence is recorded beside it. An unmapped zone falls back to
  UTC, as `HostTimezone` does now.
  - **read:** `form.HostTimezone` reads `/etc/timezone` and answers UTC on
    Windows.
  - **Change:** `form.Host` gains the Windows source, with a test that
    injects the registry value.
- **Where images live.**
  - On Windows: `%LOCALAPPDATA%\frostroot\images\<name>`. It is never
    synced to OneDrive, needs no admin, and the user never sees the path
    except through Show in folder.
  - On Linux: `$XDG_DATA_HOME/frostroot/images/<name>`, which defaults to
    `~/.local/share/…`.
  - An existing folder can be opened from Home ("Open an image folder"),
    so a recipe made with `init` anywhere works in the GUI too.
- **WSL install folders.** `%LOCALAPPDATA%\frostroot\wsl\<name>`, as in
  the mocks.

## Readiness and the first run

Home asks the server whether the machine is ready, without running a
build. The server answers from the checks `build` makes first on Windows
(**read**: `remote.StepCheckHost`):

- QEMU found, and its version;
- the guest image present and the pinned one;
- `frostroot-linux-amd64` beside the binary;
- the free disk against `remote`'s floors.

On Linux it reports whether `mmdebstrap` is present instead. The
checks are pulled out of `runBuildInGuest` into one function that both
callers use, so the floors and the pin are never written into the GUI.
The mocks' setup checklist shows exactly the missing items.

With QEMU in the release zip (next section), a machine that unzipped
the release has QEMU, and setup is only the guest image. The mocks'
`setup-qemu.html` and `fail-qemu.html` stay for a zip whose `qemu`
folder was deleted, or quarantined by security software. Their fix
becomes "Unzip frostroot again", not a trip to QEMU's site.

## QEMU in the release (the owner's answer 6)

*The owner's decision of 2026-12-09: frostroot builds its own QEMU.* The
zip no longer carries part of a prebuilt QEMU. What is below was decided
first and stays as it was written; where it says where the QEMU comes
from, what its licences and sources are, and how large it is, this note
replaces it.

- **What changed.** The release workflow builds QEMU 11.1.0 on a Windows
  runner, in MSYS2's UCRT64 environment, with `scripts/qemu-build.sh`,
  from QEMU's own release tarball, which `internal/vm/qemupin.go` pins by
  its SHA-256. It builds the x86_64 system emulator alone, with TCG, WHPX,
  user-mode networking and `qemu-img`, and every other optional feature
  off. `scripts/qemu-bundle.sh`, which cut the folder out of Stefan
  Weil's installer, is gone, and so are the installer's SHA-512 and
  Weil's tree from the pin; the installer's URL stays only as the hint
  `vm`'s "QEMU not found" gives a person who does not use the zip.
- **Why.** The folder cut from the installer held 104 DLLs, of MSYS2
  packages whose versions the installer does not say, with no licence
  text for any of them and no source to attach. None could be dropped
  either: the two programs import every one of them, directly or through
  another, so the Windows loader refuses to start without it, whether
  frostroot's command line ever reaches its code or not. Only a QEMU
  built without those features loads fewer.
- **What the zip holds now.** The two programs, nine DLLs of nine MSYS2
  packages (libfdt, glib, iconv, intl, pcre2, pixman, slirp, winpthread,
  zlib), the same five firmware files, QEMU's licence texts, the licence
  texts each package ships under `licenses\`, `PACKAGES.txt`, which names
  each DLL's package, version and licence, and `SOURCE.txt`: about 34 MB,
  as a hosted runner built it. The release attaches QEMU's tarball and
  MSYS2's source package of each of the nine packages at the version
  built with, about 230 MB together.
- **What is not promised.** The build is not the same bytes twice: MSYS2's
  compiler and libraries move, and `PACKAGES.txt` records which ones a
  folder was built with. And the QEMU frostroot ships is no longer the
  binary the earlier measurements were made with: `windows-build` and
  `cross-host-identical` ran Weil's build of 11.1.0. Until the E2E
  workflow has run them against frostroot's own build, nothing recorded
  says that build boots the guest and builds an image; one run of the
  script on a hosted runner showed that it builds, says its version and
  lists the tcg and whpx accelerators, and no more.

- **The zip.** Today a release is three loose files:
  `frostroot-linux-amd64`, `frostroot-windows-amd64.exe` and `SHA256SUMS`
  (**read**: `release.yml:46-73`). A Windows user must already fetch two
  of them, since `build` on Windows needs `frostroot-linux-amd64` beside
  the `.exe`. The release gains `frostroot-windows-amd64.zip`, holding
  both binaries and a `qemu\` folder, and named in `SHA256SUMS`. The
  loose binaries stay for scripts and for Linux. The README's Windows
  section tells people to download the zip. It contains only what `vm` runs:
  `qemu-system-x86_64.exe`, its DLLs, the edk2 firmware under `share\`,
  and the licences. No tools, no other targets.
- **Where it comes from.** QEMU's project publishes no Windows binaries of
  its own (**assumed**). The release takes one pinned build of QEMU
  11.1.0. Its URL and SHA-256 are recorded in a pin, the way the guest
  image's are (`internal/remote/guestpin.go`), and `release.yml` refuses
  an archive whose checksum differs. Which build is pinned is open
  question 2.
- **Licence.** QEMU is GPL-2.0. The same GitHub release carries the
  exact source tarball of the pinned build, and the zip's `qemu\COPYING`
  and `qemu\SOURCE.txt` say where that source is. *As built: two archives, Weil's
  tree at the commit the programs name and QEMU's 11.1.0 release for the
  firmware; the DLLs' sources are not among them (open question 2).
  Superseded on 2026-12-09 by the note at the head of this section.*
- **Finding it.** `vm.Finder` looks, in order:
  1. `FROSTROOT_QEMU`;
  2. `qemu\` beside the running binary;
  3. `PATH`;
  4. `%ProgramFiles%\qemu`.

  Today it looks at `FROSTROOT_QEMU`, `PATH` and `%ProgramFiles%\qemu`
  (**read**: `internal/vm/vm.go:128`). A user's `FROSTROOT_QEMU` still
  wins. The bundled QEMU comes before `PATH`, so that frostroot runs the
  version it was tested with. `ErrQEMUVersion` stays, for a
  `FROSTROOT_QEMU` or `PATH` copy that is too old.
- **Size.** The zip grows by the QEMU folder (**assumed**: well under
  200 MB; the spike measures it). *Measured 2026-12-08: the `qemu`
  folder is 134 MB, the unzipped zip 165 MB with both binaries, the zip
  56 MB. Superseded on 2026-12-09: the folder frostroot builds is about
  34 MB.* The guest image is still fetched by
  `guest fetch`, not bundled.
- **The CLI too.** A command-line user of the zip no longer installs QEMU
  either. The README's Windows section, `vm`'s tests and the scenarios'
  setup change with it.
- **Security software.** A quarantined DLL shows up as `ErrNoQEMU`, or as
  QEMU failing to start. The fix screen says the zip's `qemu` folder is
  incomplete and names security software as the likely cause.

## A proxy's certificate (the owner's answer 7)

On a network that re-signs HTTPS, frostroot on Windows already trusts
the Windows certificate store for what it fetches itself, because Go
verifies with Windows' chain engine (**assumed**: spike item 7). So
`guest fetch` succeeds, and it is the build inside the Linux guest that
fails, since the guest knows only Ubuntu's roots. `build` on Windows
already passes `--ca-bundle` into the guest (**read**:
`guestbuild.go:71,109`).

When a build in the guest fails on a certificate, the GUI:

1. Connects once, from Windows, to the host that failed, and takes the
   chain it is shown.
2. Looks for that chain's root in the user's and the machine's `ROOT`
   stores. Reading them needs no admin (**assumed**).
3. If the root is there, it asks: "Your network re-signs secure
   connections with a certificate called *SUBJECT*, which this PC
   already trusts. Use it for frostroot too?", with one button, Use it.
   The certificate is written as PEM to the recipe directory's `certs/`
   and named in `[certificates]`, so the image trusts it too. The mocks'
   Network section keeps the choice to use it for the build only, as
   `--ca-bundle`.
4. If it isn't there, it asks for a file, as the mocks'
   `guest-cert.html` does, and accepts PEM or DER (`.cer`), converting DER
   to PEM.

No certificate is taken until the user presses Use it, and only a root
that Windows itself trusts is offered. The code that reads the store
lives in `pki`, Windows-only, with no policy; `cli` decides when to ask.

## What follows

1. The spike ("What stays assumed").
2. The plan, `docs/superpowers/plans/2026-12-04-frostroot-gui.md`, with
   these tasks, roughly in this order:
   1. pull the command bodies out of `cli`'s flag parsing and printing,
      with no behaviour change, so the existing tests prove it;
   2. the error classifier;
   3. the readiness check;
   4. `internal/gui`'s server, security and job;
   5. the pages from the mocks;
   6. the Windows timezone, in `form`, and so for `init` too;
   7. QEMU in the release: the pin, `release.yml`, the source tarball,
      and `vm.Finder`'s new order;
   8. the certificate from the Windows store;
   9. `import` on every Windows: its usage text and the README stop
      saying it is only for a Windows without `wsl --import`;
   10. double-click detection;
   11. the README, the usage text and the `gui` line in AGENTS.md.
3. Testing:
   - **Unit:** the handler is tested with `httptest` and a fake
     `Commands` in the test file: token, host and origin refusals, one
     job at a time, the event stream, and every error kind's screen.
     `TestGuiRendersEveryField` holds the "More" fold to every
     `form.Field`.
   - **End to end:** a new e2e scenario `gui` starts `frostroot gui
     --no-browser`, drives a real build through the HTTP API with
     `curl`, and checks the lock and the tarball against a CLI build of
     the same recipe.
   - **By hand, for `docs/VERIFICATION.md`:** the whole path on a Windows
     10 1809 without admin, and in Firefox and Chrome.

## The spike, first part (2026-12-04)

Run on Windows 10 Enterprise LTSC 2019, build 17763, as an ordinary user
with no elevated token (**verified**: `WindowsPrincipal.IsInRole
(Administrator)` is false). No Go toolchain was reachable there: the
default WSL distribution's folder had been deleted, and the other, Ubuntu
20.04, has no Go. So item 1 ran as a .NET Framework console program built
with the `csc` that Windows ships. The console calls are Windows', not the
language's, so the result carries over to a Go console binary. The program is
[`2026-12-04-frostroot-gui-spike-console.cs.txt`](2026-12-04-frostroot-gui-spike-console.cs.txt). It is
still re-run with the Go binary in pull request 0.

- **Item 1, double-click: verified.**
  - A console program started on its own console, by `Start-Process`,
    which is ShellExecute, as Explorer's double-click is, saw 1 process
    on its console. `FreeConsole` returned true, `GetConsoleWindow` then
    returned 0, and the process was still running 3 seconds later.
  - The same program started from `cmd /c` saw 2 processes and kept its
    console.
  - What is not yet seen: whether the console window flashes before
    `FreeConsole`. It is expected to show for a moment.
- **Item 6, the timezone: verified.** `TimeZoneKeyName` reads `Turkey
  Standard Time` without elevation. CLDR's `windowsZones.xml` maps that
  zone to `Europe/Istanbul` (**read**, CLDR).
- **Item 7, the certificate stores, in part: verified.** `Cert:\CurrentUser\Root`
  and `Cert:\LocalMachine\Root` both list without elevation, 61
  certificates each. 14 of the machine's roots are not from a public CA,
  which is what a domain's Group Policy puts there. Whether a fetch by Go
  on Windows trusts them, and whether a build in the guest then fails, needs
  a network that re-signs HTTPS, and is pull request 0's.
- **The browser: verified, for this machine.** Recorded under "The
  browser".

## What stays assumed (the spike)

1. ~~With no arguments and `GetConsoleProcessList() == 1`, `FreeConsole`
   makes the console window go away, and the server keeps running.~~
   Verified in the first part; re-run with the Go binary, from Explorer,
   and from PowerShell and Git Bash, where the count must be 2 or more.
2. `MessageBoxW` from a console binary that has freed its console shows
   the IE fallback.
3. A bare LTSC 2019 opens `http://` in Internet Explorer 11.
4. ~~On WSL 2, a server on `127.0.0.1` inside the distribution is reached
   from Windows at `localhost`.~~ Verified on 2026-12-07 on Windows 11 Pro
   25H2 with WSL 2.6.3.0: a server on `127.0.0.1:43999` inside the
   distribution answered 200 from Windows at `localhost` and at
   `127.0.0.1` (issue #196, section 6b).
5. Running `build`'s body twice in one process, one build after another,
   leaves nothing behind that changes the second: no signal handler, no
   working directory, no umask, no environment. A test builds twice
   with a fake bootstrapper and compares the results.
   **Done in pull request 1** (#195), which read the body for every
   process-wide thing it touches:
   - signal handlers: installed by `run…`, never by a body; one
     `os/signal` goroutine a process, whatever the number of builds;
   - the working directory, the umask and the environment: not changed;
   - the hold on the recipe directory (`holdRoot`): released before the
     body returns, so a second build of the same folder is not refused;
   - the package index cache: on disk only, nothing kept in memory;
   - flags: each command parses into a `FlagSet` of its own.

   `TestBuildTwiceInOneProcess` holds the body to it. What it does not
   cover: two jobs at once on one `App` are not safe (`KeyClient`,
   `RecipeDir`), which is why the server runs one job at a time, each on
   a copy of the `App`.
6. ~~`TimeZoneKeyName` is readable without admin on 1809.~~ Verified in
   the first part.
7. On a network that re-signs HTTPS with a root in the Windows store,
   `guest fetch` succeeds and a build in the guest fails on the
   certificate. The user's and the machine's `ROOT` stores are readable
   without admin.
8. The pinned QEMU build runs from an unzipped folder, with no install
   and no admin, on 1809; and how big it is.
9. `frostroot import` works on a Windows that has `wsl --import` (Windows
   10 22H2, Windows 11): `import-boot` there, for 24.04 and 26.04. Also,
   which WSL version the distribution gets: `WslRegisterDistribution`
   takes the machine's default (**assumed**). If that is what `wsl
   --import` would give, nothing changes for the user. If not, answer 8
   goes back to the owner.
   **Verified on 2026-12-07** on Windows 11 Pro 25H2 (issue #196, section
   6b), for 24.04 and 26.04: `frostroot import` and `wsl --import` of the
   same tarball both give WSL version 2, the default user the image's
   `wsl.conf` names, and systemd as process 1. Nothing changes for the
   user, so answer 8 stands. The `import-boot` scenario expected a WSL 1
   install directory (`rootfs`, `temp`) and must accept WSL 2's, a single
   `ext4.vhdx`. WSL 1 is not available on that machine; Windows 10 1809
   remains where it is checked.

## Open questions for the owner

1. **Disk space on another drive.** Should there be a setting that moves
   only the guest's overlay, given that `XDG_CACHE_HOME` today moves the
   guest image with it? The spec leaves it out of the first version.
2. **Which QEMU build to pin** (answer 6), once the spike has measured
   the candidates. *2026-12-08: the owner said "include qemu in the zip"
   without naming a build, so the zip carries the one frostroot was
   measured with, by default: QEMU 11.1.0 for Windows by Stefan Weil,
   `qemu-w64-setup-20260811.exe`, pinned in `internal/vm/qemupin.go`. A
   different build stays the owner's choice. Open with it, for the owner:
   the DLLs come from MSYS2 packages whose versions the installer does
   not record, so their sources are not attached and their licence texts
   are not in the zip (the installer ships none); one of them is
   Berkeley DB 6.2 (`libdb-6.2.dll`, which `libjack64.dll` loads), whose
   licence is the GNU AGPL, version 3, if it is Oracle's (**assumed**,
   not checked). Weil's tree was verified as the source of the programs
   by the commit their `--version` names; that a build of it gives these
   bytes was not.* *2026-12-09: answered, and the paragraph above is
   superseded. The owner's decision is that frostroot builds its own QEMU
   from QEMU's release tarball; the zip then holds nine DLLs, none of them
   Berkeley DB, each with its package, version, licence text and source.
   The note at the head of "QEMU in the release" says what changed, why,
   and what is not promised.*
