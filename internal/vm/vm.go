// Package vm finds QEMU and runs the build guest in it: a frostroot disk
// image, read-only under a fresh overlay, reached over one loopback port
// forwarded to the guest's SSH server. It knows QEMU's command line and
// its programs, not what runs in the guest: the session is the caller's,
// and reaches this package only as functions it passes in.
//
// The package imports no other frostroot package.
package vm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Errors for a host whose QEMU frostroot cannot use, which the user can
// fix. Compare with errors.Is.
var (
	// ErrNoQEMU means no usable QEMU was found where frostroot looks, or
	// the one found lacks a file a build needs.
	ErrNoQEMU = errors.New("QEMU not found")
	// ErrQEMUVersion means the QEMU found is outside the versions
	// frostroot was measured with, or does not say its version.
	ErrQEMUVersion = errors.New("QEMU version frostroot was not measured with")
)

// QEMUEnvironment names the directory that holds qemu-system-x86_64 and
// qemu-img. When it is set, frostroot looks nowhere else.
const QEMUEnvironment = "FROSTROOT_QEMU"

// The files a build needs from a QEMU installation, without the ".exe"
// that Windows' programs carry. The firmware is under share in the
// directory of the programs, which is where QEMU for Windows puts it.
const (
	systemProgram     = "qemu-system-x86_64"
	imageProgram      = "qemu-img"
	firmwareDirectory = "share"
	firmwareCode      = "edk2-x86_64-code.fd"
	firmwareVariables = "edk2-i386-vars.fd"
)

// versionTimeout bounds `--version`, which answers at once unless the
// program hangs; endpoint security scanning a first run is the slow case.
// versionOutputBytes bounds what is kept of its output.
const (
	versionTimeout     = 30 * time.Second
	versionOutputBytes = 64 << 10
)

// measuredQEMU are the oldest and the newest QEMU versions frostroot was
// measured with, both included. The spike of 2026-11-17 booted the guest
// and built in it with QEMU 11.1.0 for Windows, the only version it ran
// (docs/superpowers/specs/2026-11-16-frostroot-windows-builder.md, spikes
// 1 to 7); spike 12, the oldest version to support, waits on the owner.
// That QEMU was Stefan Weil's build; the zip's is frostroot's own build of
// the same version (qemupin.go), which the E2E workflow builds with.
// Widen it only for a version a person has run the windows-build scenario
// with, and keep the pinned version, the one the release zip carries,
// inside it.
var measuredQEMU = [2]Version{pinnedQEMU, pinnedQEMU}

// pinnedQEMU is qemuVersion, the version of the pinned QEMU (qemupin.go).
var pinnedQEMU = versionOf(qemuVersion)

// versionOf returns text, a version such as "11.1.0", as a Version. Only a
// mistake in this package's constants can give it another form, so that
// panics.
func versionOf(text string) Version {
	version, ok := parseVersion("QEMU emulator version " + text)
	if !ok {
		panic(fmt.Sprintf("vm: %q is not a QEMU version", text))
	}
	return version
}

// Version is a QEMU version, as `--version` says it.
type Version struct {
	Major, Minor, Patch int
}

// String returns the version as QEMU writes it, "11.1.0".
func (v Version) String() string {
	return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
}

// compare returns -1, 0 or 1 as v is older than, the same as or newer than
// other.
func (v Version) compare(other Version) int {
	for _, difference := range []int{v.Major - other.Major, v.Minor - other.Minor, v.Patch - other.Patch} {
		if difference < 0 {
			return -1
		}
		if difference > 0 {
			return 1
		}
	}
	return 0
}

// QEMU is a QEMU installation a build can use: absolute paths to its
// programs and to the firmware they boot the guest with.
type QEMU struct {
	// System is qemu-system-x86_64, which runs the guest.
	System string
	// Image is qemu-img, which makes the overlay.
	Image string
	// FirmwareCode is the UEFI firmware the guest boots from, read-only.
	FirmwareCode string
	// FirmwareVariables is the template of the firmware's variable store,
	// copied for each boot, since the firmware writes to it.
	FirmwareVariables string
	// Version is the version System says it is.
	Version Version
}

// Finder looks for QEMU. Its zero value looks at the real environment and
// file system; tests set the fields.
type Finder struct {
	// Getenv reads an environment variable; nil means os.Getenv.
	Getenv func(string) string
	// Stat describes a file; nil means os.Stat.
	Stat func(string) (fs.FileInfo, error)
	// Output runs a program and returns what it wrote to standard output;
	// nil means running it for real, for at most versionTimeout.
	Output func(ctx context.Context, program string, args ...string) ([]byte, error)
	// GOOS is the system the programs are named for, which decides
	// whether they end in ".exe"; empty means runtime.GOOS.
	GOOS string
	// BinaryDir is the directory of the running frostroot, whose qemu
	// directory is where a release zip puts QEMU. Empty means Find looks
	// beside no binary: the caller knows where it runs from, and Find does
	// not ask the process behind a test's back.
	BinaryDir string
}

// bundledDirectory is the directory beside the running binary that holds
// a QEMU shipped with frostroot.
const bundledDirectory = "qemu"

// Find returns the first QEMU among, in order, the directory
// FROSTROOT_QEMU names, the qemu directory beside the running binary, the
// directories on PATH and %ProgramFiles%\qemu, once it has checked that
// the directory holds qemu-img and the firmware too and that the version
// is one frostroot was measured with. When
// FROSTROOT_QEMU is set, it looks nowhere else: a variable the user set
// that names the wrong place is a mistake to report, not to work around.
// It returns an error wrapping ErrNoQEMU or ErrQEMUVersion, which the user
// can fix.
func (f Finder) Find(ctx context.Context) (QEMU, error) {
	getenv := f.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if directory := getenv(QEMUEnvironment); directory != "" {
		if !filepath.IsAbs(directory) {
			return QEMU{}, fmt.Errorf("%w: %s is %q, not an absolute path; set it to the directory that holds %s",
				ErrNoQEMU, QEMUEnvironment, directory, f.executable(systemProgram))
		}
		installation, err := f.installation(directory)
		if err != nil {
			return QEMU{}, fmt.Errorf("%w (named by %s)", err, QEMUEnvironment)
		}
		return f.checkVersion(ctx, installation)
	}
	var searched []string
	// A qemu directory beside the binary without the program is passed
	// over, as %ProgramFiles%\qemu is: a user may unzip only frostroot.
	if filepath.IsAbs(f.BinaryDir) {
		directory := filepath.Join(f.BinaryDir, bundledDirectory)
		if f.isFile(filepath.Join(directory, f.executable(systemProgram))) {
			installation, err := f.installation(directory)
			if err != nil {
				return QEMU{}, fmt.Errorf("%w (found beside frostroot)", err)
			}
			return f.checkVersion(ctx, installation)
		}
		searched = append(searched, directory)
	}
	searched = append(searched, "PATH")
	for _, directory := range filepath.SplitList(getenv("PATH")) {
		// A relative entry would find a program in whatever directory
		// frostroot runs from, which is not a QEMU anyone installed.
		if !filepath.IsAbs(directory) || !f.isFile(filepath.Join(directory, f.executable(systemProgram))) {
			continue
		}
		installation, err := f.installation(directory)
		if err != nil {
			return QEMU{}, fmt.Errorf("%w (found on PATH)", err)
		}
		return f.checkVersion(ctx, installation)
	}
	if programFiles := getenv("ProgramFiles"); filepath.IsAbs(programFiles) {
		directory := filepath.Join(programFiles, "qemu")
		if f.isFile(filepath.Join(directory, f.executable(systemProgram))) {
			installation, err := f.installation(directory)
			if err != nil {
				return QEMU{}, err
			}
			return f.checkVersion(ctx, installation)
		}
		searched = append(searched, directory)
	}
	return QEMU{}, fmt.Errorf("%w: no %s in %s; frostroot's Windows zip carries QEMU in a qemu folder beside frostroot.exe: unzip all of it again, and if the folder goes missing, security software may have removed it; or install QEMU %s for Windows from %s, whose installer unpacks it without admin rights, and set %s to the directory it unpacked to, or put that directory on PATH",
		ErrNoQEMU, f.executable(systemProgram), strings.Join(searched, " or "), qemuVersion, qemuInstallerURL, QEMUEnvironment)
}

// installation returns the QEMU in directory, or an error wrapping
// ErrNoQEMU that names every file a build needs and the directory lacks.
func (f Finder) installation(directory string) (QEMU, error) {
	installation := QEMU{
		System:            filepath.Join(directory, f.executable(systemProgram)),
		Image:             filepath.Join(directory, f.executable(imageProgram)),
		FirmwareCode:      filepath.Join(directory, firmwareDirectory, firmwareCode),
		FirmwareVariables: filepath.Join(directory, firmwareDirectory, firmwareVariables),
	}
	var missing []string
	for _, path := range []string{installation.System, installation.Image, installation.FirmwareCode, installation.FirmwareVariables} {
		if !f.isFile(path) {
			missing = append(missing, path)
		}
	}
	if len(missing) > 0 {
		return QEMU{}, fmt.Errorf("%w: the QEMU in %s lacks %s", ErrNoQEMU, directory, strings.Join(missing, ", "))
	}
	return installation, nil
}

// checkVersion asks installation's System its version and returns
// installation with it, or an error wrapping ErrQEMUVersion when it is
// outside measuredQEMU or not said.
func (f Finder) checkVersion(ctx context.Context, installation QEMU) (QEMU, error) {
	output := f.Output
	if output == nil {
		output = runVersion
	}
	printed, err := output(ctx, installation.System, "--version")
	if err != nil {
		return QEMU{}, fmt.Errorf("%w: %s --version: %w", ErrQEMUVersion, installation.System, err)
	}
	version, ok := parseVersion(string(printed))
	if !ok {
		return QEMU{}, fmt.Errorf("%w: %s --version does not say a version frostroot can read", ErrQEMUVersion, installation.System)
	}
	if version.compare(measuredQEMU[0]) < 0 || version.compare(measuredQEMU[1]) > 0 {
		return QEMU{}, fmt.Errorf("%w: %s is QEMU %s, and frostroot was measured with %s; install that version and set %s to its directory",
			ErrQEMUVersion, installation.System, version, measuredRange(), QEMUEnvironment)
	}
	installation.Version = version
	return installation, nil
}

// measuredRange says measuredQEMU in words: "11.1.0", or "11.1.0 to
// 11.2.1".
func measuredRange() string {
	if measuredQEMU[0] == measuredQEMU[1] {
		return measuredQEMU[0].String()
	}
	return measuredQEMU[0].String() + " to " + measuredQEMU[1].String()
}

// versionLine matches the first line of `qemu-system-x86_64 --version`:
// "QEMU emulator version 11.1.0" and nothing more from a build of QEMU's
// release tarball, as the zip's is, or with the build's own name after
// it, "QEMU emulator version 11.1.0 (v11.1.0-12130-ge470268ff4)"; a
// distribution's build may say only two numbers.
var versionLine = regexp.MustCompile(`^QEMU emulator version (\d+)\.(\d+)(?:\.(\d+))?(?:[\s(]|$)`)

// parseVersion returns the version in `--version`'s output, and false when
// its first line is not of the form QEMU writes.
func parseVersion(output string) (Version, bool) {
	firstLine, _, _ := strings.Cut(strings.TrimLeft(output, "\r\n"), "\n")
	match := versionLine.FindStringSubmatch(strings.TrimRight(firstLine, "\r"))
	if match == nil {
		return Version{}, false
	}
	var numbers [3]int
	for i, text := range match[1:] {
		if text == "" {
			continue
		}
		number, err := strconv.Atoi(text)
		if err != nil {
			return Version{}, false
		}
		numbers[i] = number
	}
	return Version{Major: numbers[0], Minor: numbers[1], Patch: numbers[2]}, true
}

// executable returns the file name of program on f's system.
func (f Finder) executable(program string) string {
	goos := f.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos == "windows" {
		return program + ".exe"
	}
	return program
}

// isFile reports whether path names a regular file.
func (f Finder) isFile(path string) bool {
	stat := f.Stat
	if stat == nil {
		stat = os.Stat
	}
	info, err := stat(path)
	return err == nil && info.Mode().IsRegular()
}

// runVersion runs program with args for at most versionTimeout and
// returns at most versionOutputBytes of its standard output; on failure
// the error carries the end of its standard error.
func runVersion(ctx context.Context, program string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	stdout := newTail(versionOutputBytes)
	stderr := newTail(outputTailBytes)
	command := exec.CommandContext(ctx, program, args...)
	command.Stdout = stdout
	command.Stderr = stderr
	if err := command.Run(); err != nil {
		if tail := strings.TrimSpace(stderr.String()); tail != "" {
			return nil, fmt.Errorf("%w: %s", err, lastLine(tail))
		}
		return nil, err
	}
	return []byte(stdout.String()), nil
}

// outputTailBytes is how much of a QEMU program's output an error keeps.
const outputTailBytes = 4 << 10

// tail is an io.Writer that keeps only the last capacity bytes written to
// it, so that a program's output cannot grow without bound in memory. It
// is safe for one writer and readers that read after the writer is done.
type tail struct {
	capacity int
	kept     []byte
}

// newTail returns a tail that keeps capacity bytes.
func newTail(capacity int) *tail { return &tail{capacity: capacity} }

// Write keeps the end of data and never fails.
func (t *tail) Write(data []byte) (int, error) {
	t.kept = append(t.kept, data...)
	if excess := len(t.kept) - t.capacity; excess > 0 {
		t.kept = append([]byte(nil), t.kept[excess:]...)
	}
	return len(data), nil
}

// String returns what is kept.
func (t *tail) String() string { return string(t.kept) }

// lastLine returns the last line of text.
func lastLine(text string) string {
	return text[strings.LastIndexByte(text, '\n')+1:]
}
