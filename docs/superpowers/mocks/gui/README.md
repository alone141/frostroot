# frostroot GUI mocks

Clickable mocks of a frostroot GUI that is as easy to use as possible, made
to decide what the GUI is before its spec is written. Open `index.html` by
double-clicking it: plain HTML, one stylesheet (`mock.css`) and a little
script (`mock.js`), no build step, no network. Running screens move on by
themselves; "back" and "next" above each window walk the flow, and the
light/dark button checks both themes. Narrow the browser to about 400 px for
the small window.

Under each window a yellow note says which frostroot command the screen runs,
what it decides for the user, and what is open. That note is the contract:
the GUI only drives `init`/`edit` (answers on standard input to `--plain`),
`build --plain`, `vendor`, `guest fetch` and `import`, so that it cannot
drift from the CLI.

The questions, their titles, help text, order and defaults are
`internal/form`'s (`Fields`, `FieldsFor`, `Defaults`, the catalogs). The step
lines are `reportGuestStep`'s in `internal/cli/guestbuild.go` (PR #192) and
`builder`'s phase titles. The failure texts are the messages in
`internal/cli`, `internal/remote` and `internal/vm`, rewritten for someone who
has never opened a terminal, with the original folded under "What frostroot
said".

## Design rules the mocks follow

- One primary button per screen, and it is the next useful thing.
- No flag and no path the user did not choose. Paths frostroot picks
  (`%LOCALAPPDATA%\frostroot\…`, the WSL install folder) are never shown.
- Nothing is asked up front that a failure can detect: the certificate is
  asked after a download fails on a re-signed connection, the mirror after
  the archive cannot be reached.
- Exit 1 ("something you can fix") always gets a fix button; exit 2 ("the
  build failed") gets the first error, Show log, Try again and "Save the log
  for IT"; exit 130 says nothing was written.
- frostroot's own words where they are good: "guest", "rebuilt exactly",
  "byte for byte", "the mirror is yours to trust".
- Windows 10 1809 without admin is the target that shapes every screen; the
  Linux desktop differs only in setup and in having no guest.

## Screens

### 1. First run on Windows

| Screen | Runs | Decides for the user |
|---|---|---|
| `setup.html` Get ready to build | nothing: looks for QEMU, the guest image, `frostroot-linux-amd64` | Shown only when something is missing; one button for the first missing thing; says "no administrator" up front. |
| `setup-qemu.html` Set up QEMU | opens the QEMU download page; then watches for QEMU | One sentence on QEMU. Suggests an install folder in the user's profile (no admin) with a Copy button; notices QEMU by itself; remembers its folder and passes `FROSTROOT_QEMU`, so nobody edits PATH. |
| `guest-get.html` Get the guest image | `guest fetch`, or `guest fetch --from FILE` | Download is primary; the offline file is on the same screen, not behind a question. |
| `guest-fetch.html` Downloading | `guest fetch` | The bar moves in the tenths frostroot prints; Cancel is one Ctrl-C; done goes to Home. |
| `guest-cert.html` The network re-signs connections | `guest fetch --ca-bundle FILE` (or `--insecure`, folded) | Shown only after a TLS failure. The file is remembered and passed to every later command. The no-check download is offered only here, where the pinned checksum decides trust. |
| `guest-from-file.html` From a file | `guest fetch --from FILE` | Same bar as a download. |
| `setup-linux.html` First run on Linux | `pkexec apt-get install mmdebstrap ubuntu-keyring` | Same shape, shorter list; the command is folded for those who prefer to type it. |

### 2. New image

| Screen | Runs | Decides for the user |
|---|---|---|
| `home.html` Your images | nothing | The list of images, with New image as the primary; "rebuildable offline" is a visible state. |
| `new.html` New image | `init --plain` with the answers piped in, plus `--distro`, `--target`, `--mirror`, `--ca-bundle` only when changed | init's questions in `FieldsFor`'s order. Visible: name, user, packages. Folded with their answers in the summary: Version (release, distribution, target), System, Extra software sources, Network (certificates and the mirror). Fedora and Disk change the questions live. The folder is made for the user; "Create and build" is one click from questions to a build. |
| `folder.html` Where should it live | nothing (picks init's directory) | Reached only from "Change". Never overwrites a recipe; offers to open it instead. |
| `image.html` The image, not built | nothing until Build | One Build button; says the time and free space before it is pressed. |

### 3. Build

| Screen | Runs | Decides for the user |
|---|---|---|
| `build.html` Building | `build --plain` | `reportGuestStep`'s steps as rows, the build's phases nested under "Building", raw lines folded under Details; one Cancel; closing the window does not stop the build. |
| `build-stopping.html` Stopping | (the one Ctrl-C already sent) | No second "stop now" button. |
| `build-cancelled.html` Stopped | nothing (exit 130) | Says the promise: nothing written, the previous build as it was. |

### 4. Done

| Screen | Runs | Decides for the user |
|---|---|---|
| `done.html` Ready | nothing (reads build's stdout) | Where the file is, with Show in folder; Import into WSL is primary; "Make it rebuildable offline" is `vendor`, named for what it gives. |
| `import.html` Import, with `wsl --import` | `wsl --import NAME DIR TARBALL` | Name is the image's; install folder chosen and folded; a taken name is caught before the press. |
| `import-old.html` Import, Windows 10 1809 | `frostroot import NAME DIR TARBALL` | The same screen; the user is never told which tool imports. Unregistering is never offered. |
| `import-run.html`, `import-done.html` | the import, then `wsl -d NAME` on "Open lab" | The pax records are "preparing the image for WSL". |
| `vendor.html`, `vendor-done.html` | `vendor --plain` | "Stop", not "Cancel": vendor resumes. The result is described as "copy the folder and it builds there the same". |

### 5. When something goes wrong

| Screen | frostroot's failure | Exit | Fix button |
|---|---|---|---|
| `fail-qemu.html` | `vm.ErrNoQEMU` / `ErrQEMUVersion` | 1 | Set up QEMU |
| `fail-guest.html` | `remote.ErrNoGuest` (missing, or an older frostroot's) | 1 | Get the guest image, then the build continues |
| `fail-disk.html` | `remote.ErrNoRoom` (Linux: `builder.ErrDiskTooSmall`) | 1 | Try again; Open Storage settings |
| `fail-mirror.html` | "could not fetch from … name it once: frostroot edit --mirror URL"; the recipe's mirror unreachable or lacking the release | 2; 1 | A mirror field and "Use this mirror and build" (`edit --mirror`, then `build`) |
| `fail-package.html` | "… does not have: NAMES" | 1 | Remove it and build (`edit`, then `build`) |
| `fail-build.html` | anything else: mmdebstrap or mkosi failed | 2 | none: the first error, Show log, Try again, Save the log for IT |

### 6. Change an image, rebuild offline

| Screen | Runs | Decides for the user |
|---|---|---|
| `image-built.html` Built and rebuildable offline | `build --offline`, or `build` for "Update packages and rebuild" | With an offline copy, "Rebuild exactly" is the primary. After a change the offline rebuild is not offered at all (`?changed`), so `--offline`'s refusal is never met. |
| `edit.html` Change lab | `edit --plain` with the answers piped in | The same form as New image, filled in; Save does not build. |
| `offline.html`, `offline-done.html` | `build --plain --offline` | The same screen as a build; the result repeats frostroot's "byte for byte". |

## Choices made for ease of use

- **Setup is a checklist that hides itself.** A ready machine never sees it.
  The QEMU step does the PATH/`FROSTROOT_QEMU` work for the user.
- **Detect, don't ask.** Certificate and mirror questions appear only after
  the failure that shows they are needed, with the fix on the same screen.
- **One form for new and change**, in init's order with init's words, with
  the five-second path visible (name, user, packages) and everything with a
  good default folded behind a summary of its current answer.
- **"Create and build" in one click**, from the questions straight to a
  build.
- **Outcomes, not commands:** "Make it rebuildable offline" (vendor),
  "Rebuild exactly" (build --offline), "Update packages and rebuild"
  (build), "Import into WSL" (wsl --import or import).
- **The build survives the window**: closing it does not stop a 15-minute
  build; a notification says when it ends.
- **No dangerous button**: no `--force`, no unregister, no second Ctrl-C, no
  `--insecure` for builds.
- **GB, not GiB**, and the drive letter, in the disk failure: the numbers
  Explorer shows.

## Choices to confirm (GUI defaults that are not init's)

The owner chose all three on 2026-12-04; the folder is
`%LOCALAPPDATA%rostroot\images\<name>`, not Documents. See
[the spec](../../specs/2026-12-04-frostroot-gui.md).

- New image starts with build-essential, python3 and git ticked; init starts
  with none.
- The timezone is mapped from Windows' zone; init on Windows answers UTC,
  because it reads `/etc/timezone`.
- The default folder is Documents › frostroot › &lt;name&gt;. Documents is often
  OneDrive on corporate PCs, which would sync tarballs and gigabytes of
  vendor pool; `%USERPROFILE%\frostroot` may be wiser.
- The WSL install folder is under `%LOCALAPPDATA%\frostroot\wsl\<name>`.

## Questions the spec has to answer

Answered or carried on in
[`2026-12-04-frostroot-gui.md`](../../specs/2026-12-04-frostroot-gui.md):
a local page served by `frostroot gui`, in the same process, so 1-3, 6-8,
10-12 are settled there; the rest are its open questions or non-goals.

**Shape and packaging**

1. **Native window or local web page?** A local page (a small server in
   frostroot, `frostroot gui`, opening the default browser) reuses these
   mocks almost as they are, needs no GUI toolkit and works the same on
   Windows and Linux; but a browser tab is easy to lose, a locked-down
   browser may refuse `localhost`, and closing the tab must not stop a
   build. A native window (WebView2 on Windows, which 1809 may lack unless
   the Evergreen runtime is installed, needing no admin per user; or a Go
   toolkit) feels like an app and can sit in the tray. The mocks assume
   "a window" and work for either.
2. **Packaging.** One `frostroot-gui.exe` beside `frostroot.exe` and
   `frostroot-linux-amd64` in the release zip, unzipped anywhere, no
   installer and no admin? A Start menu shortcut needs something to make
   it (the GUI on first run?). On Linux: the same binary and a `.desktop`
   file, or a package.
3. **How it finds frostroot.exe.** Beside itself, always (the zip holds
   both), with the version checked to be its own, so a GUI never drives a
   frostroot whose questions it does not know? Or is the GUI frostroot
   itself (`frostroot gui`), which removes the question and the version
   skew?
4. **Execution policy.** The mocks never run PowerShell scripts; the GUI
   must run `frostroot.exe` and `wsl.exe` directly, never a `.ps1`.
5. **QEMU.** Should the release ship QEMU 11.1.0 (GPL-2.0, with its source
   offer) so step 1 disappears? If not, should `vm.Finder` also look in
   `%LOCALAPPDATA%\Programs\qemu`, the folder the GUI tells people to use?

**The contract with the CLI**

6. **Answers.** Piping answers into `--plain` ties the GUI to the question
   order. An answers file (`init --answers FILE`, `edit --answers FILE`) and
   a way to read a recipe's answers (`edit --print-answers`, from
   `form.FromRecipe`) would keep the GUI's form and the CLI's in step, and
   would let `edit` switch the family or target, which `edit --plain`
   cannot.
7. **Progress.** The GUI parses stderr words ("frostroot: Update package
   index", "  40%  …", reportGuestStep's lines). A `--progress=json` (step,
   phase, percent, log path, the failure's kind) would let the words change.
8. **Search.** Other packages and Python packages search frostroot's index,
   which only the TUI can today; a `frostroot search` or a library call is
   needed.
9. **State.** "Does the recipe still match the lock, and is `vendor\`
   complete?" and "is this machine ready to build?" are asked without
   running a build: a `frostroot status` / `build --check` would answer
   them from frostroot's own rules.
10. **Cancel on Windows.** A GUI process sending one Ctrl-C to a console
    child: CREATE_NEW_PROCESS_GROUP and GenerateConsoleCtrlEvent, or a stop
    file frostroot watches? When, if ever, does the GUI send the second?
11. **Who holds a build when the window closes.** The GUI process in the
    tray, or a detached helper?
12. **Errors by kind.** The fix screens key on exit codes and on words
    ("x509", "does not have:", "could not fetch from"). A machine-readable
    error kind would be sturdier.

**Behaviour**

13. **Certificates.** Export the proxy's root from the Windows certificate
    store (on a domain PC it is usually there, so `guest fetch` succeeds
    and only the build in the guest fails), instead of asking IT? Accept
    DER `.cer` files, or convert them? Does a chosen certificate go into the
    image (`[certificates]`), or only into the build (`--ca-bundle`)? The
    mocks put it in the image's Network section, defaulting to the image.
14. **Mirror.** Probe the archive at first run and offer the mirror before
    the first build fails? A non-interactive `edit --mirror URL` that does
    not need the form?
15. **Disk space.** A setting that moves only the guest's overlay to another
    drive (today `XDG_CACHE_HOME` moves the guest image too)? The floors
    (8 and 16 GiB) are provisional; the GUI must read them from frostroot.
16. **Import.** Always use `frostroot import`, on every Windows, so there is
    one path; or `wsl --import` where it exists? How is "exists" tested?
17. **The guest after an update.** Fetch the new pinned image in the
    background? Remove the old one (3 GB)?
18. **Capture.** Offer "Make an image of a WSL distribution I have"? It is
    Linux-only today.
19. **Fedora and disk images on Windows.** The mocks offer both (decision 8
    of the Windows builder plan takes them through the guest); confirm the
    disk image's own Done screen ("Show in folder", no Import).
