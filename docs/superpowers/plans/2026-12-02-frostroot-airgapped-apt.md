# frostroot Implementation Plan: an image from a mirror, smoothly

Date: 2026-12-02
Status: **a plan, revised three times the day it was written, and no
code is written.** The owner's words, in order: "it should work in
airgapped environments"; "i want frostroot to work in coorporate
networks, normal networks and airgapped networks with mirrored apt
repos. the security is not the priority"; "not every feature is supposed
to work on airgapped machines, i only want the core idea of just easliy
generating distros. no other feature is needed but i want a smooth and
easy experience when it comes to generating distros"; and, answering
this plan's decisions on 2026-12-02, **"go with the most relaxed build.
the mirror is users own responsibility"**, and of where the mirror is
named, **"should be in recipe"**. One decision is left open: a run on a
real network before the tag. Pull request 0's spike ran the same day,
and its spec,
[`2026-12-02-frostroot-mirrors.md`](../specs/2026-12-02-frostroot-mirrors.md),
settles the names, the lines, the lock's fields and the messages; this
plan is revised to it, and the spec's "What changed in the plan" lists
what moved.

So the goal is narrow and the answer is given: on a machine whose only
archive is a mirrored apt repository, a person writes a recipe and
builds an image, and it is easy. A mirror the recipe names is used as it
is: frostroot does not check its signatures unless the recipe gives a
key, and uses whatever pockets it has. Every other feature keeps working
where it works today and is not promised in an airgap.

That answer relaxes rules this project has held. "Where this meets the
project's rules" lists each, marked as answered by the owner, and the
lines of AGENTS.md the implementation must change in the same pull
request.

Every statement says how it is known: **verified** (run for this plan on
2026-12-02 in the project's test VM, or recorded as run in
[`docs/VERIFICATION.md`](../../VERIFICATION.md) or an earlier spec's
spike), **read** (in this repository's code at `aeaa884`, with the file
and line, or in an earlier plan), or **assumed** (neither). Nothing here
was built in a real airgap, and no real aptly, reprepro or Artifactory
server was asked anything; the spike made mirrors with aptly 1.5.0 and
reprepro 5.3.1 in the test VM and served them on loopback. Every message
quoted in "The target journey" is a proposal, worded in the spec against
apt's real output; none exists yet.

Extends: [`2026-09-17-frostroot-sources.md`](../specs/2026-09-17-frostroot-sources.md)
(`[[sources]]`) and
[`2026-09-18-frostroot-certificates.md`](../specs/2026-09-18-frostroot-certificates.md)
(`--ca-bundle`, `[certificates]`).
Changes the first design's line "Airgap **build** is not a v1 promise"
(`docs/superpowers/specs/2026-09-14-frostroot-design.md:268`), and the
sources spec's non-goal that nothing unsigned is installed from, for the
recipe's mirror only.

## The problem

An organisation's network has no route out. Inside it are a mirror of
Ubuntu, the organisation's own apt repositories made with aptly, reprepro
or Artifactory and signed with its own key, and perhaps a certificate
authority of its own. Someone there wants what frostroot is for: say
which release and which packages, and get an image.

Today that person can get there, if the mirror is a faithful three-pocket
copy and they pass `--mirror` to every command and never forget. If the
mirror is re-signed or holds one pocket, they cannot. And nothing along
the way tells them which of these is their trouble: they get apt's
timeouts and apt's words.

**What "smooth" means here.** The mirror is named once and never again.
No command needs a flag after that. No command waits on a public host.
frostroot does not second-guess the mirror. When the mirror does not
answer or lacks something, frostroot says what and where it looked, in
words that can be acted on without reading apt's output.

Normal and corporate networks keep working as they do today; the same
recipe setting and the same messages serve a corporate mirror.

## The target journey

What a first-time user on an airgapped machine types. The design is
worked backwards from this.

```
$ frostroot init --mirror http://mirror.corp.example/ubuntu
```

The form opens. Its package suggestions come from the mirror. It asks
what it asks today and nothing more. It writes `frostroot.toml`, which
holds

```toml
[archive]
url = "http://mirror.corp.example/ubuntu"
```

```
$ frostroot build
frostroot: archive: http://mirror.corp.example/ubuntu, used unverified (frostroot.toml names no key for it)
frostroot: the mirror has no noble-security: this image gets no security updates from it
...
frostroot: wrote dist/<name>.tar.gz and frostroot.lock
```

That is the whole of it: two commands, one URL, typed once, for a mirror
of any make: a faithful copy, one re-signed by aptly or reprepro, one
with no signature at all, with one pocket or three. `edit` and every
later `build` read the recipe. The two lines on stderr are information;
nothing is refused and nothing is asked. The tarball is imported as any
other.

An internal repository is four lines in the recipe and a key file, as
today; the recipe template shows them, commented out:

```toml
[[sources]]
name = "corp"
url  = "https://apt.corp.example/internal"
key  = "keys/corp.gpg"
```

When something is wrong, one message, and the fix in it:

| The trouble | What frostroot says |
|---|---|
| No mirror named, no internet | `could not fetch from http://archive.ubuntu.com/ubuntu. If this network has its own mirror of Ubuntu, name it once: frostroot edit --mirror URL` |
| The mirror does not answer | `cannot reach the mirror http://mirror.corp.example/ubuntu (connection refused). frostroot.toml names it under [archive].` Before mmdebstrap starts, not after apt's timeouts. |
| The release is not on the mirror | `the mirror has no noble: http://mirror.corp.example/ubuntu/dists/noble/Release answered 404. Mirror that release, or choose one the mirror has.` |
| A package is on no repository | `neither the mirror nor the recipe's sources have: foo, bar.` |
| A key is named and the mirror is not signed with it | `the mirror's indexes are not signed with keys/mirror.gpg (apt: NO_PUBKEY D90E24DFDB8DB966). Remove the key line from [archive] to use the mirror unverified.` |
| A catalog source or PPA is chosen with a mirror named | No fetch. `save docker's signing key as keys/docker.asc`, as a hand-written source is told today. |
| An HTTPS repository signed by the organisation's CA | Today's certificate message, which names `[certificates]`. |

No new flag appears anywhere in the journey.

## What exists

- `[[sources]]` has `name`, `url`, `suite`, `components` and `key`, an
  OpenPGP public key file beside the recipe (**read**,
  `internal/recipe/recipe.go:32-42`). The URL must be `http` or `https`,
  lower case, with no credentials or query (**read**,
  `internal/recipe/validate.go:245-282`); an internal URL with a port
  passes (**verified**: `frostroot validate` said ok of
  `http://apt.corp.example:8081/artifactory/internal`). The key is a file
  the person saves; nothing fetches it for a hand-written source
  (**read**, `internal/sources/fetch.go:148-155`). A hand-written source
  survives `edit` (**read**, `internal/form/values.go:384-424`).
- `build --mirror URL` replaces `http://archive.ubuntu.com/ubuntu` in all
  three pocket lines, for mmdebstrap and in the image's `sources.list`,
  and is recorded as the lock's `mirror` (**read**,
  `internal/distro/ubuntu.go:135-146`,
  `internal/builder/ubuntu.go:48-51,103,271`). **Verified** in the test
  VM: with `--mirror
  http://mirror.corp.example:8081/artifactory/ubuntu_remote` and one
  source, mmdebstrap is given

  ```
  --keyring=/usr/share/keyrings/ubuntu-archive-keyring.gpg
  deb http://mirror.corp.example:8081/artifactory/ubuntu_remote noble main restricted universe multiverse
  deb http://mirror.corp.example:8081/artifactory/ubuntu_remote noble-updates main restricted universe multiverse
  deb http://mirror.corp.example:8081/artifactory/ubuntu_remote noble-security main restricted universe multiverse
  deb [signed-by=/work/stage/keyrings/frostroot-corp.gpg] https://apt.corp.example/internal noble main
  ```
- `init --mirror URL` and `edit --mirror URL` take the form's package
  index from that archive and write nothing into the recipe (**read**,
  `internal/index/source.go:57-61`). A mirror with no `-updates` is
  tolerated there (**read**, `internal/index/fetch.go:146-149`). With the
  mirror a local copy, the form made ten requests, all to it; with
  nothing listening, the field said the index was not available and took
  names as typed (**verified**, `docs/VERIFICATION.md:69-77`).
- `[certificates]` and `--ca-bundle` add an organisation's CA to the
  host's roots, for frostroot's own fetches and for apt's (**read**,
  `internal/pki/pki.go:114-126`, `internal/builder/bootstrap.go:258-291`;
  **verified**, the `certificates` scenario).
- The proxy environment reaches frostroot's clients, apt and pip
  (**read**, `pki.go:149-160`, `bootstrap.go:366-375`); a whole online
  Ubuntu build ran through an HTTP proxy (**verified**, the Windows
  builder spec's spike 11).
- A failed build whose output has one of apt's "cannot reach" phrases
  gets a hint to "retry with --mirror URL" (**read**,
  `internal/cli/build.go:26-30,357-359`).
- `vendor` fetches the archive's files from the lock's `mirror` and
  checks each against the lock's checksum; no signature is involved
  (**read**, `internal/pool/manifest.go:143-150`,
  `internal/pool/fetch.go:241-245`). An offline build installs from the
  pool staged as `deb [trusted=yes] copy://<work>/pool ./` and writes
  the lock's source lines into the image (**read**,
  `ubuntu.go:203`).
- No integration test and no scenario builds from a `[[sources]]` entry
  (**read**: `internal/builder/integration_test.go:125` expects exactly
  three source lines, and nothing under `scripts/e2e/` writes a source).

**GitHub issues**, read for pull request 0 through GitHub's API: #85's
children are all closed. Open and bearing on this: #162 (a stale or
hostile mirror freezes what it serves into the lock; an unverified mirror
widens it, accepted by the owner's answer), #164 (redirects from https to
http; the question before the build is covered by its fix), #163 (a PPA's
key trusted on first fetch; gone with a mirror named, task 8) and #165 (a
changed checksum replaced silently). None changes a task; the spec's
"The issues read" has each.

## The gap, for the journey only

1. **The mirror is a flag on every command.** One `edit` or `build`
   without it asks `archive.ubuntu.com` (**read**,
   `index/source.go:57-61`, `ubuntu.go:48-51`), waits on apt, and is
   then told to retry with a flag.
2. **A re-signed or unsigned mirror does not build.** The archive is
   always verified with `/usr/share/keyrings/ubuntu-archive-keyring.gpg`
   (**read**, `internal/builder/builder.go:28`, `bootstrap.go:199-201`),
   and a host without that file is refused before the build (**read**,
   `bootstrap.go:332-341`). aptly and reprepro publish with the key they
   are given, and apt refuses it without that key: "NO_PUBKEY …" and
   "is not signed"; an unsigned mirror is refused with "is not signed"
   (**verified**, the spec's spike 1).
3. **A mirror with fewer than three pockets does not build.** All three
   lines are always written (**read**, `distro/ubuntu.go:141-145`).
4. **The messages are apt's.** Nothing asks the mirror anything before
   mmdebstrap starts, so an unreachable mirror and a missing release
   each arrive as mmdebstrap's failure, with exit 2. A package no
   repository has gets apt's "E: Unable to locate package NAME", after
   the essential set is installed (**verified**, spike 3), and exit 2.
5. **A catalog source's or a PPA's key is fetched from the public
   internet** after the form, by the source's name (**read**,
   `sources/fetch.go:148-163`, `internal/cli/recipeform.go:282-354`).
   What the form does when that fetch cannot connect was not run
   (**assumed**: a wait, then an error).
6. **Nothing shows how to write an internal source.** The form offers
   the catalog and PPAs only (**read**, `internal/form/form.go:377-389`).
   The recipe template writes `[[sources]]` only when there are some, with
   no commented example (**read**, `internal/cli/init.go:82-94`).
7. **Nothing checks that the journey stays off the public internet**, and
   nothing builds from a `[[sources]]` entry in any test.

## Feature by feature

Everything not marked core keeps working wherever it works today, on a
connected network, and is not promised in an airgap.

| Feature | In an airgap | Why |
|---|---|---|
| `init`, `edit`, `validate` | **core** | They make the recipe. |
| `build`, online against the mirror | **core** | It makes the image. |
| `[[sources]]` with a saved key | **core** | The organisation's own packages are the reason for the image. |
| `[certificates]`, `--ca-bundle` | **core, unchanged** | An internal HTTPS repository needs the CA; it works today. |
| The package index from the mirror | **core, and free** | It already comes from `--mirror`; the recipe's setting gives it to every `edit`. Suggestions are part of an easy `init`. |
| `import` | unchanged | It touches no network; the tarball is imported as any other. |
| `vendor`, `build --offline` | not core, and **supported** | The mirror is already local, so there is little to carry. But the owner's answer argues against a refusal, and it is one task: `vendor` needs nothing, and the lock check learns two things (task 9). |
| The lock's reproducibility promises | unchanged | `build` writes the lock as today, and two offline builds of one lock are the same bytes. |
| `capture` | out | It reads a machine, not a mirror; a machine installed from an internal mirror is captured as today, with its mirror as three sources (**verified**). |
| pip and `[python]` | out | A recipe with Python packages builds if `index_url` names an internal `https` index (**read**, `validate.go:421-431`, `internal/builder/python.go:652-658`), and that is not tested here. The form's Python suggestions ask pypi.org as today. |
| Fedora | out | It finds its mirrors through `mirrors.fedoraproject.org` (**read**, `internal/distro/fedora.go:60-66`). A Fedora recipe with `[archive]` is refused by `validate`, as it is with `[[sources]]` (**read**, `validate.go:654-666`). |
| Disk images | out, and **refused** with `[archive]` | See "The one place that still refuses". |
| The Windows builder's guest | out | It is not on `master`. The recipe crosses to the guest, so the setting should cross with it; not promised, not tested. |
| `vendor`'s Launchpad fallback | unchanged | Not on the journey. |

### The one place that still refuses

A disk recipe with `[archive]` is refused by `validate`, with one line
that says disk images cannot yet be built from the recipe's mirror, and
that `build --mirror URL` with a faithful mirror holding 26.04 is the
way today.

It is not there to guard anyone from their mirror. A disk build makes a
second root, the tools tree, always from `resolute` and always verified
with Ubuntu's keyring (**read**, `internal/builder/disktools.go:316,400,407`).
Carrying the mirror's terms into it is small code and a large proof:
`disk-boot`, three scenarios with `E2E_TARGET=disk`, and the disk
integration tests by hand, about 30 minutes and 3 GB each time, for a
target the owner put outside the goal. Letting it through unproven would
fail inside mmdebstrap with apt's words, which is what this plan exists
to end. "What a later version could add" has it first.

A Fedora recipe with `[archive]` is refused too, because there is no
Fedora mirror setting to give it to.

## The design options

| | 1. `[archive]` in the recipe, written by `init --mirror` (**chosen**) | 2. An environment variable, `FROSTROOT_MIRROR` (not chosen) | 3. Flags only, as today, with better messages (not chosen) |
|---|---|---|---|
| Named once | yes, and it travels with the recipe to a colleague | once per shell profile, per person | no |
| What a forgotten setting looks like | cannot be forgotten | a new shell, or `sudo`, drops it (**assumed**), and the build asks `archive.ubuntu.com` | every command |
| New flags | none | none, or one more variable for a key | one |
| Where a mirror's key lives | beside the recipe, like a source's key | outside the recipe directory, named again each time | the same |
| Same recipe on every network | no: the airgapped recipe names its mirror | yes | yes |
| Rule it strains | none | "the host's environment must not change the result" | none |
| Code | a recipe table, a hidden form value, the template | the flag's default in three commands | least, and gap 1 stays |

**Option 1 is the design.** The owner, 2026-12-02: "should be in
recipe". A line in the recipe is the only one of the three that cannot
be forgotten, needs nothing set on the next person's machine, and
strains no rule.

**Not chosen:** `FROSTROOT_MIRROR`. It would have kept one recipe for
every network, but a variable is missing in a new shell and would let
the host's environment decide what the image holds. Flags only leaves
gap 1 as it is.

## The design

**One setting, in the recipe.**

```toml
[archive]
url = "http://mirror.corp.example/ubuntu"
key = "keys/mirror.gpg"   # optional: check the mirror's signatures with this key
```

- `init --mirror URL` and `edit --mirror URL` write `url`, and use it for
  the form's index as they do today. This is a change on every network,
  which the owner accepted with the choice of the recipe: today those
  flags leave the recipe alone.
- `edit` with no flag reads the recipe's `url` for its index. The form
  asks no new question: the value is carried hidden, as the Python index
  URL is (**read**, `form.go:221-224`), so answers piped into `--plain`
  mean what they meant.
- `build` uses the recipe's `url`. `build --mirror URL` with `[archive]`
  in the recipe replaces the URL for that one build, on the recipe's
  terms. The lock records the mirror as today.
- `url` follows the source URL's rule. `key` is a path beside the
  recipe, confined like a source's key (**read**, `validate.go:435-450`);
  `key` without `url` is refused, and so is a `[[sources]]` entry named
  `archive` beside a `key`, since its keyring would take the archive
  key's name.
- With no `[archive]`, every command, recipe, lock and image is what it
  is today, byte for byte, `build --mirror URL` included: the flag alone
  still means a faithful copy, checked with Ubuntu's keyring, three
  pockets.

**The mirror is the user's.** With `[archive]` and no `key`:

- the archive's lines carry `[trusted=yes]`, for mmdebstrap and in the
  image's `sources.list`, so that `apt update` inside the image works on
  the same network. apt checks no signature. It still checks each
  package against the checksums in the mirror's own index (**verified**,
  spike 1: "Hash Sum mismatch");
- mmdebstrap is given no `--keyring`, and the host needs no
  `ubuntu-keyring`; no setup hook is needed (**verified**, spike 1);
- the components stay the release's four: apt skips one the mirror lacks
  with a warning (**verified**, spike 2);
- `build` prints the one line of the journey on stderr, every time;
- the lock records that the archive was not verified, in one optional
  field, as it records a Python resolve made with `--insecure`
  (**read**, `internal/recipe/lock.go:93-104`).

There is no `trusted = true`. It would be a second way to say what the
table already says by naming no key.

With `key`, the archive's lines are checked with that key in place of
Ubuntu's keyring: staged and installed as a source's key is, as
`frostroot-archive.gpg`, `signed-by` on mmdebstrap's lines and the
image's, no `--keyring`, its SHA-256 in the lock (**verified** with
aptly's and reprepro's signatures, spike 1; `--keyring` works too but
makes apt warn of a legacy keyring). Someone who has a faithful copy and
wants it checked copies Ubuntu's keyring beside the recipe and names it
(**assumed** that apt takes that file as it is: the spike's mirrors were
all re-made).

`[[sources]]` do not change: each still has a key. The organisation
signs its own repository and has the key.

**Asked before built, for smoothness only.** With `[archive]`, `build`
asks the mirror for each pocket's `InRelease`, then `Release`, before
mmdebstrap starts, through `pki.Transport` with the bounds the form's
index already uses (**read**, `index/fetch.go:292-328`). It reads
nothing out of the answers and checks nothing in them:

- no answer at all: the "cannot reach the mirror" message, exit 1;
- the release's own pocket not there: the "has no noble" message,
  exit 1;
- `-updates` or `-security` not there: left out of the lines; for
  `-security`, the one line of the journey. No refusal;
- anything else, a 500 or a stalled answer: an error that names the URL
  and the status code, never the server's own phrase.

A pocket is there when `InRelease` or `Release` answers 200: an
`apt-ftparchive` mirror has only `Release` (**verified**). Without the
question, apt under `[trusted=yes]` skips a missing `Release` and fails
on the `Packages` file, so the "has no noble" message cannot come from
apt's output (**verified**, spike 3).

`internal/cli` asks, and hands the builder the pockets to enable;
`builder` still does not import `index`.

**Offline, the same.** `vendor` needs no change. `build --offline`
accepts a lock with one of the two fields, `mirror_unverified` or
`mirror_key_sha256`, with fewer than three pockets, the release's own
always among them, and archive lines that carry `[trusted=yes]` when
the lock says the archive was unverified, or
`signed-by=/etc/apt/keyrings/frostroot-archive.gpg` when it records the
key's digest; with a key, the recipe directory's file is compared with
that digest as a source's key is (**read**,
`internal/builder/lockcheck.go:557-606`). It repeats the unverified
line. A lock with neither field, a `build --mirror` lock among them, is
held to today's rules. A lock is hostile input, so the pattern admits
those two options on lines at the lock's own `mirror` and nothing else;
the spec's "The lock" has the pattern and every rule.

**apt's words turned into the journey's.** When mmdebstrap fails, its
output is already searched for apt's "cannot reach" phrases. Two more
sets join them: a package apt could not find ("Unable to locate
package"), which gets the list of names; and, with a `key`, a signature
apt could not check ("is not signed" on a line naming the mirror). apt
also says "is not signed" after a fetch that failed (**verified**, spike
4), so a "Failed to fetch" for the same pocket wins. Each message is
printed after apt's output, not in place of it: the phrases are the
host's apt's, recorded for 24.04's apt 2.8.3 and **assumed** to differ
for a signature on a 26.04 host, where an unmatched failure exits 2 with
apt's words as today. The spec has the phrases and the wording. With a
mirror named, no message suggests `--mirror`. Each is something the user
can fix, so each exits 1 and joins the `errors.Is` list in
`reportBuildFailure`.

**No fetch of a source key with a mirror named.** The form writes the
catalog source or PPA into the recipe and says which key file to save.

**The template** gains `[archive]` and an internal `[[sources]]`, both
commented out.

**A cheap check that the journey needs no public host.**

- Unit tests: one helper, an `http.RoundTripper` that serves the test's
  own server and fails the test on any other host. `init --plain`, `edit
  --plain` and `build`'s questions to the mirror run through it.
- A scenario, `mirror`: a mirror, an internal source and a CA on
  loopback, and `http_proxy` and `https_proxy` pointed at a small
  loopback proxy that refuses every request and writes down the host,
  with `no_proxy=127.0.0.1,localhost`. Anything that asks a public host,
  apt included, fails and is in that log. No root, no network namespace.
  apt honours `no_proxy`, inside the image too, and without it sends even
  loopback to the proxy; Go never proxies loopback (**verified**, spike
  4).

## Where this meets the project's rules

**Answered by the owner, 2026-12-02: "go with the most relaxed build.
the mirror is users own responsibility".**

| Rule | What changes | State |
|---|---|---|
| Nothing unsigned is installed from (the sources spec's non-goals, lines 82-84; the README's "Deliberately not yet"), and no lock line may carry `[trusted=yes]` (**read**, `lockcheck.go:190-193`). | A mirror named in `[archive]` with no `key` is used with `[trusted=yes]`, in the build, in the image and in the lock. Nothing verifies that build's packages against anyone's signature. `[[sources]]` keep their keys. | **Answered: relaxed.** |
| Every build enables three pockets, and a lock without one is refused, so that no image ships without `-security` (**read**, `lockcheck.go:213-264`; **verified**: "it records no source line for the archive's noble-updates pocket"). | With `[archive]`, a build enables the pockets the mirror has, the release's own always among them, and a lock made so is accepted offline. One note on stderr when `-security` is missing. | **Answered: relaxed.** |
| The host must have `ubuntu-keyring` (**read**, `bootstrap.go:332-341`). | Not with `[archive]`. | **Answered: relaxed.** |
| "`build` never fetches keys." "Every primary key in a fetched key file must be pinned." | Kept: a mirror's key is a file the person saves, and with a mirror named no key is fetched at all. | kept |
| "Extra certificate authorities are added to the host's roots, never used in place of them." "Every HTTP client comes from `pki.Transport`." "No credentials in a source URL." "Every network read has a size bound and a timeout." | Kept, all four. `[trusted=yes]` is apt's signature check, not TLS, and sets no `InsecureSkipVerify`. | kept |
| "A checksum decides what is trusted, not a server." | Kept where it applies: `vendor` and an offline build still check every file against the lock. The first online build from an unverified mirror has no checksum to hold it to; that is the relaxation above. | kept |
| "The host's environment must not change the result." | Kept: the setting is in the recipe, by the owner's answer. | kept |
| "Nothing the build only used stays in the image." | Kept. The option on the image's lines, and a named key, stay on purpose and are in the lock; `no-build-leaks` must still pass. | kept |
| "The lock format stays `version = 1`. A new field is optional and `omitempty`." "Every older lock must still load and rebuild." "Everything read out of a lock is hostile input." | Kept: two optional fields, the unverified mark and the key's digest, and the line pattern widened only as "Offline, the same" says. | kept |
| The plain interface asks the same questions in the same order. | Kept: no new question. | kept |

**What AGENTS.md must say after it**, edited in the pull request that
changes the behaviour (task 12 in pull request 1, task 15 for the key):

- Under **Trust**, a new first line: a mirror the recipe names in
  `[archive]` is the user's responsibility. With no `key`, its lines
  carry `[trusted=yes]`, in the build and in the image; `build` says so
  on stderr and the lock records it. With a `key`, that key replaces
  Ubuntu's keyring. A `[[sources]]` entry always has a key. Without
  `[archive]`, the archive is checked with the host's Ubuntu keyring.
- Under **Trust**, "A checksum decides what is trusted, not a server"
  gains: the first build from an unverified mirror is the exception, by
  the owner's decision.
- Under **The lock**, a new line: a build without `[archive]` enables
  three pockets and an offline build refuses a lock with fewer; with
  `[archive]`, the pockets are the ones the mirror had, and the lock's
  lines at its own `mirror` may carry `[trusted=yes]` or `signed-by`
  only when the lock's fields say so.
- Under **The command line**: the unverified line and the `-security`
  note are information on stderr and never change the exit code.
- Under **Before you call a change done**, the scenario list gains
  `mirror`: `[archive]`, what `build` asks a mirror, the lock check's
  source lines, or a new built-in URL.
- Under **Before you call a change done**, the recipe-field bullet
  names `[archive]` as a field the form carries hidden.
- Under **Tests**, "requires eleven" becomes "requires twelve".

The README's "Scope" and "Deliberately not yet" change with it, and the
new spec records the change to the sources spec's non-goal.

## Out of scope

Everything the table "Feature by feature" marks out, and:

- `file://` and `copy://` mirrors (**verified** refused today): a
  directory is served by any static server on loopback.
- Flat repositories, and unsigned `[[sources]]`.
- A form page for hand-written sources; the template's example stands in.
- Proxies that need NTLM, Kerberos or a PAC file, and credentials for a
  repository.
- Holding every client to a list of hosts, a strict "airgapped" mode, and
  a network-namespace proof: the first draft's, not needed for the
  journey.

## Decisions for the owner

**Answered, 2026-12-02**, in the owner's words: "go with the most
relaxed build. the mirror is users own responsibility".

- **Signatures** (was decision 2): a mirror named in the recipe is used
  unverified unless the recipe gives a key. No separate opt-in.
- **Pockets** (was decision 3): whatever the mirror has.
- **Offline builds of such a lock** (was decision 4): supported.

**Answered, 2026-12-02**, in the owner's words: "should be in recipe".

- **Where the one setting lives** (was decision 1): `[archive]` in the
  recipe, written by `init --mirror`. `FROSTROOT_MIRROR` is not chosen.
  Accepted with it: `init --mirror` and `edit --mirror` start writing
  the mirror into the recipe on every network.

**Still open, and the only one:**

1. **A real network.** (Blocks the tag.) Nothing in the project's reach
   is a real Artifactory or a real airgap. Recommended: the spike uses
   aptly and reprepro in the test VM, and the owner or a user runs the
   journey on a real one before the version is tagged.

Two consequences of the "most relaxed" answer were shown to the owner
by name on 2026-12-02, and were not overturned: a *faithful* mirror
named in the recipe is unverified too, unless Ubuntu's keyring is named
as its `key`; and an image built so carries `[trusted=yes]` in its own
`sources.list`, so `apt` inside it trusts that mirror unchecked for as
long as it is used. The owner's reply after seeing them was "should be
in recipe", which speaks of neither; the plan is written with both
standing.

The version number and the tag are the owner's, as always.

## Does this need a spec first

A short one, with a spike, as pull request 0. AGENTS.md asks for a spec
per version, written before the code; this one changes what the image
holds and what an offline build accepts from a lock, and reverses a
non-goal of an earlier spec, which should be on record in a spec and not
only in a plan; and the journey's messages rest on apt's exact words,
which only a run gives. It settles

- the recipe table's names;
- the exact lines for mmdebstrap and the image, with and without a key,
  and the keyring's name in the image;
- the lock's two fields, and the pattern the lock check admits;
- the wording of every message in the journey, against apt's real
  output.

**The spike**, each experiment small, in the test VM:

1. A mirror of a few packages made three ways, with `apt-ftparchive` and
   no signature, with aptly and with reprepro, each signed one with a
   throwaway key: a bootstrap with `[trusted=yes]` and no `--keyring`;
   one with the key; `apt update` inside each image; what apt still
   checks when a `.deb` on the mirror is altered.
2. A one-pocket mirror: a bootstrap with one line, and whether anything
   in a stock image minds.
3. apt's words for a package no repository has, and for a signature its
   key does not match, through mmdebstrap.
4. The refusing proxy: apt and frostroot's clients each honour
   `http_proxy` and `no_proxy` for loopback, so that the scenario's log
   is complete.
5. `apt-get indextargets` for a mirror URL with a port, an underscore
   and a deep path, against `AptListPrefix` (**read**,
   `internal/builder/sources.go:106-124`; **verified** only that
   frostroot renders
   `mirror.corp.example:8081_artifactory_ubuntu%5fremote`).

All five ran on 2026-12-02; the spec's "The spike" has the results and
the programs that ran beside it. Spike 2 grew one run: the release's
four components against a mirror that holds only `main`.

## Tasks

Three pull requests, numbered from 0, one after the other. Every task
ends with `scripts/check.sh` clean and its own commit as `alone141`
following `CONTRIBUTING.md`; a fix inside a task comes with a test that
fails without it, proven with `scripts/mutate.sh`. While CI is off, each
pull request lists what ran by hand and says once that CI could not run.

**Goal:** on a machine whose only reachable servers are a mirror of
Ubuntu, of any make, and an internal repository, `frostroot init
--mirror URL` and `frostroot build` make an image, with no other flag
and no request to any other host; each trouble in the journey's table
gets its message; and with no `[archive]`, no recipe, lock or image
changes by a byte.

### Pull request 0: the spike and the short spec

No code.

1. **The spike's five experiments**, with the programs that ran kept
   beside the spec as `.txt` files; the issues read, and what they
   change.
2. **The spec**, `docs/superpowers/specs/<date>-frostroot-mirrors.md`,
   with the owner's two answers quoted and dated, and this plan revised
   to what the spike found.

### Pull request 1: the mirror named once, used as it is

The whole journey for a mirror with no key. Every gap.

3. **The refusing client for tests.** One helper in `internal/cli`'s
   test files. Tests, each pinning today's answer so that they pass:
   `init --plain --mirror` and `edit --plain --mirror` with a recipe of
   internal sources ask no other host; one that records the public host
   asked for a catalog source's key, whose expectation task 10 changes
   to "none".
4. **`[archive] url` in the recipe.** The field, its validation by the
   source URL's rule; refused in a Fedora recipe and in a disk recipe,
   each with its line; the hidden form value, its mapping in
   `FromRecipe` and `ToRecipe`; the template's commented lines, and a
   commented internal `[[sources]]` beside them. Tests:
   `TestRecipeRoundTrip` and `TestFormBindingCoversEveryField` cover it;
   a recipe without the table is written as the bytes it was; a URL with
   credentials is refused without being quoted.
5. **Every command reads it.** `init --mirror` and `edit --mirror` write
   it; `edit` with no flag takes its index from it; `build` uses it, and
   `--mirror` replaces the URL for one build; an offline build compares
   it with the lock's `mirror` as it compares sources. Tests:
   table-driven over the three commands, recipe and flag and both; with
   the refusing client, `edit` with no flag asks only the mirror; the
   rendered mmdebstrap arguments with no `[archive]`, with and without
   `--mirror`, are today's.
6. **Used unverified.** With `[archive]` and no key: `[trusted=yes]` on
   the archive's lines for mmdebstrap and the image; no `--keyring`; the
   host's keyring not asked for; the line on stderr; the lock's optional
   field. Tests: the rendered arguments and the image's lines; the line,
   on stderr and not stdout, with exit 0; a host without `ubuntu-keyring`
   builds with `[archive]` and is refused without it, as today; a
   `[[sources]]` line can never carry the option; a lock without the
   field loads and rebuilds.
7. **Asked before built, and the pockets it has.** `build` asks each
   pocket's `InRelease`, then `Release`, before any work directory is
   made, and the builder renders only the pockets that answered. Tests
   with `httptest`: no listener gives the "cannot reach the mirror"
   message and exit 1; the release's own missing gives "has no noble";
   three, two and one pocket; the `-security` note, with exit 0; a 500
   is an error and not "missing"; a stalled answer times out; with no
   `[archive]`, nothing is asked and three lines are written. The form's
   index follows, with the refusing client and a one-pocket mirror.
8. **Messages, and no key fetch.** apt's phrases for a missing package,
   from the spike, mapped to the message and to exit 1; the hint with no
   mirror named now says `frostroot edit --mirror URL`, and no hint
   suggests a mirror when one is named; with a mirror named, the form
   fetches no source key and names the file to save. Tests: each message
   with the fake bootstrapper printing the spike's recorded output; a
   "Failed to fetch" followed by "is not signed" for the same pocket gets
   no signature message; the test of task 3 now expects no public host,
   proven with
   `scripts/mutate.sh --sed`; without a mirror the key is fetched as
   today.
9. **Offline, the same.** The lock check admits `[trusted=yes]` on
   lines at the lock's `mirror` when `mirror_unverified` is set, and
   fewer than three pockets when it is; `build --offline` repeats the
   unverified line; `vendor` is run against such a lock. Tests: each
   admitted shape; each near miss refused in today's words: the option
   with no field, the option on a source's line, a line at another host,
   a lock with fewer pockets and no `mirror`, a lock with fewer pockets,
   a `mirror` and neither field (a `build --mirror` lock), the field
   without `mirror`, the release's own pocket missing; every lock under
   the tests' `testdata` still loads and rebuilds.
10. **An integration test with a source.**
    `TestIntegrationSourceFromALocalRepository`: a signed repository on
    an `httptest` server, one package from it, the lock's
    `[[repositories]]` and the package's `source`. It joins the list in
    `scripts/integration.sh`, which then requires twelve.
11. **`scripts/e2e/mirror.sh`.** *Preparing*, with the network: a small
    recipe is built and vendored the ordinary way, and from its pool an
    unsigned mirror is made with `apt-ftparchive`, one pocket; one
    package goes into a second repository, signed with a scenario key;
    a scenario CA signs a certificate, and both are served on loopback,
    the source over HTTPS. *The run*, with the refusing proxy in the
    environment: `init --plain --mirror`, the source added, `validate`,
    `build`, `edit --plain`, `vendor`, `build --offline` twice, and no
    other flag. It checks its own results: every exit code; the two
    lines on stderr; the image's `sources.list` names only the
    scenario's hosts; one SHA-256 for the two offline images; the
    mirror's log has the requests; **the refusing proxy's log is
    empty**. Then the troubles: the mirror stopped, a release it lacks,
    a package it lacks, each for its message and exit 1.
    `scripts/e2e/README.md` gains its row.
12. **README, usage text and AGENTS.md together.** A README section
    "Building from a mirror": the journey, the table of troubles, what
    "unverified" means for the build and for `apt` inside the image (and
    #162's stale mirror), that `unattended-upgrades` installs nothing
    from a mirror whose `Release` does not say `Origin: Ubuntu`, an
    internal source, the CA, a corporate mirror behind a proxy with its
    host in `no_proxy`, and the list of what is not promised in an
    airgap;
    "Scope" and "Deliberately not yet" with it. AGENTS.md as "What
    AGENTS.md must say after it" lists, all but the key's sentence.
13. **Proof.** `scripts/check.sh`; `scripts/integration.sh`; `mirror`,
    for 24.04 and 26.04, with both logs in the pull request;
    `offline-identical` with no `[archive]`, its checksum the one
    `master` writes at the same `SOURCE_DATE_EPOCH` and lock;
    `no-build-leaks`; `apt-trust`, if hook text changed; `wsl-boot` with
    the scenario's tarball, `apt update` inside the imported
    distribution run against the scenario's mirror; `tui`, and `tui`
    with `E2E_DISTRO=fedora`; `scripts/mutate.sh` on the lock check's
    new pattern, with the result in the commit body.
    `docs/VERIFICATION.md` gains its paragraph after these ran.

### Pull request 2: a mirror with a key

14. **`[archive] key`.** Validated and confined as a source's key;
    staged and installed as a source's key is, as
    `frostroot-archive.gpg`; `signed-by` on the archive's lines for
    mmdebstrap and the image, and no `--keyring`; its SHA-256 in the
    lock's second optional field, `mirror_key_sha256`; no unverified
    line; a `[[sources]]` entry named `archive` refused beside it.
    Offline: the lock check admits `signed-by` on the mirror's lines,
    and fewer than three pockets, when the digest is recorded, refuses a
    repository named `archive` beside it, and the file is compared with
    it. apt's phrase for a signature the key does not match gets
    its message. Tests: the rendered arguments; any new hook text run
    through a real `sh` with hostile paths; a missing or non-key file is
    `ErrSourceKey` before any work; an offline build with another key is
    refused by name; a lock without the field loads and rebuilds.
15. **README, AGENTS.md, `docs/VERIFICATION.md`.** The key line, and
    Ubuntu's keyring as the key of a faithful copy; AGENTS.md's sentence
    on the key; the verification paragraph, after it ran, with decision
    1's run on a real network if there was one.
16. **Proof.** `scripts/check.sh`; `mirror` with the mirror signed and
    `key`, and with the wrong key for its message, for 24.04 and 26.04;
    `no-build-leaks`, since a key is staged; `apt-trust`, if hook text
    changed; `offline-identical`, unchanged bytes with no `[archive]`;
    `wsl-boot` with that tarball; `scripts/mutate.sh` on the key
    comparison, with the result in the commit body. Then the version in
    `builder.Version` as the owner named it.

## The scenarios, by pull request

From AGENTS.md's "Before you call a change done", and the new one.

| Pull request | Touches | Scenarios |
|---|---|---|
| 1 | the recipe, the form, trust, what the image holds, the lock, offline builds | `mirror` (24.04 and 26.04), `offline-identical`, `no-build-leaks`, `apt-trust`, `wsl-boot`, `tui`, `tui` with `E2E_DISTRO=fedora` |
| 2 | trust, what the image holds, the lock | `mirror` with a key, `no-build-leaks`, `apt-trust`, `offline-identical`, `wsl-boot` |

No disk scenario runs: a disk recipe's path is not changed, only refused
with `[archive]`.

## What a later version could add

None is promised:

- disk images from the recipe's mirror, which ends the one refusal;
- the Windows builder's guest, tested with a mirror;
- `capture` recognising a machine's internal mirror;
- a Python index and a Fedora mirror named the same way;
- a form page for hand-written sources;
- every client held to the hosts the recipe names.

## Open questions

Answered by the spike, 2026-12-02:

- Does mmdebstrap bootstrap from lines with `[trusted=yes]` and no
  `--keyring`, from a mirror with a `Release` and no `InRelease`? **Yes**
  (spike 1). No setup hook.
- Does apt, run by mmdebstrap, take the base suite's key from
  `signed-by`, as it does a source's, or must it be `--keyring`? **It
  takes it from `signed-by`**, with no warning; `--keyring` works and
  warns of a legacy keyring (spike 1).
- Are apt's phrases for a missing package and a foreign signature stable
  enough across 24.04 and 26.04 to match on? The phrases are the host's
  apt's, not the image's. A 24.04 host's are recorded; a 26.04 host's
  were not run. So the message is printed beside apt's own output and
  not in place of it (spike 3).
- Does anything in a stock image mind a missing `-security` pocket,
  `unattended-upgrades` for one? **No**: it exits 0 and upgrades
  nothing, and it would upgrade nothing from a re-made mirror whose
  `Release` does not say `Origin: Ubuntu` either (spike 2).
- Does apt honour `no_proxy`, so that the refusing proxy sees only what
  should not have been asked? **Yes**, inside the image too; without it,
  apt sends even loopback to the proxy (spike 4).

Still open:

- An Artifactory that answers a package with a redirect to a second
  internal host: **assumed** to work, decision 1's run; #164's fix must
  not refuse it when both are https or both http.
- Should `edit --mirror ""` remove the setting, or is deleting two lines
  by hand enough?
