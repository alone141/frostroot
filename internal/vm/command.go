package vm

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// guestSSHPort is the port the guest's SSH server listens on, which the
// forwarded loopback port leads to.
const guestSSHPort = 22

// Spec is one boot of the guest: the files QEMU opens, the loopback port
// it forwards and the machine it makes. Every path is absolute.
type Spec struct {
	// FirmwareCode is the UEFI firmware, attached read-only.
	FirmwareCode string
	// FirmwareVariables is this boot's own copy of the firmware's variable
	// store, which the firmware writes.
	FirmwareVariables string
	// Overlay is the qcow2 overlay whose backing file is the guest image.
	Overlay string
	// Credentials are the files that each hold one systemd credential;
	// their contents never reach the command line.
	Credentials []string
	// Port is the loopback port forwarded to the guest's SSH server.
	Port int
	// SerialLog receives the guest's serial console.
	SerialLog string
	// MemoryMiB is the guest's memory in MiB.
	MemoryMiB int
	// Processors is the guest's processor count.
	Processors int
}

// ErrSpec means a Spec cannot make a command line: a path is not absolute,
// or a number is out of range. It is the caller's mistake, not the user's.
var ErrSpec = errors.New("invalid QEMU machine specification")

// Arguments returns QEMU's arguments for spec, the program name not
// included. They are the command line the spike booted the guest with:
// a q35 machine on QEMU's own UEFI firmware, WHPX when the host has it and
// TCG otherwise, QEMU's most capable processor without VMX, the overlay as
// a virtio disk, user-mode networking with one forward from the loopback
// port to the guest's SSH server, no display and no monitor, the serial
// console into a file, and each credential by the path of its file, as
// `-smbios type=11,path=`.
//
// Each value is one argument, never a shell string. QEMU splits an option
// value like `file=PATH,if=virtio` at its commas, so a comma in a path is
// doubled there, which QEMU reads as one comma; `-serial file:PATH` takes
// the rest of its argument as the path, and is left as it is.
//
// Rendering a path is not the same as QEMU opening it: QEMU 11.1.0 for
// Windows reads its arguments in the ANSI code page, so a letter outside
// that page reaches it as "?", and it fails to open the file. A path of
// letters outside ASCII works only when the code page has them all.
func Arguments(spec Spec) ([]string, error) {
	if err := spec.check(); err != nil {
		return nil, err
	}
	arguments := []string{
		"-name", "frostroot-guest",
		"-machine", "q35",
		"-accel", "whpx",
		"-accel", "tcg",
		// Without VMX: when the processor offers it, QEMU asks the
		// firmware to lock IA32_FEATURE_CONTROL, and under WHPX that
		// write faults in OVMF's PlatformPei on every processor but the
		// first, so the guest never leaves the firmware (#213). TCG
		// offers no VMX, and the build needs none.
		"-cpu", "max,vmx=off",
		"-smp", strconv.Itoa(spec.Processors),
		"-m", strconv.Itoa(spec.MemoryMiB) + "M",
		"-drive", "if=pflash,format=raw,readonly=on,file=" + optionValue(spec.FirmwareCode),
		"-drive", "if=pflash,format=raw,file=" + optionValue(spec.FirmwareVariables),
		"-drive", "file=" + optionValue(spec.Overlay) + ",if=virtio,format=qcow2,cache=writeback,discard=unmap",
		"-netdev", fmt.Sprintf("user,id=net0,hostfwd=tcp:127.0.0.1:%d-:%d", spec.Port, guestSSHPort),
		"-device", "virtio-net-pci,netdev=net0",
		"-device", "virtio-rng-pci",
		"-display", "none",
		// QEMU runs without a window but on frostroot's console: the
		// monitor it would open there by default reads nothing and must
		// write nothing.
		"-monitor", "none",
		"-serial", "file:" + spec.SerialLog,
	}
	for _, credential := range spec.Credentials {
		arguments = append(arguments, "-smbios", "type=11,path="+optionValue(credential))
	}
	return arguments, nil
}

// check returns an error wrapping ErrSpec when spec cannot make a command
// line.
func (s Spec) check() error {
	var problems []error
	paths := []struct{ name, path string }{
		{"firmware code", s.FirmwareCode},
		{"firmware variables", s.FirmwareVariables},
		{"overlay", s.Overlay},
		{"serial log", s.SerialLog},
	}
	for _, credential := range s.Credentials {
		paths = append(paths, struct{ name, path string }{"credential", credential})
	}
	for _, named := range paths {
		if !filepath.IsAbs(named.path) {
			problems = append(problems, fmt.Errorf("%w: the %s %q is not an absolute path", ErrSpec, named.name, named.path))
		}
	}
	if s.Port < 1 || s.Port > 65535 {
		problems = append(problems, fmt.Errorf("%w: port %d", ErrSpec, s.Port))
	}
	if s.MemoryMiB < 1 {
		problems = append(problems, fmt.Errorf("%w: memory of %d MiB", ErrSpec, s.MemoryMiB))
	}
	if s.Processors < 1 {
		problems = append(problems, fmt.Errorf("%w: %d processors", ErrSpec, s.Processors))
	}
	return errors.Join(problems...)
}

// optionValue returns value as one value of a QEMU option list, in which a
// comma separates two options and a doubled comma is a comma.
func optionValue(value string) string {
	return strings.ReplaceAll(value, ",", ",,")
}
