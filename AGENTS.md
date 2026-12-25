# AGENTS.md

For AI models and anyone else working in this repository.
[CONTRIBUTING.md](CONTRIBUTING.md) is the standard for code, tests and
commits; read it first. This file covers what CONTRIBUTING.md doesn't: how to
run things, the rules that are easy to break without noticing, and where to
find the project's state. Claude Code reads this file through
[CLAUDE.md](CLAUDE.md).

## What frostroot is

A Go command line that freezes an Ubuntu root filesystem for WSL. A recipe
(`frostroot.toml`) becomes a lock (`frostroot.lock`) and a tarball. The
tarball is built by driving [mmdebstrap], and `wsl --import` takes it as it
is. `vendor` downloads everything the lock names. `build --offline` rebuilds
from those files byte for byte. Builds need Linux: on Windows, `build`
starts a pinned Linux guest under QEMU, runs the Linux build in it over
SSH (`internal/remote`'s launcher) and brings the lock and the image back,
and `import` registers a tarball on a Windows without `wsl --import`.
`gui` serves the same commands on 127.0.0.1 (`internal/gui`), in the
same process, with its pages embedded in the binary
(`internal/gui/pages`), and shows them in an app-mode window of the Edge
or Chrome installed, or a tab of the default browser without either.
`window` runs the same commands in a window of Windows' own
(`internal/wingui`), a Win32 program with no browser and no server, and
is what a double-click on `frostroot.exe` opens. `gui` is deprecated, by
the owner's decision of 2026-12-09: it says so on stderr each time it
starts, gets fixes and no new features, and a later release removes it.
Until then its rules and scenarios below hold as they are.

The README's "Layout" section maps the packages.

[mmdebstrap]: https://gitlab.mister-muffin.de/josch/mmdebstrap

## Commands

| To | Run | Notes |
|---|---|---|
| Run every check before a push | `scripts/check.sh` | gofmt, vet with and without the integration tag, `go test -race`, the Windows build, shellcheck over `scripts/`, golangci-lint. About 2 minutes. CI runs the same script. |
| Test one package, or one test | `scripts/check.sh --only test -- -run TestName ./internal/cli/` | Arguments after `--` go to `go test`. |
| Run the unit tests on Windows | `scripts/check.sh --only windows-test` | Where `go env GOOS` is windows: `go test ./...` without `-race`. Anywhere else the step fails and says so; there, cross-compile the test binaries and carry them over, as "On a Windows checkout" says. Not a default step; CI's Windows job runs it. |
| Check for known vulnerabilities | `scripts/check.sh --only vuln` | Runs govulncheck against the toolchain go.mod pins. Needs the network. |
| Fuzz the parsers of hostile input | `scripts/check.sh --only fuzz` | Every `Fuzz` target for `FROSTROOT_FUZZTIME` (10s) each; CI runs them two minutes each, weekly. A crasher lands in the package's `testdata/fuzz`: commit it with the fix. |
| Run the integration tests as CI does | `scripts/integration.sh` | Real mmdebstrap and real mkosi. About 12 minutes in CI and much longer on a slow link; `FROSTROOT_INTEGRATION_TIMEOUT=90m` raises the 40m limit. Fails if a required test skipped or went missing. |
| Run the disk integration tests | `FROSTROOT_INTEGRATION_DISK=1 scripts/integration.sh -run 'TestIntegration.*Disk' ./internal/builder/` | A real 26.04 disk, read back with the host's e2fsprogs, util-linux, dosfstools and mtools, and its offline rebuild twice: about 30 minutes, 3 GB of downloads, 5 GB of disk. Never in CI, at the owner's choice; they skip without the variable. |
| Prove a test pins a fix | `scripts/mutate.sh --revert COMMIT` | Reverts the commit's non-test code, keeps its tests, and runs them. Exit 0 means the tests caught it. |
| Break one line and run the tests | `scripts/mutate.sh --sed FILE 'SED'` | Restores the file however the run ends. |
| Run real-build scenarios | `scripts/e2e/run.sh`, then `scripts/e2e/run.sh NAME` | No arguments lists them. Each scenario checks its own results. See [scripts/e2e/README.md](scripts/e2e/README.md). |
| Remove what the scenarios made | `scripts/e2e/clean.sh` | Deletes everything under `/var/tmp/frostroot-e2e-<uid>`. |
| Run the scenarios on hosted runners | the E2E workflow, `.github/workflows/e2e.yml` | On a push to a `test/...` branch or "Run workflow"; never on its own. Every Linux scenario in the environments below, the guest image against its pin, `gui-pages` in Chromium and Firefox, and on Windows QEMU built with `scripts/qemu-build.sh`, about 20 minutes, then with that QEMU `windows-build`, both halves of `cross-host-identical`, `windows-gui` and `import-boot`. Read the results in its annotations and summary; `scripts/e2e/ci-report.sh` writes them. |
| Re-record the TUI's golden frames | `FROSTROOT_UPDATE_FRAMES=1 go test ./internal/tui/` | Then read the diff; each frame is what a person sees. |
| Rebuild the guest image and check it against the pin | `scripts/guest-image.sh` | `vendor` and `build --offline` of `guest/` in a copy under `/var/tmp`, then `gzip -n -9`; prints the values in the pin's form and fails unless they are `internal/remote/guestpin.go`'s. Needs what a disk build needs, and the network for `vendor`. |
| Build the binary | `go build ./cmd/frostroot` | `frostroot version` shows the commit, with `+dirty` if there are uncommitted changes. |

### On a Windows checkout

The toolchain lives in WSL. Run every command above through the wrapper for
your shell:

- Git Bash: `scripts/wsl.sh scripts/check.sh`
- PowerShell: `.\scripts\wsl.ps1 scripts/check.sh`

They start WSL in the checkout rather than naming it with `--cd`, so they
work with the `wsl.exe` of Windows 10 1809 too, which has no `--cd`; on a
machine whose default distribution does not start, `FROSTROOT_WSL_DISTRO`
names another.

Some things run on Windows itself, without the wrappers: `frostroot.exe`'s
`build`, `guest fetch` and `import` (and `validate`, `version`, `vendor`);
the scenarios `windows-build`, the Windows half of `cross-host-identical`,
`import-boot`, `windows-gui` and `windows-window`, in Git Bash; and `scripts/check.sh --only windows-test`
in Git Bash, where Go for Windows is installed. Everything else goes
through the wrappers. `scripts/check.sh` only builds and vets the Windows
code; CI's Windows job runs its unit tests, and nothing runs `build` in a
guest but the scenarios. Without Go on Windows, cross-compile where Go
is, carry the files over, and run them on Windows, from PowerShell, `cmd`
or Git Bash:

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o frostroot-windows-amd64.exe ./cmd/frostroot
GOOS=windows GOARCH=amd64 go test -c -o wslapi.test.exe ./internal/wslapi/
GOOS=windows GOARCH=amd64 go test -c -o cli.test.exe ./internal/cli/
```

then `wslapi.test.exe`, `cli.test.exe -test.run 'Import|WSLConf'` and the
`import-boot` scenario. `build` on Windows needs the Linux binary beside
the Windows one and its SHA-256 compiled in, as the README's "Building on
Windows" shows: `CGO_ENABLED=0 GOOS=linux go build -o
frostroot-linux-amd64 ./cmd/frostroot`, then the Windows build above with
`-ldflags "-X frostroot/internal/cli.linuxBinarySHA256=<its sha256sum>"`. Every package's unit tests pass on Windows, each
test binary run from its package's directory (`go test -c` for each
package), and a test of something Windows lacks skips itself with the
reason; a change to code Windows runs is checked so too. Windows 10
before version 1903 starts no distribution from inside another, so there
neither `import` nor `import-boot` works from a WSL shell.

Hand-typed alternatives break in ways that are easy to miss:

- `wsl -- bash -lc '...'` goes through WSL's default shell, which expands
  every `$VAR` before your command sees it. The wrappers use `wsl -e`, which
  starts no shell.
- Git Bash turns `/var/tmp/x` into `C:/Program Files/Git/var/tmp/x` when it
  calls a Windows program. `scripts/wsl.sh` switches that off.
- golangci-lint is installed in `$(go env GOPATH)/bin`, which no login
  profile puts on PATH. `scripts/wsl-exec.sh` adds it.
- A variable set on the Windows side reaches WSL only if `WSLENV` names
  it. The wrappers forward every `FROSTROOT_*` and `E2E_*` variable and
  `SOURCE_DATE_EPOCH`, so `FROSTROOT_INTEGRATION_TIMEOUT=90m scripts/wsl.sh
  scripts/integration.sh` works. Any other variable has to be set inside
  WSL.
- Windows PowerShell 5.1 drops the double quotes inside an argument it
  passes to a native program. Put anything that needs them in a script file.
- frostroot refuses to build under `/mnt`, a Windows drive.
- WSL empties `/tmp`. Keep anything you need later under `/var/tmp` or `~`.

## Before you call a change done

- `scripts/check.sh` passes.
- A behavior change comes with a test that fails without it.
  `scripts/mutate.sh` can show that for a fix, by reverting it or breaking
  one line; running it is a choice, and a commit body says "with X
  reverted, TestY fails" only when that ran.
- If the change touches what the image holds, the lock, trust, or
  mmdebstrap's or mkosi's flags, run the matching scenario:
  - offline builds or reproducibility: `offline-identical`
  - certificates: `certificates`
  - anything the build uses but must not ship: `no-build-leaks`
  - hook text: `apt-trust`
  - pip's trust flags: `pip-trust`
  - the form: `tui`, and `tui` with `E2E_DISTRO=fedora`
  - the pages: `gui-pages`, with `E2E_BROWSER=chromium` and `firefox`
  - frostroot's own window (`internal/wingui`, `window` in
    `internal/cli`), or what a double-click opens: `windows-window`, in
    Git Bash on Windows, with `E2E_FROSTROOT` naming the `frostroot.exe`
    cross-compiled from the change; and `internal/wingui`'s tests on
    Windows, which open the real window without showing it. A change to
    how a screen looks is looked at too: `FROSTROOT_WINDOW_DEMO` (see
    "The native window" below)
  - the double-click, the Windows timezone or the Windows certificate
    store: `windows-gui`, in Git Bash on Windows, as an administrator for
    the store
  - capture: `capture-roundtrip`
  - what the imported distribution does at first login: `wsl-boot`, which
    also stands in for the README's manual release check
  - `import`, `internal/wslapi`, `internal/paxstrip`, or anything of what a
    tarball's pax records hold: `import-boot`, in Git Bash on a Windows
    without `wsl --import`, with a tarball built elsewhere and the Windows
    binary cross-compiled from the change, for 24.04 and for 26.04
  - anything of the launcher (`internal/remote`, `internal/vm`,
    `build` on Windows in `internal/cli`), the guest image or
    `internal/transfer`: `windows-build`, in Git Bash on the Windows
    machine with `E2E_FROSTROOT` naming the `frostroot.exe` cross-compiled
    from the change, the Linux binary beside it; with `E2E_DISTRO=fedora`
    and `E2E_TARGET=disk` too when the change can reach them
  - the QEMU pin (`internal/vm/qemupin.go`), `scripts/qemu-build.sh` or
    `scripts/windows-zip.sh`: the E2E workflow, which builds QEMU with the
    script on a Windows runner, runs every Windows scenario with that
    QEMU, and whose Windows half of cross-host builds from the zip made of
    it (`ci-windows.sh qemu-beside`). Nothing else runs the script: it
    needs MSYS2, and no check on Linux builds QEMU. A pin of another
    version changes the version `vm` accepts too
  - the launcher, the guest image, the guest's lock, or `internal/builder`,
    and every release: `cross-host-identical`, both halves, the Linux
    half in Linux and the Windows half on Windows, for Ubuntu, Fedora and
    a disk; the pull request names both checksums of each. Ubuntu and the
    disk must be one SHA-256; Fedora must list the same entries and is not
    promised the same bytes (see "Building on Windows" below). A target
    that fails it is a finding to report, not something to make pass by
    changing the builder's output
  - a new Ubuntu release: every one of them with `E2E_RELEASE` naming it,
    after a spike like the one in
    `docs/superpowers/specs/2026-09-28-frostroot-resolute.md`
  - anything of a Fedora build: `offline-identical`, `no-build-leaks` and
    `failed-build` with `E2E_DISTRO=fedora`, and `wsl-boot` on Windows
  - anything of a disk image, what it holds, the assembly or the lock's
    `[disk]`: `disk-boot`, and `offline-identical`, `no-build-leaks` and
    `failed-build` with `E2E_TARGET=disk`; the disk integration tests
    too, by hand, since CI never runs them
  - `[archive]`, what `build` asks a mirror, the lock check's source
    lines, or a new built-in URL: `mirror`
  - the pages or the server (`internal/gui`, `gui` in `internal/cli`):
    `gui`
- A new recipe field needs a form field, a mapping in `FromRecipe` and
  `ToRecipe`, and a line in the recipe template in `internal/cli/init.go`.
  Otherwise `edit` silently drops it. `TestRecipeRoundTrip` and
  `TestFormBindingCoversEveryField` catch most of this. A field no
  question asks is carried hidden instead, as `[python]` `index_url` and
  `[archive]` `url` are (`keyPythonIndexURL`, `KeyArchiveURL`), so that
  the plain interface's questions do not change. A field only one
  family asks names it in `Field.Families`, and one only one target asks
  (WSL's systemd, a disk's size) in `Field.Targets`; `ToRecipe` leaves its
  answer out of the other's recipe: an edit that switches the family or
  the target carries every answer into the switch. A WSL recipe names no
  target unless it already did, so that it stays the bytes it was.
- A user-visible change updates the README and the command's usage text in
  `internal/cli` together.

## Rules that are easy to break

**What reaches the image**

- Build-only apt settings go in through a `--setup-hook` and come out in
  the last `--customize-hook`. Never use `--aptopt` for them: mmdebstrap
  ships every `--aptopt` in the image. See `aptTrustSetupHook` in
  `internal/builder/bootstrap.go`.
- Only mmdebstrap or mkosi writes the tarball, and only the disk tools
  tree's programs write a file system or a partition table. Go code never
  makes an archive from a tree or a tree from an archive, and never walks
  or deletes a root filesystem, because ownership, hardlinks and
  capabilities would come out wrong; for a disk it renders text (the
  sfdisk script, fstab, grub.cfg, the units) and runs tools
  (`diskAssembly` in `internal/builder/diskassemble.go`). `internal/export`
  only names and places the tarball or the image, mkosi removes the Fedora
  tools tree it made, and `rm` removes the disk tools tree, in the user
  namespace that made it (`Bubblewrap.RemoveTree`). `import` copies a
  tarball block by block (`internal/paxstrip`), dropping only the pax
  records named `SCHILY.xattr.system.posix_acl_*`, which WSL 1 refuses;
  every other block passes through as it was read, which
  `TestCopyDropsOnlyTheACLRecords` holds it to. Windows unpacks it, and
  after a failed import `import` removes only names it knows with
  `os.Remove`, never a rootfs.
- Two offline builds of one lock are byte-identical. Online builds and
  offline builds are not promised to match. An offline build takes
  everything from the lock and never writes it: the frozen instant, the deb
  lines, apt's auto marks and the pip version.
- Nothing the build only used stays in the image, whether pip's reports,
  the wheels, `--ca-bundle` copies, the host's `resolv.conf`, the copy of it
  systemd-resolved's maintainer script keeps
  (`/etc/.resolv.conf.systemd-resolved.bak`), or the log the finalize
  script's own dnf5 queries write. If you stage a new file, a hook
  or the finalize script must delete it, and `no-build-leaks` must still
  pass.
- The host's environment must not change the result. mmdebstrap gets the
  host's environment without any `PYTHON*` or `PIP_*` variable
  (`hostEnvironment` in `internal/builder/bootstrap.go`), because it hands
  its environment to dpkg's maintainer scripts and py3compile is Python: a
  `PYTHONPYCACHEPREFIX` once put 930 caches under a directory named after
  the host into the image. The Python step drops both again, unsets the
  certificate path variables and sets `HOME`. mkosi builds the environment
  of what it runs itself, but reads `MKOSI_DNF` and `MKOSI_INTERPRETER`
  from its own, which `mkosiWrapper` unsets. Don't pass anything else
  through.
- Every value that reaches a shell is validated with a strict pattern and
  quoted with `shellQuote`. A hook never swallows a failure: no `|| true`.
  `TestHooksAndScriptNeverSwallowFailures` checks this.

**The lock**

- A failed or interrupted build writes no lock, no tarball and no temporary
  file, keeps its work directory, and leaves a previous image and its lock
  as they were. The tarball is staged in `dist/` under a temporary name
  (`export.Stage`), then the lock is renamed into place, then the tarball;
  a failure between them puts things back (`export.Unstage`,
  `restoreLock`).
- The lock format stays `version = 1`. A new field is optional and
  `omitempty`. An unknown field is an error, and every older lock must still
  load and rebuild.
- Package names belong in the recipe, versions in the lock. The recipe is
  intent and the lock is fact.
- A build without `[archive]` enables the archive's three pockets, and an
  offline build refuses a lock with fewer. With `[archive]`, the pockets
  are the ones the mirror had, the release's own always among them, and
  the lock's lines at its own `mirror` may carry `[trusted=yes]` only when
  the lock says `mirror_unverified`, and then all of them do
  (`checkLockSourceLines`).

**Trust**

- A mirror the recipe names in `[archive]` is the user's responsibility,
  by the owner's decision of 2026-12-02. Its lines carry `[trusted=yes]`,
  in the build and in the image; `build` says so on stderr and the lock
  records it. A `[[sources]]` entry always has a key. Without `[archive]`,
  the archive is checked with the host's Ubuntu keyring.
- Every primary key in a fetched key file must be pinned, not only the
  first, because apt trusts any key in a signed-by keyring.
  `TestFetchKeyRefusesAKeyAppendedToThePinnedOne` checks this.
- `build` never fetches keys. An offline build refuses a key or
  certificate file that changed since the lock was written.
- No credentials in a source URL or `index_url`, and no error message
  quotes them.
- Extra certificate authorities are added to the host's roots, never used
  in place of them. `--ca-bundle` reaches neither the image nor the lock.
- Every HTTP client comes from `pki.Transport`, which keeps the proxy
  environment and requires TLS 1.2 or newer. It is the only place
  `InsecureSkipVerify` is set. Every client names `pki.CheckRedirect`
  too, which never follows a redirect from https to anything else;
  `TestEveryClientChecksItsRedirects` reads the module for a client
  without it.
- A checksum decides what is trusted, not a server: the pinned pip's
  SHA-256, `--require-hashes`, and vendor's check before it renames a file
  into place. The first build from an unverified mirror is the exception,
  by the owner's decision: it has no checksum to hold the mirror to.

**Files and the network**

- Outputs are written to a temporary file in the same directory, then
  renamed. Never `chmod` them: it fails with EPERM on a Windows drive
  mounted in WSL. `internal/export` has the helper.
- Paths a recipe names are relative and stay inside the recipe directory.
  Everything read out of a lock is hostile input.
- `capture` only reads. It copies public signing keys and CA certificates,
  nothing else, and needs no root.
- Every network read has a size bound and a timeout, and honors the
  context. An apt index is bounded by the size its Release entry declares,
  read before decompression; a body no metadata declares a size for gets
  `index.Options.MaxBodyBytes`, and a server's own Content-Length only
  lowers that bound.
- The package index only suggests names. `internal/builder` never imports
  `internal/index`, and `--plain` never fetches.

**The command line**

- Only `internal/cli` prints or exits. Exit codes are 0, 1 (the user can fix
  it), 2 (the build failed) and 130 (interrupted). A new error the user can
  fix must be given a kind by `classifyFailure` in `internal/cli/failure.go`,
  a row of `failureSentinels` for a sentinel, and a row of
  `TestClassifyFailureKeepsEveryExitCode`; otherwise it exits 2.
  `reportBuildFailure` says each kind and exits with its code. apt's words
  for one, a package no repository has, are matched in mmdebstrap's output
  by the build's body instead (`explainBuildFailure`), said after it, and
  exit 1.
- Within `internal/cli`, a command's work is a body that neither prints
  nor exits: `build`, `vendor`, `guestFetch`, `importTarball` and
  `writeAnswers` take a context, their options and a `sink`, and return
  what they did and an error. `run…` keeps the flags, the signal handling
  and the words, and prints what the body tells its sink through
  `lineSink` or the full-screen view. A body installs no signal handler
  and changes nothing of the process: `TestBuildTwiceInOneProcess`.
  `frostroot gui` runs the same bodies through `guiCommands`
  (`internal/cli/guicommands.go`), each on a copy of the App made for its
  folder, with `guiSink` turning what they tell into a page's events. A
  change to what a command does is made in the command, never there.
- `build` never prompts. Results go to stdout; warnings and progress go to
  stderr. The line that a mirror is used unverified, and the note that it
  has no `-security`, are information on stderr and never change the exit
  code.
- mmdebstrap's process group gets SIGINT, never SIGKILL.
- The plain interface asks the same questions in the same order, because
  people pipe answers into it. It never asks the family or the target:
  `init --distro` and `init --target` answer them, and `form.FieldsFor`
  gives that family's and target's questions.

**Building on Windows**

- The launcher never reads inside an image. It checks the output it
  brings back against the size and SHA-256 the guest named and places it
  as a Linux build does; the lock is the one file it reads, as hostile
  input (`checkGuestLock` in `internal/remote/launcher.go`).
- Only the listed variables cross to the guest: `SOURCE_DATE_EPOCH` and
  the proxy variables, `guestVariables` in `internal/remote/environment.go`.
  A proxy at the host's loopback is rewritten to `10.0.2.2`, and said
  without its credentials. `FROSTROOT_VM_*` set the guest's machine and
  do not cross.
- `build` never downloads the guest image, and the frostroot program
  never downloads QEMU. `guest fetch` is the one way the image arrives,
  checked against the pin in `internal/remote/guestpin.go`. QEMU arrives
  in the release's Windows zip, or is installed by hand. The zip's QEMU
  is frostroot's own build, by the owner's decision of 2026-12-09: the
  release workflow builds it on a Windows runner (`scripts/qemu-build.sh`)
  from QEMU's release tarball, which `internal/vm/qemupin.go` pins, with
  only what `internal/vm`'s command line uses. Every DLL in the folder is
  named in its `PACKAGES.txt` with its MSYS2 package, version and licence,
  its licence texts are in the folder, and its source is attached to the
  release; a feature that makes QEMU load another library adds all of
  that or is not turned on. The build is not promised to be the same
  bytes twice.
- QEMU is ended only after the build in the guest has exited: a Ctrl-C is
  the guest build's SIGINT, and the guest is waited for while it cleans
  up. A second Ctrl-C is the one exception, and ends QEMU at once. The
  guest ends before anything is placed in `dist/`.
- An offline build in the guest of an Ubuntu WSL image or an Ubuntu disk
  is the bytes an offline build of the same lock on Linux writes, and
  `cross-host-identical` says so. A Fedora offline build in the guest
  holds the same files with the same contents, owners and times, but is
  not promised the same bytes, by the owner's decision of 2026-12-05:
  member order and which name of a hardlink group is stored as the file
  follow the directory order of the file system the image was assembled
  on. Don't change the Fedora builder to close that gap without the
  owner; two offline builds of one lock in the guest are still the same
  bytes, Fedora's too.

**The native window**

- `internal/wingui` is two halves, and a change goes in the right one.
  What a screen shows, and every decision, is plain Go: a `Page` of
  blocks that the `Controller` builds from `gui.Commands`, tested on
  Linux against a `Host` that records pages. The files that end in
  `_windows.go` only draw a `Page` and report what was pressed. A new
  screen, a new button or a new failure's fix is a change to the
  Controller and its tests; if it needs a kind of block the window
  cannot draw, that is a second, separate change to the renderer.
- Nothing but the window's own thread touches a control. Work runs in a
  goroutine (`Controller.async`, a job's `report`) and comes back through
  `Host.Post`. The window never calls the Controller from inside a
  message: it posts the call, because the Controller may answer by
  replacing every control, the one that sent the message among them.
- It calls `gui.Commands` in this process: it never starts
  `frostroot.exe` and never talks to `gui`'s server. One job at a time,
  as the server enforces; `Controller.startJob` is the one place a job
  starts.
- No dependency and no cgo: Win32 through `syscall`, every DLL by its
  full path in the system directory (`loadAPI`), comctl32 version 6
  through the activation context of shell32's manifest. The binary has
  no manifest and no resource, so visual styles and DPI awareness are
  set at run time, before the first window.
- The form's tabs are made from `form.Fields`. Don't name a field's key
  to lay it out unless it needs something no other field has (the
  certificate file button, the mirror); a field the window does not
  know must still appear, and `TestFormKeepsAQuestionItCannotDraw` holds
  that.
- What a screen says is `internal/gui/pages/frostroot.js`'s words where
  both have the screen. Change them together, or say in the commit why
  one differs.
- `FROSTROOT_WINDOW_DEMO=screen=NAME[,tab=TITLE][,dpi=144]` opens the
  window against `wingui.Demo`, which builds nothing, on any screen:
  `wingui.DemoScreens` lists them, each failure kind among them. Use it
  to look at a screen you changed, at 100% and at `dpi=144`; the README
  does not mention it.
- The Windows tests open the real window, never shown (`Hidden`), and
  must stay that way: no test shows a window, a dialog or a message box.

**Package boundaries**

- Each dependency is imported only where CONTRIBUTING.md's "Design" says:
  the Charm libraries in `tui`, zstd and xz in `deb` and `index`, go-toml
  in `recipe`, `golang.org/x/crypto/ssh` in `remote`.
- `builder` doesn't import `index`, and `pool` doesn't import `builder`.
- `gui` imports only `form`; the Charm libraries, go-toml, zstd, xz and
  `x/crypto/ssh` stay where they are. It defines `Commands`, which `cli`
  implements with the commands' bodies, and decides nothing itself;
  `TestImportsOnlyFormAndTheStandardLibrary` holds the boundary.
- `wingui` imports only `gui`, for `Commands` and its types, and `form`,
  and nothing outside the standard library; like `gui`, it decides
  nothing itself. `TestImportsOnlyGuiFormAndTheStandardLibrary` holds the
  boundary. `cli` is the only package that imports it.
- `deb`, `pgp`, `pki`, `distro`, `export`, `textdiff`, `paxstrip`,
  `wslapi` and `vm` import no other frostroot package. `deb`, `pgp`, `pki`,
  `paxstrip` and `wslapi` know nothing of recipes and hold no policy.
  `wslapi` is the only place `wslapi.dll` is named, and loads it by its
  full path in the system directory.

**Tests**

- CONTRIBUTING.md's "Tests" holds the rules for unit tests and fakes.
  Here, `httptest` counts as offline, and the environment is injected
  through `Getenv`.
- Integration tests carry the `integration` build tag, are named
  `TestIntegration*`, and call `skipUnlessMmdebstrapAvailable`, for
  Fedora `skipUnlessFedoraToolsAvailable`, or for the disk tools tree
  `skipUnlessDiskToolsAvailable`. `scripts/integration.sh` requires twelve
  of them by name, so renaming one means editing that list. The disk
  integration tests, `TestIntegration*Disk*`, are not among them: they run
  only with `FROSTROOT_INTEGRATION_DISK=1`, and `skipUnlessDiskIntegrationAsked`
  says so.
- New hook text is run through a real `sh`, with hostile paths.

## Where the state is

- **What is open:** GitHub issues. #85 indexes the 2026-09-19 audit, and
  each issue says whether it is fixed. Don't infer state from branch
  names; old branches linger.
- **Design:** `docs/superpowers/specs/` has one spec per version. Each is
  written before the code, then updated as the code teaches.
  `docs/superpowers/plans/` holds the task lists features are built from.
  `docs/superpowers/reviews/` holds dated findings. The audit there is a
  point-in-time record and is never edited after the fact; its issues
  track what changed.
- **Verification:** [docs/VERIFICATION.md](docs/VERIFICATION.md) records
  what was run for real, one paragraph per version. Add yours after you
  have run it, not before.
- **Releases:** `builder.Version` must equal the tag, or `release.yml`
  refuses to publish. Keep the line as `const Version = "X.Y.Z"`, because
  the workflow reads it with sed. Pushing the tag is the owner's decision.
  The workflow builds the Linux binary first and compiles its SHA-256 into
  the Windows one, zips the two with the `qemu` folder a Windows runner
  built with `scripts/qemu-build.sh` (zipped by `scripts/windows-zip.sh`),
  attaches QEMU's release tarball and the source package of every library
  in the folder, runs `frostroot.exe
  version` and the zip's QEMU on a Windows runner, and, when `guestReleaseTag` in `internal/remote/guestpin.go` is
  the tag, rebuilds the guest image with `scripts/guest-image.sh` and
  publishes it; keep that constant on a line of its own, since the
  workflow reads it with sed too. When the archive has dropped a package
  the guest's lock names and Launchpad does not give it, the rebuild
  takes the packages from snapshot.ubuntu.com at the lock's instant, as
  the E2E workflow does, in up to eight tries that keep what was
  downloaded (`--pool`); a release still fails when neither answers.

## Working agreements

- Only language models write code here, by the owner's decision of
  2026-12-25; CONTRIBUTING.md's "Who writes the code" is the rule. Don't
  ask a person to type a fix, and don't commit code one typed: write the
  change yourself from what it shows.
- A branch per change, and a pull request into `master`. Never commit to
  `master` directly.
- CI runs only on pull requests and on pushes to `master`, so open the PR
  to get checks. A pull request runs the quick jobs (format, vet, the
  tests on Linux and on Windows, lint, govulncheck), about three minutes;
  merge when they are green. The integration job runs only on `master`,
  after the merge, by the owner's decision of 2026-12-16: read its result,
  and if it fails, the next pull request fixes it before anything else
  lands. A change to Markdown or to `docs/` alone runs no CI at all, and
  merges without waiting.
- Commits follow CONTRIBUTING.md and are authored as
  `alone141 <68744286+alone141@users.noreply.github.com>`. Before the first
  commit, check that `git config user.name` and `git log -1 --format='%an'`
  agree: the local config has drifted once.
- Work that spans several pull requests gets a plan in
  `docs/superpowers/plans/<date>-frostroot-<topic>.md` before the code.
  Anything smaller needs none.
- Don't commit `vendor/`, `dist/` or a lock produced by a scenario. The
  one lock committed on purpose is `guest/frostroot.lock`, the guest the
  Windows build boots, which changes only with `guest/frostroot.toml`.
