// Package cli implements the frostroot command line: init, edit, capture,
// validate, build, vendor, import, guest, gui and version.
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
	"strings"
	"time"

	"frostroot/internal/builder"
	"frostroot/internal/form"
	"frostroot/internal/pki"
	"frostroot/internal/pool"
	"frostroot/internal/recipe"
	"frostroot/internal/remote"
	"frostroot/internal/sources"
	"frostroot/internal/tui"
	"frostroot/internal/wingui"
)

// readCABundle reads the file --ca-bundle named, or returns nil when the
// flag was not given. A bundle that is not certificates is reported before
// the work starts rather than at the first fetch, by an error wrapping
// errCABundle.
func readCABundle(path string) ([]byte, error) {
	if path == "" {
		return nil, nil
	}
	bundle, err := pki.ReadBundle(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errCABundle, err)
	}
	return bundle, nil
}

// trustPool returns the host's root certificates with the recipe's
// certificate authorities, extraPEM, and the --ca-bundle file's added, or
// nil for the host's alone. Its errors are the person's to fix.
func trustPool(extraPEM []byte, caBundlePath string) (*x509.CertPool, error) {
	bundle, err := readCABundle(caBundlePath)
	if err != nil {
		return nil, err
	}
	if len(extraPEM) == 0 && len(bundle) == 0 {
		return nil, nil // the host's own store, which is what a fetch uses anyway
	}
	trusted, err := pki.SystemPoolWith(append(append([]byte(nil), extraPEM...), bundle...))
	if err != nil {
		return nil, fixable(err)
	}
	return trusted, nil
}

// printedTrustPool is trustPool for a command that prints its refusal
// itself: ok is false once it has.
func (a *App) printedTrustPool(extraPEM []byte, caBundlePath string) (*x509.CertPool, bool) {
	trusted, err := trustPool(extraPEM, caBundlePath)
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
	// Known whoever made the client: a pool is given only when --ca-bundle
	// or the recipe's [certificates] added an authority to the host's.
	a.keyClientAddedAuthorities = rootCAs != nil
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
	// windowsTimezone names this Windows machine's timezone, which the
	// form's default is on Windows, and is asked only where GOOS is
	// windows. It is the registry's only when ReadFile is the real one
	// too: a test that gave the form a host of its own with ReadFile gets
	// no timezone from the machine running it, on Windows as on Linux.
	// Tests name their own.
	windowsTimezone func() (string, error)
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
	// keyClientAddedAuthorities is true when the key client verifies
	// against more than the host's own roots: an authority of --ca-bundle
	// or of the recipe's [certificates], which can answer as any host.
	keyClientAddedAuthorities bool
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
	// now is the clock import times its steps by; nil means time.Now.
	now func() time.Time
	// unpackTicks says when import says again that Windows is still
	// unpacking, and stop ends it; nil means every unpackNoteInterval.
	// Tests tick themselves.
	unpackTicks func() (ticks <-chan time.Time, stop func())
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
	// windowsRoots reads the authorities this Windows machine trusts, which
	// build on Windows hands its guest; nil means Windows' ROOT stores.
	// Tests name their own.
	windowsRoots func() ([]*x509.Certificate, error)
	// linuxBinaryPin is the Linux frostroot's SHA-256 build on Windows
	// checks; "" means the one the release compiled in. Tests pin their
	// own.
	linuxBinaryPin string
	// openBrowser opens the default browser at a URL, for gui; nil means
	// the system's own way. Tests record the URL instead.
	openBrowser func(url string) error
	// browserHost is where gui looks for the Edge or Chrome its window
	// opens in; nil means this machine. Tests name their own browsers.
	browserHost *browserHost
	// startWindow starts that browser with its arguments and does not wait
	// for it; nil means starting it as a process. Tests record it.
	startWindow func(program string, args ...string) error
	// probeGui reports whether a gui server answers at a URL with its
	// token; nil means asking it over the loopback. Tests answer it.
	probeGui func(ctx context.Context, url string) bool
	// console is the console frostroot was started with, which tells a
	// double-click from a shell; nil means this process's own. Tests fake
	// it.
	console console
	// openWindowHost opens frostroot's own window and returns when it is
	// closed; nil means wingui.Run. Tests record what it was given.
	openWindowHost func(options wingui.RunOptions) (alreadyRunning bool, err error)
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
		if a.windowsTimezone == nil {
			a.windowsTimezone = windowsTimezoneName
		}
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
	if a.now == nil {
		a.now = time.Now
	}
	if a.unpackTicks == nil {
		a.unpackTicks = func() (<-chan time.Time, func()) {
			ticker := time.NewTicker(unpackNoteInterval)
			return ticker.C, ticker.Stop
		}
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
  import     register a tarball as a WSL distribution, as wsl --import does,
             and where it is missing (the Windows binary)
  guest      guest fetch downloads the pinned Linux guest image that build
             on Windows runs in
  gui        open frostroot in a window of its own, served on this machine's
             loopback
  window     open frostroot in a window of Windows' own, with no browser
             (the Windows binary)
  version    print the version

init, edit, capture, build and vendor show a full-screen interface in a terminal
and plain lines otherwise; --plain asks for the lines. Run "frostroot <command> -h"
for a command's flags. On Windows, frostroot.exe double-clicked in Explorer runs
window, and closes the console window Windows opened for it.
`

// Run executes the command named by args[0] and returns the process exit
// code: 0 success, 1 user error, 2 build or download error, 130 interrupted.
func (a *App) Run(args []string) int {
	a.withDefaults()
	if len(args) == 0 {
		started := a.console
		if started == nil {
			started = systemConsole()
		}
		// Decided before anything is printed: a double-click in Explorer
		// opens the GUI instead of flashing a console with the usage.
		if doubleClicked(args, started.ProcessCount()) {
			if a.doubleClickOpensWindow() {
				return a.runDoubleClickedCommand(started, a.runWindow, "window", nil)
			}
			return a.runDoubleClicked(started, nil)
		}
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
	case "gui":
		return a.runGui(commandArgs)
	case "window":
		// A console Windows made for this process alone, as it does for a
		// shortcut or Start-Process, is freed as a double-click frees it:
		// otherwise it stays open beside the window, and on the taskbar
		// with Windows' generic icon, since frostroot.exe carries none.
		started := a.console
		if started == nil {
			started = systemConsole()
		}
		if started.ProcessCount() == 1 {
			return a.runDoubleClickedCommand(started, a.runWindow, "window", commandArgs)
		}
		return a.runWindow(commandArgs)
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

// recipeError is a recipe a command cannot work from: one that is missing
// or does not load, or one that loads and has problems, one line each.
type recipeError struct {
	dir      string   // the recipe directory
	err      error    // why it did not load; os.ErrNotExist for none there
	problems []string // what is wrong with one that loaded
}

func (e *recipeError) Error() string {
	switch {
	case len(e.problems) > 0:
		return strings.Join(e.problems, "; ")
	case errors.Is(e.err, os.ErrNotExist):
		return fmt.Sprintf("no %s in %s; create one with: frostroot init", recipeFileName, e.dir)
	}
	return e.err.Error()
}

func (e *recipeError) Unwrap() error { return e.err }

// readRecipe loads the recipe and checks its fields, and with requireFiles
// that every source key and certificate file is in place too. edit
// requires none, since it fetches missing keys after the form. Its error
// is a *recipeError.
func (a *App) readRecipe(requireFiles bool) (recipe.Recipe, error) {
	recipePath := filepath.Join(a.RecipeDir, recipeFileName)
	imageRecipe, err := recipe.Load(recipePath)
	if err != nil {
		return recipe.Recipe{}, &recipeError{dir: a.RecipeDir, err: err}
	}
	if problems := recipe.Validate(imageRecipe); len(problems) > 0 {
		return recipe.Recipe{}, &recipeError{dir: a.RecipeDir, problems: problems}
	}
	if !requireFiles {
		return imageRecipe, nil
	}
	problems := recipe.CheckSourceKeys(a.RecipeDir, imageRecipe.Sources)
	if len(problems) > 0 {
		problems = append(problems, "frostroot edit fetches the keys of the sources it knows; for others, save the source's public key at the path the recipe names")
	}
	problems = append(problems, recipe.CheckCertificateFiles(a.RecipeDir, imageRecipe.CertificatePaths())...)
	if len(problems) > 0 {
		return recipe.Recipe{}, &recipeError{dir: a.RecipeDir, problems: problems}
	}
	return imageRecipe, nil
}

// loadValidatedRecipe is readRecipe without requiring files, for a command
// that prints its refusal itself: ok is false once it has.
func (a *App) loadValidatedRecipe() (imageRecipe recipe.Recipe, ok bool) {
	return a.printedRecipe(a.readRecipe(false))
}

// loadRecipe is readRecipe requiring every file, for a command that prints
// its refusal itself: ok is false once it has, and the command should stop
// with exitUserError.
func (a *App) loadRecipe() (imageRecipe recipe.Recipe, ok bool) {
	return a.printedRecipe(a.readRecipe(true))
}

// printedRecipe prints readRecipe's refusal, if any.
func (a *App) printedRecipe(imageRecipe recipe.Recipe, err error) (recipe.Recipe, bool) {
	if err != nil {
		a.reportRecipeError(err)
		return recipe.Recipe{}, false
	}
	return imageRecipe, true
}

// reportRecipeError prints why the recipe cannot be worked from: each
// problem on a line of its own, or why it did not load.
func (a *App) reportRecipeError(err error) {
	var problemsErr *recipeError
	if errors.As(err, &problemsErr) && len(problemsErr.problems) > 0 {
		a.reportRecipeProblems(problemsErr.problems)
		return
	}
	a.stderrf("frostroot: %v\n", err)
}

func (a *App) reportRecipeProblems(problems []string) {
	for _, problem := range problems {
		a.stderrf("%s: %s\n", recipeFileName, problem)
	}
}
