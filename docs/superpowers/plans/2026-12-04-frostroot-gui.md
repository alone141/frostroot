# frostroot Implementation Plan: a GUI, served by `frostroot gui`

Date: 2026-12-04
Status: **partly built; see "Where it stands" at the end.** When this
was written no code was. The design is
[`2026-12-04-frostroot-gui.md`](../specs/2026-12-04-frostroot-gui.md), with
the owner's eight answers. The screens are the mocks in
[`../mocks/gui/`](../mocks/gui/README.md). Two questions are still open
(the spec's "Open questions for the owner"), and neither blocks pull
requests 1 to 4. Statements are marked **verified**, **read**
(`origin/master`, `4b881d4`) or **assumed**, as in the spec.

**Goal:** someone who has never opened a terminal, on a Windows 10 1809
with no admin, downloads one zip, double-clicks `frostroot-windows-amd64.exe`,
and gets every step in a browser page:

1. the guest image;
2. a new image's questions;
3. a build;
4. Import into WSL;
5. "Make it rebuildable offline";
6. Change, then "Rebuild exactly".

Every step runs the same code the commands run. A recipe, lock or
tarball made through the GUI is byte for byte what the CLI makes from
the same answers.

## Rules for every task

- Each task ends with `scripts/check.sh` clean, and with a commit as
  `alone141` that follows CONTRIBUTING.md.
- A behaviour change comes with a test that fails without it. Prove that
  with `scripts/mutate.sh --revert HEAD`, or with `--sed` when the revert
  can't compile, and write the result in the commit body.
- A pull request lists the scenarios it ran ("The scenarios, by pull
  request").
- The GUI never changes what a command does. A task that changes a
  command does it in the CLI first, with the CLI's tests, and the GUI
  then calls it.

## Pull request 0: the rest of the spike

No code in the tree. The programs that run are kept beside the spec as
`.txt` files, as the mirrors spec's are, and the spec's "What stays
assumed" is updated with each result.

1. **Item 1 again, with Go.** A Go console binary, started:
   - from Explorer;
   - from `cmd`, from PowerShell and from Git Bash;
   - as `frostroot.exe` with no arguments through a shortcut.

   Record the console count each time, and whether the window flashes.
2. **Items 2 and 3, the browser fallback.**
   - On a fresh LTSC 2019 VM: what opens an `http://` URL.
   - `MessageBoxW` from a binary that has freed its console.
3. **Item 4, WSL 2.** On Windows 10 22H2 or Windows 11: a server on
   `127.0.0.1` inside a WSL 2 distribution, reached from Windows at
   `localhost`.
4. **Item 5, two builds in one process.** On a branch that is never
   merged: call `runBuild`'s body twice in one test, with `builder`'s
   `fakeBootstrapper`. List every process-wide thing it touches:
   - signal handlers;
   - the working directory;
   - the umask;
   - the environment;
   - the package index cache;
   - `holdRoot`.

   Pull request 1 then designs around that list.
5. **Item 7, a network that re-signs HTTPS.** Use a test proxy whose
   root is added only to the Windows user store:
   - `guest fetch` succeeds;
   - a build in the guest fails, with which words;
   - the root is found by the failing chain's issuer.
6. **Item 8, the QEMU candidates.** For each Windows build of QEMU
   11.1.0 that is a candidate:
   - where its source is;
   - its licence files;
   - the size of only what `vm` runs;
   - whether it runs unzipped, with no install, as an ordinary user, on
     1809 and on 22H2.

   The owner picks one, which is the spec's open question 2.
7. **Item 9, `import` where `wsl --import` exists.** Run the `import-boot`
   scenario on Windows 10 22H2 and on Windows 11, for 24.04 and 26.04.
   Record which WSL version the distribution gets. If it differs from
   what `wsl --import` gives, ask the owner again before pull request 2.

## Pull request 1: the commands' bodies, without the printing

No behaviour change. The existing tests prove that; the CLI's output
does not change by a byte.

8. **Split each command.** `runInit`, `runEdit`, `runBuild`,
   `runVendor`, `runGuestFetch` and `runImport` each become two parts:
   - flag parsing and printing, which stay in `run…`;
   - a body that takes a context, typed options and a sink for events,
     and returns a result and an error. The body neither prints nor
     exits.

   `plainProgress`, the full-screen view and `reportGuestStep` become
   sinks. The signal handling stays in `run…`, and so does the "Ctrl-C
   again" of `guestInterrupts`. Apply what pull request 0's item 4
   found.
9. **The error classifier.** `reportBuildFailure`'s `errors.Is` list,
   apt's words for a missing package, and the mirror's messages become
   one function, `classifyFailure(err) failureKind`. Each kind
   carries its exit code: `NoQEMU`, `QEMUVersion`, `NoGuest`, `NoRoom`,
   `MirrorUnreachable`, `PackageMissing`, `Certificate`, `PoolIncomplete`,
   `Interrupted` and `BuildFailed`, and the rest of today's list.
   `reportBuildFailure` uses it.
   - **Test:** every error in today's list maps to the exit code it
     returns now, one table row each.
   - AGENTS.md's line "A new error the user can fix must be added to the
     `errors.Is` list in `reportBuildFailure`" is changed to name the
     classifier.
10. **Readiness.** The host checks that `runBuildInGuest` makes first
    (`remote.StepCheckHost`) become `checkReadiness(…)
    (readiness, error)`:
    - QEMU and its version;
    - the guest image and its pin;
    - `frostroot-linux-amd64`;
    - the free disk against the floors.

    On Linux it checks for `mmdebstrap`. `runBuildInGuest` calls it.
    - **Test:** each missing piece gives the error it gives now.

## Pull request 2: what the owner decided for the CLI

Each task is user-visible, so it updates the README and the command's
usage text in the same commit.

11. **The Windows timezone.**
    - `form.Host` gains a source for the Windows zone name.
      `internal/cli` fills it from the registry, in a Windows-only file.
    - `HostTimezone` maps the name through an embedded copy of CLDR's
      `windowsZones.xml`, with its licence beside it.
    - **Tests:** `Turkey Standard Time` gives `Europe/Istanbul`; an
      unknown name gives UTC; on Linux, `/etc/timezone` still decides.
    - **Scenario:** `tui`. The plain interface's questions and their
      order don't change.
12. **`import` on every Windows.**
    - The usage text and the README stop saying "for a Windows without
      `wsl --import`".
    - Nothing in the code refuses such a Windows today (**read**:
      `import.go` has no such check). If pull request 0's item 7 found a
      difference in WSL version, this task waits for the owner.
    - **Scenario:** `import-boot` on 1809 and on 22H2.
13. **`vm.Finder` looks beside the binary.**
    - The order becomes `FROSTROOT_QEMU`, `qemu\` beside the running
      binary, `PATH`, then `%ProgramFiles%\qemu`.
    - **Test:** the `vm_test.go` table gains the row, with
      `FROSTROOT_QEMU` still first.
14. **The Windows zip.**
    - **The pin:** the QEMU build's URL and SHA-256, in a pin file like
      `guestpin.go`.
    - **`release.yml`:**
      1. fetch the QEMU archive and refuse it on a checksum mismatch;
      2. copy only what `vm` runs, plus the licences;
      3. write `qemu\SOURCE.txt`;
      4. zip it with both binaries;
      5. attach the zip and the QEMU source tarball to the release;
      6. add the zip to `SHA256SUMS`.
    - **README:** the Windows section says "download the zip", and the
      QEMU setup becomes the fallback.
    - **Scenarios:** `wsl-boot` from the unzipped release built by a
      dry run of the workflow on a fork, or by the same steps by hand.

## Pull request 3: `internal/gui`, the server

No pages yet. The API is exercised by tests and `curl`.

15. **The package and its boundary.**
    - `internal/gui` imports `form` and the standard library only.
    - It defines `Commands`, its event type and its failure kinds.
    - AGENTS.md gains `gui` in "Package boundaries", with this rule:
      "`gui` imports only `form`; the Charm libraries, go-toml, zstd,
      xz and `x/crypto/ssh` stay where they are".
16. **The server and its security.**
    - `127.0.0.1` on a random port.
    - The token in the opened URL, swapped for an `HttpOnly`,
      `SameSite=Strict` cookie.
    - The `Host` check, the `Origin` check on every `POST`, no CORS, and
      the CSP header.
    - **Tests with `httptest`:** without the cookie, 403; a wrong `Host`,
      403; a cross-origin `POST`, 403; a `GET` that would change state
      doesn't exist (a table over every route); the token is never in a
      response or a log.
17. **The job.**
    - One job at a time; a second gets a refusal that names the running
      one.
    - Events go to every connected page through `EventSource`. Cancel
      ends the job's context.
    - The last outcome is kept for the next page.
    - **Tests:** with a fake `Commands` in the test file: two `POST`s;
      cancel mid-job; a page that connects late gets the state; each
      failure kind arrives as its kind.
18. **The routes.**
    - readiness;
    - images: the list, new, open a folder;
    - the form: `FieldsFor` as JSON, the values, the search;
    - build, offline build, vendor, guest fetch, import;
    - Show in folder;
    - the folder and file picker;
    - Quit.

    `internal/cli/gui.go` implements `Commands` with pull request 1's
    bodies.
    - **Test:** `TestGuiServesEveryField` holds the form route to every
      `form.Field`, and the "More" fold to any field the layout doesn't
      name.
19. **`frostroot gui` and its lifetime.**
    - The command takes `--port` and `--no-browser`.
    - `gui.json`, written to a temporary file and then renamed, holds the
      address and token. A second start opens the browser at the running
      server.
    - The server exits after 10 minutes with no page and no job.
    - Usage text and README.
    - **Tests:** a second start finds the first through an injected
      file; the idle timeout through an injected clock.

## Pull request 4: the pages

20. **The pages from the mocks.**
    - `mock.css` and `mock.js` become `gui`'s stylesheet and script. The
      mock bar and the notes are removed, and every hard-coded answer is
      replaced by data from the API.
    - The questions are rendered from `FieldsFor`, with the layout's
      visible keys (name, user, packages) and folds.
    - The GUI's defaults: the three packages ticked; images in
      `%LOCALAPPDATA%\frostroot\images\<name>` or
      `$XDG_DATA_HOME/frostroot/images/<name>`.
    - The mocks' design rules are checked screen by screen.
21. **Picking files and folders.** The server-side picker. A
    certificate for `[certificates]` is copied into the recipe
    directory's `certs/`, and DER is converted to PEM.
    - **Tests:** a path outside the recipe directory is refused, as
      `recipe.Validate` refuses it.
22. **The certificate from the Windows store.**
    - `pki` gains a Windows-only reader for the `ROOT` stores, with no
      policy.
    - On a `Certificate` failure, `cli` takes the failing host's chain,
      finds its root in the store, and the page offers it.
    - **Tests:** the chain matching, with certificates made in the test;
      the store reader behind an interface faked in the test file.
    - **Scenario:** `certificates`, and by hand on pull request 0's
      re-signing proxy.
23. **The double-click and the IE fallback.**
    - No arguments, with a console count of 1: run `gui` and
      `FreeConsole`.
    - If the default browser's ProgId is `IE.HTTP`, show the message box
      instead of opening the browser.
    - Every page starts with a block that IE renders and a modern
      browser hides.
    - **Test:** the decision as a pure function of (arguments, console
      count). The calls themselves are checked by hand.
24. **The `gui` e2e scenario.**
    - `scripts/e2e/gui.sh` starts `frostroot gui --no-browser` and reads
      the token from `gui.json`.
    - Through the API with `curl`, it makes an image, builds it, vendors
      it and rebuilds it offline.
    - It checks the lock and the tarball against a CLI build of the same
      answers, and that the offline rebuild is byte-identical.
    - Its README entry goes in `scripts/e2e/README.md`.
25. **Verification by hand**, written in `docs/VERIFICATION.md` after
    it ran:
    - the whole path on a Windows 10 1809 VM as an ordinary user, from
      the zip, in Firefox and in Chrome;
    - the Linux desktop path in one browser;
    - the headless path through `ssh -L`.

## The scenarios, by pull request

| Pull request | Touches | Scenarios |
|---|---|---|
| 1 | every command's body, the failure messages | `offline-identical`, `no-build-leaks`, `failed-build`, `mirror`, `tui`, and `import-boot` on 1809 |
| 2 | the form's default, `import`, QEMU's lookup, the release | `tui`, `tui` with `E2E_DISTRO=fedora`, `import-boot` (1809, 22H2), `wsl-boot` from the zip |
| 3 | a new package; no command changes | none beyond `scripts/check.sh` |
| 4 | the pages, certificates, the double-click | `gui`, `certificates`, `wsl-boot` through the GUI |

## Out of scope

The spec's non-goals:

- capture;
- listening beyond loopback;
- Internet Explorer;
- an installer, a tray icon, an auto-update;
- `--answers` and `--progress=json` for scripts.

Also out: the open question about the guest's overlay on another drive.

## Where it stands, 2026-12-08

What is on `master`, by pull request of this plan. Tests that only a
real build can make were left to another machine and are listed in the
issues named; until those have run, "a build works through the GUI" is
unverified.

| Plan | Merged as | What it holds | Left to test |
|---|---|---|---|
| 1 | #195 | The bodies (`build`, `vendor`, `guestFetch`, `importTarball`, `writeAnswers`) and their `sink`, `classifyFailure`, `checkReadiness`. The command line's words did not change by a byte: 169 captures on Linux and 102 on Windows compared with `master`. | #200 |
| 3 | #197 | `internal/gui`: the server, its checks, the one job, the routes; `frostroot gui`. | #200 |
| 4, tasks 20, 21, 24 | #201 | The pages, drawn from the API; the three default packages; the certificate copied into `certs/`; `scripts/e2e/gui.sh`, written and never run. | #202 |

Not on `master` when this was written: pull request 2 (the Windows
timezone and QEMU beside the binary are written, on a branch; `import`
on every Windows no longer waits, see the spec's item 9; QEMU in the zip
waits for the spec's open question 2), tasks 22 and 23 of pull request
4, and pull request 0's items that need a fresh LTSC 2019 (what opens an
`http://` URL there, and the Internet Explorer fallback).

Task 14, QEMU in the zip, is written on the branch
`feat/qemu-in-the-zip`, after the owner said "include qemu in the zip"
without naming a build. The build is the one frostroot was already
measured with, chosen by default and the owner's to change: QEMU 11.1.0
for Windows by Stefan Weil, `qemu-w64-setup-20260811.exe`. What was done
(the pin, the folder and the source below are superseded by the owner's
decision of 2026-12-09, in the note after this list; what was tested on
the LTSC 2019 machine was tested of that folder, not of the one frostroot
builds now):

- **The pin** is `internal/vm/qemupin.go`: the installer's URL and
  SHA-512, and two source archives with their SHA-256. `vm` accepts the
  pinned version and no other (`measuredQEMU` is made from it), and the
  scripts read the pin with sed; `ci-windows.sh` keeps no copy.
- **The folder** is made by `scripts/qemu-bundle.sh`, for the release and
  the E2E workflow alike: the two programs, the 104 DLLs their import
  tables reach (10 of the installer's 114 are left out: ANGLE's GL and
  Vulkan stand-ins, which only a GL display loads), five files of
  `share\`, the installer's licence texts and `SOURCE.txt`. 165 MB
  unzipped, against 1.2 GB for the whole installer; the zip is 56 MB.
  `scripts/windows-zip.sh` zips it in byte order with fixed times: two
  zips of one tree were one SHA-256.
- **The source** is not QEMU's release tarball alone: the installer's
  programs are built from commit e470268ff4 of Stefan Weil's tree
  (repo.or.cz `qemu/ar7.git`), which merges v11.1.0 into his own changes,
  and differs from the release in some 200 files. The release attaches
  that commit as a tarball (fetched with git and made with `git archive`
  and `gzip -n`, the bytes repo.or.cz's snapshot link served once; the
  link now answers programs with a bot check) and QEMU's 11.1.0 tarball,
  which holds the firmware's sources the first lacks. The DLLs' sources are not
  attached; see the spec's open question 2.
- **Tested on the LTSC 2019 machine**: the folder, made on Windows from
  the local installer and on Linux from a download, was the same bytes
  both ways and the same as the machine's unpacked installer; from it,
  QEMU booted the pinned guest image to Linux's user space under TCG, and
  `frostroot.exe build` from the unzipped zip, with nothing else of
  QEMU on the machine's search path, took its QEMU and stopped at the
  missing guest image. Without `vgabios-stdvga.bin` or `efi-virtio.rom`
  QEMU refused to start; without `kvmvapic.bin` it said an error and
  booted. Not run: the workflows; a full build from the zip is the E2E
  workflow's `qemu-beside`, and `wsl-boot` from the zip waits for a
  release or a dry run.

**The owner's decision of 2026-12-09: frostroot builds its own QEMU.**
The folder cut from Weil's installer held 104 DLLs of MSYS2 packages
whose versions the installer does not say, with no licence text and no
source for any of them, and none could be left out: the two programs
import every one, directly or through another, so the loader refuses to
start without it. What was done instead, on the branch
`feat/qemu-zip-licences`:

- **The build** is `scripts/qemu-build.sh`, in MSYS2's UCRT64 shell on a
  Windows runner: QEMU 11.1.0 from QEMU's own release tarball, the
  x86_64 system emulator alone with TCG, WHPX, user-mode networking and
  `qemu-img`, everything else off. `scripts/qemu-bundle.sh` is deleted.
- **The pin** is that tarball's URL and SHA-256. The installer's SHA-512
  and Weil's tree are gone from it; the installer's URL stays only as the
  hint `vm`'s error gives a person without the zip.
- **The folder** holds the two programs, 9 DLLs of 9 MSYS2 packages
  (libfdt, glib, iconv, intl, pcre2, pixman, slirp, winpthread, zlib),
  the same five files of `share\`, QEMU's licence texts, each package's
  licence texts under `licenses\`, `PACKAGES.txt` (each DLL's package,
  version and licence) and `SOURCE.txt`: about 34 MB, on a hosted runner.
- **The source** attached to a release is QEMU's tarball and MSYS2's
  source package of each of the nine packages at the version built with,
  about 230 MB together.
- **The workflows**: a job on `windows-latest` builds the folder, in
  `release.yml` for the zip and in the E2E workflow for the zip and for
  every Windows job, which no longer unpack the installer.
- **Not promised**: the build is not the same bytes twice, since MSYS2's
  compiler and libraries move. And the QEMU shipped is no longer the
  binary `windows-build` and `cross-host-identical` were measured with,
  which was Weil's, until the E2E workflow has run against this one.
- **Run so far**: the script once on a hosted `windows-latest` runner,
  where it built, both programs said 11.1.0, and `-accel help` listed
  tcg and whpx. Not run: either workflow as it is now written, a guest
  booted by this QEMU, or a build with it.

What the code taught, where it departs from this plan:

- **A `Commands` interface the server calls, not the bodies themselves.**
  `internal/cli/guicommands.go` implements it, beside `gui.go`, which
  holds the command.
- **The cookie holds a second secret**, not the token, so that no
  response carries the token; it is named after the port, since browsers
  keep cookies by host.
- **Readiness names the first missing piece only**, as `checkReadiness`
  does.
- **A failed build in the Windows guest arrives without its kind**: only
  the exit code crosses back. The pages show the guest's own lines.
- **The pages left out what the API could not serve**: a folder of the
  user's choice, where an import's files go, the sizes the mocks show, a
  guided QEMU install, and "changed since the last build" after a
  reload.
- **The rule "prove it with `scripts/mutate.sh`"** in "Rules for every
  task" was dropped for the whole project on 2026-12-05: AGENTS.md says
  running it is a choice.

Found on the way, outside the plan:

- "Test on Windows" failed in most runs since it was added, for a test
  helper that made symbolic links in a map's order (#199). #198 makes
  the job name a failing test as an annotation, for a network that
  cannot read a job's log.
- One lock's guest image differed between two hosts in one file, the
  build host's `resolv.conf` kept by systemd-resolved's maintainer
  script (issue #196). The pin in `guestpin.go` is therefore one
  machine's until that is fixed and the pin measured again.
