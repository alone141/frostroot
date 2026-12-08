package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"frostroot/internal/builder"
	"frostroot/internal/distro"
	"frostroot/internal/export"
	"frostroot/internal/recipe"
	"frostroot/internal/transfer"
)

// guestUsageText is printed for receive's and send's help and misuse only:
// they are what the Windows launcher runs inside the build guest, not
// commands for a person, so neither the usage text of frostroot nor guest's
// own names them. guest fetch, which is a person's, has guestFetchUsageText.
const guestUsageText = `usage: frostroot guest receive [--max-file-size BYTES] [--max-total-size BYTES] DIR
       frostroot guest send DIR
       frostroot guest send --logs
       frostroot guest build [build's flags]

What the Windows launcher runs inside its Linux build guest, over SSH, to
move files in and out without a shell, and to build. Linux only.

receive reads from standard input the names it may receive, one per line,
then an empty line, then a set of files in frostroot's transfer framing, and
writes each file into DIR, which it makes if it is missing. A name not in the
list, a file over a cap, a checksum that does not match or a stream cut short
fails it (exit 2); the files that landed before stay.

send writes to standard output the lock and the output of the build that
finished in the recipe directory DIR: frostroot.lock, then
dist/<name>-<distro>-<release>-amd64.tar.gz, or a disk recipe's .img.
send --logs writes instead the logs a failed build kept: those in the one
work directory under the work root, named relative to it, or none when the
build failed before it made one. A work root holding more than one work
directory is refused.

build is frostroot build, with the same flags, words and exit codes, and
after a failure one more line on standard error that tells the launcher its
kind: "frostroot guest build: failure " and a JSON object, whose "kind" is
the failure's kind as the GUI names it, and for a package no repository has
or an archive apt could not reach, "missing" and "explanation" too. The
launcher reads that line in place of relaying it.

`

// The caps receive puts on what it is sent, unless its flags say others. The
// guest's disk is 40 GiB, and the build needs most of it: these leave room
// for the largest vendored pool and recipe directory the project has seen,
// and refuse a stream that would fill the disk before the build starts.
const (
	defaultGuestMaxFileSize  = 4 << 30
	defaultGuestMaxTotalSize = 16 << 30
)

// maxGuestNames bounds how many names receive reads before the set, which
// bounds what it allocates for them.
const maxGuestNames = 1 << 16

// guestNamesBufferSize is the reader receive reads the names and the set
// through. It holds a whole line, so a line longer than a name may be is
// found without reading it to its end.
const guestNamesBufferSize = 64 << 10

// errGuestNames is wrapped by every error about the names that come before
// the set.
var errGuestNames = errors.New("malformed list of names")

func (a *App) runGuest(args []string) int {
	if len(args) == 0 {
		a.stderrf("frostroot guest: want fetch\n\n%s", guestFetchUsageText)
		return exitUserError
	}
	subcommand, subcommandArgs := args[0], args[1:]
	switch subcommand {
	case "fetch":
		return a.runGuestFetch(subcommandArgs)
	case "receive":
		return a.runGuestReceive(subcommandArgs)
	case "send":
		return a.runGuestSend(subcommandArgs)
	case "build":
		if a.refuseGuestOffLinux("build") {
			return exitUserError
		}
		return a.runBuildCommand(subcommandArgs, true)
	case "help", "-h", "--help":
		a.stdoutf("%s", guestFetchUsageText)
		return exitSuccess
	default:
		a.stderrf("frostroot guest: unknown command %q\n\n%s", subcommand, guestFetchUsageText)
		return exitUserError
	}
}

// refuseGuestOffLinux says that a guest command runs only in the Linux
// guest, and reports whether it did. The check is per command, not for
// guest as a whole, so that a guest command meant for Windows can join them.
func (a *App) refuseGuestOffLinux(command string) bool {
	if a.GOOS == "linux" {
		return false
	}
	a.stderrf("frostroot guest %s: runs inside the Linux build guest that frostroot.exe starts, not on %s\n", command, a.GOOS)
	return true
}

func (a *App) runGuestReceive(args []string) int {
	flags := a.newFlagSet("guest receive", guestUsageText)
	maxFileSize := flags.Int64("max-file-size", defaultGuestMaxFileSize, "refuse a file of more than `BYTES`")
	maxTotalSize := flags.Int64("max-total-size", defaultGuestMaxTotalSize, "refuse a set of more than `BYTES` in all")
	if err := flags.Parse(args); err != nil {
		return flagParseExitCode(err)
	}
	if flags.NArg() != 1 {
		a.stderrf("frostroot guest receive: want DIR, got %d arguments\n", flags.NArg())
		flags.Usage()
		return exitUserError
	}
	if *maxFileSize < 0 || *maxTotalSize < 0 {
		a.stderrf("frostroot guest receive: a cap cannot be negative\n")
		return exitUserError
	}
	if a.refuseGuestOffLinux("receive") {
		return exitUserError
	}
	directory := flags.Arg(0)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		a.stderrf("frostroot guest receive: %v\n", err)
		return exitUserError
	}
	ctx, stopSignalHandling := a.notifyInterrupt()
	defer stopSignalHandling()
	// The names come on standard input, not as arguments: they are the
	// paths a recipe and a lock name, and none of those may become part of
	// the command line the launcher runs. The set follows them on the same
	// reader, so nothing read ahead is lost.
	input := bufio.NewReaderSize(a.Stdin, guestNamesBufferSize)
	names, err := readGuestNames(input)
	if err != nil {
		a.stderrf("frostroot guest receive: %v\n", err)
		return exitBuildFailed
	}
	landed, err := transfer.Receive(ctx, input, transfer.ReceiveOptions{
		Directory:    directory,
		Names:        names,
		MaxFileSize:  *maxFileSize,
		MaxTotalSize: *maxTotalSize,
	})
	if err != nil {
		return a.reportGuestTransferFailure(ctx, "receive", err, len(landed), directory)
	}
	return exitSuccess
}

// readGuestNames reads the names receive may receive from the start of
// input: one per line, ended by an empty line. What makes a name safe is
// transfer.Receive's to check, as it does for every name it is given.
func readGuestNames(input *bufio.Reader) ([]string, error) {
	var names []string
	for {
		line, err := input.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) || len(line) > transfer.MaxNameLength+1 {
			return nil, fmt.Errorf("%w: a name of more than the %d bytes a name may have", errGuestNames, transfer.MaxNameLength)
		}
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%w: it ends before the empty line that ends it", errGuestNames)
		}
		if err != nil {
			return nil, fmt.Errorf("reading the names: %w", err)
		}
		name := strings.TrimSuffix(string(line), "\n")
		if name == "" {
			return names, nil
		}
		if len(names) == maxGuestNames {
			return nil, fmt.Errorf("%w: more than %d names", errGuestNames, maxGuestNames)
		}
		names = append(names, name)
	}
}

func (a *App) runGuestSend(args []string) int {
	flags := a.newFlagSet("guest send", guestUsageText)
	logs := flags.Bool("logs", false, "send the logs of a failed build instead of its output")
	if err := flags.Parse(args); err != nil {
		return flagParseExitCode(err)
	}
	switch {
	case *logs && flags.NArg() != 0:
		a.stderrf("frostroot guest send: --logs takes no DIR: the logs are in the work directory\n")
		flags.Usage()
		return exitUserError
	case !*logs && flags.NArg() != 1:
		a.stderrf("frostroot guest send: want DIR, got %d arguments\n", flags.NArg())
		flags.Usage()
		return exitUserError
	}
	if a.refuseGuestOffLinux("send") {
		return exitUserError
	}
	var directory string
	var names []string
	var ok bool
	if *logs {
		directory, names, ok = a.guestLogs()
	} else {
		directory = flags.Arg(0)
		names, ok = a.guestOutputs(directory)
	}
	if !ok {
		return exitUserError
	}
	ctx, stopSignalHandling := a.notifyInterrupt()
	defer stopSignalHandling()
	if _, err := transfer.Send(ctx, a.Stdout, directory, names); err != nil {
		return a.reportGuestTransferFailure(ctx, "send", err, 0, "")
	}
	return exitSuccess
}

// guestOutputs returns what send sends from the recipe directory of a
// finished build: the lock, then the tarball or the disk image. Each must be
// there before anything is written, so that a build that did not finish is
// refused with nothing on standard output. An offline build wrote no lock,
// but read one, which goes back all the same: the launcher takes the same
// set whichever way the build ran.
func (a *App) guestOutputs(recipeDir string) ([]string, bool) {
	imageRecipe, err := recipe.Load(filepath.Join(recipeDir, recipeFileName))
	if err != nil {
		a.stderrf("frostroot guest send: %v\n", err)
		return nil, false
	}
	if problems := recipe.Validate(imageRecipe); len(problems) > 0 {
		a.reportRecipeProblems(problems)
		return nil, false
	}
	names, err := guestOutputNames(imageRecipe)
	if err != nil { // unreachable after validation, but never ignore an error
		a.stderrf("frostroot guest send: %v\n", err)
		return nil, false
	}
	for _, name := range names {
		info, err := os.Stat(filepath.Join(recipeDir, filepath.FromSlash(name)))
		if err != nil {
			a.stderrf("frostroot guest send: no finished build in %s: %v\n", recipeDir, err)
			return nil, false
		}
		if !info.Mode().IsRegular() {
			a.stderrf("frostroot guest send: %s in %s is not a file\n", name, recipeDir)
			return nil, false
		}
	}
	return names, true
}

// guestOutputNames returns the names of what a finished build of
// imageRecipe leaves in its recipe directory, slash-separated as a transfer
// names them: the lock, then the tarball or the disk image.
func guestOutputNames(imageRecipe recipe.Recipe) ([]string, error) {
	family, err := distro.FamilyOf(imageRecipe.Image.Distro)
	if err != nil {
		return nil, err
	}
	image := imageRecipe.Image
	outputPath := export.TarballRelPath(image.Name, string(family), image.Release, image.Arch)
	if imageRecipe.Target() == recipe.TargetDisk {
		outputPath = export.ImageRelPath(image.Name, string(family), image.Release, image.Arch)
	}
	return []string{builder.LockFileName, filepath.ToSlash(outputPath)}, nil
}

// guestLogs returns the work directory of the one build that ran in the
// guest and the logs in it, or no names when no build made a work
// directory. More than one work directory means the guest is not the fresh
// one the launcher starts for every build, whose logs could be any build's,
// and is refused.
func (a *App) guestLogs() (string, []string, bool) {
	workRoot, err := builder.WorkRoot(a.Getenv, os.Getuid())
	if err != nil {
		a.stderrf("frostroot guest send: %v\n", err)
		return "", nil, false
	}
	entries, err := os.ReadDir(workRoot)
	if errors.Is(err, os.ErrNotExist) {
		return workRoot, nil, true
	}
	if err != nil {
		a.stderrf("frostroot guest send: %v\n", err)
		return "", nil, false
	}
	var buildDirs []string
	for _, entry := range entries {
		if matched, _ := filepath.Match(builder.BuildDirPattern, entry.Name()); matched && entry.IsDir() {
			buildDirs = append(buildDirs, filepath.Join(workRoot, entry.Name()))
		}
	}
	if len(buildDirs) == 0 {
		return workRoot, nil, true
	}
	if len(buildDirs) > 1 {
		a.stderrf("frostroot guest send: %d work directories under %s, where one build ran one: %s\n", len(buildDirs), workRoot, strings.Join(buildDirs, ", "))
		return "", nil, false
	}
	var names []string
	for _, name := range builder.LogNames() {
		info, err := os.Lstat(filepath.Join(buildDirs[0], filepath.FromSlash(name)))
		if err == nil && info.Mode().IsRegular() {
			names = append(names, name)
		}
	}
	return buildDirs[0], names, true
}

// reportGuestTransferFailure explains a receive or send that failed once
// the stream had started, and returns its exit code. Whatever the stream
// was refused for, it is not something a person fixes in a recipe or a
// flag: the stream came from frostroot at the other end, or the connection
// carrying it failed, which the spec counts as a failed build (exit 2), as
// it does a file that comes back with another checksum.
func (a *App) reportGuestTransferFailure(ctx context.Context, command string, err error, landedCount int, directory string) int {
	if errors.Is(err, context.Canceled) || ctx.Err() != nil {
		a.stderrf("frostroot guest %s: interrupted\n", command)
		return exitInterrupted
	}
	a.stderrf("frostroot guest %s: %v\n", command, err)
	if landedCount > 0 {
		a.stderrf("frostroot guest %s: %d files received before it stay in %s\n", command, landedCount, directory)
	}
	return exitBuildFailed
}

// flagParseExitCode is the exit code for a flag set's Parse error: success
// for -h, which printed the usage, and a user error otherwise.
func flagParseExitCode(err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return exitSuccess
	}
	return exitUserError
}
