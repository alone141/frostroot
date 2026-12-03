# frostroot: an image from a mirror the recipe names

Date: 2026-12-02
Status: **the owner's two answers are given, and the spike ran the same
day** (see "The spike"); one decision is open, a run on a real network
before the tag, and no code is written. The tasks are in
[`2026-12-02-frostroot-airgapped-apt.md`](../plans/2026-12-02-frostroot-airgapped-apt.md),
revised to what the spike found ("What changed in the plan").
Every statement says how it is known: **verified** (run for this spec on
2026-12-02 in the project's test VM: Ubuntu 24.04, mmdebstrap 1.4.3, apt
2.8.3, aptly 1.5.0, reprepro 5.3.1), **read** (in this repository's code
at `667b235`, or in the tools' own output files), or **assumed** (neither).
Extends: [`2026-09-17-frostroot-sources.md`](2026-09-17-frostroot-sources.md)
(`[[sources]]`) and
[`2026-09-17-frostroot-vendor.md`](2026-09-17-frostroot-vendor.md) (the
lock an offline build reads).
Changes: the sources spec's non-goal "sources without a signing key
(`[trusted=yes]` …)", for the archive the recipe names in `[archive]`
only; and the first design's "Airgap **build** is not a v1 promise"
(`2026-09-14-frostroot-design.md:268`), for an online build against that
mirror.

## The owner's answers, 2026-12-02

> "go with the most relaxed build. the mirror is users own responsibility"

> "should be in recipe"

So: a mirror named in the recipe is used as it is. With no key it is used
`[trusted=yes]`, with whatever pockets it has; with a key, that key is
checked in place of Ubuntu's keyring. With no `[archive]`, nothing changes
by a byte.

## The recipe

```toml
[archive]
url = "http://mirror.corp.example/ubuntu"
key = "keys/mirror.gpg"   # optional
```

- The table is `[archive]`, the fields `url` and `key`. Go:
  `Recipe.Archive *Archive`, `toml:"archive,omitempty"`;
  `Archive.URL` `toml:"url"`, `Archive.Key` `toml:"key,omitempty"`.
- `url` is checked by `recipe.CheckSourceURL`, the rule `--mirror` uses
  since #79, so a refusal never quotes credentials (#112).
- `key` is a path in the recipe directory, confined as a source's key is
  (**read**, `internal/recipe/validate.go:435-450`). `key` without `url`
  is refused.
- Refused by `validate`: `[archive]` in a Fedora recipe; `[archive]` in a
  disk recipe; and, with `key`, a `[[sources]]` entry named `archive`,
  whose keyring would have the archive key's name (below).
- The form carries it hidden, as the Python index URL. No new question.

## The lines

The pockets are the release's own and whichever of `-updates` and
`-security` the mirror has (see "Asked before built"). Components stay
the release's four: a mirror that lacks some builds, with apt's warning
(**verified**, spike 2). The examples show all three pockets.

**No key.** mmdebstrap is given no `--keyring`; the host needs no
`ubuntu-keyring`. Its lines, and the image's `/etc/apt/sources.list`,
which mmdebstrap leaves as it was given (**verified**, spike 1):

```
deb [trusted=yes] http://mirror.corp.example/ubuntu noble main restricted universe multiverse
deb [trusted=yes] http://mirror.corp.example/ubuntu noble-updates main restricted universe multiverse
deb [trusted=yes] http://mirror.corp.example/ubuntu noble-security main restricted universe multiverse
```

No setup hook is needed: mmdebstrap bootstraps from `[trusted=yes]`
lines with no keyring, from a mirror with a `Release` and no `InRelease`
(**verified**, spike 1). The plan's fallback, an apt setting in a setup
hook, is not used.

**With a key.** mmdebstrap is given no `--keyring`. The key is staged and
installed as a source's key is, under the name `frostroot-archive.gpg`:

```
mmdebstrap:  deb [signed-by=<work>/stage/keyrings/frostroot-archive.gpg] http://mirror.corp.example/ubuntu noble main restricted universe multiverse
the image:   deb [signed-by=/etc/apt/keyrings/frostroot-archive.gpg] http://mirror.corp.example/ubuntu noble main restricted universe multiverse
```

and the same for each pocket, with the key at
`/etc/apt/keyrings/frostroot-archive.gpg` in the image. As with
`[[sources]]`, the image's lines are uploaded as `/etc/apt/sources.list`
by the stage, since mmdebstrap's name a host path.
`signed-by`, not `--keyring`: both bootstrap, but `--keyring` makes apt
warn "Key is stored in legacy trusted.gpg keyring" and gives the image's
lines no key (**verified**, spike 1). A mirror re-signed by aptly or
reprepro and checked so builds, and `apt-get update` inside the image
passes (**verified**). That Ubuntu's own keyring, copied beside the recipe
and named as `key`, checks a faithful copy is **assumed**: it was not
run, since the spike's mirrors were all re-made.

**`[[sources]]` lines do not change**, and can never carry
`[trusted=yes]`.

## Asked before built

With `[archive]`, `build` asks each pocket's `InRelease`, then its
`Release`, before mmdebstrap starts, through `pki.Transport` and the
index's bounds. A pocket is there when either answers 200. It reads
nothing out of the answers. The spike's unsigned mirror answered 404 for
`InRelease` and 200 for `Release` (**verified**), so asking only
`InRelease` would lose it.

What the spike adds to the plan here:

- Without the question, apt does not stop at a missing `Release` under
  `[trusted=yes]`: it ignores it and fails on the `Packages` file
  (**verified**, spike 3), which is why a message cannot come from apt's
  output for this case.
- Go never sends a loopback URL through a proxy; apt does, unless
  `no_proxy` names it (**verified**, spike 4). For a mirror on loopback
  with a proxy set and no `no_proxy`, the question passes and apt then
  fails at the proxy. The README's proxy paragraph says to name the
  mirror's host in `no_proxy`.
- An answer's status line is the server's text. The messages quote the
  status code and Go's `http.StatusText` for it, never the server's
  phrase (#119 is the same caution for index text).

## The lock

Two optional top-level fields, beside `mirror`, at most one of them set:

```toml
mirror = "http://mirror.corp.example/ubuntu"
mirror_unverified = true                # [archive] with no key
# or
mirror_key_sha256 = "<hex SHA-256 of the key file>"   # [archive] with a key
```

Go: `Lockfile.MirrorUnverified bool`, `toml:"mirror_unverified,omitempty"`,
and `Lockfile.MirrorKeySHA256 string`, `toml:"mirror_key_sha256,omitempty"`,
named as `LockRepository.KeySHA256` is. `version` stays 1. A lock with
neither is a lock of today and is held to today's rules, byte for byte.

**The line pattern** (`lockSourceLinePattern`,
`internal/builder/lockcheck.go:137`) admits one more option:

```
^deb (\[(?:signed-by=/etc/apt/keyrings/frostroot-[a-z0-9][a-z0-9-]*\.gpg|trusted=yes)\] )?([^\s\[]\S*) (\S+)((?: \S+)+)$
```

and `checkLockSourceLines` admits it only so:

- `[trusted=yes]` only when `mirror_unverified` is set, only on a line
  whose URL is the lock's `mirror` and whose suite is one of the release's
  three pockets; and then on every archive line.
- `[signed-by=/etc/apt/keyrings/frostroot-archive.gpg]` on a line at the
  lock's `mirror` only when `mirror_key_sha256` is set, and then on every
  archive line; such a line is the archive's, not a repository's. A lock
  that also names a repository `archive` is refused.
- With either field, the release's own pocket must be there, `-updates`
  and `-security` may not. With neither, all three must, as today.
- Either field without `mirror`, or both fields, is refused.

Every refusal is `pool.ErrBadLock` in today's words. An offline build
with `mirror_key_sha256` compares the recipe's key file with the digest,
as a source's key is compared (`ErrSourceKey`).

## The messages

Each is printed by `internal/cli` after mmdebstrap's output, not in place
of it, so that apt's own words are still there when a phrase is missed.
apt's phrases are those of the **host's** apt, which runs mmdebstrap's
update and install, whatever release the image is; a 24.04 host's apt
2.8.3 is what was run. A 26.04 host's apt 3 was not run, and its words for
a signature are **assumed** to differ: when no phrase matches, the build
fails as today, exit 2, with apt's words.

| The trouble | When | frostroot says | Exit | apt's words without it (**verified**, apt 2.8.3) |
|---|---|---|---|---|
| No `[archive]`, the archive unreachable | apt's output has one of today's "cannot reach" phrases | `could not fetch from http://archive.ubuntu.com/ubuntu. If this network has its own mirror of Ubuntu, name it once: frostroot edit --mirror URL` | 2, as today | `Could not connect to …`, `Failed to fetch …` (today's list, `internal/cli/build.go:26-30`) |
| The mirror does not answer | the question, before any work directory | `cannot reach the mirror http://mirror.corp.example/ubuntu (connection refused). frostroot.toml names it under [archive].` | 1 | `Could not connect to 127.0.0.1:8099 (127.0.0.1). - connect (111: Connection refused)`, after `Ign:1` three times |
| The release is not on the mirror | the question | `the mirror has no noble: http://mirror.corp.example/ubuntu/dists/noble/Release answered 404. Mirror that release, or choose one the mirror has.` | 1 | `E: Failed to fetch http://127.0.0.1:8081/ftp/dists/plucky/main/binary-amd64/Packages  404  File not found [IP: 127.0.0.1 8081]` |
| Any other answer | the question | `the mirror answered 500 (Internal Server Error) for http://…/dists/noble/InRelease. frostroot.toml names it under [archive].` | 1 | not run |
| No `-security` | the question | `the mirror has no noble-security: this image gets no security updates from it` | none; information | `E: Failed to fetch …/dists/noble-security/main/binary-amd64/Packages  404  File not found …`, had the line been written |
| No key | every online and offline build with `[archive]` | `archive: http://mirror.corp.example/ubuntu, used unverified (frostroot.toml names no key for it)` | none; information | none, or, for a signed mirror, `W: GPG error: … InRelease: The following signatures couldn't be verified because the public key is not available: NO_PUBKEY D90E24DFDB8DB966`, a warning, and the build passes |
| A package on no repository | `E: Unable to locate package NAME` lines | `neither the mirror nor the recipe's sources have: foo, bar` (no sources: `the mirror does not have: foo, bar`; no `[archive]`: the archive's URL in place of "the mirror") | 1 | `E: Unable to locate package frostroot-spike-absent`, after the essential set is installed |
| A key, and the mirror not signed with it | a line `E: The repository '<the mirror's URL> <suite> InRelease' is not signed.` (or `Release'`), and no `Failed to fetch` line for that pocket | `the mirror's indexes are not signed with keys/mirror.gpg (apt: NO_PUBKEY D90E24DFDB8DB966). Remove the key line from [archive] to use the mirror unverified.` | 1 | `The following signatures couldn't be verified because the public key is not available: NO_PUBKEY D90E24DFDB8DB966` then `E: The repository 'http://127.0.0.1:8081/aptly noble InRelease' is not signed.`; the same through `signed-by` and through `--keyring` |
| A package altered on the mirror | apt | nothing new: apt's words | 2 | `E: Failed to fetch http://127.0.0.1:8081/ftp-bad/pool/main/hello_2.10-3build1_amd64.deb  Hash Sum mismatch` |

Each message starts `frostroot: ` on stderr. Rules for the matching:

- **Names** are taken from `Unable to locate package ` lines, kept only
  if they match the recipe's package-name pattern, in order, once each.
- **The signature message** needs the mirror's URL in apt's line: apt
  also says "is not signed" after a fetch that failed (**verified**,
  spike 4: a proxy's 403 was followed by
  `E: The repository 'http://archive.ubuntu.com/ubuntu noble-security InRelease' is not signed.`),
  so a `Failed to fetch` line for the same pocket wins and the message is
  not printed. The `NO_PUBKEY` id is quoted only if it is 16 or 40
  hexadecimal digits; otherwise the parenthesis is left out.
- **The reason in "cannot reach"** is the last part of Go's error after
  its final `: `: "connection refused" and "no such host" were the two
  seen (**verified**); a timeout is **assumed** to read "i/o timeout".
- With `[archive]`, no hint names `--mirror`.

## The spike

Run on 2026-12-02 in the test VM, which emulates its processor (TCG), as
an ordinary user, mmdebstrap in unshare mode. The programs are beside
this file (see "The record"). A pool of 222 `.deb` files (78 MB) was
fetched once from the archive for noble's `important` variant, frostroot's
`EssentialPackages`, `unattended-upgrades` and `hello`; every mirror was
made from it, with one pocket, `noble`, and one component, `main`, served
by `python3 -m http.server` on 127.0.0.1:8081. Key A, a throwaway RSA key,
signed the aptly and reprepro mirrors; key B signed nothing. Each
bootstrap discarded its image (`/dev/null`) after hooks printed the
image's sources and ran `apt-get update` inside it. Every failure below
is mmdebstrap's exit status 25.

| Spike | Result | Settles |
|---|---|---|
| 1. Three mirrors | **Unsigned** (`apt-ftparchive`, a `Release`, no `InRelease`, no `Release.gpg`): `deb [trusted=yes]` and no `--keyring` built (290 s, the `important` variant), and so did an empty `--keyring` directory (165 s); the image kept the line; `apt-get update` inside said `Ign:1 … InRelease`, `Hit:2 … Release`, `Ign:3 … Release.gpg`, exit 0. Without the option: `E: The repository 'http://127.0.0.1:8081/ftp noble Release' is not signed.` **aptly and reprepro**, signed with A: `[trusted=yes]` built, apt warning `NO_PUBKEY` in mmdebstrap's update and in the image's, both exit 0; `--keyring=A.gpg` built, with "Key is stored in legacy trusted.gpg keyring … see the DEPRECATION section in apt-key(8)"; `[signed-by=A.gpg]` built with no warning, with an empty `--keyring` directory and with no `--keyring` at all, and the image's line `deb [signed-by=/etc/apt/keyrings/frostroot-archive.gpg] …` with the key there gave `Hit:1 … InRelease`, exit 0. **An altered package** (one byte of `hello`'s `.deb` changed, its size kept) under `[trusted=yes]`: `Hash Sum mismatch`, with the expected and received SHA-512, SHA-256, SHA-1 and MD5. | The lines without a key and with one; `signed-by` over `--keyring`; no setup hook. apt still checks each package against the mirror's own index under `[trusted=yes]`. |
| 2. One pocket | Every run above had one line and one pocket; nothing minded. The `important` image with `unattended-upgrades`: `unattended-upgrade --dry-run --debug` exit 0, "Allowed origins are: o=Ubuntu,a=noble, o=Ubuntu,a=noble-security, …", the mirror's index "Marking not allowed … o=,l= … with -32768 pin", "No packages found that can be upgraded unattended and no pending auto-removals"; `apt-get -s upgrade`: "0 upgraded". A pocket written and absent fails (spike 3). **Added while it ran:** the release's four components against a `main`-only mirror built, unsigned and signed, with three warnings like `W: Skipping acquire of configured file 'universe/binary-amd64/Packages' as repository 'http://127.0.0.1:8081/ftp noble InRelease' doesn't have the component 'universe' (component misspelt in sources.list?)`. | Missing pockets are left out of the lines; components need no setting. `unattended-upgrades` installs nothing from a mirror whose `Release` does not say `Origin: Ubuntu`: `apt-ftparchive` and reprepro wrote none, aptly `Origin: . noble` (**read**, their `Release` files). A README line, not a message. |
| 3. apt's words | See the table in "The messages": a missing package, a wrong key through `--keyring` and through `signed-by`, a refused connection, a missing release, a missing pocket, an unsigned mirror without the option. Go's errors for the same, through `pki.Transport`: `dial tcp 127.0.0.1:8099: connect: connection refused`; `404 File not found`; `dial tcp: lookup no-such-host.invalid on 127.0.0.53:53: no such host`. | The matching rules and the words. A missing package is seen only after the essential set is installed, minutes into a build. |
| 4. The refusing proxy | `http_proxy` and `https_proxy` at a proxy on 127.0.0.1:3199 that answers 403 and logs. **apt**, with `no_proxy=127.0.0.1,localhost`: the `important` bootstrap from the loopback mirror built in 251 s and the proxy was asked nothing; inside the image, with the variables inherited and `ubuntu-pro-client` 38ubuntu0~24.04 and its `20apt-esm-hook.conf` installed, `apt-get update` asked it nothing either. Without `no_proxy`, apt sent all 16 of its loopback requests to the proxy and failed (`403  refused by the spike's proxy [IP: 127.0.0.1 3199]`). With a public line beside the mirror, the proxy logged `GET http://archive.ubuntu.com/ubuntu/dists/noble-security/InRelease` and the build failed. **Go** (`pki.Transport`): 127.0.0.1 and `localhost` went direct with and without `no_proxy`; `http://archive.ubuntu.com/…` reached the proxy as `GET`, `https://` as `CONNECT archive.ubuntu.com:443`, both refused. | The scenario's log is complete for apt and frostroot when `no_proxy` names `127.0.0.1,localhost`; Go's loopback exception is why the scenario's own hosts never appear in it. |
| 5. List file names | `apt-get indextargets` for `http://127.0.0.1:8081/artifactory/ubuntu_remote`, with and without a final slash: `127.0.0.1:8081_artifactory_ubuntu%5fremote_dists_noble_main_binary-amd64_Packages`; `AptListPrefix` of both: `127.0.0.1:8081_artifactory_ubuntu%5fremote`, and of `http://mirror.corp.example:8081/artifactory/ubuntu_remote`: `mirror.corp.example:8081_artifactory_ubuntu%5fremote`. | They agree; `recordChecksums` needs no change for a port, an underscore or a deep path. |

**Found on the way.**

- mmdebstrap deletes the essential set's `.deb` files once it has
  installed them unless given `--skip=essential/unlink`; the spike's first
  pool lacked `libc6`, and a bootstrap from it installed nothing while
  exiting 0. Task 11 makes its mirror from a vendored pool, which holds
  everything, so it is not affected.
- The `404  Not Found` in `archiveUnreachableMessages` is the archive's
  own reason phrase; Python's server says `404  File not found`. The
  `Failed to fetch` entry catches both.
- Disk on Windows: 26.69 GB free before, 26.16 GB after; the VM's
  `/var/tmp/mirror0-spike`, the copy of the checkout, and aptly and
  reprepro, installed for the spike, were removed afterwards.

## The issues read

All 189 issues and pull requests, through GitHub's API on 2026-12-02,
searched for mirror, proxy, airgap, offline, keyring, trusted and source.
#85, the 2026-09-19 audit's index, is closed, and so is every child;
#147, the 2026-11-10 audit's index, is open, and every child of it is
closed. What bears on this:

- **#162** (open): a stale `InRelease` replayed by whoever is on the path,
  or a stale `--mirror`, freezes old packages into the lock. An
  unverified mirror widens it: anyone who can answer as the mirror
  chooses the packages, not only their age. Nothing here fixes it; the
  owner's answer accepts it for `[archive]`, and the README's paragraph on
  "unverified" names it. No task changes.
- **#164** (open): every client follows a redirect from https to http.
  The question before the build is one more client; it takes whatever
  `pki` gives the others, so #164's fix covers it. The plan's open
  question on an Artifactory that redirects to a second internal host
  stays with decision 1.
- **#163** (open): a PPA's key is trusted on first fetch. With a mirror
  named, task 8 fetches no key at all, so that path is gone there; without
  one, it is unchanged.
- **#165** (open): an online rebuild replaces a locked checksum silently.
  For an unverified mirror it would be the only signal that the mirror
  served other bytes for the same file; not changed here.
- **#166** (open): `pki.Transport`'s TLS floor. The question uses
  `pki.Transport`; no change.
- **#79, #112, #113, #58, #114, #115** (closed): `--mirror` checked by
  `CheckSourceURL`, refusals that never quote credentials, the lock's
  source lines checked before use, bounded and timed reads. `[archive]`
  and the new pattern build on each; tasks 4, 7 and 9 already say so.
- **#5** (closed): the original "an airgapped classroom can currently
  *run* a frostroot image but not *build* one". This is the rest of it.
- **#189** (open, the Windows builder's guest): its script passes
  `--mirror` to `vendor`; `vendor` reads the lock's `mirror`, unchanged.

## What changed in the plan

The plan keeps its owner-answer records. Changed, where the spike or the
issues changed it:

- Its status and "What exists": the issues are read; the template has no
  commented `[[sources]]` (**read**, `internal/cli/init.go:82-94`); apt's
  words for a missing package are known.
- "The gap": aptly and reprepro do publish with the key they are given,
  and apt refuses it without the key: now **verified**.
- "The design": `[trusted=yes]` with no `--keyring` and no setup hook;
  apt still checks packages against the mirror's index (**verified**); a
  key goes through `signed-by` as `frostroot-archive.gpg`, with a source
  named `archive` refused beside it; components stay four.
- "Offline, the same" and task 9: fewer than three pockets only when one
  of the two fields is set, not whenever `mirror` is; a `build --mirror`
  lock with neither keeps today's three-pocket rule.
- The messages: printed after apt's output, the signature message only
  when no fetch of that pocket failed, and the first row's wording.
- Task 8 gains the near miss of a failed fetch followed by "is not
  signed"; task 12's README gains `unattended-upgrades` and `no_proxy`;
  task 14 drops "or `--keyring` if the spike says so".
- "Open questions": each answered or marked open.

## What stays assumed

- A faithful copy of Ubuntu's archive checked with Ubuntu's own keyring
  named as `key`.
- A 26.04 host's apt 3 and its words for a signature; and apt's words for
  more than one missing package (one per line, by analogy).
- A real aptly, reprepro or Artifactory server, a redirect between
  internal hosts, and a real airgap: decision 1, before the tag.
- An unsigned mirror with a `key` named gives "is not signed" without
  `NO_PUBKEY`, by analogy with the unsigned mirror run without the option.
- A timeout's reason reads "i/o timeout".

## The record

The programs that ran, kept as text so that nothing runs them:

- [`…-spike-pool.sh.txt`](2026-12-02-frostroot-mirrors-spike-pool.sh.txt),
  the pool;
- [`…-spike-mirrors.sh.txt`](2026-12-02-frostroot-mirrors-spike-mirrors.sh.txt),
  the keys and the mirrors;
- [`…-spike-bootstraps.sh.txt`](2026-12-02-frostroot-mirrors-spike-bootstraps.sh.txt),
  spikes 1 to 3, each run's mmdebstrap arguments in it;
- [`…-spike-proxy.sh.txt`](2026-12-02-frostroot-mirrors-spike-proxy.sh.txt)
  and [`…-spike-refusing-proxy.py.txt`](2026-12-02-frostroot-mirrors-spike-refusing-proxy.py.txt),
  spike 4 for apt;
- [`…-spike-transport_test.go.txt`](2026-12-02-frostroot-mirrors-spike-transport_test.go.txt),
  spike 4 for Go, spike 3's Go errors and spike 5's `AptListPrefix`, with
  the commands that ran it;
- [`…-spike-indextargets.sh.txt`](2026-12-02-frostroot-mirrors-spike-indextargets.sh.txt),
  spike 5 for apt.

Two runs went wrong and were run again; the table holds the second. The
first `important` bootstrap of spike 2 stopped at a hook that used bash's
`PIPESTATUS` under `sh`, after printing what the table quotes; the first
of spike 4's `important` bootstrap was interrupted by a signal meant for
another run, after its hook had run. The logs were not kept.
