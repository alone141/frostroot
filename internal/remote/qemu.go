package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"frostroot/internal/vm"
)

// The guest's side of a build: who logs in, where the binary goes, and
// where the files the build reads land. The guest is a single-purpose
// machine thrown away after every build, and the build runs as root in it
// (the spec's "The build runs as root").
const (
	guestLoginUser = "root"
	// guestUserName is the user guest/frostroot.toml makes, whose
	// first-boot password prompt a credential answers.
	guestUserName = "builder"
	// guestBinary is where the Linux frostroot is put.
	guestBinary = "/root/frostroot"
	// guestInputRoot holds the recipe directory and, beside it, the
	// directory of --ca-bundle's file, which guestCABundleArg names
	// relative to the recipe directory.
	guestInputRoot = "/root/in"
)

// guestDirPaths are the guest's directories GuestDir names.
var guestDirPaths = map[GuestDir]string{
	GuestRecipeDir: path.Join(guestInputRoot, "recipe"),
	GuestTrustDir:  path.Join(guestInputRoot, "trust"),
}

// installScript is what InstallBinary runs: the binary arrives on standard
// input, goes to a file of its own and takes its name only once whole, and
// its SHA-256 is printed. Every value in it is a constant of this package.
var installScript = fmt.Sprintf("set -e; umask 077; cat > %[1]s.part; chmod 0700 %[1]s.part; mv %[1]s.part %[1]s; sha256sum %[1]s", guestBinary)

// Each command the launcher runs in the guest has a file of its own, named
// for that run, holding its process ID. commandWrapper writes the file
// named by its first argument and then becomes the command, so that the ID
// is the command's own; interruptScript sends that process SIGINT, as a
// Ctrl-C would on Linux. sshd sends no signal to a root session (see
// Command.Interrupt), so this is how a Ctrl-C on Windows reaches the build
// in the guest.
//
// A file per run means an interrupt never reads the ID of a command that
// ended before. One sent before the wrapper has written the file fails,
// and Run sends it again until it succeeds. The file's path reaches both
// scripts as an argument, which commandLine quotes, never as their text.
const (
	commandPIDPrefix = "/run/frostroot-command-"
	commandWrapper   = `echo $$ > "$1" && shift && exec "$@"`
	interruptScript  = `test -s "$1" && kill -INT "$(cat "$1")"`
)

// interruptible returns args run so that interruptScript interrupts them,
// with a process ID file no other command has.
func interruptible(args []string) Command {
	// rand.Text is letters and digits only, so the name holds nothing a
	// shell would read as more than a name, quoted or not.
	pidFile := commandPIDPrefix + rand.Text() + ".pid"
	return Command{
		Args:      append([]string{"sh", "-c", commandWrapper, "frostroot-command", pidFile}, args...),
		Interrupt: []string{"sh", "-c", interruptScript, "frostroot-interrupt", pidFile},
	}
}

// run runs args in the guest, interruptible, with the given streams.
func (g *qemuGuest) run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	command := interruptible(args)
	command.Stdin, command.Stdout, command.Stderr = stdin, stdout, stderr
	return g.client.Run(ctx, command)
}

// maxChecksumOutputBytes bounds what is kept of sha256sum's output.
const maxChecksumOutputBytes = 4 << 10

// maxGuestErrorBytes bounds what is kept of a guest command's standard
// error for an error message.
const maxGuestErrorBytes = 4 << 10

// QEMUBackend runs the guest in QEMU on this machine: the pinned guest
// image, read-only under a fresh overlay, reached over SSH on a forwarded
// loopback port.
type QEMUBackend struct {
	// Finder finds QEMU; its zero value looks at the real environment.
	Finder vm.Finder
	// Preparer makes each boot's overlay and keys; its zero value is the
	// real one.
	Preparer vm.Preparer
	// Image is the pinned guest image, which GuestDir holds.
	Image GuestImage
	// GuestDir is where guest fetch put the image.
	GuestDir string
	// WorkRoot is where each boot's overlay and keys go, in a directory of
	// their own that is removed when the guest stops.
	WorkRoot string
	// Resources are the guest's memory, processors and boot timeout.
	Resources Resources
	// FreeSpace returns the bytes free to this user on the disk that holds
	// a directory; nil means the system's answer.
	FreeSpace func(dir string) (int64, error)

	// qemu and imagePath are what CheckHost found, for StartGuest.
	qemu      vm.QEMU
	imagePath string
}

// CheckHost finds QEMU, checks the guest image against its pin, and checks
// that WorkRoot's disk has needBytes free.
func (b *QEMUBackend) CheckHost(ctx context.Context, needBytes int64) error {
	qemu, err := b.Finder.Find(ctx)
	if err != nil {
		return err
	}
	if err := b.Image.check(); err != nil {
		return fmt.Errorf("%w: %w", ErrNoGuest, err)
	}
	present, err := guestPresent(ctx, b.Image, b.GuestDir)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %w", ErrNoGuest, err)
	}
	if !present.AlreadyThere {
		if present.Replaced {
			return fmt.Errorf("%w: %s is not the image this frostroot pins; run frostroot guest fetch", ErrNoGuest, present.Path)
		}
		return fmt.Errorf("%w: no %s; run frostroot guest fetch", ErrNoGuest, present.Path)
	}
	if b.WorkRoot == "" {
		return fmt.Errorf("%w: no directory for the guest's overlay", ErrNoRoom)
	}
	if err := os.MkdirAll(b.WorkRoot, 0o755); err != nil {
		return fmt.Errorf("%w: %w", ErrNoRoom, err)
	}
	freeSpace := b.FreeSpace
	if freeSpace == nil {
		freeSpace = diskFreeBytes
	}
	// A disk whose free space cannot be read is tried all the same: one
	// that fills up fails the build, and the overlay goes with it.
	if free, err := freeSpace(b.WorkRoot); err == nil && free < needBytes {
		return fmt.Errorf("%w: %s free in %s, and a build needs %s there; free some, or point %s at a larger disk",
			ErrNoRoom, formatGuestBytes(free), b.WorkRoot, formatGuestBytes(needBytes), workRootHint)
	}
	b.qemu, b.imagePath = qemu, present.Path
	return nil
}

// workRootHint says how to move the work root.
const workRootHint = "XDG_CACHE_HOME"

// GuestWorkRoot returns where each boot's overlay and keys go: beside the
// guest image's directory, in the same cache, as "vm". It returns "" when
// GuestImageDir does.
func GuestWorkRoot(getenv func(string) string, goos string) string {
	return besideGuestDir(getenv, goos, "vm")
}

// GuestLogRoot returns where a failed build's logs come back, each build's
// in a directory of its own: beside the guest image's directory, as
// "logs". It returns "" when GuestImageDir does.
func GuestLogRoot(getenv func(string) string, goos string) string {
	return besideGuestDir(getenv, goos, "logs")
}

// besideGuestDir returns the directory name beside GuestImageDir.
func besideGuestDir(getenv func(string) string, goos, name string) string {
	guestDir := GuestImageDir(getenv, goos)
	if guestDir == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(guestDir), name)
}

// StartGuest makes a boot's overlay and keys, starts QEMU and connects to
// the guest. On failure QEMU has ended and the boot's files are removed.
func (b *QEMUBackend) StartGuest(ctx context.Context) (GuestSession, error) {
	if b.imagePath == "" {
		return nil, errors.New("the host was not checked before the guest was started")
	}
	workspace, err := b.Preparer.Prepare(ctx, b.qemu, vm.Guest{Image: b.imagePath, UserName: guestUserName}, b.WorkRoot)
	if err != nil {
		return nil, err
	}
	var client *Client
	machine, err := vm.Start(ctx, vm.Launch{
		Program: b.qemu.System,
		Spec:    workspace.Spec(b.qemu, b.Resources.MemoryMiB, b.Resources.Processors),
		Connect: func(connectCtx context.Context, port int) error {
			connected, err := Dial(connectCtx, Config{
				Port:        port,
				User:        guestLoginUser,
				ClientKey:   workspace.ClientKey,
				HostKey:     workspace.HostKey,
				BootTimeout: b.Resources.BootTimeout,
			})
			client = connected
			return err
		},
	})
	if err != nil {
		// The console goes with the workspace, and it is the one account
		// of a guest that never answered: where its boot stopped.
		if console := readConsoleTail(workspace.SerialLog); len(console) > 0 {
			err = &BootError{Err: err, Console: console}
		}
		// QEMU has ended, so Windows lets the overlay go.
		if removeErr := workspace.Remove(); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("removing %s: %w", workspace.Directory, removeErr))
		}
		return nil, err
	}
	return &qemuGuest{client: client, machine: machine, workspace: workspace}, nil
}

// maxBootConsoleBytes is how much of the end of a guest's console a
// BootError keeps: the boot's last screens, far more than where it stopped
// needs.
const maxBootConsoleBytes = 256 << 10

// readConsoleTail returns the last maxBootConsoleBytes of the console log
// at filePath, or nothing when there is none to read.
func readConsoleTail(filePath string) []byte {
	file, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }() // read only
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	if info.Size() > maxBootConsoleBytes {
		if _, err := file.Seek(info.Size()-maxBootConsoleBytes, io.SeekStart); err != nil {
			return nil
		}
	}
	console, err := io.ReadAll(io.LimitReader(file, maxBootConsoleBytes))
	if err != nil {
		return nil
	}
	return console
}

// qemuGuest is a guest running in QEMU, reached over SSH.
type qemuGuest struct {
	client    *Client
	machine   *vm.Machine
	workspace *vm.Workspace

	stopOnce sync.Once
	kept     string
	stopErr  error
}

func (g *qemuGuest) InstallBinary(ctx context.Context, binary io.Reader) (string, error) {
	stdout := newTail(maxChecksumOutputBytes)
	stderr := newTail(maxGuestErrorBytes)
	status, err := g.run(ctx, []string{"sh", "-c", installScript}, binary, stdout, stderr)
	if err != nil {
		return "", err
	}
	if status != 0 {
		return "", guestCommandError("writing the binary", status, stderr)
	}
	checksum, _, _ := strings.Cut(stdout.String(), " ")
	return checksum, nil
}

func (g *qemuGuest) SendFiles(ctx context.Context, into GuestDir, stream io.Reader) error {
	directory, ok := guestDirPaths[into]
	if !ok {
		return fmt.Errorf("no guest directory %d", into)
	}
	stderr := newTail(maxGuestErrorBytes)
	status, err := g.run(ctx, []string{guestBinary, "guest", "receive", directory}, stream, nil, stderr)
	if err != nil {
		return err
	}
	if status != 0 {
		return guestCommandError("guest receive", status, stderr)
	}
	return nil
}

// Build runs the build in the recipe directory with env, which takes the
// variables as arguments: sshd refuses SSH's own environment requests, and
// nothing reads the build's standard input. Its standard output, the
// summary a Linux build prints, is the host's to say in its own words.
func (g *qemuGuest) Build(ctx context.Context, args []string, environment []Variable, stderr io.Writer) (int, error) {
	command := []string{"env", "-C", guestDirPaths[GuestRecipeDir]}
	for _, variable := range environment {
		command = append(command, variable.Name+"="+variable.Value)
	}
	command = append(command, guestBinary)
	command = append(command, args...)
	return g.run(ctx, command, nil, io.Discard, stderr)
}

func (g *qemuGuest) FetchOutputs(ctx context.Context, stream io.Writer) error {
	return g.send(ctx, stream, guestDirPaths[GuestRecipeDir])
}

func (g *qemuGuest) FetchLogs(ctx context.Context, stream io.Writer) error {
	return g.send(ctx, stream, "--logs")
}

// send runs guest send with argument, its standard output to stream.
func (g *qemuGuest) send(ctx context.Context, stream io.Writer, argument string) error {
	stderr := newTail(maxGuestErrorBytes)
	status, err := g.run(ctx, []string{guestBinary, "guest", "send", argument}, nil, stream, stderr)
	if err != nil {
		return err
	}
	if status != 0 {
		return guestCommandError("guest send", status, stderr)
	}
	return nil
}

func (g *qemuGuest) Abandon() {
	_ = g.machine.Kill() // QEMU ends either way; Stop reports what is left
	_ = g.client.Close() // the connection went with QEMU
}

// Stop asks the guest to power off, ends QEMU when it has not by the time
// ctx is done, and then removes the boot's files; QEMU must have ended
// first, since Windows deletes no file a running program holds open.
func (g *qemuGuest) Stop(ctx context.Context, options StopOptions) (string, error) {
	g.stopOnce.Do(func() {
		var problems []error
		powerOff := func(powerCtx context.Context) error {
			// The connection ends as the guest powers off, so the command's
			// own result says nothing.
			_, err := g.client.Run(powerCtx, Command{Args: []string{"systemctl", "poweroff"}})
			if err != nil && !errors.Is(err, ErrConnectionLost) {
				return err
			}
			return nil
		}
		if err := g.machine.Stop(ctx, powerOff); err != nil {
			problems = append(problems, err)
		}
		_ = g.client.Close() // the guest is gone; nothing is lost
		if options.ConsoleDir != "" {
			// Best effort: the console is evidence, not a result.
			_ = moveFile(g.workspace.SerialLog, filepath.Join(options.ConsoleDir, filepath.Base(g.workspace.SerialLog)))
		}
		if options.KeepWorkspace {
			// The overlay stays; the keys go, the guest's host key among them.
			for _, credential := range g.workspace.Credentials {
				if err := os.Remove(credential); err != nil && !errors.Is(err, os.ErrNotExist) {
					problems = append(problems, err)
				}
			}
			g.kept = g.workspace.Directory
		} else if err := g.workspace.Remove(); err != nil {
			problems = append(problems, fmt.Errorf("removing %s: %w", g.workspace.Directory, err))
		}
		g.stopErr = errors.Join(problems...)
	})
	return g.kept, g.stopErr
}

// moveFile moves the file at source to destination, by a rename or else a
// copy and a removal.
func moveFile(source, destination string) error {
	if err := os.Rename(source, destination); err == nil {
		return nil
	}
	content, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if err := os.WriteFile(destination, content, 0o644); err != nil {
		return err
	}
	return os.Remove(source)
}

// guestCommandError says that a command in the guest exited with status,
// with the last line of what it wrote to its standard error.
func guestCommandError(what string, status int, stderr *tail) error {
	if last := lastLine(strings.TrimSpace(stderr.String())); last != "" {
		return fmt.Errorf("%s in the guest exited with status %d: %s", what, status, last)
	}
	return fmt.Errorf("%s in the guest exited with status %d", what, status)
}

// tail is an io.Writer that keeps only the last capacity bytes written to
// it. It is safe for one writer and readers that read after the writer is
// done.
type tail struct {
	capacity int
	kept     []byte
}

func newTail(capacity int) *tail { return &tail{capacity: capacity} }

func (t *tail) Write(data []byte) (int, error) {
	t.kept = append(t.kept, data...)
	if excess := len(t.kept) - t.capacity; excess > 0 {
		t.kept = append([]byte(nil), t.kept[excess:]...)
	}
	return len(data), nil
}

func (t *tail) String() string { return string(bytes.Clone(t.kept)) }

// lastLine returns the last line of text.
func lastLine(text string) string {
	return text[strings.LastIndexByte(text, '\n')+1:]
}
