// Package cli implements the frostroot command line: init, edit, capture,
// validate, build, vendor, import, guest and version.
package cli

import (
	"context"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"time"

	"frostroot/internal/builder"
	"frostroot/internal/form"
	"frostroot/internal/pki"
	"frostroot/internal/pool"
	"frostroot/internal/recipe"
	"frostroot/internal/remote"
	"frostroot/internal/sources"
	"frostroot/internal/tui"
)

// readCABundle reads the file --ca-bundle named, or returns nil when the
// flag was not given. A bundle that is not certificates is reported before
// the work starts rather than at the first fetch.
func (a *App) readCABundle(path string) ([]byte, bool) {
	if path == "" {
		return nil, true
	}
	bundle, err := pki.ReadBundle(path)
	if err != nil {
		a.stderrf("frostroot: --ca-bundle: %v\n", err)
		return nil, false
	}
	return bundle, true
}

// trustPool returns the host's root certificates with the recipe's
// certificate authorities, extraPEM, and the --ca-bundle file's added, or
// nil for the host's alone.
func (a *App) trustPool(extraPEM []byte, caBundlePath string) (*x509.CertPool, bool) {
	bundle, ok := a.readCABundle(caBundlePath)
	if !ok {
		return nil, false
	}
	if len(extraPEM) == 0 && len(bundle) == 0 {
		return nil, true // the host's own store, which is what a fetch uses anyway
	}
	trusted, err := pki.SystemPoolWith(append(append([]byte(nil), extraPEM...), bundle...))
	if err != nil {
		a.stderrf("frostroot: %v\n", err)
		return nil, false
	}
	return trusted, true
}

// ensureKeyClient sets the production signing-key HTTPS client once
// --ca-bundle, the recipe's certificate authorities and --insecure are
// known, and sets it again when they change. Tests that inject KeyClient are
// left alone.
func (a *App) ensureKeyClient(rootCAs *x509.CertPool, insecure bool) {
	if a.KeyClient != nil && !a.ownKeyClient {
		return
	}
	a.KeyClient = sources.HTTPClient{UserAgent: "frostroot/" + builder.Version, RootCAs: rootCAs, Insecure: insecure}
	a.ownKeyClient = true
}

// recipeFileName is the recipe every command works on, in App.RecipeDir.
const recipeFileName = builder.RecipeFileName

// Exit codes returned by App.Run.
const (
	exitSuccess     = 0
	exitUserError   = 1   // something the user can fix: a recipe, a flag, the host
	exitBuildFailed = 2   // the build itself failed
	exitInterrupted = 130 // Ctrl-C, by shell convention 128 + SIGINT
)

// Prompt asks one question and returns the answer, or defaultAnswer when the
// answer is empty. init is the only command that prompts, and tests script it.
type Prompt interface {
	Ask(question, defaultAnswer string) (string, error)
}

// App is one invocation of frostroot. Fields left at their zero value fall
// back to the real process environment.
type App struct {
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
	RecipeDir string // directory holding frostroot.toml; defaults to the working directory
	GOOS      string // operating system; defaults to runtime.GOOS
	Prompt    Prompt
	Builder   *builder.Builder
	Getenv    func(string) string
	// WSLPath converts a Linux path to its Windows form for the import hint.
	// An error only means that the hint is not printed.
	WSLPath func(linuxPath string) (string, error)
	// IsTerminal reports whether Stdin or Stdout is a terminal, which decides
	// between the full-screen and the plain interface. Tests set it.
	IsTerminal func(stream any) bool
	// ReadFile reads host files the form consults, such as the timezone list.
	ReadFile func(name string) ([]byte, error)
	// BuildInfo returns the binary's build information for the version
	// command; defaults to debug.ReadBuildInfo.
	BuildInfo func() (*debug.BuildInfo, bool)
	// VendorFallback returns where to fetch a package the mirror no longer
	// has, or "" for nowhere; nil means Launchpad for the archive and PPAs.
	// Tests point it at their own server.
	VendorFallback func(pool.Entry) string
	// VendorClient fetches the vendored files; nil means a client honoring
	// the proxy environment. Tests answer from their own server, whose
	// certificate only its own client trusts.
	VendorClient *http.Client
	// KeyClient fetches the signing keys of extra sources; defaults to the
	// network. Tests answer from a map.
	KeyClient sources.Client
	// ownKeyClient is true once ensureKeyClient set KeyClient, which it may
	// then set again; a KeyClient a test injected is never replaced.
	ownKeyClient bool
	// IndexClient fetches the package index the recipe form searches, and
	// asks the recipe's mirror which pockets it has before a build; nil
	// means a client honoring the proxy environment. Tests answer from
	// their own server.
	IndexClient *http.Client
	// runForm shows the full-screen form; nil means tui.RunForm. Tests
	// answer it themselves.
	runForm func(ctx context.Context, fields []form.Field, initial form.Values, preview tui.PreviewFunc, input io.Reader, output io.Writer) (form.Values, error)
	// interruptContext stands in for the signal handling of capture's
	// plain interface; nil means SIGINT, SIGTERM and SIGHUP. Tests end
	// the context themselves instead of sending a signal.
	interruptContext func() (context.Context, context.CancelFunc)
	// holdRoot is where build and vendor hold the recipe directory; ""
	// means builder.DefaultWorkRoot. Tests keep it in their temporary
	// directory, out of /var/tmp.
	holdRoot string
	// wsl is what import asks of Windows; nil means wslapi.dll. Tests fake
	// it.
	wsl wslAPI
	// executable returns the path of the running program, which import
	// copies into the install directory; nil means os.Executable.
	executable func() (string, error)
	// runInstalledCopy runs import's second stage from that copy and
	// returns its exit code; nil means starting it as a process. Tests run
	// the stage in this one.
	runInstalledCopy func(ctx context.Context, executablePath string, args []string) (int, error)
	// guestImage is the pin guest fetch fetches; nil means remote.Guest.
	// Tests pin a small image of their own.
	guestImage *remote.GuestImage
	// guestClient downloads the guest image; nil means a client from
	// pki.Transport. Tests answer from their own server.
	guestClient *http.Client
	// guestStallTimeout is how long guest fetch waits for a byte; 0 means
	// remote's default. Tests shorten it.
	guestStallTimeout time.Duration
	// guestBackend is where build on Windows runs its guest; nil means
	// QEMU on this machine. Tests fake it.
	guestBackend remote.Backend
	// linuxBinaryPin is the Linux frostroot's SHA-256 build on Windows
	// checks; "" means the one the release compiled in. Tests pin their
	// own.
	linuxBinaryPin string
}

// New returns an App wired to the real process.
func New() *App {
	return (&App{}).withDefaults()
}

// withDefaults fills every unset field from the real process and returns a.
func (a *App) withDefaults() *App {
	if a.Stdin == nil {
		a.Stdin = os.Stdin
	}
	if a.Stdout == nil {
		a.Stdout = os.Stdout
	}
	if a.Stderr == nil {
		a.Stderr = os.Stderr
	}
	if a.RecipeDir == "" {
		if workingDir, err := os.Getwd(); err == nil {
			a.RecipeDir = workingDir
		}
	}
	if a.GOOS == "" {
		a.GOOS = runtime.GOOS
	}
	if a.Getenv == nil {
		a.Getenv = os.Getenv
	}
	if a.Prompt == nil {
		a.Prompt = newLinePrompt(a.Stdin, a.Stdout)
	}
	if a.WSLPath == nil {
		a.WSLPath = windowsPathOf
	}
	if a.IsTerminal == nil {
		a.IsTerminal = isTerminal
	}
	if a.ReadFile == nil {
		a.ReadFile = os.ReadFile
	}
	if a.BuildInfo == nil {
		a.BuildInfo = debug.ReadBuildInfo
	}
	if a.Builder == nil {
		a.Builder = &builder.Builder{Bootstrapper: &builder.Mmdebstrap{}, Fedora: &builder.Mkosi{}, Tools: &builder.Bubblewrap{}}
	}
	if a.wsl == nil {
		a.wsl = windowsWSL{}
	}
	if a.executable == nil {
		a.executable = os.Executable
	}
	if a.runInstalledCopy == nil {
		a.runInstalledCopy = a.startInstalledCopy
	}
	return a
}

const usageText = `usage: frostroot <command> [flags]

Commands:
  init       answer a few questions and write frostroot.toml
  edit       change an existing frostroot.toml with the same questions
  capture    describe this installed Ubuntu system as a recipe, with a report of the gaps
  validate   check frostroot.toml (no network, no root)
  build      build frostroot.lock and dist/<name>-<distro>-<release>-amd64.tar.gz,
             or a disk recipe's .img
  vendor     download what the lock names into vendor/debs, vendor/rpms and
             vendor/wheels, for build --offline
  import     register a tarball as a WSL distribution, on a Windows without
             wsl --import (the Windows binary)
  guest      guest fetch downloads the pinned Linux guest image that build
             on Windows runs in
  version    print the version

init, edit, capture, build and vendor show a full-screen interface in a terminal
and plain lines otherwise; --plain asks for the lines. Run "frostroot <command> -h"
for a command's flags.
`

// Run executes the command named by args[0] and returns the process exit
// code: 0 success, 1 user error, 2 build or download error, 130 interrupted.
func (a *App) Run(args []string) int {
	a.withDefaults()
	if len(args) == 0 {
		a.stderrf("%s", usageText)
		return exitUserError
	}
	command, commandArgs := args[0], args[1:]
	switch command {
	case "init":
		return a.runInit(commandArgs)
	case "edit":
		return a.runEdit(commandArgs)
	case "capture":
		return a.runCapture(commandArgs)
	case "validate":
		return a.runValidate(commandArgs)
	case "build":
		return a.runBuild(commandArgs)
	case "vendor":
		return a.runVendor(commandArgs)
	case "import":
		return a.runImport(commandArgs)
	case "guest":
		return a.runGuest(commandArgs)
	case "version", "--version", "-v":
		return a.runVersion(commandArgs)
	case "help", "-h", "--help":
		a.stdoutf("%s", usageText)
		return exitSuccess
	default:
		a.stderrf("frostroot: unknown command %q\n\n%s", command, usageText)
		return exitUserError
	}
}

// stdoutf writes formatted text to standard output. A failed write to the
// terminal has nowhere better to be reported, so its error is deliberately
// discarded here, in one place, rather than at every call site.
func (a *App) stdoutf(format string, args ...any) {
	_, _ = fmt.Fprintf(a.Stdout, format, args...)
}

// stderrf writes formatted text to standard error; see stdoutf about errors.
func (a *App) stderrf(format string, args ...any) {
	_, _ = fmt.Fprintf(a.Stderr, format, args...)
}

// newFlagSet returns a flag set for a subcommand that prints usageText,
// followed by the flag defaults, to standard error.
func (a *App) newFlagSet(command, usageText string) *flag.FlagSet {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(a.Stderr)
	flags.Usage = func() {
		a.stderrf("%s", usageText)
		flags.PrintDefaults()
	}
	return flags
}

// parseFlags parses a subcommand's flags. When the command should stop, for
// help or for bad flags, it returns stop == true and the exit code.
func (a *App) parseFlags(flags *flag.FlagSet, args []string) (exitCode int, stop bool) {
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitSuccess, true
		}
		return exitUserError, true
	}
	if flags.NArg() > 0 {
		a.stderrf("frostroot %s: unexpected argument %q\n", flags.Name(), flags.Arg(0))
		flags.Usage()
		return exitUserError, true
	}
	return exitSuccess, false
}

// loadValidatedRecipe loads the recipe and checks its fields. It does not
// require key or certificate files: edit fetches missing keys after the form.
func (a *App) loadValidatedRecipe() (imageRecipe recipe.Recipe, ok bool) {
	recipePath := filepath.Join(a.RecipeDir, recipeFileName)
	imageRecipe, err := recipe.Load(recipePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			a.stderrf("frostroot: no %s in %s; create one with: frostroot init\n", recipeFileName, a.RecipeDir)
		} else {
			a.stderrf("frostroot: %v\n", err)
		}
		return recipe.Recipe{}, false
	}
	problems := recipe.Validate(imageRecipe)
	if len(problems) > 0 {
		a.reportRecipeProblems(problems)
		return recipe.Recipe{}, false
	}
	return imageRecipe, true
}

// loadRecipe loads and validates the recipe, including that every source
// key and certificate file is in place. ok is false when the command should
// stop with exitUserError.
func (a *App) loadRecipe() (imageRecipe recipe.Recipe, ok bool) {
	imageRecipe, ok = a.loadValidatedRecipe()
	if !ok {
		return recipe.Recipe{}, false
	}
	problems := recipe.CheckSourceKeys(a.RecipeDir, imageRecipe.Sources)
	if len(problems) > 0 {
		problems = append(problems, "frostroot edit fetches the keys of the sources it knows; for others, save the source's public key at the path the recipe names")
	}
	problems = append(problems, recipe.CheckCertificateFiles(a.RecipeDir, imageRecipe.CertificatePaths())...)
	if len(problems) > 0 {
		a.reportRecipeProblems(problems)
		return recipe.Recipe{}, false
	}
	return imageRecipe, true
}

func (a *App) reportRecipeProblems(problems []string) {
	for _, problem := range problems {
		a.stderrf("%s: %s\n", recipeFileName, problem)
	}
}
