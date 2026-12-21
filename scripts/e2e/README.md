# End-to-end scenarios

Some of frostroot's promises only a real build can check. Examples: two
offline rebuilds are the same bytes, nothing the build trusted for itself
ships in the image, and the full-screen form draws in a real terminal. Unit
tests can't reach these, and the integration tests
(`scripts/integration.sh`) check only a few. The scenarios here check the
rest. Each one runs the real binary, mmdebstrap and network, checks its own
results, and ends in a verdict.

```sh
scripts/e2e/run.sh                      # list them, with what each proves and how long it takes
scripts/e2e/run.sh pip-trust tui        # run some
scripts/e2e/run.sh all                  # run every one: about two hours
scripts/e2e/clean.sh                    # remove everything they made
```

On a Windows checkout, run these through `scripts/wsl.sh` or
`scripts/wsl.ps1`, like every other command, except the ones that put a
Windows binary through its paces, which run in Git Bash: see
[On Windows](#on-windows).

## The scenarios

| Scenario | Proves | Takes |
|---|---|---|
| `offline-identical` | Two offline rebuilds of one lock are byte-identical, the Python environment included, whatever `PYTHON` variables the build host has set (and for Fedora `MKOSI_DNF`), and leave the lock as it was; with `E2E_TARGET=disk`, two offline disk images are. | ~30 min, ~5 for Fedora, ~45 for a disk |
| `certificates` | `[certificates]` reaches the image and the lock. `--ca-bundle` reaches neither. Offline rebuilds are the same bytes with and without it. An offline build refuses a certificate changed under the lock. | ~30 min |
| `no-build-leaks` | Two online builds frozen at one instant over HTTPS, one plain and one with `--ca-bundle` and `--insecure`, come out the same bytes. No file in the image names the build's work directory. With `E2E_TARGET=disk`, the two disks' roots differ only in what carries the seed each build drew. | ~15 min, ~3 for Fedora, ~25 for a disk |
| `insecure` | `build --insecure` warns and marks the Python resolve unverified in the lock. `vendor` and `build --offline` repeat the warning, and a verified `vendor` reports what it checked. | ~25 min |
| `apt-trust` | The apt that mmdebstrap runs obeys the settings frostroot's setup hook writes, and the cleanup hook removes them. Shown by running mmdebstrap directly with a CA bundle that cannot verify the mirror. | ~10 min |
| `pip-trust` | The pinned pip refuses a private authority, and accepts it with `--cert` or `--trusted-host`, against a local HTTPS server. | ~1 min |
| `failed-build` | A misspelled package fails the build. apt's own explanation is printed first, then the package no repository has, with exit 1; for Fedora dnf5's, with exit 2. Neither a lock nor a tarball is written, nor a disk image with `E2E_TARGET=disk`. | ~2 min |
| `mirror` | A recipe that names a mirror in `[archive]` is written by `init --plain --mirror`, then validated, built, edited, vendored and rebuilt offline twice with no other flag, while a proxy that refuses everything stands in for every other host and is asked nothing. The mirror, made from a vendored pool with `apt-ftparchive`, is unsigned and has one pocket: `build` says it is used unverified and has no `-security`, on stderr, and the lock records it. An internal source over HTTPS, signed with the scenario's key and served with a certificate its authority signs, supplies a package the mirror lacks. The image's apt sources name only those two hosts, and the two offline images are the same bytes. A package nobody has, a release the mirror lacks and a stopped mirror each get their message and exit 1. Ubuntu and a tarball only. Needs `apt-ftparchive` (apt-utils), `gpg`, `openssl` and `python3`. | ~35 min |
| `capture-roundtrip` | `capture` of an image frostroot built writes a recipe that validates and asks for the same packages, and one of an image built with `ubuntu-standard` lists what the set brought in. | ~15 min |
| `tui` | The full-screen form draws in a pseudo-terminal, searches the real archive and PyPI, and writes what was picked; for Fedora, moves the distribution to Fedora with the arrow key, searches Fedora's repositories, and writes a Fedora recipe. | ~3 min |
| `disk-boot` | A disk image boots in QEMU with OVMF and Microsoft's keys, Secure Boot on: the password set from a hashed credential, a login on the serial line, systemd running with nothing failed, the root grown to fill the disk, DHCP and DNS, the host name, a machine id of its own, the SSH host keys made at the first boot; and with OVMF's snakeoil variables the firmware refuses it. Needs `qemu-system-x86_64`, `qemu-img`, `ovmf` and `python3`; `E2E_OVMF_DIR` names where the firmware files are. A real PC with Secure Boot on is the owner's check. | ~15 min without KVM |
| `wsl-boot` | An image imports into WSL and boots: the user, sudo, systemd, DNS, locale, timezone, the Python environment, the recipe's certificate authority, and apt still verifying TLS; a Fedora image, its machine id, rpm and dnf5 instead of the last three. Needs `wsl.exe`, so it skips anywhere but WSL. `E2E_FROSTROOT=/path/to/binary` puts a release's binary through it. | ~15 min |
| `import-boot` | `frostroot import` registers a tarball built elsewhere, as `wsl --import` does and where it is missing, and the distribution starts: the user, sudo, DNS, locale, timezone, the capability on `ping`; a name already taken and a file that is not a tarball are refused and leave nothing. Takes `E2E_TARBALL`, the tarball of a recipe as the scenarios write it, and `E2E_FROSTROOT_WINDOWS`, the Windows binary, and skips without them; `E2E_IMPORT_NAME` names the distribution. On such a Windows it runs in Git Bash, not in WSL, with `FROSTROOT_E2E_ROOT` naming the lab's directory: see below. systemd is not checked: WSL 1 starts none. | ~2 min |
| `windows-build` | `frostroot.exe` builds in its Linux guest under QEMU: an online build, `vendor`, two offline builds with one SHA-256 that leave the lock as it was, a build of a package that does not exist that writes nothing and brings its log and the guest's console back, and a build interrupted by a real console Ctrl-C that exits 130, says so once, and leaves the lock and the output as they were. No QEMU, overlay or staged file outlives a build, and the online build's overlay at its largest, plus the output, fits the free-disk floor `build` asks for. Runs in Git Bash on Windows, with `E2E_FROSTROOT` naming `frostroot.exe`: see below. | ~40 min without acceleration, ~80 for Fedora, ~120 for a disk |
| `cross-host-identical` | One lock and its pool rebuilt offline in the Windows guest give the bytes an offline build of them on a Linux host gives, for an Ubuntu tarball and with `E2E_TARGET=disk` an Ubuntu disk, and it prints both checksums. With `E2E_DISTRO=fedora`, which is not promised the same bytes, the two tarballs list the same entries with the same modes, owners and times, and it says whether the bytes matched too. Two halves that meet in a directory: see below. | Linux ~25 min, Windows ~10; more for Fedora and a disk |
| `gui` | `frostroot gui --no-browser`, driven through its API with `curl` from the address and token in `gui.json`, serves its page under the policy, refuses a request without the session, makes an image, builds it, vendors it and rebuilds it offline twice, byte-identical, and stops on Quit. The recipe is the one `init --plain` writes from the same answers, and a command-line offline build of the same lock and pool writes the same tarball and leaves the lock as it was. Ubuntu and a tarball only. Needs `curl` and `python3`. | ~40 min |
| `gui-pages` | The pages themselves, in a real headless browser that Playwright drives through their own controls, found by role and visible text as a person finds them: home ready, the new image form (build-essential, python3 and git ticked, the host's timezone, every fold, Fedora and back), a build whose screen moves and survives a reload while a second page is told a job runs, vendor and two "Rebuild exactly" of one SHA-256, a changed image with a package nobody has and the button that removes it, a cancelled build that writes nothing, a certificate through the picker into `certs/` and a file refused, a new image in a folder of one's choice and a folder with one offered to open, a 400-pixel window, no console error, failed request or request off the origin, the policy on every response, and Quit. `E2E_BROWSER` is `chromium` (the default) or `firefox`; `E2E_PYTHON` names a Python with Playwright and the browser installed (`python3 -m venv DIR && DIR/bin/pip install playwright && DIR/bin/python -m playwright install --with-deps chromium firefox`), and it skips without one. `E2E_GUI_PAGES_NO_BUILD=1` leaves out every step that builds, and the verdict says so. On a failure the driver, `gui-pages.py`, saves `fail-NN.png` and `fail-NN.txt` in the lab. Ubuntu and a tarball only. | ~75 min |
| `windows-gui` | On Windows, `frostroot.exe` started as a double-click starts it (`Start-Process`, which is ShellExecute, no arguments), with `FROSTROOT_DOUBLE_CLICK=gui` so that the double-click opens `gui` and not frostroot's own window, serves the GUI with no console window and no `conhost.exe` left, answers 303 at its token address, sends a second double-click to the running one, and stops on Quit with exit 0 and no `gui.json`; from `cmd` and PowerShell no arguments still prints the usage and exits 1; `init --plain` writes the IANA zone CLDR's `windowsZones.xml` gives `tzutil /g`'s zone; and, as an administrator, a root added to `LocalMachine\Root` is what the GUI's store lookup finds for a local HTTPS host its leaf, through `TestE2EStoreCertificateFindsTheIssuingRoot` (build tag `e2e`), and is removed again. Runs in Git Bash, with `E2E_FROSTROOT` naming `frostroot.exe`; the store part needs an administrator, `openssl`, Python 3 and `go` or `E2E_CLI_E2E_TEST` naming `internal/cli`'s test binary built with `-tags e2e`, and is left out otherwise, which the verdict says. It opens the default browser, as a double-click does. | ~2 min |
| `windows-window` | On Windows, `frostroot.exe` started as a double-click starts it opens frostroot's own window, a Win32 window, with no console window, no `conhost.exe` left, no `gui.json` and no server. The window is driven through Windows UI Automation, as a screen reader reads it, by each control's kind and name: home says "Your images", has the list, and says what this PC lacks for a build; "New image", a name set in the field called "Image name" and "Only save it" write `frostroot.toml` under `LOCALAPPDATA\frostroot\images`, which `frostroot validate` accepts; "Open an image folder" opens Windows' own folder dialog, and a folder with a recipe given there is listed and remembered in `opened.json`; a second double-click opens no second window and exits 0; the window's own Close ends the process with exit 0 and `window.json` kept. The driver is `windows_window.ps1` and `windows_window_uia.cs` beside it, which calls UI Automation through COM because .NET's managed client calls every Win32 control a pane in some PowerShells. Runs in Git Bash, with `E2E_FROSTROOT` naming `frostroot.exe`. No build runs. The window is on the desktop for the length of it. | ~1 min |
| `harness` | The harness reports a failure when it should, and never removes anything outside its root. | seconds |

AGENTS.md has a list of which change calls for which scenario.

## On Windows

`windows-build` and the Windows half of `cross-host-identical` put
`frostroot.exe` through real builds in its guest. Run them in Git Bash on
the Windows machine, with QEMU and the guest image in place as the
README's "Building on Windows" says, `E2E_FROSTROOT` naming the
`frostroot.exe` under test with `frostroot-linux-amd64` beside it, and
`FROSTROOT_E2E_ROOT` naming the lab's root, since Git Bash has no
`/var/tmp` of its own:

```sh
export FROSTROOT_E2E_ROOT=/tmp/frostroot-e2e
export E2E_FROSTROOT=/c/path/to/frostroot.exe   # frostroot-linux-amd64 beside it
export FROSTROOT_QEMU='C:\path\to\qemu'          # unless QEMU is on PATH or in %ProgramFiles%\qemu
scripts/e2e/run.sh windows-build
```

`E2E_CA_BUNDLE`, `E2E_DISTRO=fedora` and `E2E_TARGET=disk` work as they do
on Linux. What of `lib.sh` is Linux's alone (`e2e_require_bootstrap`, a
disk image's `e2e_disk_*`, `e2e_build_frostroot`) is not used there; the
`e2e_require_windows_build`, `e2e_windows_*` and `e2e_run_interrupted`
functions are what replaces it. The interrupted build gets a real
console Ctrl-C: `e2e_run_interrupted` starts `frostroot.exe` in a hidden
console of its own, through PowerShell, and sends that console the event
a keyboard sends with `GenerateConsoleCtrlEvent`, once the guest's build
says it downloads packages. Bash's `kill -INT` would not do:
a Windows program gets no signal from it, and Git Bash's own Ctrl-C
handling depends on the terminal it runs in.

When to run them: `windows-build` for anything of the launcher, the guest
image or `internal/transfer`; `cross-host-identical` for the launcher, the
guest image, the guest's lock or `internal/builder`, and for every
release, both halves, for Ubuntu, Fedora and a disk. AGENTS.md's list
says the same.

`cross-host-identical` cannot run on one machine. Its Linux half, run as
any scenario on Linux (`scripts/e2e/run.sh cross-host-identical`, with
`E2E_FROSTROOT` naming the Linux binary of the release under test), builds
online, vendors, rebuilds offline, and leaves `carry/` in its lab: the
recipe, the lock and the pool under `carry/recipe/`, and `carry/about.txt`
with the offline output's SHA-256. Carry that directory to the Windows
machine; the Windows half rebuilds it offline in the guest and passes only
if the SHA-256 is the Linux half's:

```sh
E2E_CROSS_HOST_FROM=/c/path/to/carry scripts/e2e/run.sh cross-host-identical
```

Fedora is the exception, by the owner's decision of 2026-12-05: a Fedora
offline build in the guest holds the same files with the same contents,
owners and times as on Linux, but is not promised the same bytes, because
the order of the tarball's members and which name of a hardlink group is
stored as the file follow the directory order of the file system the
image was assembled on. For Fedora the Linux half also carries
`entries.txt`, the tarball's sorted listing without the type letter, the
size and the target of a hardlink, and the Windows half passes when its
own listing is that one, printing both checksums and whether they match.
Contents are not compared by the scenario.

The e2e workflow (below) runs both halves, the Ubuntu tarball's, on hosted
runners; Fedora's and a disk's still run by hand, and a pull request says
they ran and names both checksums.

`import-boot` runs in Git Bash too, for a reason of its own: it does not
run in WSL on the machines it is for. Windows 10 before version 1903 starts no distribution from
inside another, so neither `frostroot import` nor the scenario's checks
can run from a WSL shell there. Run it in Git Bash on that machine, which
has no `/var/tmp`, so name the root:

```sh
export FROSTROOT_E2E_ROOT=/tmp/frostroot-e2e
export E2E_TARBALL=/c/path/to/e2e-capture-ubuntu-24.04-amd64.tar.gz
export E2E_FROSTROOT_WINDOWS=/c/path/to/frostroot-windows-amd64.exe
scripts/e2e/run.sh import-boot
```

The tarball is built elsewhere, on Linux or WSL 2: any scenario that builds
leaves one in its lab, `capture-roundtrip` the quickest.

Every scenario that writes a recipe builds Ubuntu 24.04 unless
`E2E_RELEASE` names another release:
`E2E_RELEASE=26.04 scripts/e2e/run.sh offline-identical`. `apt-trust`
always bootstraps noble, because what it tests is the build host's apt,
whatever the image's release.

`E2E_DISTRO=fedora` builds Fedora 44 instead, with mkosi, in
`offline-identical`, `no-build-leaks`, `failed-build` and `wsl-boot`:
`E2E_DISTRO=fedora scripts/e2e/run.sh offline-identical`; `tui` then
chooses Fedora in the form. The scenarios that check what only Ubuntu
images have so far, `certificates`, `insecure` and `capture-roundtrip`,
skip.

On a host behind a network that inspects TLS, `E2E_CA_BUNDLE` names a PEM
file of its authority: `offline-identical`, whose builds fetch Python
packages, passes it as `--ca-bundle`, which reaches neither the image nor
the lock.

`E2E_TARGET=disk` builds a raw disk image instead of a tarball, of Ubuntu
alone so far, in `offline-identical`, `no-build-leaks` and `failed-build`:
`E2E_TARGET=disk scripts/e2e/run.sh offline-identical`. `disk-boot` always
builds a disk. A disk scenario needs bubblewrap for the build, and reads
the image back with the host's `sfdisk` and `debugfs`.

## Verdicts

A scenario prints `ok` or `FAIL` for each check, then one of:

| Verdict | Exit | Meaning |
|---|---|---|
| `PASS` | 0 | Every check held. |
| `FAIL` | 1 | At least one check failed; the lab is kept to look at. |
| `INCONCLUSIVE` | 3 | The world moved under it, such as the archive publishing between two builds. Run it again. |
| `SKIP` | 4 | A tool it needs is missing, such as mmdebstrap or openssl. |

`run.sh` exits 0 only when every scenario it ran passed.

## Where things go

Everything is under one root, `$FROSTROOT_E2E_ROOT`, which defaults to
`/var/tmp/frostroot-e2e-<uid>`:

```
/var/tmp/frostroot-e2e-1000/
  cache/                  XDG_CACHE_HOME for every run: frostroot's work
                          directories and its package-index cache
  offline-identical/      one scenario's lab: recipes, locks, dist/, the
                          stdout and stderr of every command, unpacked images
  offline-identical.log   what run.sh printed while it ran
```

Each scenario empties its own lab when it starts. `clean.sh` removes the
whole root, and nothing outside it.

The root is under `/var/tmp`, not your home directory. mmdebstrap runs in a
user namespace that cannot enter a 0750 home, and some scenarios hand it
their files. It isn't under `/tmp` either, because WSL empties `/tmp`.

## Writing a scenario

A scenario is `scripts/e2e/NAME.sh`, and `run.sh` finds it by that name.
Start from this:

```bash
#!/usr/bin/env bash
# proves: one sentence; run.sh lists it
# needs: the network, mmdebstrap, ubuntu-keyring, user namespaces
# takes: about N minutes: what takes the time
#
# Why this needs a real build, and what the checks rest on.
# shellcheck source=scripts/e2e/lib.sh
source "$(dirname "$0")/lib.sh"

e2e_begin NAME
e2e_require_bootstrap                  # SKIP unless a real build can run here
e2e_build_frostroot                    # this checkout's binary, as $FROSTROOT
e2e_recipe "$LAB/lab" e2e-name "$E2E_RELEASE" "git" "requests"

e2e_run build "$LAB/lab" "$FROSTROOT" build --plain
e2e_expect_status 0 build              # ends the scenario if it is not 0
e2e_check "the lock records the wheels" e2e_contains "$LAB/lab/frostroot.lock" "[[pypi]]"
e2e_end
```

`lib.sh` provides these:

- `e2e_build_frostroot` builds the checkout's binary into the lab as
  `$FROSTROOT`, or copies in the one `E2E_FROSTROOT` names.
- `$E2E_RELEASE` is the Ubuntu release to build, 24.04 unless the caller
  set it. A scenario that writes a recipe passes it to `e2e_recipe` and
  names its tarball with it.
- `e2e_run LABEL DIR COMMAND...` runs a command, with its output in
  `$LAB/LABEL.out` and `$LAB/LABEL.err`, and its exit status in
  `$e2eStatus`. Standard input is `/dev/null` unless `E2E_STDIN` names a
  file.
- `e2e_check DESCRIPTION COMMAND...` counts a check that passes when the
  command succeeds. The predicates are `e2e_contains`, `e2e_lacks`,
  `e2e_has_line`, `e2e_matches`, `e2e_lacks_match`, `e2e_tree_lacks`,
  `e2e_same_file` and `e2e_not`.
- `e2e_entries TARBALL` and `e2e_unpack TARBALL DIR` read an image.
- `e2e_check_no_build_trust TARBALL` checks that no build-only trust
  setting is left in the image's `/etc/apt`, and no staged file at its
  root.
- `e2e_certificate` makes a throwaway certificate authority.
- `e2e_inconclusive` ends a scenario that can't decide either way.

Rules the harness can't enforce:

- **Every check must be able to fail.** A "lacks" predicate insists that
  its file exists, because a file that was never written lacks everything.
  Before `openssl verify` expects a refusal, check that the store it reads
  exists. When a scenario passes on its first run, look at its logs and
  confirm it saw what it claims.
- **Prove the negative once.** A check that something is refused needs a
  run where it is refused. `apt-trust`'s `refuse` arm and `pip-trust`'s
  `refuse` download are the model.
- **Nothing outside the lab.** No reading `~/frostroot-*` left over from
  earlier sessions, and no writing into the repository. A scenario builds
  what it needs, certificates and servers included.
- **Under `set -o pipefail`, never put `grep -q` at the end of a pipe.**
  grep exits at its first match, and the SIGPIPE that the command before it
  gets turns a match into a failure. Write to a file first, or use a
  here-string.
- Run `harness` after changing `lib.sh`.
