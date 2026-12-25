# Contributing to frostroot

frostroot is written to be read. Anyone opening a file should be able to tell
what every name means without scrolling, and the code should be a fair example
of idiomatic Go. This document is the standard; `golangci-lint` and CI enforce
the parts a machine can check. [AGENTS.md](AGENTS.md) adds how to run
things, the design rules that are easy to break, and where the project's
state lives; it is written for AI models, and holds for everyone.

If this document and the code disagree, fix one of them in the same change.

## Who writes the code

**Large language models write all of frostroot's code. A pull request with
code a person wrote by hand is not accepted, however small or correct it
is.** All the code already here was written this way.

Code is everything that is compiled or run: Go, the pages, scripts, tests,
workflows and their configuration. What a tool generates, such as `gofmt`'s
formatting, `go.sum` or a Dependabot update, is fine, since nobody typed it.

People do everything else, and all of it is welcome:

- report bugs and ask for features; an issue needs no code, and code in one
  is read as a description of the fix
- direct a model, and send what it wrote
- review, and test on real machines
- write and correct documentation, by hand or not

If you send a model's work, you answer for it: read it, run
`scripts/check.sh`, and be sure you may contribute it under the
[MIT license](LICENSE). Name the model or tool in the pull request. To
change a line in review, ask the model for the change instead of typing it.

Nobody runs a detector over your pull request, because none is reliable.
The rule rests on your word. It covers this repository only: the license
lets you change your own copy however you like.

## Before you push

```sh
scripts/check.sh
```

That runs, in order:

- `gofmt -l` over the files git would commit
- `go vet ./...`, with and without the `integration` tag
- `go test -race ./...`
- `GOOS=windows go build ./...` and `GOOS=windows go vet ./...`, because
  the module must still compile off Linux, and `import`'s Windows code is
  compiled nowhere else
- `shellcheck` over every script under `scripts/`; the step fails when
  shellcheck is not installed (`sudo apt-get install shellcheck`), and the
  builder's unit tests run it over the hooks and scripts it renders whenever
  it is
- `golangci-lint run ./...`, at the version CI pins (v2.15.0, configured by
  `.golangci.yml`)

Every step runs even when one fails, and the summary names the failures.
`--only` and `--skip` choose steps, and `--only vuln` runs govulncheck
against the toolchain go.mod pins. `--only windows-test` runs `go test
./...`, without `-race`, which needs cgo on Windows, where `go env GOOS`
is `windows`, that is with Go for Windows on Windows itself; anywhere else
it fails and says so, since a pass there would report tests nobody ran. CI runs the same script on every pull
request and every push to `master`. On a Windows checkout the toolchain
lives in WSL, so run it as `scripts/wsl.sh scripts/check.sh` from Git Bash
or `.\scripts\wsl.ps1 scripts/check.sh` from PowerShell.

The integration tests need mmdebstrap, bubblewrap, mkosi 20.2 with dnf,
rpm and createrepo_c, uidmap unless run as root, the network and user
namespaces.
CI runs them, and this runs them the same way by hand:

```sh
scripts/integration.sh
```

Some things only a real build can show: byte identity end to end, what
reaches the image, the form in a real terminal. The scenarios in
[scripts/e2e/](scripts/e2e/README.md) check those, each ending in a
verdict.

A fix comes with a test that fails without it. `scripts/mutate.sh` can
show that, by reverting the fix or breaking one line; running it is a
choice. [AGENTS.md](AGENTS.md) collects the rules that are easy to break
without noticing.

## The base standard

In order of precedence:

1. The [Google Go Style Guide](https://google.github.io/styleguide/go/)
   (guide, decisions, best practices).
2. [Effective Go](https://go.dev/doc/effective_go).
3. [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments).

The rules below are the ones that come up most here, plus the few choices this
project makes where those documents leave room.

## Names

**A name says what the thing is.** `recipePath`, `workRoot`, `tarballInfo`,
`installedPackageCount`, not `p`, `wr`, `fi`, `n`. Functions say what they do:
`checkOutputWritable`, `renderProvisionScript`, `combinePackages`.

Only these stay short, because every Go reader knows them:

| Name | Meaning |
|---|---|
| `err` | the error just returned |
| `ctx` | a `context.Context` |
| `t`, `b` | `*testing.T`, `*testing.B` |
| `i`, `j` | an index in a loop of a few lines |
| method receivers | one or two letters from the type: `(a *App)`, `(b *Builder)`, `(r Release)` |

Other Go naming rules that surprise newcomers:

- **Exported means capitalized.** `Load` is visible outside the package,
  `decodeStrict` is not. There are no `public`/`private` keywords.
- **Initialisms keep one case:** `UID`, `URL`, `WSL`, `ID` in exported names,
  `uid`, `mirrorURL` otherwise. Never `Uid` or `Url`.
- **No stutter.** The package name is part of every use, so `recipe.Load`, not
  `recipe.LoadRecipe`; `export.Place`, not `export.ExportPlace`.
- **No `Get` prefix** on getters.
- **Don't shadow an imported package.** A variable named `recipe` hides the
  `recipe` package for the rest of the scope. This project uses
  `imageRecipe` for a `recipe.Recipe` everywhere, and revive's
  `import-shadowing` rule catches slips.
- **Sentinel errors are `ErrXxx`,** error types are `XxxError`.
- **Constants are MixedCaps,** not `ALL_CAPS`: `maxUserNameLength`.

File names are lowercase, one word where possible, named for what they hold
(`build.go`, `workdir.go`). Platform-specific files end in `_unix.go` or
`_other.go` with a matching build constraint.

## Errors

Go has no exceptions. A function that can fail returns an `error` last, and
the caller handles it immediately.

- **Never drop an error silently.** When ignoring one is really right, assign
  it to `_` and say why in a comment:

  ```go
  defer func() { _ = file.Close() }() // read-only: closing cannot lose data
  ```

- **Add context when passing an error up,** with `%w` so callers can still
  inspect it: `fmt.Errorf("reading %s: %w", path, err)`. Don't repeat what the
  wrapped error already says.
- **Compare with `errors.Is` and `errors.As`,** never `==` or a type switch on
  a wrapped error.
- **Error strings are lowercase with no final period,** because they get
  embedded in other messages: `keyring for the Ubuntu archive not found`.
- **Several independent problems:** collect them with `errors.Join`, so the
  user sees all of them at once.
- **No `panic`** for anything a user, a file or the host can cause. Panics are
  for broken invariants inside the program, and even then an error is usually
  better.

## Design

- **Accept interfaces, return concrete types.** Interfaces are small and live
  with the code that uses them (`builder.Bootstrapper` is declared by the
  builder, which consumes it, and implemented by `Mmdebstrap`).
- **No mutable package-level state.** Package-level `var`s hold values that
  never change after initialization: tables, compiled regular expressions,
  parsed templates. Anything a test would want to replace is passed in as a
  field or parameter (`Options.Getenv`, `App.WSLPath`) instead.
- **Zero values are useful.** `App{}` and `Mmdebstrap{}` work; unset fields
  fall back to the real environment.
- **`context.Context` is the first parameter** of anything that can block or be
  cancelled, and is never stored in a struct.
- **Keep the happy path unindented.** Handle the error and return early; don't
  nest the rest of the function in an `else`.
- **Standard library first.** A new dependency needs a reason that would
  convince a reviewer. Four standing exceptions:
  - The terminal interface: the Charm libraries (`bubbletea`, `huh`,
    `bubbles`, `lipgloss`) are imported by `internal/tui` and nowhere else.
    Everything the interface shows is computed in plain packages
    (`internal/form`, `internal/builder`) that know nothing about
    terminals, so it can be tested without one.
  - Compression the standard library lacks. `.deb` files keep their control
    file in a `control.tar` member compressed with gzip, xz or zstd,
    depending on the Ubuntu release. So `internal/deb` imports
    `github.com/klauspost/compress/zstd` and `github.com/ulikunitz/xz`.
    `internal/index` imports both as well: the archive publishes its
    `Packages` files as `.xz`, and Fedora its primary metadata as `.zst`.
    Nothing else imports either.
  - TOML: `github.com/pelletier/go-toml/v2`, imported by `internal/recipe`
    and nowhere else, since that package alone owns `frostroot.toml` and
    `frostroot.lock`.
  - SSH: `golang.org/x/crypto/ssh`, imported by `internal/remote` and
    nowhere else. On Windows, `build` runs the Linux build in a QEMU
    guest and talks to it over SSH. The standard library has no SSH, and
    the alternative is a protocol and an agent of frostroot's own, which
    the guest image would have to carry and start, to do what sshd does
    in every Ubuntu image. Windows' own `ssh.exe` is on some machines and
    not on others. The guest is trusted by the one host key frostroot
    made for it, not by `known_hosts`.

## Comments

- **Every exported identifier has a doc comment** that starts with its name
  and is a full sentence: `// Load reads and strictly decodes a recipe file.`
- Every package has one package comment, in its main file.
- Comments explain **why**, or what is not obvious from the code: the drvfs
  chmod failure, the reason mmdebstrap is never sent SIGKILL. They do not
  narrate what the next line does.
- American spelling in code and comments, as in the Go standard library.

## Tests

- Standard library `testing` only; no assertion libraries.
- **Table-driven** when several inputs exercise the same behavior, with
  `t.Run` subtests named after the case.
- Failure messages say what was wrong, as `got, want`:
  `t.Errorf("packageCount(%d) = %q, want %q", count, got, want)`.
- `t.Fatal` when the rest of the test cannot run, `t.Error` otherwise, so one
  run reports every failure.
- **Helpers call `t.Helper()`** first, so failures point at the caller.
- Use `t.TempDir()` for files; tests never touch the real home directory or
  `/var/tmp`.
- Fakes implement the same interface as the real thing and live in the test
  file that uses them. Name them for what they fake: `fakeBootstrapper`,
  `scriptedPrompt`.
- Tests run offline, without root and without mmdebstrap. Anything else goes
  behind the `integration` build tag.

## Formatting and imports

`gofmt` decides formatting; there is nothing to discuss. Imports come in two
groups separated by a blank line: the standard library, then everything else,
with frostroot's own packages last (`goimports -local frostroot`).

## Commits and pull requests

- [Conventional Commits](https://www.conventionalcommits.org/):
  `feat:`, `fix:`, `docs:`, `test:`, `refactor:`, `chore:`, `ci:`. The subject
  says what changed, in the imperative, lowercase, without a final period.
  The body says why.
- One logical change per commit; every commit builds and passes the tests.

## Coming from C++

A few Go habits that differ from C++ and show up throughout this code:

| C++ habit | Go equivalent here |
|---|---|
| exceptions, RAII | returned `error` values; `defer` for cleanup |
| `const&` parameters everywhere | pass small structs by value; pointers when the callee mutates or the struct is large |
| class hierarchies | small interfaces satisfied implicitly, plus struct embedding |
| constructors | a useful zero value, or a `NewXxx` function when there are invariants |
| header/source split, `public:` | one package per directory; capitalized names are exported |
| `std::optional<T>` | a second return value: `value, found := m[key]` |
| templates | generics exist, but concrete code is preferred until duplication hurts |
| `snake_case` / `m_member` | `mixedCaps`, no prefixes; the receiver name says whose field it is |
