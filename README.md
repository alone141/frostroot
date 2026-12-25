<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/brand/frostroot-logo-dark.svg">
  <img src="docs/brand/frostroot-logo.svg" alt="frostroot" height="64">
</picture>

# frostroot

**Freeze an Ubuntu or Fedora root filesystem into a recipe, a lockfile, and a golden image you can hand to anyone.**

> **Status: v0.17.8.** `init`, `edit`, `capture`, `validate`, `build`,
> `vendor` and `build --offline` work for Ubuntu 20.04, 22.04, 24.04 and
> 26.04, and all but `capture` for Fedora 44, built with mkosi (see
> [Fedora](#fedora), which says where a Fedora image's start under WSL
> has been checked). An Ubuntu recipe can add third-party apt
> sources (PPAs, Docker, Node.js, VS Code...), Python packages from PyPI and
> certificate authorities for a network that inspects TLS, and two offline
> rebuilds of one lock produce the same bytes. In a terminal,
> `init`, `edit` and `capture` are a full-screen form driven with the arrow
> keys in which any package of the release, of the third-party sources the
> recipe adds, and any project on PyPI, is found by typing (see
> [Finding packages](#finding-packages)) and which shows the recipe, or the
> diff, before writing it; `build` and
> `vendor` are a progress screen with bars, and a failed build says which
> line of the log explains it. Every path in
> this README was run for real: images for Ubuntu 20.04, 22.04 and 24.04 were
> built with `frostroot build`, imported with `wsl --import` on Windows 11,
> and logged into; a lock was vendored and rebuilt offline twice, to one
> `sha256sum`; a 24.04 image with `requests` and `numpy` imported both
> from its own environment on the first login; and 26.04 images went through
> every end-to-end scenario that runs without Windows, as Fedora 44 images
> went through every one that applies to them, rebuilt offline byte for
> byte; the first login of each is the check still to make before the
> release. See [Verification](#verification).

---

## The problem

You are setting up a programming lab for thirty students. Everyone needs the
same compiler, the same tools, the same versions. "Run these apt commands"
does not work: a student installing today gets different package versions than
one who installed last month, and some lab machines have no internet at all.

frostroot builds the environment **once**, freezes it, and gives you a file.
Everyone imports that same file and gets an identical machine.

## How it works

You write about fifteen lines of TOML, or let `frostroot init` write them:

```toml
[image]
name = "cpp-lab"
release = "22.04"     # 20.04 | 22.04 | 24.04 | 26.04
arch = "amd64"

[user]
name = "student"
sudo = true

[wsl]
systemd = true
default_user = "student"

[locale]
lang = "en_US.UTF-8"
timezone = "Europe/Istanbul"

[packages]
include = ["git", "build-essential", "cmake"]
```

Run `frostroot build`, and you get two things:

**`dist/cpp-lab-ubuntu-22.04-amd64.tar.gz`**: the frozen machine, a few
hundred megabytes. This is what you hand out. On Windows:

```powershell
wsl --import cpp-lab C:\wsl\cpp-lab dist\cpp-lab-ubuntu-22.04-amd64.tar.gz
wsl -d cpp-lab
```

No internet needed on the receiving end.

**`frostroot.lock`**: a receipt listing every package that ended up inside,
with exact versions, the checksum of every `.deb` file, and the instant the
image is frozen at. You asked for three packages; installing them pulled in
several hundred, and the lock records all of them, marking the ones apt
chose for you. Commit it to git and you can see exactly what changed between
builds.

```toml
version = 1
distro = 'ubuntu'
release = '22.04'
suite = 'jammy'
arch = 'amd64'
mirror = 'http://archive.ubuntu.com/ubuntu'
sources = [
  'deb http://archive.ubuntu.com/ubuntu jammy main universe',
  'deb http://archive.ubuntu.com/ubuntu jammy-updates main universe',
  'deb http://archive.ubuntu.com/ubuntu jammy-security main universe'
]
frostroot_version = '0.6.0'
requested = [
  'git',
  'build-essential',
  'cmake'
]
source_date_epoch = 1789662022

[[packages]]
name = 'binutils'
version = '2.38-4ubuntu2.12'
arch = 'amd64'
auto = true
sha256 = '7da8d527d9a4ba9b6fea5fe6126a98f81f538db3a4aaa4ced32d2a26761a4707'
size = 3184
filename = 'pool/main/b/binutils/binutils_2.38-4ubuntu2.12_amd64.deb'

[[packages]]
name = 'git'
version = '1:2.34.1-1ubuntu1.17'
arch = 'amd64'
sha256 = '8794fcf2c4606c445df0db3dc963c8fb852772208bfb12727a12717c03767af7'
size = 3173622
filename = 'pool/main/g/git/git_2.34.1-1ubuntu1.17_amd64.deb'
```

That is an excerpt of a real lock: this recipe produced 341 `[[packages]]`
entries, 123 of them marked `auto` (pulled in by `build-essential`, as
`binutils` was), and a 222 MB tarball. `source_date_epoch` is the instant
the image is frozen at, 2026-09-17 16:20:22 UTC here. (It was written by
v0.6.0; since v0.10 the `sources` lines name all four components, `main
restricted universe multiverse`.)

The recipe is **intent** and you edit it. The lock is **fact** and the build
writes it. Versions never appear in the recipe.

The lock is also what makes a rebuild exact. `frostroot vendor` downloads
every file it names into `vendor/debs/`, checked against those checksums, and
`frostroot build --offline` rebuilds the image from that directory alone: no
archive, no network, and it fails rather than produce an image whose packages
differ from the lock by one version. Two such rebuilds, on any day, on any
machine with the same mmdebstrap, produce the same bytes. See
[Rebuilding offline](#rebuilding-offline).

## Install

frostroot is a **Linux** program. On Windows, run it inside WSL, or let the
Windows binary run it for you: `frostroot.exe build` starts a Linux guest of
frostroot's own under QEMU and builds in it, on a Windows with no WSL at
all and no administrator (see [On Windows](#on-windows) and
[Building on Windows](#building-on-windows)). The images it builds
are imported into WSL, but they do not have to be built there. `import`
runs on Windows itself too: see
[Registering with `frostroot import`](#registering-with-frostroot-import)
below.

From a [release](https://github.com/alone141/frostroot/releases): download
`frostroot-linux-amd64` and `SHA256SUMS`, then

```sh
sha256sum -c --ignore-missing SHA256SUMS
install -m 0755 frostroot-linux-amd64 ~/.local/bin/frostroot
frostroot version
sudo apt install mmdebstrap        # also pulls uidmap
```

`sha256sum -c` says the binary is the file `SHA256SUMS` names;
`--ignore-missing` because the file also names the Windows files, which
you did not download. The release workflow also attests the build
provenance of the files: a signed
statement that this repository's release workflow built them from the
tagged commit. With the [GitHub CLI](https://cli.github.com/):

```sh
gh attestation verify frostroot-linux-amd64 --repo alone141/frostroot
```

A release published before the attestation step was added has none, and
the command fails for it; `sha256sum -c` is then the check there is.

For Fedora images, on Ubuntu 24.04:

```sh
sudo apt install mkosi dnf rpm createrepo-c bubblewrap uidmap
```

frostroot drives mkosi 20.2, the version 24.04 ships, and refuses another:
mkosi's settings and the bytes it writes change between versions. Under
WSL that is all. On a machine that boots Ubuntu's own kernel, AppArmor lets
a program use the user namespace it makes only when a profile of its own
allows it, and mkosi has none (mmdebstrap has one), so build Fedora there
with `sudo`, or lift the restriction with `sudo sysctl -w
kernel.apparmor_restrict_unprivileged_userns=0`; frostroot says so before
it starts.

The binary is static and runs on any distribution, including Ubuntu 20.04.
Or from source, with Go 1.27.5 or newer, the version `go.mod` names:

```sh
go build -o frostroot ./cmd/frostroot
```

On a Debian host, also `sudo apt install ubuntu-keyring`.

Building needs either **user namespaces** (normal on current distributions,
and what you get when you run frostroot as yourself) or **root** (`sudo
frostroot build`). It needs network access; consuming the tarball does not.
WSL 1 cannot build an image, as yourself or as root: build on Linux or in
a WSL 2 distribution and bring the image here. Where Windows is new
enough (Windows 10 version 1903 on), `wsl --set-version DISTRIBUTION 2`
converts the distribution. frostroot refuses WSL 1, and a kernel that
switched user namespaces off, with exit 1 before anything starts.

Either way, mmdebstrap mounts `/proc`, `/sys` and `/dev` in the image while
it installs. That takes `mount`, which a standard Ubuntu installation has,
and, as root, the `CAP_SYS_ADMIN` capability, which a container has only
when it is started with it (`docker run --privileged`, for one). Without
them mmdebstrap would install anyway and systemd's setup would quietly come
out incomplete, so frostroot refuses such a host with exit 1: before
anything starts when `mount` is missing, and within a second of starting
otherwise.

### On Windows

Download `frostroot-windows-amd64.zip` from a
[release](https://github.com/alone141/frostroot/releases), unzip it into
any directory you can write, and double-click `frostroot.exe`, or run
`frostroot.exe gui` (see [The window and its server](#the-window-and-its-server-frostroot-gui)).
Nothing needs an administrator and nothing else needs installing: the zip
holds the QEMU a build runs, and the window offers to fetch the guest
image, about 1.2 GB (see [The guest image](#the-guest-image)), before the
first build. The
binary is not signed, so Windows may ask before it runs it. From
PowerShell:

```powershell
Expand-Archive frostroot-windows-amd64.zip $HOME\frostroot
cd $HOME\frostroot
.\frostroot.exe guest fetch
```

and `frostroot.exe build` in a recipe directory builds as
[Building on Windows](#building-on-windows) says. Keep the zip's files
together: `frostroot.exe` runs the `frostroot-linux-amd64` beside it in its
guest, and finds QEMU in the `qemu` folder beside it.

To check the download first, get `SHA256SUMS` from the same release, and in
PowerShell or `cmd`, in the directory the files were downloaded to:

```powershell
certutil -hashfile frostroot-windows-amd64.zip SHA256
findstr frostroot-windows-amd64.zip SHA256SUMS
```

The two lines must show the same checksum; with the GitHub CLI,
`gh attestation verify frostroot-windows-amd64.zip --repo alone141/frostroot`
checks the provenance, as for the Linux binary.

#### What the zip contains

- `frostroot.exe`, the Windows frostroot;
- `frostroot-linux-amd64`, the Linux frostroot that `frostroot.exe` runs in
  its guest, and whose SHA-256 it was built with;
- `qemu\`, **QEMU 11.1.0 for Windows**, the version frostroot accepts,
  built for frostroot from QEMU's own
  [release tarball](https://download.qemu.org/qemu-11.1.0.tar.xz) with only
  what frostroot asks of it: `qemu-system-x86_64.exe` with its own
  emulation (TCG), the Windows Hypervisor Platform and user-mode
  networking, `qemu-img.exe`, the nine DLLs those two load, and of
  `share\` the UEFI firmware and the option ROMs frostroot's guest boots
  with. It has no display, no sound, no USB passthrough and no network
  protocol frostroot never uses. The folder is about 34 MB.

QEMU is free software under the GNU General Public License, version 2, and
each library it loads is under a licence of its own. `qemu\COPYING`,
`qemu\COPYING.LIB`, `qemu\LICENSE` and `qemu\share\edk2-licenses.txt` are
QEMU's licence texts. The DLLs are libraries of
[MSYS2](https://www.msys2.org/) packages, unchanged: `qemu\PACKAGES.txt`
names each DLL's package, version and licence, `qemu\licenses\` holds the
licence texts each package ships, and `qemu\SOURCE.txt` says how the
folder was built and where the source of everything in it is. The release
that publishes the zip attaches that source too: `qemu-11.1.0.tar.xz`,
QEMU's release, which holds the firmware's sources as well, and MSYS2's
source package of each of the nine packages, a `mingw-w64-*.src.tar.zst`,
at the version built with.

The release workflow builds that QEMU on a Windows runner, in MSYS2, with
`scripts/qemu-build.sh`, from the tarball `internal/vm/qemupin.go` pins by
its SHA-256. Two things are not promised of it. The build is not the same
bytes twice: MSYS2's compiler and libraries move, and `PACKAGES.txt` says
which ones a folder was built with. And every build on Windows recorded in
[docs/VERIFICATION.md](docs/VERIFICATION.md) so far ran another binary of
the same version, the one from Stefan Weil's installer named below; the
E2E workflow builds images with frostroot's own QEMU, and until a run of it
is recorded there, those measurements are not of the QEMU the zip carries.

Releases before v0.17.1 zip only the two binaries; with those, set QEMU up
by hand, as below.

#### QEMU by hand

Building from source, or keeping QEMU somewhere else, frostroot takes any
**QEMU 11.1.0 for Windows**. QEMU's project publishes none itself; one is
Stefan Weil's installer for [qemu.weilnetz.de](https://qemu.weilnetz.de/w64/),
[`qemu-w64-setup-20260811.exe`](https://qemu.weilnetz.de/w64/2026/qemu-w64-setup-20260811.exe),
an archive 7-Zip unpacks without an administrator. It is not the zip's
QEMU, and frostroot neither downloads nor checks it:

```powershell
7z x qemu-w64-setup-20260811.exe "-o$env:LOCALAPPDATA\qemu"
[Environment]::SetEnvironmentVariable('FROSTROOT_QEMU', "$env:LOCALAPPDATA\qemu", 'User')
```

`FROSTROOT_QEMU` names the directory that holds `qemu-system-x86_64.exe`,
and when it is set frostroot looks nowhere else. Without it frostroot
looks, in order, in the `qemu` directory beside `frostroot.exe`, where the
zip puts it, passed over when it holds no `qemu-system-x86_64.exe`; on
`PATH`; then in `%ProgramFiles%\qemu`, where the installer puts QEMU when
an administrator runs it. A QEMU found in any of them must be 11.1.0.
Open a new PowerShell afterwards, so that it sees the variable.
The zip's own QEMU can be built by hand too: `scripts/qemu-build.sh OUT`,
in MSYS2's UCRT64 shell, writes `OUT\qemu`, and its header says what it
builds and why.

How long a build takes depends on whether QEMU can use the **Windows Hypervisor Platform**, a
Windows feature an administrator turns on once (Windows 10 version 1803
and newer). frostroot asks QEMU for it first and for its own emulation
(TCG) after. Every build measured so far ran under TCG, on Windows 10
Enterprise LTSC 2019 with no hypervisor: the guest answered in about 45
seconds, and an online build of a small Ubuntu recipe took 12 to 14
minutes, Fedora about 21 and an Ubuntu disk image about 29. No build
with the Hypervisor Platform has been measured yet; it is expected to be
much faster, and how much is not known.

### Registering with `frostroot import`

`frostroot import`, a command of the Windows build of frostroot, registers
a tarball as `wsl --import` does. It is needed where there is no
`wsl --import`: Windows 10 before version 1903, or a machine with only
WSL 1. Elsewhere it gives what `wsl --import` gives: on Windows 11, with
24.04 and 26.04 images, both register a WSL 2 distribution whose default
user is the one the image's `wsl.conf` names, with systemd as process 1.
It needs no administrator, no QEMU and no guest, and builds nothing. Releases after v0.15.1 carry
`frostroot-windows-amd64.exe` beside the Linux binary, named in the same
`SHA256SUMS` and attested with it; from the release after v0.16.0 it is
the zip's `frostroot.exe` under another name, and it alone is enough for
`import`. In PowerShell, in the directory the two files were downloaded
to:

```powershell
(Get-FileHash .\frostroot-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
Select-String frostroot-windows-amd64.exe .\SHA256SUMS
```

The two lines must show the same checksum. With the GitHub CLI,
`gh attestation verify frostroot-windows-amd64.exe --repo alone141/frostroot`
checks the provenance, as for the Linux binary. The binary is not signed,
so Windows may ask before it runs it. Or from source, on any machine with
Go:

```sh
GOOS=windows GOARCH=amd64 go build -o frostroot-windows-amd64.exe ./cmd/frostroot
```

### The guest image

`build` on Windows runs the Linux build in a virtual machine that boots a
guest image of frostroot's own: an Ubuntu 24.04 disk image built from a
recipe and lock in this repository, which each frostroot pins by size and
SHA-256. `guest fetch` fetches and checks the image; `build` never
downloads it itself.

```sh
frostroot guest fetch
```

downloads the image the binary pins, about 1.2 GB compressed and 3 GB
unpacked, into `%LOCALAPPDATA%\frostroot\guest\` on Windows and
`~/.cache/frostroot/guest/` elsewhere, or under `$XDG_CACHE_HOME` when that
is set, as the package index's cache is. It unpacks the download as it
arrives and checks both the compressed bytes and the image against the pin
before the image takes its name, so a download that fails, stalls for a
minute, runs past four hours or is interrupted leaves nothing behind, and an
image there before stays until a checked one replaces it. It checks for
room for the image before it starts. Run again, it checks the image already
there and downloads nothing. On a network that inspects TLS, `--ca-bundle`
and `--insecure` work as for `vendor`; the image is checked against the pin
either way.

A machine without the network takes the compressed image carried in by
hand, the `.img.gz` among a release's files. A release publishes the image
only when its guest changed, and a later one keeps pointing at it, so the
image to carry is the one at the URL `guest fetch` prints as it starts,
in the release whose guest this frostroot pins:

```sh
frostroot guest fetch --from guest.img.gz
```

with the same checks. It takes the compressed file only, not an unpacked
image: that is the file the release publishes, and a third of the size to
carry.

### Building on Windows

Unzip the release's `frostroot-windows-amd64.zip`, then double-click
`frostroot.exe`, or run `frostroot.exe gui`, for the window, or
`frostroot.exe build` in a recipe directory: everything a build runs is in
the zip but the guest image, which `guest fetch` or the window brings (see
[On Windows](#on-windows)).

`frostroot.exe build`, in a recipe directory on a Windows machine, builds
the recipe in a Linux guest under QEMU and writes `frostroot.lock` and
`dist\<name>-<distro>-<release>-amd64.tar.gz` there, as a Linux build does;
`build --offline` rebuilds from the lock and `vendor\`. It needs no WSL and
no administrator, and finds, before it starts anything:

- **QEMU 11.1.0 for Windows**, the one version it was measured with: the
  release zip's, in the `qemu` directory beside `frostroot.exe`. Without
  the zip, unpack one without admin rights as [QEMU by hand](#qemu-by-hand)
  shows. frostroot looks in the directory `FROSTROOT_QEMU` names, else in a
  `qemu` directory beside `frostroot.exe`, else on `PATH`, else in
  `%ProgramFiles%\qemu`.
- **The guest image**, which `frostroot guest fetch` puts in place (see
  [The guest image](#the-guest-image)).
- **`frostroot-linux-amd64` beside `frostroot.exe`**, with the SHA-256 that
  `frostroot.exe` was built with. The release's
  `frostroot-windows-amd64.zip` holds both; from source, build the Linux
  binary first and give its checksum to the Windows one:

  ```sh
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o frostroot-linux-amd64 ./cmd/frostroot
  sum=$(sha256sum frostroot-linux-amd64 | cut -d' ' -f1)
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "-X frostroot/internal/cli.linuxBinarySHA256=$sum" -o frostroot.exe ./cmd/frostroot
  ```

- **Free disk** for the guest's overlay, which grows on NTFS as the guest
  writes and never shrinks: 4 GiB for a tarball and 16 GiB for a disk image,
  plus the files the build is sent, in `%LOCALAPPDATA%\frostroot\vm\`. An
  online build of a small recipe took up to 2.4 GB there with its tarball
  (Fedora), and 10.8 GB with its disk image.

Each build boots a fresh overlay over the pinned image, which takes about 45
seconds without the Windows Hypervisor Platform, puts the Linux frostroot in
and checks its checksum there, sends only the files the build reads (the
recipe, the lock, the keys and certificates it names, `--ca-bundle`'s file
and offline the pool files the lock names), runs `frostroot build --plain`
with your flags, prints its lines, and brings the lock and the image back,
each checked against the SHA-256 the guest named. The lock is read as
hostile input before anything is placed, and both are placed as on Linux:
a failed or interrupted build writes no lock and no image and leaves the
previous pair as it was. The guest and its overlay are removed afterwards
on every path; `--keep-work` keeps the overlay and says where. A failed
build's logs, and the guest's serial console, come back into
`%LOCALAPPDATA%\frostroot\logs\`, in a directory the message names.

The guest trusts what this PC trusts. `frostroot.exe` verifies HTTPS against
Windows' own certificate store, as every Windows program does, and an online
build sends the guest the authorities in the current user's and the
machine's `ROOT` stores too, those that have not expired, with
`--ca-bundle`'s: so on a network that re-signs HTTPS with an authority
Windows already trusts, as a company's or a school's usually does, a build
needs no certificate file and no flag. They are trusted while the build
fetches, exactly as `--ca-bundle`'s are, and reach neither the image nor the
lock; `build` says how many crossed. A store that cannot be read is said,
and the build goes on with the guest's own roots. To have the image trust
your network's authority too, name it in `[certificates]`.

`build --offline` checks every pool file against the lock, by size and
SHA-256, before the guest starts, as the build in the guest checks them
again: a file `vendor` has not fetched, or one changed since, is named and
refused with exit 1 before anything boots.

The guest gets 2048 MiB and up to 4 processors, which `FROSTROOT_VM_MEMORY`
(in MiB) and `FROSTROOT_VM_CPUS` change, and 10 minutes to answer, which
`FROSTROOT_VM_BOOT_TIMEOUT` changes (`20m`). Nothing else of the Windows
environment reaches the build but `SOURCE_DATE_EPOCH` and the proxy
variables (`http_proxy`, `https_proxy`, `ftp_proxy`, `all_proxy`,
`no_proxy`, in either case). The guest's own `127.0.0.1` is the guest, so a
proxy at `127.0.0.1` or `localhost` is given to it at `10.0.2.2`, which is
how QEMU's network reaches this machine's loopback; `build` says so, without
the proxy's credentials. The first Ctrl-C interrupts the build in the guest,
waits for it to clean up and brings its logs back; a second ends the guest
at once. Without acceleration, on the machine it was measured on, an online
build of a small recipe took 12 to 14 minutes in the guest, Fedora about 21
and a disk image about 29; with the Windows Hypervisor Platform it has not
been measured.

An offline build in the guest of an Ubuntu WSL image or an Ubuntu disk
image is the same bytes as an offline build of the same lock on a Linux
host, and the `cross-host-identical` scenario holds it to that. A Fedora
offline build in the guest holds the same files, with the same contents,
owners and times, but is not promised the same bytes as on Linux: the
order of the tarball's members, and which name of a hardlink group is
stored as the file, follow the directory order of the file system the
image was assembled on. Two offline builds of one lock in the guest are
the same bytes, for Fedora too.

## Quick start

```sh
mkdir cpp-lab && cd cpp-lab
frostroot init
```

`init` opens a form. Six pages, each a few questions: the image name, the
distribution (Ubuntu or [Fedora](#fedora)) and its release; the user name
and whether it gets passwordless sudo; the timezone
(type `ist` to filter the list down to `Europe/Istanbul`; it starts at this
machine's, `/etc/timezone`'s on Linux and the Windows timezone on Windows),
locale and whether
the image boots with systemd; third-party apt sources, picked from a catalog
(deadsnakes, git-core, Docker, NodeSource, GitHub CLI, Kitware, LLVM, VS
Code, the Ubuntu Toolchain test PPA, Go backports, Ansible, Azure CLI,
Wireshark, Ettus UHD, ROS 2), plus a line for other PPAs as `owner/name`; then the packages, picked
with Space from a catalog grouped by category (C/C++, Python, version
control, editors, tools, languages, then C/C++ tools and libraries, Python
tools, the command line, the network and more), and any other package of
**the archive and the sources just chosen**, found by typing into a search
over both, and Python packages found
the same way in PyPI (see [Finding packages](#finding-packages)); and last
the certificate files the image should trust, for a network that inspects
TLS, each checked to be there and to be a certificate as you type. The
pages after the first follow the distribution: Fedora's have a catalog and
a search of Fedora's own packages, and no apt sources, Python packages or
certificates, which a Fedora recipe cannot hold yet.

The sources come before the packages because that is the order the answers
depend on: the picker searches the repositories the recipe has, so it can
only find `docker-ce` once Docker's repository is one of them. A recipe that
adds none passes the page with two keystrokes. Enter moves on, Shift-Tab
goes back, Ctrl-C or Esc leaves without writing (exit 130). The last page shows the recipe
exactly as it will be written — or, for `edit`, a diff of the file against
it, with a count and a warning when comments of your own are about to be
replaced by the template's; when nothing would change, the question defaults
to not writing. Answers that cannot be built, such as a disk image of Ubuntu
22.04 after `--target disk`, are named on that page, and Write takes you
back to the form with every answer kept and the problem at the top of the
first page.
`capture` opens with a page of what it found and what a
recipe cannot carry. You type an image name, a user name and, if you want,
extra package names or PPAs; everything else is a choice. The signing keys
of the sources you picked are fetched, checked against pinned fingerprints
and saved under `keys/` when the recipe is written.

During `build` and `vendor` the screen is a checklist of phases with a
spinner, a bar or a count for each, the last lines of mmdebstrap's output in
a pane (`l` grows it, the arrow keys scroll it), the download rate and the
time left once ten seconds of downloading have been seen, and a footer with
the elapsed time and where the log is. It draws down to 60 columns without
wrapping, and in ASCII when the locale is not UTF-8 (a `LANG=C` session).
When a build fails, the plain summary that follows the screen prints the
first line of `mmdebstrap.log` that explains it — apt's `E:`, pip's
`ERROR:`, the provision script's `frostroot:` — before the tail of the
output, so a pip traceback or an apt cleanup cannot hide the reason.

```console
$ frostroot validate
frostroot.toml: ok (cpp-lab, Ubuntu 22.04 amd64, 3 packages requested)

$ frostroot build
```

`build` shows its phases as a checklist: a spinner and elapsed time while a
phase runs, a percentage bar where the work can be measured (the downloads,
in bytes; the installs, in dpkg steps), a check when it is done. The last
lines of mmdebstrap's own output scroll in a pane below (`l` grows it), and
the complete output is written to `mmdebstrap.log` in the work directory.
When the build finishes the screen closes and the summary stays in the
terminal:

```console
Wrote dist/cpp-lab-ubuntu-22.04-amd64.tar.gz (222 MB)
Wrote frostroot.lock (341 packages), frozen at 2026-09-17 16:20:22 UTC

Import it on Windows:
  wsl --import cpp-lab <install-dir> dist/cpp-lab-ubuntu-22.04-amd64.tar.gz
or from any directory in PowerShell:
  wsl --import cpp-lab <install-dir> '\\wsl.localhost\Ubuntu\home\you\cpp-lab\dist\cpp-lab-ubuntu-22.04-amd64.tar.gz'
or on a Windows without wsl --import (Windows 10 before version 1903, or a machine with only WSL 1):
  frostroot-windows-amd64.exe import cpp-lab <install-dir> dist/cpp-lab-ubuntu-22.04-amd64.tar.gz
```

A build takes a few minutes and downloads a few hundred megabytes: about two
minutes for a minimal 24.04 image, and four and a half for this one on a
2 MB/s connection. On WSL, `build` also prints the tarball's Windows path, so
the import line can be pasted into PowerShell from any directory.

To be able to rebuild this exact image later, run `frostroot vendor` now,
while the archive still has every file the lock names; see
[Rebuilding offline](#rebuilding-offline).

Without a terminal (a pipe, CI, a redirected log) or with `--plain`, `init`
and `edit` ask the same questions one line at a time, and `build` and
`vendor` print one line per phase and one at every tenth of a measured phase.
The distribution is not one of those questions: `init --distro fedora`
answers it, a plain `init` without it writes an Ubuntu recipe, and `edit`
keeps the recipe's, so a script that pipes answers in answers the same
questions it always did. An empty answer keeps the value shown in
brackets; `-` empties a question that may be empty, such as the other
packages, the Python packages or a list.

**The order of those questions changed in v0.12**, because the sources are
now asked before the packages. A script that answers them by position — a
here-document piped into `frostroot init` — answers two different questions
than it did, and nothing will complain: a number that used to pick a package
picks a source instead. Such a script needs two more blank lines before its
package answer, or, better, a recipe written once and committed.

Then, in PowerShell:

```powershell
wsl --import cpp-lab C:\wsl\cpp-lab '\\wsl.localhost\Ubuntu\home\you\cpp-lab\dist\cpp-lab-ubuntu-22.04-amd64.tar.gz'
wsl -d cpp-lab
```

You are logged in as `student`, with passwordless `sudo`, systemd running, and
`apt install` working against the same three pockets the image was built from.

Or register it with the Windows binary, which a Windows without
`wsl --import` needs and any other Windows takes too: copy the tarball over
and run it as an ordinary user, from PowerShell or `cmd` (on Windows 10
before version 1903 not from a shell inside a WSL distribution: such a
Windows starts no distribution from inside another, and `import` runs two
commands in the new one):

```powershell
.\frostroot-windows-amd64.exe import cpp-lab C:\wsl\cpp-lab cpp-lab-ubuntu-22.04-amd64.tar.gz
wsl -d cpp-lab
```

`import` registers a copy of the tarball without the two ACLs
systemd-tmpfiles puts on `/var/log/journal`, which WSL 1 refuses, and makes
the user the image's `/etc/wsl.conf` names the default, which Windows 10
before version 1903 does not read from the file. WSL 1 starts no systemd;
on a Windows with WSL 2 the distribution is what `wsl --import` makes,
systemd included.

## Commands

| Command | What it does |
|---|---|
| `frostroot init [--distro ubuntu\|fedora] [--target wsl\|disk] [--force] [--plain] [--mirror URL] [--python-index URL] [--ca-bundle FILE] [--insecure] [--refresh-index]` | Opens the form and writes a commented `frostroot.toml`, then fetches the signing keys of the sources you picked into `keys/`. The form asks for the distribution first, unless `--distro` answers it, and for the target after the release, unless `--target` answers it: a tarball for WSL, or a disk image (see [Disk images](#disk-images)), which is built for Ubuntu only so far: `--distro fedora --target disk` is refused before any question. Refuses to overwrite a recipe without `--force`. Writes nothing unless the answers validate and you confirm. `--mirror` writes the mirror into the recipe as `[archive] url`; with a mirror named, no signing key is fetched. |
| `frostroot edit [--plain] [--mirror URL] [--python-index URL] [--ca-bundle FILE] [--insecure] [--refresh-index]` | Opens the existing `frostroot.toml` in the same form, with its values preselected, and writes it back; fetches any missing source keys. The full-screen form can move the recipe to the other distribution, or to the other target. The file is regenerated from the template, so your own comments in it do not survive. The form's index comes from the recipe's `[archive]` mirror, or from `--mirror`, which names a mirror in its place. |
| `frostroot capture [--root DIR] [--force] [--plain] [--mirror URL] [--python-index URL] [--ca-bundle FILE] [--insecure] [--refresh-index]` | Describes an installed Ubuntu system (this one, or one mounted at `DIR`) as a recipe: opens the form with what apt, the source files and the configuration say, starting with a page of what it found and what a recipe cannot carry, writes `frostroot.toml`, the signing keys of the third-party sources it could carry and the certificate authorities the machine added under `/usr/local/share/ca-certificates`, and writes `frostroot-capture.md`, a report of everything a recipe cannot carry. Copies nothing but those public keys and certificates; needs no root. On Windows it exits 1: run it inside the WSL distribution, or on the Linux machine, to capture. |
| `frostroot validate` | Checks `frostroot.toml`, including that every source's key file is there and is a key, and prints every problem. No network, no root. |
| `frostroot build [--mirror URL] [--ca-bundle FILE] [--insecure] [--keep-work] [--plain]` | Recipe to `frostroot.lock` plus `dist/<name>-<distro>-<release>-amd64.tar.gz`, such as `dist/lab-ubuntu-24.04-amd64.tar.gz`. A recipe with `[python]` also gets a virtual environment at `/opt/frostroot/venv`. Never prompts. Overwrites the previous lock and tarball. A disk recipe gets `dist/<name>-<distro>-<release>-amd64.img` instead, a raw GPT image that boots with Secure Boot on (see [Disk images](#disk-images)). With `[archive]`, installs from that mirror, unverified, with the pockets it has (see [Building from a mirror](#building-from-a-mirror)). On Windows, builds in a Linux guest under QEMU and brings the lock and the image back (see [Building on Windows](#building-on-windows)). |
| `frostroot vendor [--mirror URL] [--ca-bundle FILE] [--insecure] [--prune] [--plain]` | Downloads every package `frostroot.lock` names into `vendor/debs/`, a disk image's tools tree's included, or `vendor/rpms/` for Fedora, and every wheel it names into `vendor/wheels/`, checked against the lock's checksums. Keeps what is already there and correct, so rerunning resumes. `--prune` removes files the lock does not name, including the partial download an abandoned run leaves behind. |
| `frostroot build --offline [--keep-work] [--plain]` | Rebuilds the image from `frostroot.lock` and `vendor/debs/` or `vendor/rpms/`, without the network. Fails unless the result has exactly the lock's packages. The lock is read, not written. A disk recipe's rebuild makes the same image, byte for byte. |
| `frostroot import NAME INSTALL-DIR TARBALL` | On Windows, as `frostroot-windows-amd64.exe`: registers `TARBALL` as the WSL distribution `NAME` with its file system in `INSTALL-DIR`, as `wsl --import` does: needed on a Windows without it (Windows 10 before version 1903, or a machine with only WSL 1), and elsewhere giving what `wsl --import` gives. `INSTALL-DIR` must be new or empty. Registers a copy, written beside `INSTALL-DIR` and removed afterwards, without the pax records `SCHILY.xattr.system.posix_acl_*`, which WSL 1 refuses; runs a copy of itself from `INSTALL-DIR` while it does, since Windows puts the file system beside the program that registers it; then makes the user `/etc/wsl.conf` names in the image the default (root when it names none). Says the tarball's size, how long the copy took, every 15 seconds while Windows unpacks it that it still does, and at the end what it registered: the system from `/etc/os-release`, the WSL version, the user it starts as with its uid, whether `/etc/wsl.conf` asks for systemd, how long it took, and how to start and remove it. Never prompts. A failed or interrupted import leaves nothing registered, and removes `INSTALL-DIR` if it made it. Off Windows it exits 1. |
| `frostroot guest fetch [--from FILE] [--ca-bundle FILE] [--insecure]` | Downloads the Linux guest image this frostroot pins into `%LOCALAPPDATA%\frostroot\guest\`, or `~/.cache/frostroot/guest/` off Windows, for `build` on Windows to run in (see [The guest image](#the-guest-image)). Checks the compressed download and the image against the pinned sizes and SHA-256s before the image takes its name; a failed or interrupted fetch leaves nothing. Keeps an image already there with the pinned checksum. `--from` takes the compressed image from a file instead, without the network. Runs on Windows and Linux. |
| `frostroot gui [--port PORT] [--tab \| --no-browser]` | **Deprecated**: it gets no new features and a later release removes it; on Windows, `frostroot window` is the window to use. Opens frostroot in a window of its own: a server at `127.0.0.1` on a random port, shown in an app-mode window of the Edge or Chrome already installed, or in a tab of the default browser with neither or with `--tab`; see [The window and its server](#the-window-and-its-server-frostroot-gui). It runs what `init`, `edit`, `build`, `vendor`, `guest fetch` and `import` run, in the same process, one job at a time. A second `frostroot gui` opens a window at the server that runs. Stops on Quit, 20 seconds after its window closed once no job runs, or after 10 minutes with no page, no job and no request. Its pages are in the binary; a new image starts with build-essential, python3 and git ticked. |
| `frostroot window` | On Windows: opens frostroot in a window of Windows' own, a Windows program with Windows' controls, with no browser and no server, which runs what `gui`'s pages run. It is what a double-click on `frostroot.exe` opens (see [The window that is a Windows program](#the-window-that-is-a-windows-program-frostroot-window)). |
| `frostroot version` | Prints the version and the commit it was built from. |

All of them but `import`, `guest fetch`, `gui` and `window` work on the recipe in the current directory. `--plain` asks for
the line interface even in a terminal. For `init` and `edit`, `--mirror`
names a mirror of Ubuntu's archive in the recipe, as `[archive] url`, which
every later command uses; see [Building from a mirror](#building-from-a-mirror).
For `build`, `--mirror` replaces the recipe's mirror for one build, or
without one replaces `http://archive.ubuntu.com/ubuntu` in all three
pockets, for a faithful local or faster copy checked with Ubuntu's keyring;
for `vendor` it replaces the mirror recorded in the lock. A Fedora
build refuses it: Fedora's metalinks choose its mirrors.
`--keep-work` keeps the work directory after a successful build, and on Windows the guest's overlay (the work directory is always
kept after a failure). `--ca-bundle` names a PEM file of certificate
authorities to trust while fetching, for a network that inspects TLS; see
[Networks that inspect TLS](#networks-that-inspect-tls). `--insecure` skips
certificate verification on every fetch instead, warns about what that
gives up, and marks a lock whose Python packages were resolved that way; see
[Without the certificate](#without-the-certificate---insecure). For `init`,
`edit` and `capture`, `--mirror`, `--ca-bundle` and `--insecure` say where
the form's apt index comes from and whom to trust for it, `--python-index`
points the PyPI search at another simple index, and `--refresh-index` fetches
them again before their week is up. A Fedora recipe's search reads Fedora's
own server, which `--mirror`, an Ubuntu archive, does not replace. Both
`--mirror` and `--python-index` are held to the rule of a source URL, as
`build` and `vendor` hold `--mirror`: http or https, written in lower case,
with no space, bracket, `#` or query, and no credentials, which the index
cache would keep and an error would print. Either is refused, exit code 1,
before anything is fetched.

| Exit code | Meaning |
|---|---|
| 0 | success; for `gui`, stopped by Quit or after 10 idle minutes; for `window`, closed, or another one was open and was shown |
| 1 | something you can fix: for `window`, not Windows; for `gui`, a `--port` it cannot listen at, `--tab` with `--no-browser`, or a `FROSTROOT_GUI_BROWSER` that is not a file; invalid or missing recipe, not Linux, mmdebstrap or ubuntu-keyring missing, a mirror the recipe names that does not answer, lacks the release or answers otherwise than 200 or 404, a package no repository has (said after apt's output), a host without `mount` or one that cannot mount in the build, for Fedora mkosi or a program it runs missing, an mkosi frostroot does not know, or user namespaces restricted, or a package in its package cache twice with different contents (the work directory is kept), WSL 1, a kernel without user namespaces when building as yourself, for a disk image bubblewrap or uidmap missing or a `disk.size` too small for the image (the work directory is kept), unusable work directory, a `dist/` you cannot write to or a directory where the lock or the image goes, a source key or certificate file that cannot be read, an unusable `SOURCE_DATE_EPOCH`, another `build` or `vendor` of yours running in the same directory; for `vendor` and `--offline`, no lock, a lock that cannot be read or holds what no build writes, a lock without checksums, a recipe that changed since the lock, an incomplete `vendor/debs/` or `vendor/rpms/`, or a file in it that cannot be read; for `vendor`, a pool it cannot create, write or prune; for `init`, `edit` and `capture`, declining to write the recipe; for `capture`, Windows; for `import`, not Windows, a Windows without WSL, a name WSL cannot have or one already registered, a tarball that is missing, not a `.tar.gz` or not a tar archive it can read, an `INSTALL-DIR` that is not empty or whose directory does not exist; for `guest fetch`, a frostroot that pins no guest image, a `--from` file that is not the pinned compressed image, a guest directory that cannot be made or written, or a disk without room for the image; for `build` on Windows, no QEMU or one of another version, no guest image or not the pinned one, no `frostroot-linux-amd64` beside `frostroot.exe` or not the one it pins, less free disk than a build needs, an unusable `FROSTROOT_VM_MEMORY`, `FROSTROOT_VM_CPUS` or `FROSTROOT_VM_BOOT_TIMEOUT`, or the build in the guest exiting 1 |
| 2 | the build failed: for `window`, Windows did not make the window; mmdebstrap or mkosi failed (mirror unreachable, a package dnf cannot find), provisioning failed, the tarball could not be placed, an offline build's packages differ from the lock; for `vendor`, a download failed or a file did not match its checksum; for `import`, Windows refused the tarball, or making the image's user the default failed, after which the distribution is unregistered again; for `guest fetch`, a download that failed, stalled or ran past its time, or was not the pinned image, which leaves nothing; for `build` on Windows, QEMU ended or the guest did not answer within the boot timeout, the connection to the guest was lost, a file crossed with another checksum than the guest named, the guest sent a lock this build cannot have written, or the build in the guest exiting 2 |
| 130 | interrupted with Ctrl-C, at any step up to placing the image, or Ctrl-C or Esc in the form; nothing is written and the work directory is kept; `vendor` keeps finished downloads; `capture --plain` interrupted while it fetches signing keys keeps the recipe it wrote and its report, and names the keys still missing; `import` unregisters what it registered, once Windows has finished registering it; `guest fetch` leaves nothing; `build` on Windows interrupts the build in the guest and brings its logs back, and a second Ctrl-C ends the guest at once. A build killed outright may leave a hidden `.tmp` file in the recipe directory or `dist/`; the next build there removes it; for `window`, Ctrl-C in the console it was started from stops a job that runs, waits for it to clean up, and closes the window |

### The window and its server (`frostroot gui`)

> **Deprecated.** The pages and their server get no new features, and a
> later release removes them. `frostroot gui` says so on standard error
> each time it starts and works as before until then. On Windows,
> [`frostroot window`](#the-window-that-is-a-windows-program-frostroot-window)
> runs the same commands in a window of Windows' own. On Linux and over
> `ssh -L` there is no other window: `init`, `edit` and the other commands
> in a terminal are what stays.

`frostroot gui` is frostroot for someone who has never opened a terminal:
a window of its own, with no tabs and no address bar, whose pages a small
server on this machine, in the same binary, serves. Its pages are embedded
in the binary: one page, its stylesheet, its script and its icon, plain
HTML, CSS, JavaScript and SVG that need nothing from the network and work
in current Chrome, Edge and Firefox. They draw every screen from the API
under `/api/`, which is also how the tests, the `gui` scenario and `curl`
drive it.

- **The window.** It is a window of the Edge or Chrome already installed,
  in its app mode (`--app=`), at 820 by 860 pixels, titled with the screen
  it shows. It has no back button and no reload: every screen has its own
  way back, through the path at the top right or its own buttons, and
  each screen reads what it shows afresh when it opens. On Windows, Edge
  and then Chrome are looked for where they install
  (`Microsoft\Edge\Application\msedge.exe` under `%ProgramFiles(x86)%`,
  `%ProgramFiles%` and `%LOCALAPPDATA%`, then
  `Google\Chrome\Application\chrome.exe` under `%ProgramFiles%`,
  `%ProgramFiles(x86)%` and `%LOCALAPPDATA%`), and the default browser is
  used when it is one of them, as the registry's choice for `http` says;
  on Linux, `microsoft-edge`, `google-chrome`, `google-chrome-stable`,
  `chromium` and `chromium-browser` on `PATH`, in that order.
  `FROSTROOT_GUI_BROWSER` names another browser built on Chromium by its
  full path, and `gui` refuses one that is not a file (exit 1). The window
  belongs to that browser's own profile, like its other windows: frostroot
  writes no profile of its own, and no first-run screen appears. With
  neither browser, or one that does not start, a tab of the default browser
  opens instead, and `gui` says so on stderr; `--tab` opens the tab
  whatever is installed.
- **What the pages do.** Home lists the images and says whether this
  machine can build; when it cannot, it shows the first thing missing, as
  `build` finds it. New image asks `init`'s questions, from the form itself,
  with the name, the user and the packages in sight and the rest folded
  under a summary of its answers; a question the page cannot draw is still
  shown, under More. An image's page builds it, makes it rebuildable
  offline (`vendor`), rebuilds it exactly (`build --offline`), imports it
  into WSL on Windows, and changes it (`edit`). A running job shows its
  steps and phases as they happen, with frostroot's own lines under
  Details, and keeps running when the page is closed. A failure shows the
  screen for its kind: a fix where there is one, frostroot's own words
  always.
- **Its defaults.** A new image starts from `init`'s answers with
  build-essential, python3 and git ticked; each can be unticked. The
  timezone is this machine's, as `init` reads it. A certificate file chosen
  for an image, PEM or DER, is copied into its `certs/` folder as PEM, and
  the recipe names it there.
- **A network that re-signs HTTPS.** When a download or a build fails on a
  certificate, on Windows the page first offers the authority this PC
  already trusts: the server reads the certificates the failing host
  presents, with one connection that verifies nothing and sends no
  request, and looks in the current user's and the machine's `ROOT` stores
  for the certificate that issued them, by its subject and by its
  signature. Its subject, issuer, validity and SHA-256 are shown, and it is
  used only when you choose it, exactly as a chosen file is: copied into an
  Ubuntu image's `certs/`, or for the one run as `--ca-bundle`. It is added
  to the roots frostroot trusts, never in their place. A build in the guest
  says it failed on a certificate only in its lines, so the host is read
  from apt's or Go's words there.

- **A double-click.** `frostroot.exe` double-clicked in Explorer opens
  [frostroot's own window](#the-window-that-is-a-windows-program-frostroot-window),
  not this one. With `FROSTROOT_DOUBLE_CLICK=gui` in the environment it
  runs `frostroot gui` instead, as it did before there was the other: with
  no arguments, on a console no other process shares, which is the one
  Windows opens for a program Explorer starts, it frees that console, so
  that no black window stays, and opens the window. If the server cannot
  start, a window says what `frostroot gui` would have printed. From
  `cmd`, PowerShell or Git Bash, `frostroot` with no arguments still
  prints the usage and exits 1.
- **Where it listens.** `127.0.0.1` only, at a random port, or `--port`.
  On a build machine without a desktop, forward the port:
  `ssh -L 8765:127.0.0.1:8765 HOST frostroot gui --port 8765 --no-browser`,
  then open the printed address on your own machine.
- **Who it answers.** The address it opens carries a random token once.
  The server swaps it for an `HttpOnly`, `SameSite=Strict` cookie and
  answers nothing without that cookie (403), nothing whose `Host` is not
  `127.0.0.1:PORT` or `localhost:PORT`, and no `POST` whose `Origin` is not
  its own. Every response carries `Content-Security-Policy: default-src
  'self'`, and none a CORS header. Only a `POST` changes anything.
- **How the browser gets the token.** On Linux, a program's arguments are
  in `/proc` for every local user to read while it runs, so neither the
  window's browser nor `xdg-open` is ever given the address: each is given
  a page beside `gui.json` (`$XDG_RUNTIME_DIR/frostroot-gui-open.html`, as
  a `file://` address to the window), written readable by you alone, that
  sends the browser on to the address with a refresh, and a link where the
  refresh is not followed. The server removes the page when the token is
  swapped for the cookie, and when it stops. On Windows the address goes
  as it is to the window's browser, or to the URL handler,
  `rundll32 url.dll,FileProtocolHandler`: there a process's command line is
  read only by your own processes and by administrators.
- **Where it keeps things.** The address and its token go in
  `%LOCALAPPDATA%\frostroot\gui.json` on Windows and
  `$XDG_RUNTIME_DIR/frostroot-gui.json` on Linux, readable by you alone, so
  that a second `frostroot gui`, or a second double-click, opens a window
  at the server that runs.
  New images go in `%LOCALAPPDATA%\frostroot\images\<name>`, which OneDrive
  does not sync, or `$XDG_DATA_HOME/frostroot/images/<name>`, unless you
  choose a folder: a new one, an empty one, or one holding only what
  frostroot writes beside a recipe (a folder with a `frostroot.toml` is
  opened instead, never written over). A folder with a `frostroot.toml`
  anywhere else can be opened too, and is remembered in `opened.json`
  beside them, as a folder chosen for a new image is. Import registers the
  distribution in `%LOCALAPPDATA%\frostroot\wsl\<name>`, or in a new or
  empty folder you choose, and says before it starts whether WSL has the
  name already.
- **What it runs.** The bodies of `init`, `edit`, `build`, `vendor`,
  `guest fetch` and `import`, in its own process, so a recipe, a lock or a
  tarball made through it is what the command makes from the same answers.
  One job runs at a time; a second is refused with the one that runs.
  Closing the page does not stop a build. Cancel is a build's first
  Ctrl-C. Once `import` has Windows register the distribution, it can no
  longer be cancelled, and cancel says so.
- **When it stops.** Closing the window closes frostroot: once a page has
  been there, the server stops when no page, no job and no request has
  been there for 20 seconds, which a reload or a stream that reconnects
  stays well inside (exit 0). A build goes on with the window closed, and
  the server stops 20 seconds after it ends unless a window came back.
  Before any page has reached it, and in a tab, it stops after 10 minutes
  with no page, no job and no request (exit 0). It stops on Quit, which
  waits for no job, and on Ctrl-C, which interrupts a job that runs, waits
  for its cleanup, and exits 130.

| Route | What it answers |
|---|---|
| `GET /`, `GET /frostroot.css`, `GET /frostroot.js`, `GET /favicon.svg` | the page, its stylesheet, its script and its icon, from the binary; `/favicon.ico` is not served |
| `GET /api/session` | the version, and whether Show in folder is offered |
| `GET /api/readiness` | whether this host can build, the first thing it lacks, and on Windows the pinned guest image's sizes |
| `GET /api/images`, `GET /api/image?dir=` | the images the GUI knows: the recipe, whether it is built, locked and vendored, the vendored files' size as the lock records it, and whether the recipe changed since the lock in a way `build --offline` refuses |
| `POST /api/images/open` `{dir}` | remembers a folder with a `frostroot.toml` |
| `GET /api/images/folder?dir=` | whether a folder can take a new image: new, empty, or holding only what frostroot writes beside a recipe |
| `POST /api/images/new` `{answers, folder}` | `init`'s recipe, in a new folder named after the image, or in `folder`, which is then remembered as an opened folder |
| `POST /api/images/write` `{dir, answers}` | `edit`'s recipe |
| `GET /api/form?dir=` | every question, with the answers they start from |
| `POST /api/form/check` `{dir, answers}` | what keeps the answers from being written, and the recipe they make |
| `POST /api/search` `{dir, answers, field, query}` | names from the index a search field searches |
| `POST /api/jobs/build` `{dir, offline}`, `/vendor` `{dir, prune}`, `/guest-fetch` `{from, insecure}`, `/import` `{dir, name, installDir}` | starts the job |
| `GET /api/import/name?name=` | whether `import` would take the name, by its own check, and a free name like a taken one; off Windows, that import is not offered |
| `POST /api/jobs/cancel` | ends the job's context, or says why it cannot |
| `GET /api/job`, `GET /api/events` | the job, and its events as server-sent events |
| `GET /api/browse?dir=&files=` | the folders, and the files of the kinds asked for, to pick from |
| `POST /api/certificates/add` `{dir, file}` | copies the certificate in `file`, PEM or DER, into the image's `certs/` as PEM, and answers the path the recipe names it by; the recipe is not changed |
| `GET /api/certificates/store` | the authority in Windows' `ROOT` stores that issued what the host the last job failed on presents, as text; only that host is read |
| `POST /api/certificates/store/save` `{sha256}` | writes the certificate it offered as PEM under the data directory, and answers the file, which is then used as a chosen file |
| `POST /api/show` `{dir, file}` | opens the file manager there, unless started with `--no-browser` |
| `POST /api/quit` | stops the server |

### The window that is a Windows program (`frostroot window`)

On Windows, `frostroot window` opens frostroot in a window of Windows'
own: a Win32 window with Windows' buttons, lists, tabs and progress bar,
in the system's font and colors. There is no browser, no web view, no
HTML, no server and no port. It runs what `frostroot gui`'s pages run,
the bodies of `init`, `edit`, `build`, `vendor`, `guest fetch` and
`import`, in the same process, one job at a time. It needs nothing
installed and no administrator, and is made for Windows 10 1809 and
later.

`frostroot gui` is still there, deprecated: it is the only window on
Linux and over `ssh -L` until a later release removes it. The two do the
same things, but for Delete, which only this window has; they look
different because one is a page and the other a Windows program.

- **A double-click.** `frostroot.exe` double-clicked in Explorer opens
  this window: with no arguments, on a console no other process shares,
  which is the one Windows opens for a program Explorer starts, it frees
  that console, so that no black window stays. If the window cannot be
  made, a message box says what `frostroot window` would have printed.
  `FROSTROOT_DOUBLE_CLICK=gui` makes a double-click run `frostroot gui`
  instead. `frostroot window` started on a console of its own, as a
  shortcut or `Start-Process` starts it, frees that console too, so that
  no empty console stays beside the window, or on the taskbar with
  Windows' generic icon; from a shell, which shares its console, it
  leaves it alone.
- **Home.** Your images in a list at the left, each with its state
  (not built, built, rebuildable offline, changed since built, cannot be
  read), and the chosen one at the right: its system, user, packages,
  built file and folder, and the button for what it needs next: Build;
  Make it rebuildable offline; Rebuild exactly; Import into WSL; Change;
  Show in folder. When this PC lacks something a build needs, home says
  the one thing, in frostroot's words, with Get the guest image or Check
  again.
- **Delete.** An image the window made, under
  `%LOCALAPPDATA%\frostroot\images`, has Delete: after you answer the
  question it asks on the page, its whole folder (the recipe, the built
  file and the offline copy) goes to the Recycle Bin, where it can be
  restored from. A folder you opened, or chose for a new image, has
  Remove from list instead: the list forgets it and its files stay where
  they are. Nothing is deleted outright, and neither touches a
  distribution already imported into WSL. Both wait while a job runs.
- **The questions.** New image and Change show the form's questions on
  tabs, one for each page of the form (Image, User, System, Sources,
  Packages, Trust), one for each field that searches an index, and a
  last one with what `frostroot.toml` will say. A new image starts from
  `init`'s answers with build-essential, python3 and git ticked and this
  PC's timezone, as in `gui`. What keeps the answers from being saved is
  said under the tabs as you type, in the form's own words. The tabs are
  made from the form itself: a question frostroot gains later appears on
  its page's tab, and one of a kind the window cannot draw yet is shown
  with its answer, which is kept.
- **A job.** A build, an offline rebuild, `vendor`, the guest image and
  an import each show a progress bar, the step or phase they are in, the
  checklist of steps, and their lines as they arrive. Cancel stops a job
  as Ctrl-C does and the window waits for it to clean up; once a job can
  no longer be stopped (an import that Windows is registering) the
  button is gone and the window says why. The window stays movable and
  answers while a job runs.
- **How it ended.** Done, with what was made and what comes next; or the
  failure by its kind, with the fix `gui` offers for it: a package no
  repository has can be removed and the build started again; an archive
  that cannot be reached asks for the network's own mirror; a certificate
  the network puts on secure connections is offered from Windows' own
  `ROOT` store when it is there, with its subject, issuer, validity and
  SHA-256, and otherwise asked for as a file; no guest image leads to
  getting it; and so on. frostroot's own words are always on the screen,
  and the whole of what a failed job said can be saved to a file.
- **Folders and files** are chosen in Windows' own dialogs.
- **Closing it while a job runs** asks: Yes keeps the job running and
  hides the window, which comes back, without taking the focus, when the
  job ends, or when frostroot is started again; No stops the job and
  closes when it has cleaned up; Cancel stays.
- **One window.** A second `frostroot window`, or a second double-click,
  shows the one that is open and exits 0. It shares nothing with a
  running `frostroot gui` but the images on disk, which `build` and
  `vendor` hold as they do between two command lines.
- **What it keeps.** Images go where `gui` puts them,
  `%LOCALAPPDATA%\frostroot\images\<name>`, and the folders opened are
  the ones `gui` lists. The window's size and position are in
  `%LOCALAPPDATA%\frostroot\window.json`.
- **Keyboard, DPI, contrast.** Tab moves through the controls in the
  order they are read, Enter presses the default button, Esc the screen's
  cancel, Alt with a button's underlined letter presses it, and Ctrl+Tab
  turns the form's tabs. A job's lines follow their end until you scroll
  back to read, and then stay where you are. The
  window lays itself out for the DPI of the monitor it is on, and again
  when moved to another. Every color is the system's, so a high contrast
  theme is used as it is. Its controls are Windows' own, which Narrator
  and other UI Automation clients read by their names; the
  `windows-window` scenario drives it that way.

Where it does less than `gui`'s pages: it has no notification outside
the window (it flashes in the task bar when a job ends instead), the
questions are on tabs rather than one scrolling page with folded
sections, and package search shows the first 50 names found rather than
narrowing by section. `frostroot.exe` carries no resources, so Explorer
shows the default icon for it; the window's own icon is made when it
opens.

## The recipe

| Field | Rules | `init` default |
|---|---|---|
| `image.name` | letters, digits, `.` `_` `-`; names the tarball and the WSL distro, or the disk image | `lab` |
| `image.distro` | `ubuntu` or `fedora` (see [Fedora](#fedora)); may be omitted, which means `ubuntu` | omitted for Ubuntu, `fedora` for Fedora |
| `image.release` | `20.04`, `22.04`, `24.04` or `26.04`; for Fedora, `44` | the newest: `26.04`, or `44` |
| `image.arch` | `amd64` | `amd64` |
| `image.target` | `wsl` or `disk` (see [Disk images](#disk-images)); may be omitted, which means `wsl` | omitted for WSL, `disk` for a disk image |
| `user.name` | lowercase, digits, `_` `-`, 1 to 32 characters, not `root` | `student` |
| `user.sudo` | `true` gives passwordless sudo; `false` gives none | `true` |
| `wsl.systemd` | boot with systemd; WSL only | `true` |
| `wsl.default_user` | `user.name`, or `root` to start as root (see below); may be omitted; WSL only | the user name |
| `disk.size` | the image file's size, a whole number with `G` or `M` (GiB or MiB), `1G` to `64T`; may be omitted, which sizes it to fit; disk only | omitted |
| `disk.formats` | formats to write beside the raw image, which is always written; this version writes none and refuses every name (qcow2 and vhdx come later); disk only | none |
| `locale.lang` | e.g. `en_US.UTF-8`, `tr_TR.UTF-8`, `C.UTF-8` | `en_US.UTF-8` |
| `locale.timezone` | e.g. `UTC`, `Europe/Istanbul`, `America/Argentina/Buenos_Aires` | the host's timezone: `/etc/timezone`'s on Linux, and on Windows the Windows timezone, named as CLDR's `windowsZones.xml` names it ([its copy](internal/form/cldr/SOURCE)); `UTC` when the form's list has no name for it |
| `packages.include` | apt package names only, or Fedora's rpm names; no versions, no suites, and no trailing `-`, which apt reads as "remove" | none |
| `python.include` | PyPI names only; see [Python packages](#python-packages); Ubuntu only so far | none |
| `python.index_url` | an `https` PEP 691 simple index to resolve from instead of PyPI, with no credentials or query; needs `python.include`; see [Resolving from an internal index](#resolving-from-an-internal-index) | none, which is PyPI |
| `[[sources]]` | extra apt repositories; see [Third-party sources](#third-party-sources); Ubuntu only | none |
| `certificates.include` | PEM files beside the recipe; see [Networks that inspect TLS](#networks-that-inspect-tls); Ubuntu only so far | none |
| `archive.url` | a mirror of Ubuntu's archive, used in place of `http://archive.ubuntu.com/ubuntu` and unverified; http or https, with no credentials or query; see [Building from a mirror](#building-from-a-mirror); Ubuntu WSL recipes only | none, or `init --mirror`'s URL |

Unknown fields are an error, so a `[package]` typo fails loudly instead of
building an image without your packages. `locale` and `timezone` are checked
strictly because they reach shell scripts. Whether the timezone and locale
actually exist can only be checked inside the image, so `build` fails if they
do not. Files saved by Windows editors are fine: CRLF line endings and a UTF-8
byte order mark are both accepted.

**Starting as root.** `default_user = "root"` in `[wsl]` makes the
distribution start as root: what an editor such as Visual Studio runs in it,
a CMake install into `/usr/local` among it, then runs with root's rights and
needs no `sudo`. The recipe's user is still made, with its home and its
`sudo`, and `wsl -d NAME -u student` starts as that user. Files made as root
are root's, so a build tree made that way is not the user's to change
afterwards; installing into a prefix the user owns, such as
`-DCMAKE_INSTALL_PREFIX=$HOME/.local`, or `sudo` for the one step that needs
it, avoids that. The full-screen form, the window and the pages ask it on
their System page, as "Start as root", for a WSL image; the plain interface
never asks it, so that answers piped into it mean what they meant, and
`edit --plain` keeps what the recipe says.

### Disk images

`target = "disk"` in `[image]` asks for a disk image that boots a PC or a VM
with Secure Boot on, instead of a tarball for WSL: `build` writes
`dist/<name>-ubuntu-<release>-amd64.img`, a raw GPT image with an EFI system
partition and an ext4 root, for Ubuntu 24.04 and 26.04. A disk recipe has no
`[wsl]`, which is `wsl.conf`'s, and may have a `[disk]` table with the image
file's size, by default the content with room to spare. The raw image is the
only format so far: a qcow2 comes in a later version, and `formats` refuses
it until then. `init
--target disk` writes one, the full-screen form asks the target after the
release and offers a disk image only for Ubuntu 24.04 and 26.04, and `edit`
moves a recipe between the two targets, carrying every answer.

Beyond a WSL image, the disk holds the kernel with its modules and
firmware, the signed shim and GRUB that boot under Secure Boot with
Microsoft's keys, one GRUB entry for the kernel the image was built with,
netplan asking DHCP of every wired interface, and the image's name as its
host name. Nothing per machine ships: the machine id reads `uninitialized`,
there are no SSH host keys (a 24.04 image makes them at its first boot;
26.04 does on its own), and no password is in the recipe, the lock or the
image. The first boot asks for the user's password on the screen before any
login, and systemd-repart grows the root partition to the end of whatever
disk the image was written to. A hypervisor can pass the password's hash as
the credential `passwd.hashed-password.<user>`, over SMBIOS or fw_cfg, to
provision a headless VM. Write the image to a disk with `dd`, or attach it
to a VM with OVMF.

The disk is assembled by a **disk tools tree**: a small Ubuntu 26.04 tree
of e2fsprogs, dosfstools, mtools, fdisk and qemu-utils that mmdebstrap makes
in the build's work directory before the image, whose programs run through
bubblewrap with an environment of frostroot's own, and which goes when the
build is done. It is 26.04's whatever the recipe's release, because its
e2fsprogs reads the tarball and dates what it writes by the frozen instant.
The lock records the tree's packages as `disk_tools`, and the disk's layout
as `[disk]`: the seed every identifier on the disk derives from, as
systemd-repart derives them, the sizes, and the shim file copied. `vendor`
fetches the tree's packages into `vendor/debs/` beside the image's, and
`build --offline` makes the tree and the disk from them: two offline builds
of one lock are the same image, byte for byte. A disk build needs
`bubblewrap` and, unprivileged, `uidmap`, on top of mmdebstrap, and about
three times the image's size in its work directory. Unprivileged, bwrap and
`unshare --map-auto` (util-linux 2.38 or newer, with subordinate ids for you
in `/etc/subuid` and `/etc/subgid`) run in user namespaces of their own: on
a machine that boots Ubuntu's own kernel, where AppArmor keeps programs
without a profile out of those, build with `sudo` or lift the restriction
as for Fedora. frostroot checks both before it starts. The design is in the
[bare-metal spec](docs/superpowers/specs/2026-10-09-frostroot-bare-metal.md).

## Finding packages

The catalog on the Packages page is ninety names. "Other packages", under
it, is the rest of the release: type, and the list shows the packages whose
name or one-line description holds what you typed — the exact name first,
then names that start with it, then the others, shorter names before longer.
Space adds the highlighted row or takes it out again, `/` narrows to an
archive section (`devel`, `python`, `libs`...), Esc clears the search, and an
empty search lists what you have chosen. A comma after a name, or a pasted
list, adds names the way the old free-text line took them.

```
┃ Other packages
┃ type to search the release's archive, or a name; Space adds the row
┃ > cmake
┃ 26 found · all sections · noble · 85,574 packages · fetched just now
┃ > [ ] cmake         3.28.3-1build7    cross-platform, open-source make system
┃   [ ] cmake-doc     3.28.3-1build7    extended documentation in various formats…
┃   [ ] cmake-data    3.28.3-1build7    CMake data files (modules, templates and…
┃   [ ] cmake-extras  1.7-2             Extra CMake utility modules
┃ chosen (1): ninja-build
```

**The sources the recipe adds are searched too.** Choosing Docker on the
page before puts `docker-ce` in the list, Kitware puts its own `cmake` there,
and deadsnakes puts `python3.13`; a row says which repository it comes from,
and the line above the results names every repository searched:

```
┃ Other packages
┃ type to search the archive and the sources above, or a name; Space adds
┃ > docker
┃ 1 found · all sections · noble + docker · 85,589 packages · fetched just now
┃ > [ ] add "docker" as typed · not in the index
┃   [ ] docker-ce  5:29.8.1-1~ubun…  docker · Docker: the open-source applicati…
```

A PPA is shortened to the part that says which one it is —
`ppa-deadsnakes-ppa` in the recipe is `deadsnakes` in a row, where the name
shares the line with a version and a description — and the line above the
results names every repository in full.

A name two repositories offer is shown as the source's, which is the one
added on purpose — apt itself chooses by version, so the version shown is not
a promise of the version installed. A source whose repository cannot be read
is named in that line (`docker not reachable`) rather than silently missing,
and the archive is searched regardless.

**A name no repository has is a warning, never a refusal.** What you typed is
offered as the first row whenever it is not an exact match, so Space after a
whole name adds that name and never a neighbor. The last page lists such
names with the nearest ones that do exist (`ninja-buld  nearest:
ninja-build`) and says whether the recipe has a source that could provide
them. The question below it still defaults to Write.

**Where the index comes from.** The archive's own `Packages` files, for the
release pocket and `-updates`, in the four components a build enables: about
21 MB for 24.04, fetched the first time the field is reached, with a progress
line, in three to seven seconds here. Each source the recipe adds is fetched
the same way and cached under its own name — one suite, no `-updates`, and
tens to hundreds of kilobytes rather than megabytes: deadsnakes, Docker and
Kitware together took under two seconds and added 15 packages to the 85,574
of `noble`. `--mirror` is an Ubuntu mirror and is never applied to a source. It is reduced to names, versions,
sections and one-line descriptions and kept as one 1.7 MB file a release under
`$XDG_CACHE_HOME/frostroot/index/` (or `~/.cache/frostroot/index/`, and on
Windows `%LOCALAPPDATA%\frostroot\index\`) for a week, or fetched again at
once if it is dated later than the clock; `--refresh-index` fetches it
sooner. The recipe directory is never
written to. `--mirror` fetches from another archive, `--ca-bundle` trusts an
authority for an HTTPS one, and `http_proxy` is honored as everywhere else.

**Offline is not an error.** With no cached index and no archive in reach the
field says so and is a list editor: type a name, Space adds it, `build` checks
it. `--plain` never fetches; it asks for the names on one line as before, and
warns about the ones a cached index lacks when there is a cached index.

**The index only suggests.** Each file is checked against the size and
SHA-256 in the pocket's `InRelease`, which catches a cut or half-published
download, but `InRelease` is read without verifying its signature. A hostile
mirror could make the search lie about what exists. It could not make a build
install anything: `build` never reads this index, and apt verifies every
package against Ubuntu's signed archive exactly as before.

**A Fedora recipe searches Fedora's repositories.** Its catalog is
Fedora's (see [Fedora](#fedora)), and "Other packages" searches the
release's own two repositories, `fedora` and `updates`, the only ones a
Fedora recipe installs from: each one's `repomd.xml` from Fedora's server,
then the primary metadata it names, 22 MB compressed and 274 MB of XML for
Fedora 44, read as a stream and reduced to each name's newest x86_64 or
noarch package, 69,653 of them, in about ten seconds the first time. It is
cached and refreshed like the archive's. A row shows rpm's version, its
epoch included, and there are no sections to narrow to: Fedora's packages
no longer carry groups. `repomd.xml` is not signed either, so the metadata
is checked against the size and SHA-256 it gives, bounded by that size
before decompression and by its open size after, and `build` checks every
package against the release's key, as it always does. A name the
repositories lack is a warning on the last page: `build` would stop at
dnf5's "No match for argument".

### Python packages, which are a different kind of index

"Python packages", under it, searches PyPI the same way, with one honest
difference: **PyPI publishes names and nothing else.** Its complete index is
894,000 project names — no version, no section, no description — so the rows
are bare names, `/` says the index has no sections, and what tells one
`requests-*` from the next is the summary of the row your cursor is resting
on, fetched when it rests there and remembered:

```
┃ Python packages
┃ type to search PyPI, or a name; installed into the image's virtual environment
┃ > requests
┃ 200 of 713 shown, keep typing
┃ > [ ] requests
┃   [ ] requestsH
┃   [ ] requestsaa
┃   [ ] requests-go
┃ Python HTTP for Humans.
┃ chosen: none
```

Getting every summary up front is not on offer: one request a project is
894,000 of them, about 75 hours. One on demand is 4–26 kB and under a fifth
of a second, and it is asked for only after the cursor has been still for a
quarter of a second, so running down the list is one lookup rather than
twenty. Offline, or against an index with no JSON API, the line is simply
absent and the list is names — which is all PyPI gave anyone anyway.

Names are compared the way PEP 503 compares them, so `Flask_SQLAlchemy`,
`flask-sqlalchemy` and `Flask.SQLAlchemy` are one project and none of them
is reported missing. The index is 9.7 MB gzipped, cached as 4.2 MB for a
week. `--python-index URL` searches another PEP 691 simple index instead,
and summaries then come from that host and not from pypi.org: an index of
your own must not mean telling PyPI which names you looked up.

The warning on the last page has a second block when a Python name is not on
PyPI, and it is a warning like the other — a private index, or a project
published this morning, is reason enough for a name to be right and unknown
here:

```
Not on PyPI:
  reqeusts  nearest: requests, reqwests
build will stop when pip cannot resolve them, unless they come from an
index of your own.
```


## Third-party sources

Most labs need something the Ubuntu archive does not have: Python 3.12 on
22.04, a current git, Docker, Node.js, VS Code. A recipe can name apt
repositories besides the archive:

```toml
[[sources]]
name = "docker"
url = "https://download.docker.com/linux/ubuntu"
components = ["stable"]      # default ["main"]
key = "keys/docker.asc"      # the repository's OpenPGP public key, next to the recipe

[[sources]]
name = "ppa-deadsnakes-ppa"
url = "https://ppa.launchpadcontent.net/deadsnakes/ppa/ubuntu"
key = "keys/ppa-deadsnakes-ppa.asc"
```

`suite` defaults to the release's code name (`noble`), which is what PPAs
and most vendors use. Every source has a suite, components and a key: flat
repositories and unsigned sources are not supported, and there is no
`key_url` that `build` fetches blindly.

The form offers a catalog (deadsnakes, git-core, Docker, NodeSource, GitHub
CLI, Kitware, LLVM, VS Code, the Ubuntu Toolchain test PPA, Go backports,
Ansible, Azure CLI, Wireshark, Ettus UHD, ROS 2) whose key fingerprints are
pinned in frostroot,
and takes PPAs as `owner/name`, whose fingerprints come from Launchpad's
API. When the recipe is written the keys are fetched, checked against those
fingerprints, and saved as `keys/<name>.asc`; a key that does not match is
refused. For any other repository, save its public key yourself at the path
the recipe names, and commit the `keys/` directory with the recipe. A key
file, like a certificate file, must be a regular file inside the recipe
directory, at most 1 MiB (a certificate file 4 MiB): a symbolic link may
point elsewhere in the directory, never out of it, so that the lock pins
nothing of the host's. The same holds for the files `init`, `edit` and
`capture` save: a `keys/` or `certs/` that is a link out of the recipe
directory is refused, and nothing is written there.

`build` installs from the archive and the sources together, each source
verified by its own key and nothing else. The lock records which source
every package came from and the checksum of every key file
(`[[repositories]]`), `vendor` fetches each package from its own source (with
Launchpad as the fallback for PPAs), and `build --offline` rebuilds from the
pool as before, refusing if the recipe's sources no longer match the lock's
or if a key file is no longer the bytes the lock recorded: the file becomes
the source's keyring in the image, so a changed one is a different image. A
key you mean to change — a rotation — goes through an online build, which
writes the new checksum into the lock where a review can see it.
In the image, the sources are in `/etc/apt/sources.list` with their keys
under `/etc/apt/keyrings/`, so `apt update` there works with the same trust.

HTTPS sources are fetched by apt on the build host, so they need the host's
CA certificates; see the note on networks that inspect TLS.

The package catalog `init` offers is a convenience, not a recipe feature: the
recipe holds plain apt names, whether they came from the catalog or were
typed. The catalog lives in `internal/form/catalog.go`; adding a package is
adding a line, and an integration test checks that every entry exists in
every supported release.

## Python packages

apt has `python3-numpy`, but not the version a course pins, and nothing from
PyPI that Ubuntu does not package. A recipe can name PyPI packages beside its
apt ones:

```toml
[packages]
include = ["python3", "git"]

[python]
include = ["numpy", "pandas", "jupyterlab", "requests"]
```

`build` creates one virtual environment in the image, at
`/opt/frostroot/venv`, installs those packages into it, and puts it on `PATH`
for every login shell, so `python` in the image is the environment's python
and `import numpy` works without activating anything. Ubuntu 24.04 refuses
`pip install` outside a virtual environment (PEP 668); this is the
environment, made once, at build time.

The lock records every wheel that ended up inside, the way `[[packages]]`
records every `.deb`:

```toml
[python]
requested = ['numpy', 'pandas', 'jupyterlab', 'requests']
venv = '/opt/frostroot/venv'
interpreter = '3.12.3'
pip_version = '24.3.1'

[[pypi]]
name = 'numpy'
version = '2.5.3'
sha256 = 'b7e18c623bb5c95acb3b3328861272816ba199fb531921c5d6d0b675f1fde9e3'
filename = 'numpy-2.5.3-cp312-cp312-manylinux_2_27_x86_64.manylinux_2_28_x86_64.whl'
url = 'https://files.pythonhosted.org/packages/65/af/aa78d1a88805456e212b65461354cd943197fb9acecc4c90fd12295123a3/numpy-2.5.3-cp312-cp312-manylinux_2_27_x86_64.manylinux_2_28_x86_64.whl'
```

Those four names pulled in 93 entries on 24.04: the four themselves, the 88
packages they depend on, and the pip below. Everything the recipe did not
ask for carries `auto = true`, as dependencies do on the apt side. `vendor`
downloads every one of those wheels into `vendor/wheels/`, checked against
these checksums, and `build --offline` reinstalls exactly them.

Three rules, each for a reason:

- **Names in the recipe, versions in the lock.** `numpy==2.5.3` in a recipe
  is an error that says so. The recipe is what you want; the lock is what you
  got.
- **Wheels only.** A package with no wheel for the image's Python would be
  compiled during the build, which needs a compiler in the image and produces
  files no second build can reproduce. The build fails instead, naming the
  package.
- **One pinned pip does the work.** 22.04 ships pip 22.0.2 and 20.04 pip
  20.0.2, and neither can say what it installed, which is where the lock's
  checksums come from. So frostroot installs one pinned pip (24.3.1, by
  checksum) into the environment first, on every release. It is part of the
  environment, so the lock records it and `vendor` fetches it like any other
  wheel.

Which versions you get still depends on the release's Python: 24.04 resolves
`numpy` to 2.5.3 for Python 3.12, 22.04 to 2.2.6 for 3.10, and 20.04 to
1.24.4 for 3.8, since that is the last one with wheels for it. The lock says
which.

An environment of `numpy`, `pandas` and `jupyterlab` adds about 370 MB to the
image and about 75 MB to `vendor/`.

### Resolving from an internal index

The networks that inspect TLS are very often the same networks that block
pypi.org and mandate an internal mirror — Artifactory, Nexus, devpi. Name it
in the recipe:

```toml
[python]
include = ["requests"]
index_url = "https://nexus.example.com/repository/pypi/simple"
```

`build` resolves through it and installs its pinned pip through it as well,
since the direct `files.pythonhosted.org` URL that pin normally uses is
exactly what such a network blocks. The hash still decides which file is
accepted, so an index offering another build of that pip fails the install
rather than passing it on. The lock records the index under `[python]`, the
`[[pypi]]` URLs are whatever pip reported — the mirror's — and `vendor`
fetches from there. An offline rebuild whose recipe names a different
`index_url` than the lock is a lock mismatch, like a changed apt source.

The pinned pip is recorded in the lock at the URL that index served, not at
its usual `files.pythonhosted.org` address, so `vendor` fetches every file —
pip included — from the one place such a network allows.

It must be `https`, because PyPI has no package signing: TLS is the only
thing between the resolve and whatever answers, and the hashes that first
resolve writes are pinned from then on. It must carry no credentials, since
a recipe is committed and reviewed, and no query, since pip joins each
project's name onto the URL; the scheme is written in lower case. It
replaces PyPI rather than adding to it: `--extra-index-url` invites
dependency confusion and is deliberately not offered. It needs at least one package in `include`: with none there is no
Python step, so the lock would never record the index and an offline rebuild
could never match it, and `validate` refuses the recipe. The field has no
question in the form yet; write it by hand, and `frostroot edit` gives it
back unchanged.

## Networks that inspect TLS

Many corporate networks terminate TLS at a proxy and re-sign every response
with their own certificate authority. Nothing that verifies against the
public roots alone can talk to anything, and that is two separate problems:
the build has to fetch, and the image has to work afterwards.

Name the authority in the recipe and both are solved:

```toml
[certificates]
include = ["certs/corp-root.pem"]
```

The file sits beside `frostroot.toml`, like a source's signing key, and holds
one or more PEM certificates. `build` installs each one into the image under
`/usr/local/share/ca-certificates/` and runs `update-ca-certificates`, so
`git clone https://…`, `curl` and `pip` work inside the imported
distribution. It also trusts them while building: `pip` is given `--cert`,
`apt` is given `Acquire::https::CaInfo` for a recipe's HTTPS sources, and
frostroot's own downloads verify against the host's roots **plus** yours, so
a network that inspects only some hosts still verifies the rest: `vendor`'s,
and the package index and signing keys `edit` and `capture` fetch, and the
keys `init` fetches once the recipe naming them is written. That apt
setting lasts as long as the build and is not in the image: it names a file
on the build host, and the image's own apt verifies against the image's own
store, where your certificates now are.

The lock records each file's SHA-256, and an offline rebuild refuses a
certificate that changed since the lock was written.

To trust an authority while building without shipping it in the image:

```bash
frostroot build --ca-bundle /etc/ssl/corp/proxy-root.pem
```

That file never reaches the image or the lock, so a build with it produces
the same bytes as a build without it. `vendor` takes the same flag.

The authorities of `--ca-bundle` and `[certificates]` are added to the build
host's own certificate store while apt and dnf fetch, never used in place of
it. `build` reads the store from the first of the files Go looks in that
exists, `/etc/ssl/certs/ca-certificates.crt` on Debian and Ubuntu,
`/etc/pki/tls/certs/ca-bundle.crt` on Fedora, `/etc/ssl/ca-bundle.pem` on
openSUSE, and on a host with none of them stops, exit 1, before apt or dnf
fetches anything.

**This costs no integrity.** Wheels install under `--require-hashes` against
the lock's checksums and `.deb` files are checked against the archive's
indexes, so a proxy that altered a byte fails the build. The certificate buys
transport, not trust in what arrives.

If you do not have the proxy's certificate as a file, your browser or your IT
department has it; `openssl s_client -showcerts -connect pypi.org:443
</dev/null` prints the chain the proxy presents, and the last certificate in
it is the root to save.

### Without the certificate: `--insecure`

Sometimes nobody has it. `--insecure` skips certificate verification on
every fetch, on each of the five commands that fetch:

```bash
frostroot build --insecure
```

It is not the same trade everywhere, and the difference is what to know
before using it:

| What it touches | Still protected by |
|---|---|
| The `.deb` packages apt installs | the archive's and each source's signatures, as always |
| Everything `vendor` downloads | the lock's SHA-256 of every file |
| The package picker and the PyPI search in `init`, `edit` and `capture` | nothing, but they only suggest names, and `build` checks every one |
| A PPA's signing key, fetched by `init`, `edit` or `capture` | **nothing**: the fingerprint is Launchpad's answer over the same connection, and every later build trusts the key. The command prints the PPA's Launchpad page to compare it with, and prints it too without `--insecure` when the connection was verified with an authority of `--ca-bundle` or `[certificates]`: a network that inspects TLS can answer as Launchpad. |
| The first `[python]` resolve | **nothing**: PyPI signs no packages, so whoever is on the network path decides what is resolved, and the lock then pins it by hash for every rebuild |

The last row is the one that matters, so the lock records it:

```toml
[python]
transport = "unverified"
```

`build --offline` and `vendor` warn every time they read such a lock. To
check it, vendor it on a trusted network without the flag: every wheel is
downloaded over a verified connection and compared with the lock, and one
that is not what its server publishes is refused. Remove `vendor/wheels`
first if it was already filled, so that every wheel is fetched again; the
command says how many it did not fetch. A real but older release that a
middleman substituted would pass this check, and the versions are in the lock
to read. A build with a certificate, or on a trusted network, replaces the
mark.

Every run with the flag says what it gives up, first the same way everywhere,
then for the command at hand. Nothing of the flag reaches the image: the apt
setting lives in the chroot only while mmdebstrap runs, and pip's
`--trusted-host` is a flag of that one run. apt, `git`, `curl` and `pip`
inside the imported distribution verify as they always did, which on that
same network means they fail until the recipe ships the authority in
`[certificates]`.

pip has no way to verify nothing, only hosts it may trust unverified, so the
flag names the index's host and `files.pythonhosted.org`. A custom
`index_url` whose files come from a third host still fails on that host.

## Building from a mirror

On a network whose only archive is its own mirror of Ubuntu, an airgapped
classroom or a corporate network that blocks the internet, name the mirror
once:

```bash
frostroot init --mirror http://mirror.corp.example/ubuntu
frostroot build
```

`init --mirror` writes it into the recipe, where every later command reads
it:

```toml
[archive]
url = "http://mirror.corp.example/ubuntu"
```

The form's package search comes from the mirror, `edit` reads it there
(`edit --mirror URL` names another one), and `build` installs from it. No
command needs a flag after that, and none asks Ubuntu's own archive:

```
$ frostroot build
frostroot: archive: http://mirror.corp.example/ubuntu, used unverified (frostroot.toml names no key for it)
frostroot: the mirror has no noble-security: this image gets no security updates from it
...
```

Both lines are information; neither changes the exit code. `build
--mirror URL` replaces the recipe's mirror for one build, on the same terms.

**The mirror is yours.** A mirror the recipe names is used as it is, of any
make: a faithful copy, one re-signed by aptly or reprepro, one with no
signature at all, with one pocket or three. That means:

- Its lines carry `[trusted=yes]`, in the build and in the image's
  `/etc/apt/sources.list`, so that `apt update` inside the image works on
  the same network. No signature on it is checked, by the build or by apt
  in the image, for as long as the image uses it. apt still checks every
  package against the checksums in the mirror's own index, so a package
  altered on its way fails the build with `Hash Sum mismatch`; but whoever
  can answer as the mirror chooses what the image holds, not only how old
  it is ([#162](https://github.com/alone141/frostroot/issues/162)).
- The host needs no `ubuntu-keyring`, and mmdebstrap is given no keyring.
- `build` asks each pocket's `InRelease`, then its `Release`, before it
  starts, and enables the pockets the mirror has: the release's own always,
  `-updates` and `-security` when they are there. Without `-security` the
  image gets no security updates from the mirror, which `build` says. The
  components are the release's four; apt skips one the mirror lacks, with a
  warning.
- The lock records `mirror_unverified = true`, and the pockets the mirror
  had; `vendor` and `build --offline` work as for any lock, and an offline
  build says the same line. A recipe that drops `[archive]`, or a lock of
  the same URL built with `build --mirror`, is a recipe the lock no longer
  matches.
- `unattended-upgrades` installs nothing from a mirror whose `Release` does
  not say `Origin: Ubuntu`, which a mirror made by `apt-ftparchive`,
  reprepro or aptly usually does not: such an image is updated with `apt
  upgrade`, by hand or by a job of your own.

Without `[archive]` nothing changes: the archive is
`http://archive.ubuntu.com/ubuntu`, or `build --mirror URL`'s faithful copy
of it, with all three pockets, checked with the host's Ubuntu keyring.

When something is wrong, `build` says what and where it looked:

| The trouble | What frostroot says | Exit |
|---|---|---|
| No mirror named, the archive unreachable | `could not fetch from http://archive.ubuntu.com/ubuntu. If this network has its own mirror of Ubuntu, name it once: frostroot edit --mirror URL`, after apt's output | 2 |
| The mirror does not answer | `cannot reach the mirror http://mirror.corp.example/ubuntu (connection refused). frostroot.toml names it under [archive].`, before anything is built | 1 |
| The release is not on the mirror | `the mirror has no noble: http://mirror.corp.example/ubuntu/dists/noble/Release answered 404. Mirror that release, or choose one the mirror has.` | 1 |
| The mirror answers something else | `the mirror answered 500 (Internal Server Error) for http://…/dists/noble/InRelease. frostroot.toml names it under [archive].` | 1 |
| A package is on no repository | `neither the mirror nor the recipe's sources have: foo, bar`, after apt's output | 1 |
| A catalog source or a PPA is chosen in `init` or `edit` with a mirror named | no fetch: `save docker's signing key as keys/docker.asc` | 1 |

apt's words are matched as a 24.04 host's apt 2.8.3 says them; where the
build host's apt says them otherwise, the build fails with apt's own words
and exit 2, as before.

An organisation's own apt repository is four lines in the recipe and its
signing key beside it, as any source (see [Third-party
sources](#third-party-sources)); the recipe template shows them commented
out:

```toml
[[sources]]
name = "corp"
url  = "https://apt.corp.example/internal"
key  = "keys/corp.gpg"
```

An HTTPS repository or mirror whose certificate the organisation's own
authority signed needs that authority in `[certificates]` (see [Networks
that inspect TLS](#networks-that-inspect-tls)).

**Behind a proxy.** A mirror the proxy serves works as any other host. One
it does not serve must be named in `no_proxy`, with its host as the URL
writes it: apt sends every request to the proxy that `no_proxy` does not
exempt, a loopback address too, while frostroot's own question to the
mirror never goes through a proxy for loopback, so without `no_proxy` the
question passes and apt then fails at the proxy.

**Not promised on an airgapped network:** catalog sources and PPAs, whose
keys come from the public internet (save the key by hand, as for any
source); the PyPI search in the form, and `[python]` unless `index_url`
names an internal index; Fedora, which finds its mirrors through
`mirrors.fedoraproject.org`; disk images, which `validate` refuses with
`[archive]` (a disk build makes its tools tree from 26.04's archive, so
`build --mirror URL` with a faithful mirror that holds 26.04 is the way for
now); `capture`; and `vendor`'s fallback to Launchpad. Each works where it
works today.

## Capturing a machine you already have

Most labs start from a machine that works, not from a blank recipe. Run
`frostroot capture` on it (inside the WSL distribution, or on the server)
and it reads what apt installed and how the machine is set up, opens the
form with those values, and writes the recipe. On Windows itself it exits
1 and says so: what it reads is an installed Ubuntu, from the inside.

It recovers what you asked for, not the dependency closure: apt remembers
which packages were installed automatically, and `capture` drops those, the
base system and frostroot's own essentials. One kind of automatic package
it keeps: what Ubuntu's own sets brought in. An Ubuntu installation is made
of `ubuntu-minimal`, `ubuntu-standard` and `ubuntu-wsl`, `ubuntu-server` or
`ubuntu-desktop`, and apt marks everything such a set depends on or
recommends as automatic: `rsync`, `wget` and `man-db` on a stock WSL
distribution. A recipe names no set, so `capture` lists by name what an
installed one brought in and the machine still has, and says how many names
those are and which sets they came with, on its first page and in the
report. A machine installed as a desktop lists its desktop that way too:
read the list before you build, and take out what the image has no use for.

The user comes from `/etc/wsl.conf` or the first ordinary account, sudo
from the `sudo` group, timezone and locale from `/etc/timezone` and
`/etc/default/locale`, the image name from the hostname. Third-party apt
sources that have a signing
key (`signed-by` in a `.list` file, `Signed-By` in a `.sources` file, as a
key file or inline) become `[[sources]]` entries, with their keys saved
under `keys/`; sources without one, and flat repositories, are reported.

The certificate authorities an organization added, in
`/usr/local/share/ca-certificates`, become `[certificates]` entries saved
under `certs/`, so a machine behind a proxy that inspects TLS keeps its trust
in the image. They live outside `/etc`, which is why nothing else capture
reads would find them. `/etc/ssl/certs` is not copied: `update-ca-certificates`
regenerates it from that directory and from the `ca-certificates` package, so
a certificate only found there is reported instead, with what to do about it.

A machine installed from the Ubuntu installer needs two things said about
it. Its package list is long, because the installer marks much of its seed
as manually installed and capture cannot tell those from what you chose,
and because what its sets brought in is listed by name.
And its kernel, bootloader, firmware and drivers — `linux-image-*`,
`grub-*`, `linux-firmware`, `*-microcode`, `nvidia-driver-*`, `mdadm`,
`lvm2`, `plymouth`, the `cloud-initramfs-*` hooks and the rest — belong to
the machine, not to an image: WSL supplies its own kernel and has no bootloader or disks to assemble. Capture leaves
those out and lists every one under "Packages that belong to the machine",
so you can put back any you meant. `linux-tools-*` is not among them: perf
is useful inside WSL. Snaps stay report-only.

Two rules, both deliberate:

- **It reports what it could not see.** apt is the only thing a recipe
  understands. Software from pip, npm, cargo, `curl | sh` or `make install`,
  anything in `/opt` or `/usr/local`, edits to `/etc`, hand-written systemd
  units, cron jobs, other users, dotfiles: none of that fits in a recipe, so
  `frostroot-capture.md` lists each area with what was found and what to do
  about it. A capture that stayed quiet about these would leave you believing
  the machine was captured when it was not.
- **It copies nothing but apt signing keys and certificate authorities,
  which are public.** A live
  machine holds SSH keys, tokens, `.env` files and shell history; an image
  built from a tarball of it would hand all of that to every student.
  `capture` reads package metadata and a few configuration files, lists the
  names of the entries in your home directory and nothing more, and needs no
  root. The report marks `.ssh`, `.gnupg`, `.aws`, `.kube` and `.docker` as
  secrets that must never be copied.

`--root DIR` captures another root filesystem, such as a mounted disk.

## Rebuilding offline

The Ubuntu archive moves. The `-updates` and `-security` pockets change
weekly, and superseded packages leave the pool soon after, so a lock older
than a few weeks names packages the archive no longer serves. If the frozen
image is the tarball, the frozen *recipe for the tarball* is the lock plus
the packages it names, and that is what `vendor` keeps:

```console
$ frostroot vendor
Vendored 341 packages (173 MB) into vendor/debs: 341 downloaded.

$ frostroot build --offline
Wrote dist/cpp-lab-ubuntu-22.04-amd64.tar.gz (222 MB), rebuilt from frostroot.lock: 341 packages, every one as locked.
Frozen at 2026-09-17 16:20:22 UTC: every offline build of this lock produces this tarball, byte for byte.
```

`vendor` reads the lock, checks what `vendor/debs/` already holds, and
downloads the rest from the mirror the lock records, four files at a time,
each verified by size and SHA-256 before it gets its final name. A package
the archive has dropped is fetched from Launchpad's librarian, which keeps
every file ever published to Ubuntu; the checksum decides, not the source.
Rerunning after an interruption resumes; a corrupt file is replaced. A file
that cannot be fetched does not stop the others: `vendor` goes on, names
every file that failed at the end and exits 2, so that a rerun, with
`--mirror` perhaps, has only those left to fetch. After 20 files have failed in a row it
stops asking, since a mirror that is down would fail them all.

`build --offline` refuses to start unless the lock still describes the
recipe (same release, architecture and `include` list, and for a disk image
the same `disk.size`, which the lock's layout was made for; the user, sudo,
locale, timezone and systemd may change freely) and `vendor/debs/` holds
every locked file intact. It then hands mmdebstrap a local, trusted
repository of exactly those files, installs every one of them, and compares
the result with the lock. A difference is a failed build (exit 2) with the
packages named; nothing is placed. No archive is contacted and no keyring is
needed: the checksum check against the lock is the trust.

**Byte for byte.** Every image is frozen at one instant: the second the
online build started, or `SOURCE_DATE_EPOCH` if that is set, as the
reproducible-builds convention has it. The lock records it as
`source_date_epoch`, and every offline build of that lock freezes at the
same instant. mmdebstrap dates no file later than it, sorts the tarball's
entries, writes a gzip header without a timestamp and drops the files that
would carry the build time (dpkg and apt logs, `machine-id`); the image's
`/etc/shadow` is dated by it too. So two offline builds of one lock, days or
years apart, produce one `sha256sum`, and you can check a tarball someone
hands you by rebuilding it. Offline, `SOURCE_DATE_EPOCH` in the environment
is ignored, with a note, because the lock is the input; a lock written by
frostroot 0.5 or earlier records no instant, and `build --offline` says so
and freezes at its own start until you build online once more.

The online build itself is not byte-identical with its offline rebuild:
mmdebstrap installs the essential packages first online and everything in
one pass offline, which leaves the paragraph order of apt's
`extended_states`, the line order of `/var/lib/dpkg/triggers/File` and, on
24.04, one directory timestamp different; the files, their contents and
their owners are otherwise the same. Nor does the promise cross mmdebstrap
or dpkg versions, or packages that generate random material when installed
(an SSH host key, say; do not ship one in a golden image anyway). Measured
for one 26.04 lock: a 24.04 build host (mmdebstrap 1.4.3) and a 26.04 one
(1.5.7) rebuild it to images that differ in debconf's `config.dat-old` and
`templates.dat-old` and one empty directory, and in nothing else. To get
the same `sha256sum` again, rebuild with the mmdebstrap that made the first
rebuild.

**A changed file is refused.** An online build that replaces a lock
compares the new one with the old: a `.deb`, `.rpm` or wheel the old lock
names, at the same name, version and source, that came with another
SHA-256 is a refusal (exit 1) naming the file and both checksums. Neither
an archive nor PyPI publishes two files under one name, so the archive, a
proxy, or someone between it and you served other bytes; and since pip has
no signatures, the hash is all that stands behind a wheel. The old lock and
image stay as they were. If you trust the new files, delete `frostroot.lock`
and build again. A new version is another file and passes without a word.

The online build also records which packages apt installed on its own as
`auto = true` in the lock, and the offline build restores those marks, so
`apt autoremove` and `frostroot capture` see the same image either way.

A recipe with `[python]` vendors its wheels the same way, into
`vendor/wheels/`, each checked against the lock and fetched from PyPI, which
never drops a file it has published. The offline build hands that directory
to pip with every wheel pinned to its checksum, and compares the environment
with the lock afterwards, as it does the packages.

`vendor/` is a few hundred megabytes to a gigabyte. Ship it beside the
tarball or in an archive; add it to `.gitignore` unless you use git LFS.

If the recipe directory is also a **Go module**, `vendor/` is the one name
`go build` reads as that module's vendored dependencies: it switches to
vendoring mode and stops with `inconsistent vendoring`, an error that names
`go.mod` rather than the recipe beside it. frostroot's own checkout is such
a directory. `vendor` and `build --offline` say so when they see a `go.mod`;
build that module with `go build -mod=mod`, or keep the recipe in a
directory of its own.

## Fedora

> **A Fedora image's start under WSL has been checked on one machine
> only:** a Windows 11 machine with WSL 2, where a Fedora 44 image passes
> every check of the `wsl-boot` scenario (its user, sudo, systemd, DNS,
> locale, timezone, its own machine id, rpm and dnf5). Images from 0.17.6
> and before do not start there: mkosi linked `/init` to systemd, where
> WSL keeps its own init, and every command failed with
> `Wsl/Service/CreateInstance/E_UNEXPECTED`
> ([#281](https://github.com/alone141/frostroot/issues/281)). frostroot
> now leaves the link out, empties `/etc/machine-id` as an Ubuntu image's
> is, so that systemd's first-boot prompt does not wait on a console no
> one sees, and keeps rpm's database readable by every user. Building,
> locking and rebuilding offline work as described below.

A recipe that says `distro = "fedora"` builds Fedora 44:

```toml
[image]
name = "fedora-lab"
distro = "fedora"
release = "44"
arch = "amd64"

[user]
name = "student"
sudo = true

[wsl]
systemd = true
default_user = "student"

[locale]
lang = "tr_TR.UTF-8"
timezone = "Europe/Istanbul"

[packages]
include = ["git", "gcc", "NetworkManager-tui"]
```

`frostroot init` writes one: choose Fedora on the form's first page, where
the release below follows it, or run `frostroot init --distro fedora`,
which answers the question for the full-screen form and for `--plain`. The
pages after it are Fedora's. Its catalog names what a lab asks for as
Fedora does: `gcc`, `gcc-c++` and `make` where Ubuntu has
`build-essential`, `nodejs24-bin` and `nodejs24-npm-bin`, which put `node`,
`npm` and `npx` on the path, `java-25-openjdk-devel`, `golang`, `rust` and
`cargo`; any other name is found by searching Fedora's own repositories
(see [Finding packages](#finding-packages)) and checked by Fedora's rule,
which allows `NetworkManager`. `frostroot edit` opens a Fedora recipe with
Fedora's questions, and in the full-screen form can move a recipe from one
distribution to the other: the release becomes the other's newest, and
the catalog keeps what both catalogs offer. `capture` describes Ubuntu
systems only. A recipe written by hand works as well, and `frostroot
validate` checks it, rpm names included. `[[sources]]`, `[python]` and
`[certificates]` are Ubuntu's alone so far, which is why the form does not
ask for them, and so is `--mirror`: Fedora's metalinks choose its mirrors,
over HTTPS.

mkosi builds the image, with the host packages under [Install](#install).
It first makes a small Fedora tools tree with the host's dnf, then installs
the image with that tree's dnf5 and rpm in a user namespace, as mmdebstrap
does for Ubuntu, and writes the tar. The image holds a lean WSL base
(systemd, sudo, dnf5, the core command-line tools, `curl`, `man-db`,
`tzdata`, `ca-certificates`), the recipe's packages with their weak
dependencies, the glibc langpack of the recipe's locale, and the user, in
`wheel` and with passwordless sudo through `/etc/sudoers.d/90-frostroot`,
`wsl.conf`, the locale and the timezone.
Every package is checked against Fedora 44's signing key, which frostroot
carries, pinned by its fingerprint: no build fetches a key.

The lock records every package's epoch, version, release and arch, its
file's SHA-256, size and path, the repository it came from (`fedora` or
`updates`), the source rpm it was built from, and dnf5's reason for it:
`User`, `Dependency` or `Weak Dependency`. It records the tools tree's
packages the same way, because their versions are part of the image's
bytes.

`vendor` fetches both into `vendor/rpms/` from Fedora's server. An update
the repository has since replaced comes from Koji, Fedora's build system,
which keeps every build, signed with the release's key; the checksum
decides, as for Ubuntu. `build --offline` stages the files as local
repositories under their online names, makes the tools tree and the image
from them alone, puts dnf5's reasons back as the lock has them, and
compares both with the lock. Two offline rebuilds of one lock are the same
bytes, with or without root; measured here, so was an online build at the
lock's instant, though that is not promised.

Downloads stay in a package cache under the work root,
`/var/tmp/frostroot-<uid>/fedora-packages` by default, so the next build
fetches only what changed. Built as yourself, that cache belongs to the
subordinate ids of mkosi's user namespace, which `rm -rf` cannot remove;
this can:

```sh
unshare --map-auto --map-root-user rm -rf /var/tmp/frostroot-$(id -u)/fedora-packages
```

## What is in the image

- Ubuntu `--variant=important` plus your packages, with **Recommends on**, so
  `include` behaves like `apt install` on stock Ubuntu.
- Always: `systemd`, `systemd-sysv`, `dbus`, `sudo`, `locales`, `tzdata`,
  `passwd`, `ca-certificates`.
- Packages from the release, `-updates` and `-security` pockets: patched
  versions, not release-day ones. The same three lines are in
  `/etc/apt/sources.list`.
- All four components, `main restricted universe multiverse`, as a stock
  Ubuntu install and the official WSL image enable them, so that
  `nvidia-cuda-toolkit` or `unrar` is a line in the recipe like any other.
  Up to v0.9 it was `main universe`. A lock made then still rebuilds offline
  to the same bytes: the lock records the image's `deb` lines, and an offline
  build writes those.
- Your user with a home directory and bash; passwordless sudo through
  `/etc/sudoers.d/90-frostroot`.
- `/etc/wsl.conf` with systemd on, your user as the default, and
  `useWindowsTimezone=false` so the recipe's timezone sticks (WSL otherwise
  resets it to the Windows zone at every start).
- Your locale and timezone.
- With `[certificates]`: each authority under
  `/usr/local/share/ca-certificates/` and merged into
  `/etc/ssl/certs/ca-certificates.crt`. Nothing `--ca-bundle` named is in the
  image.
- With `[python]`: a virtual environment at `/opt/frostroot/venv`, root-owned
  and readable by everyone, with your packages and a pinned pip in it, and
  one line in `/etc/profile.d` that puts it on `PATH`.
- No `/etc/resolv.conf` or `/etc/hostname` from the build machine, an empty
  `/etc/machine-id` so every import gets its own, and no home directory but
  your user's.

## Pipeline

```
frostroot.toml ──▶ validate ──▶ mmdebstrap ──▶ image.tar.gz ──▶ dist/*.tar.gz
                                     │              │
                                customize      dpkg status ──▶ frostroot.lock
                                  hooks
```

`mmdebstrap` bootstraps the base system and writes the tarball itself, from
inside its user namespace, which is the only place ownership, symlinks,
hardlinks and file capabilities come out correct, with `SOURCE_DATE_EPOCH`
in its environment. Customize hooks upload the rendered `wsl.conf` and
sudoers drop-in and run one generated provisioning script (user, sudo,
locale, timezone, cleanup), copy out the apt indexes the chroot verified
(the lock's checksums come from them), download apt's `extended_states`
(the lock's `auto` marks come from it), then download the image's dpkg
status, which frostroot parses into the lock. A recipe with `[python]` gets
one more hook in between, which creates the environment and installs into
it, and whose report becomes the lock's `[[pypi]]` entries; the build host's
`/etc/resolv.conf` is removed after it, since that hook is the one that
needs to resolve a name. The tarball is staged in `dist/` under a temporary
name, then the lock is renamed into place, then the tarball: the lock's
rename is the one that fails in practice, and it fails while the previous
tarball is still whole, so `dist/` holds one image and its lock whatever
happens. A failed build writes neither, and leaves a previous image and its
lock as they were.

Offline, the three `deb http://…` lines become one
`deb [trusted=yes] copy://<work>/pool ./` pointing at a flat repository
frostroot writes in the work directory from the vendored files (their own
control files, plus a `Release` naming the suite, which mmdebstrap needs to
find the essential set), every locked package goes into `--include`, and
hooks restore the archive's lines in the image's `sources.list` and the
lock's `auto` marks in its `extended_states`. The Python step works the same
way: the wheels are copied in, pip installs from that directory with every
checksum pinned and no index to reach, and the environment is compared with
the lock before anything is placed.

Work happens in `$XDG_CACHE_HOME/frostroot` if that is set, otherwise in
`/var/tmp/frostroot-<uid>` (one per user, so a `sudo` build cannot leave a
root-owned directory in the way of the next normal one), never under `/mnt`
(on WSL that is a slow 9p mount of a Windows drive). The recipe directory
itself can be on a Windows drive. Before spending minutes on a bootstrap,
`build` checks that it will be able to write the lock and the tarball.

## Notes

**Two ways to freeze.** The tarball is the golden image: hand it out and
everyone gets the same machine. The lock plus `vendor/debs/` is the frozen
build: `build --offline` produces that machine again, with a different user
name or timezone if you like, in a year, without the archive. A plain
`build` next month fetches whatever the archive holds then, and the new lock
shows exactly what moved.

**Online builds need network; consuming the tarball and offline builds do
not.**

**Building as root.** `sudo frostroot build` works, but everything it writes
into the recipe directory (`dist/`, `frostroot.lock`) belongs to root
afterwards. A later build as yourself in that directory stops before
bootstrapping and says so; `sudo chown -R $USER dist frostroot.lock` or
removing them fixes it. Its work directory, `/var/tmp/frostroot-0`, stays out
of the way of unprivileged builds.

**One build per recipe directory at a time.** A `build` or `vendor` holds
its recipe directory until it is done, and a second one started there
meanwhile stops at once with exit 1, naming the one that is running. The
hold is a lock file under `/var/tmp/frostroot-<uid>/holds`, whatever
`XDG_CACHE_HOME` says, so that two of your runs started from different
environments still see each other; only where that directory cannot be
used is it under your work directory instead, and then two runs with
different `XDG_CACHE_HOME` are not kept apart. It keeps out your own runs
only: a build of another user, or one under `sudo`, is not seen, and two
of those in one directory can still leave a lock and a tarball of
different builds.

**20.04 images ship known, unfixed CVEs.** Focal's standard support ended in
May 2025. Its packages are still on the archive, but security fixes since then
go to Ubuntu Pro, not to `focal-security`, and `build` warns about it. Freezing
an old release is a legitimate use of this tool; prefer 22.04, 24.04 or 26.04
unless you specifically need focal.

**Python on 24.04 and 26.04.** PEP 668 makes `pip install` outside a virtual
environment fail by design. Name the packages in the recipe's `[python]`
table and the image has one; for anything installed after import,
`python3 -m venv .venv`.

**A 26.04 image runs what 26.04 ships.** `sudo` is sudo-rs, coreutils are
the Rust rewrite except GNU's `cp`, `mv`, `rm`, `df` and `true`, and time
is kept by chrony rather than systemd-timesyncd. frostroot changes none
of it: its provisioning and the recipe's passwordless sudo work the same
there. The C sudo is installed too, as `sudo.ws`.

**`systemctl is-system-running` says `degraded`, not `running`.** On 24.04 the
failed units are gettys (`getty@tty1`, sometimes `console-getty`), because WSL
has no console to attach them to. On 22.04 and 20.04 it is `ua-auto-attach`
(Ubuntu Pro auto-attach, for cloud instances), and on the very first start of
a 20.04 image `user@1000.service` can also fail once. None of them affects
login, sudo, networking or apt. On a Windows 11 machine with WSL 2.6.3, a
24.04 image started with no other distribution running said `running`, and
its getty failed only while another one ran.

**Another distribution that is running can stop the user's session.** Every
WSL 2 distribution runs in one virtual machine and shares its cgroup tree.
When a distribution with systemd already runs a session for a user id,
root's included, an image with systemd 259 or 262 (Fedora 44 and 45, Ubuntu
26.04) cannot start its own session for that id. `wsl.exe` prints `Failed to
start the systemd user session for 'student'`, `user@1000.service` fails
with `Device or resource busy`, and `systemctl is-system-running` says
`degraded`. `systemctl --user`, and anything that needs the user's D-Bus,
then do not work there; login, sudo, networking and the package manager
still do. Fedora's own WSL image does the same, so the image cannot change
it. Start it with no other distribution running: `wsl --terminate` the
other one first, or `wsl --shutdown`. A 24.04 image's systemd 255 starts its
session either way.

**On a Windows without `wsl --import`.** Windows 10 before version 1903,
or any machine with only WSL 1, cannot build an image and has no
`wsl --import`. Build elsewhere, on Linux or in a WSL 2 distribution, carry
the tarball over, and register it with the Windows binary: `frostroot
import`, from PowerShell or `cmd`. Tried on Windows 10 1809 with 24.04 and
26.04 images; not with 22.04, 20.04 or Fedora. What such a distribution is
like:

- **No systemd.** WSL 1 starts none, whatever the recipe says:
  `systemctl is-system-running` says `offline`, and services start by hand.
- **Do not let apt upgrade systemd.** Its post-installation script cannot
  take the lock on `/etc/passwd` on the WSL 1 kernel and fails, and from
  then on every apt run ends with an error for the half-configured package,
  though it still installs what was asked. Before the first upgrade:
  `sudo apt-mark hold systemd`. `import` does not do this for you.
- **The umask is 000** in every shell on Windows 10 before build 18945, so
  new files are writable by everyone. Set one in the shell's profile:
  `umask 022`.
- **The journal's two ACLs are gone.** `import` leaves them out because
  WSL 1 refuses a tarball that has them; they gave the `adm` group read
  access to a journal that WSL 1 never writes.
- Everything else arrives as it was built: owners, modes, hard links, the
  capability on `ping`, the user, passwordless sudo, the locale and the
  timezone.

**Networks that inspect TLS.** An image trusts the public certificate
authorities from `ca-certificates` plus whatever `[certificates]` names; see
[Networks that inspect TLS](#networks-that-inspect-tls). The Ubuntu archive
is fetched over plain HTTP with signed metadata, so it is never affected.
A signature says who wrote an index, not when: Ubuntu's carry no expiry, so
someone on the path could replay an old one and freeze the lock at that
day's packages. `build` refuses an `-updates` or `-security` index from
Ubuntu's archive dated more than a week ago (exit 1), since Ubuntu
republishes both every day, and says on stderr when a mirror's is that old.
frostroot's own downloads trust the host's store, the recipe's
`[certificates]` and `--ca-bundle FILE`; `init` has no recipe until it
writes one, so give its package search `--ca-bundle`.

**Building from a Windows checkout.** If `go build` inside WSL reports `error
obtaining VCS status`, git is refusing a repository owned by Windows; add
`-buildvcs=false`.

**Redistribution.** A golden image contains Ubuntu binaries. frostroot's own
MIT licence covers frostroot, not the packages it bundles into an image.
Redistributing unmodified archive packages is fine; Canonical's trademark
policy constrains calling a modified image "Ubuntu". Worth a look before
publishing images publicly.

## Scope

**In v1:** Ubuntu 20.04, 22.04 and 24.04, amd64, apt packages by name, one sudo
user, WSL-ready images.

**Since then:** the arrow-key form and progress screen (v0.2), `frostroot
capture` (v0.3), vendoring and offline rebuilds with a release process
(v0.4), third-party apt sources (v0.5), byte-identical offline rebuilds
(v0.6), Python packages from PyPI (v0.7), certificate authorities for
networks that inspect TLS (v0.8), a form that shows the recipe or the diff
before writing, capture's findings first, a Trust page, a failed build that
explains itself, and screens for narrow and non-UTF-8 terminals (v0.9), a
package picker that searches the whole Ubuntu archive from inside the form
(v0.10), the same search for PyPI names (v0.11), and a search that covers
the third-party sources the recipe adds, which are now chosen before the
packages that come from them (v0.12), `--insecure` for a network whose
certificate authority nobody has, with the lock recording what it could not
verify (v0.13), Ubuntu 26.04, which new recipes now start on (v0.14), and
Fedora 44, built with mkosi, rebuilt offline byte for byte, and offered by
the form beside Ubuntu (v0.15), and a raw disk image of Ubuntu 24.04 or
26.04 that boots a PC or a VM (v0.15.1), `frostroot import`, which
registers an image on a Windows without `wsl --import` (v0.16), a
mirror of Ubuntu's archive named once in the recipe and used as it is, for
a network whose only archive is its own, and `build` on a Windows without
WSL or an administrator, in a Linux guest under QEMU, released as a zip of
`frostroot.exe` and the Linux binary it runs (both v0.17), and with the
QEMU it runs in that zip.

**Deliberately not yet:** families other than Ubuntu and Fedora · flat apt
repositories, and unsigned ones in `[[sources]]` (the recipe's own mirror
of Ubuntu's archive, in `[archive]`, may be unsigned: it is yours to trust)
· a disk image built from the recipe's mirror · npm and cargo lockfiles ·
Python source
distributions · an ISO image, or a disk image of Fedora · on Windows,
`capture`, the full-screen build screen, a QEMU that frostroot itself
fetches, a WSL 2 backend for `build`, and a Fedora image that is the same
bytes as one built on Linux (Windows builds every target Linux does: an
Ubuntu or Fedora tarball and an Ubuntu disk image) · building inside
WSL 1 · architectures other than amd64.

Each exclusion has a door left open in the design. Fedora went in behind a
seam in the builder that another family can use too.

## Verification

```sh
go test ./...
```

runs offline, without root, without mmdebstrap and without a terminal
(`scripts/check.sh` runs it under the race detector, together with every
other check [CONTRIBUTING.md](CONTRIBUTING.md) asks for). It
covers recipe and lock parsing, the distro table, dpkg status parsing, the
rendered files and hooks (including running the hook text through a real
shell with hostile paths, and through shellcheck where it is installed), the
build orchestration against a fake bootstrapper, every exit code, the
progress parser against a recording of a
real mmdebstrap run, the form's field table and its recipe round trip, the
two screens driven key by key, `.deb` reading for every compression Ubuntu
has used, the flat repository writer, the vendor pool against a local HTTP
server (fresh, resumed, corrupt, dropped from the mirror, mismatched,
interrupted), offline builds against the fake bootstrapper, including every
refusal and the final comparison with the lock, and the frozen instant: taken
from the environment or the clock online, from the lock offline, refused
when unusable, with apt's marks parsed and rendered in its own format. For
the Python step it covers pip's own installation report parsed into lock
entries, every refusal (a source distribution, a missing checksum, a report
version frostroot does not know, a requested package the report never
mentions), the two rendered scripts through a real shell with a hostile
package name, the hook order online and offline, and the comparison of an
image's environment with the lock. Every parser of what the network, a lock
or a captured machine hands over, from signing keys and `.deb` files to
indexes, recipes and what a build reads back out of its image, has a fuzz
target whose seeds run with the tests; `scripts/check.sh --only fuzz`
fuzzes each for a while, and CI does so every week.

On Windows, with Go for Windows installed, `scripts/check.sh --only
windows-test` runs the same tests on Windows itself, from Git Bash, without
the race detector, which needs cgo there, as a CI job does on GitHub's
Windows runner; anywhere else that step fails and
says so, rather than pass with nothing run. Without Go on Windows,
cross-compile a package's tests where Go is (`GOOS=windows go test -c`) and
run the binary on Windows, as [AGENTS.md](AGENTS.md) describes. A test of
something Windows lacks, Unix permission bits or a symbolic link a user may
not make, skips there and says why.

```sh
scripts/integration.sh
```

runs every test behind the `integration` tag the way CI does, and fails
unless each test CI requires was seen to pass. It builds a real 24.04 image
and a real 26.04 one with mmdebstrap and inspects each tarball: thousands
of symlinks all with targets, hardlinks and file capabilities intact, no
subordinate-uid owners, the user, sudoers, `wsl.conf`, timezone and locale in
place, and no leaked host files; it also checks that the build reported every
phase in order with a real download total, and that every package in the
`init` catalog exists in every supported release. A second test builds an image
online, vendors it, rebuilds it offline twice and requires one SHA-256, no
entry dated after the lock's instant, and the online image's apt marks in
the offline one. A third does the same for a recipe with Python packages: it
checks the lock's `[python]` table and `[[pypi]]` entries, that the
environment and its `profile.d` line are in the tarball, that nothing the
Python step used was left in the image, and that two offline rebuilds have
one SHA-256. A fourth gives mmdebstrap a `mount` that does not run, and
requires the build to stop before any package is downloaded and fail as
the user's to fix. Two more build Fedora 44 with mkosi: one inspects the
tarball as the Ubuntu ones do, and the lock, which records dnf5's reason and
repository for every package and the tools tree's packages too; the other
vendors a build from Fedora's server, rebuilds it offline twice, and
requires one SHA-256, the lock's reasons in the image, and no dnf5 log.
They need Linux, mmdebstrap, ubuntu-keyring, mkosi 20.2 with dnf, rpm,
createrepo_c and bubblewrap, network, and user namespaces or root, and take
about twenty-five minutes.

The [end-to-end scenarios](scripts/e2e/README.md) go further, and each ends
in a verdict of its own. They check that two offline rebuilds with Python
packages are the same bytes, and what `[certificates]`, `--ca-bundle` and
`--insecure` do and do not leave in the image. They run apt and pip against
authorities they cannot verify, capture an image frostroot built, and drive
the full-screen form in a real pseudo-terminal. `scripts/e2e/run.sh` lists
them.

**The WSL boot check cannot run in CI**, because no runner can run
`wsl --import`. On a WSL host, `scripts/e2e/run.sh wsl-boot` makes it: it
builds an image, imports it as a throwaway distribution, checks it at first
login and removes it, and `E2E_FROSTROOT` puts a release's binary through
it. For every release you ship, run it, or import the tarball and check by
hand: `whoami` is your user, `sudo -n id` needs no password,
`systemctl is-system-running` is `running` or `degraded`,
`getent hosts archive.ubuntu.com` resolves, `locale` has no warnings, and
`date` shows the recipe's timezone.

**Nor can the check on a Windows without `wsl --import`**, where the image
arrives through `frostroot import`. There, in Git Bash,
`scripts/e2e/run.sh import-boot` imports a tarball built elsewhere with the
Windows binary, makes the same checks but for systemd, tries what `import`
refuses, and removes the distribution again;
[scripts/e2e/README.md](scripts/e2e/README.md) has the command.

**Nor can a build on Windows**, since no runner boots the guest. In Git
Bash on Windows, `scripts/e2e/run.sh windows-build` puts `frostroot.exe`
through an online build, `vendor`, two offline builds with one SHA-256, a
failed build and an interrupted one; `cross-host-identical`, in two halves
on Linux and on Windows, rebuilds one lock offline on both and requires
one SHA-256 for an Ubuntu tarball and an Ubuntu disk, and for Fedora the
same listing. The release workflow runs `frostroot.exe version` on a
Windows runner, and rebuilds the guest image a release publishes and
checks it against the pin.

What was run for real, release by release since v0.1.0, is recorded in
[docs/VERIFICATION.md](docs/VERIFICATION.md).

## Documentation

| Document | What it is |
|---|---|
| [AGENTS.md](AGENTS.md) | For AI models and anyone new: the commands, the design rules that are easy to break, where the project's state lives. |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Who writes the code (language models only), and the code standard: names, errors, design, comments, tests, commits. |
| [End-to-end scenarios](scripts/e2e/README.md) | What each real-build scenario proves, and how to write one. |
| [Verification record](docs/VERIFICATION.md) | What was run for real, release by release: the boot checks, the scenarios and CI. |
| [Design spec](docs/superpowers/specs/2026-09-14-frostroot-design.md) | Source of truth for v1: recipe, lock, tarball, build pipeline. |
| [TUI spec](docs/superpowers/specs/2026-09-17-frostroot-tui.md) | v0.2: the form, the build screen, the progress parser, the plain fallback. |
| [Capture spec](docs/superpowers/specs/2026-09-17-frostroot-capture.md) | v0.3: reading an installed machine, the report of the gaps. |
| [Vendor spec](docs/superpowers/specs/2026-09-17-frostroot-vendor.md) | v0.4: checksums in the lock, `vendor`, `build --offline`, releases; with the spike results. |
| [Sources spec](docs/superpowers/specs/2026-09-17-frostroot-sources.md) | v0.5: `[[sources]]`, the catalog and PPAs, keys, how `build`, the lock, `vendor` and `capture` handle them. |
| [Reproducible spec](docs/superpowers/specs/2026-09-17-frostroot-reproducible.md) | v0.6: the frozen instant in the lock, apt's auto marks, what byte identity does and does not cover; with the spike and the verification. |
| [Python spec](docs/superpowers/specs/2026-09-17-frostroot-python.md) | v0.7: `[python]`, the image's virtual environment, the pinned pip, `[[pypi]]` in the lock, wheels in `vendor/`; with the spike and the verification. |
| [Python plan](docs/superpowers/plans/2026-09-17-frostroot-python.md) | The nine tasks v0.7 was built from. |
| [Certificates spec](docs/superpowers/specs/2026-09-18-frostroot-certificates.md) | v0.8: `[certificates]`, `--ca-bundle`, what a TLS inspection proxy breaks and where the trust is applied; with the spike and the verification. |
| [Certificates plan](docs/superpowers/plans/2026-09-18-frostroot-certificates.md) | The ten tasks v0.8 was built from. |
| [Picker spec](docs/superpowers/specs/2026-09-18-frostroot-picker.md) | v0.10: the package picker and the index behind it, all four components in builds; with the spike, the decisions and the verification. |
| [PyPI spec](docs/superpowers/specs/2026-09-18-frostroot-pypi.md) | v0.11: searching PyPI, why its picker cannot look like the apt one, and the summary fetched on demand; with the spike and the verification. |
| [Source search spec](docs/superpowers/specs/2026-09-19-frostroot-source-search.md) | v0.12: searching the third-party sources a recipe adds, which are now chosen before the packages that come from them. |
| [`--insecure` plan](docs/superpowers/plans/2026-09-24-frostroot-insecure.md) | v0.13: the flag that skips TLS verification, what it gives up and where people are told, and the six tasks it was built from. |
| [Ubuntu 26.04 spec](docs/superpowers/specs/2026-09-28-frostroot-resolute.md) | v0.14: what 26.04 changes, and the spike that built it end to end, on a 24.04 host and a 26.04 one, before any code changed. |
| [Ubuntu 26.04 plan](docs/superpowers/plans/2026-09-28-frostroot-resolute.md) | The seven tasks v0.14 was built from. |
| [Fedora spec](docs/superpowers/specs/2026-09-28-frostroot-fedora.md) | v0.15: Fedora 44 through mkosi with a Fedora tools tree; the spike, what it found about byte identity and unprivileged builds, the seam, the form, and the owner's decisions. |
| [Fedora plan](docs/superpowers/plans/2026-09-28-frostroot-fedora.md) | The eighteen tasks v0.15 was built from, in three pull requests: the seam, building Fedora, the form. |
| [WSL 1 spec](docs/superpowers/specs/2026-11-16-frostroot-wsl1.md) | Importing on a Windows without `wsl --import`: the probes of Windows 10 1809, the spike that ended building inside WSL 1, the import experiments, the owner's decisions, and what the implementation found. |
| [WSL 1 plan](docs/superpowers/plans/2026-11-16-frostroot-wsl1.md) | The twenty tasks `frostroot import` was built from, in five pull requests after the spec's own. |
| [Windows builder spec](docs/superpowers/specs/2026-11-16-frostroot-windows-builder.md) | `build` on a Windows without WSL: the ways compared, QEMU and the guest image, the launcher, the rules it touches, the spike on Windows 10 1809, and the owner's decisions. |
| [Windows builder plan](docs/superpowers/plans/2026-11-16-frostroot-windows-builder.md) | The forty-one tasks `build` on Windows was built from, in eight pull requests. |
| [GUI spec](docs/superpowers/specs/2026-12-04-frostroot-gui.md) | `frostroot gui`: a local page served by frostroot itself, since the owner's decision of 2026-12-08 shown in an app window of Edge or Chrome, its security, its screens and defaults, the owner's answers, and the spike. The screens are the [mocks](docs/superpowers/mocks/gui/README.md). |
| [GUI plan](docs/superpowers/plans/2026-12-04-frostroot-gui.md) | The tasks the GUI is built from, in five pull requests, and where it stands. |
| [Native window spec](docs/superpowers/specs/2026-12-09-frostroot-native-gui.md) | `frostroot window`: a Win32 window through the standard library alone, the toolkits weighed, how it is built and tested, and the log of every decision made while the owner was away. |
| [Mirrors spec](docs/superpowers/specs/2026-12-02-frostroot-mirrors.md) | `[archive]`: a mirror of Ubuntu named once in the recipe and used as it is, the owner's two answers, the lines, the lock's fields, the messages against apt's real words, and the spike that settled them. |
| [Mirrors plan](docs/superpowers/plans/2026-12-02-frostroot-airgapped-apt.md) | An image from a mirror, smoothly: the journey, where it meets the project's rules, and the tasks it is built from, in three pull requests. |
| [TUI plan, second round](docs/superpowers/plans/2026-09-18-frostroot-tui-2.md) | What a walk through the interface found, the six tasks v0.9 was built from, and the tasks of v0.10's package picker. |
| [Implementation plan](docs/superpowers/plans/2026-09-15-frostroot-v1.md) | The 13 tasks v1 was built from, with the spike's amendments. |
| [TUI plan](docs/superpowers/plans/2026-09-17-frostroot-tui.md) | The seven tasks v0.2 was built from. |
| [Plan review](docs/superpowers/reviews/2026-09-14-frostroot-plan-review.md) | Found four defects that would have shipped a non-booting image |
| [Feasibility analysis](docs/superpowers/reviews/2026-09-15-frostroot-feasibility.md) | Independent assessment, plus the recorded spike and WSL boot results |
| [Original plan](docs/superpowers/plans/2026-09-14-frostroot.md) | **Superseded.** Kept for history. |

## Layout

```
cmd/frostroot/      main
internal/cli/       init, edit, capture, validate, build, vendor, import, guest, gui, window, version; flags, exit codes, the plain line interface, and the commands gui and window run
internal/gui/       the local server of frostroot gui: its token, cookie, Host and Origin checks, its routes, the one job it runs, and its embedded pages in pages/ (imports only form)
internal/wingui/    the window of frostroot window: every screen as plain pages and a controller that asks gui's Commands, and, for Windows only, the Win32 window that draws them (imports only gui and form; no dependency, every DLL by its full path)
internal/capture/   reading an installed system: packages asked for, user, locale, and the report of the gaps
internal/form/      the questions as data: fields and the families that ask them, each family's package catalog, timezones, locales, recipe mapping, what a package search needs of an index
internal/index/     what the form searches: the archive's Packages files, a Fedora release's primary metadata and PyPI's simple index, fetched, checked, reduced, cached and searched, and PyPI summaries one at a time
internal/sources/   the catalog of third-party repositories, PPAs, and fetching and checking their keys
internal/pgp/       OpenPGP public keys: armor, the fingerprint of every primary key; nothing else
internal/tui/       the full-screen form with its package picker, and the progress screen (the only package using the Charm libraries)
internal/recipe/    frostroot.toml and frostroot.lock: types, strict parsing, validation
internal/distro/    the families frostroot builds: Ubuntu's releases, archive URL, components and pocket lines, and Fedora's releases, repositories and signing key
internal/builder/   orchestration and what depends on the family; for Ubuntu, the mmdebstrap runner and progress parser, provisioning, the Python step, dpkg status, lock checksums, offline builds; for a disk image, the tools tree mmdebstrap makes, the bubblewrap runner that runs its programs and removes it, and the lock's record of it; for Fedora, the mkosi runner, its configuration and scripts, the tools tree, the lock from dnf5's records, and the local repositories of an offline build
internal/pool/      the vendored pools: manifests from the lock, verify, fetch (with Launchpad's and Koji's fallbacks), prune, stage as a flat repository or a directory of files
internal/deb/       Debian formats: control stanzas, Packages indexes, .deb control files, flat repository index
internal/export/    tarball naming and atomic placement
internal/paxstrip/  import's copy of a tarball, block by block, without the pax records WSL 1 refuses
internal/wslapi/    Windows' wslapi.dll: register, configure, run in and unregister a distribution
internal/transfer/  a set of files as a stream, each with its size and SHA-256, and the receiver that accepts only the names and sizes it was told to expect
internal/vm/        finding QEMU and checking its version, the pin of the QEMU the Windows zip carries (qemupin.go), its command line, the overlay, the per-boot keys and credentials, starting and ending it
internal/remote/    build on Windows: the guest image's pin and guest fetch, the SSH session to the guest (the only package using golang.org/x/crypto/ssh), and the launcher that runs the Linux build there and brings its outputs back
guest/              the recipe and the committed lock of the guest image build on Windows boots
testdata/           recipe fixtures
scripts/            check.sh (every check before a push), integration.sh, mutate.sh, guest-image.sh (rebuild the guest image and check it against the pin), qemu-build.sh and windows-zip.sh (the Windows zip's qemu folder, built from QEMU's pinned release tarball in MSYS2, and the zip), and wsl.sh/wsl.ps1 to run any of them in WSL from Windows
scripts/e2e/        real-build scenarios that check themselves: byte identity, what reaches the image, trust, the form in a terminal
```

## Contributing

Code in frostroot is written by large language models, and pull requests
with hand-written code are not accepted. Bug reports, ideas, reviews and
documentation from people are welcome. [CONTRIBUTING.md](CONTRIBUTING.md)
has the whole rule and the code standard.

## License

[MIT](LICENSE). This covers frostroot itself; the packages it bootstraps into
an image carry their own licences from the Ubuntu archive.
