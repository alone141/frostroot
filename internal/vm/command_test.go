package vm

import (
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// hostileDirectory is a directory name a user's machine can have: spaces,
// both quotes, a comma, which QEMU's option lists split at, and letters
// outside ASCII. The tests check the arguments rendered from it, not
// that QEMU opens it: see Arguments on the ANSI code page.
const hostileDirectory = `Şükrü's "work", ğüş 日本`

func TestArgumentsKeepEachPathOneArgument(t *testing.T) {
	directory := filepath.Join(t.TempDir(), hostileDirectory)
	qemuDirectory := filepath.Join(t.TempDir(), "Program Files", "qemu, 11")
	spec := Spec{
		FirmwareCode:      filepath.Join(qemuDirectory, "share", "edk2-x86_64-code.fd"),
		FirmwareVariables: filepath.Join(directory, "vars.fd"),
		Overlay:           filepath.Join(directory, "overlay.qcow2"),
		Credentials:       []string{filepath.Join(directory, "credential-1"), filepath.Join(directory, "credential,2")},
		Port:              49152,
		SerialLog:         filepath.Join(directory, "serial.log"),
		MemoryMiB:         2048,
		Processors:        4,
	}
	got, err := Arguments(spec)
	if err != nil {
		t.Fatalf("Arguments() error = %v", err)
	}
	doubled := func(path string) string { return strings.ReplaceAll(path, ",", ",,") }
	want := []string{
		"-name", "frostroot-guest",
		"-machine", "q35",
		"-accel", "whpx",
		"-accel", "tcg",
		"-cpu", "max,vmx=off",
		"-smp", "4",
		"-m", "2048M",
		"-drive", "if=pflash,format=raw,readonly=on,file=" + doubled(spec.FirmwareCode),
		"-drive", "if=pflash,format=raw,file=" + doubled(spec.FirmwareVariables),
		"-drive", "file=" + doubled(spec.Overlay) + ",if=virtio,format=qcow2,cache=writeback,discard=unmap",
		"-netdev", "user,id=net0,hostfwd=tcp:127.0.0.1:49152-:22",
		"-device", "virtio-net-pci,netdev=net0",
		"-device", "virtio-rng-pci",
		"-display", "none",
		"-monitor", "none",
		"-serial", "file:" + spec.SerialLog,
		"-smbios", "type=11,path=" + doubled(spec.Credentials[0]),
		"-smbios", "type=11,path=" + doubled(spec.Credentials[1]),
	}
	if !slices.Equal(got, want) {
		t.Errorf("Arguments() =\n%q\nwant\n%q", got, want)
	}
	for _, argument := range got {
		if strings.Contains(argument, "io.systemd.credential") || strings.Contains(argument, "value=") {
			t.Errorf("Arguments() holds %q, a credential's value rather than its file", argument)
		}
	}
}

func TestArgumentsOfAWindowsUsersPaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip(`C:\Users\... is an absolute path only on Windows`)
	}
	directory := `C:\Users\Şükrü Öz\AppData\Local\frostroot\vm-1`
	got, err := Arguments(Spec{
		FirmwareCode:      `C:\Program Files\qemu\share\edk2-x86_64-code.fd`,
		FirmwareVariables: directory + `\vars.fd`,
		Overlay:           directory + `\overlay.qcow2`,
		Credentials:       []string{directory + `\credential-1`},
		Port:              2223,
		SerialLog:         directory + `\serial.log`,
		MemoryMiB:         2048,
		Processors:        4,
	})
	if err != nil {
		t.Fatalf("Arguments() error = %v", err)
	}
	for _, want := range []string{
		`if=pflash,format=raw,readonly=on,file=C:\Program Files\qemu\share\edk2-x86_64-code.fd`,
		`file=C:\Users\Şükrü Öz\AppData\Local\frostroot\vm-1\overlay.qcow2,if=virtio,format=qcow2,cache=writeback,discard=unmap`,
		`file:C:\Users\Şükrü Öz\AppData\Local\frostroot\vm-1\serial.log`,
		`type=11,path=C:\Users\Şükrü Öz\AppData\Local\frostroot\vm-1\credential-1`,
	} {
		if !slices.Contains(got, want) {
			t.Errorf("Arguments() = %q, want an argument %q", got, want)
		}
	}
}

func TestArgumentsRefuseABadSpec(t *testing.T) {
	directory := t.TempDir()
	good := Spec{
		FirmwareCode:      filepath.Join(directory, "code.fd"),
		FirmwareVariables: filepath.Join(directory, "vars.fd"),
		Overlay:           filepath.Join(directory, "overlay.qcow2"),
		Port:              2223,
		SerialLog:         filepath.Join(directory, "serial.log"),
		MemoryMiB:         2048,
		Processors:        1,
	}
	tests := []struct {
		name   string
		change func(*Spec)
		wantIn string
	}{
		{"a relative overlay", func(s *Spec) { s.Overlay = "overlay.qcow2" }, "overlay"},
		{"no serial log", func(s *Spec) { s.SerialLog = "" }, "serial log"},
		{"a relative credential", func(s *Spec) { s.Credentials = []string{"credential"} }, "credential"},
		{"no port", func(s *Spec) { s.Port = 0 }, "port 0"},
		{"a port past the last", func(s *Spec) { s.Port = 65536 }, "port 65536"},
		{"no memory", func(s *Spec) { s.MemoryMiB = 0 }, "memory"},
		{"no processor", func(s *Spec) { s.Processors = 0 }, "processors"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			spec := good
			test.change(&spec)
			_, err := Arguments(spec)
			if !errors.Is(err, ErrSpec) || !strings.Contains(err.Error(), test.wantIn) {
				t.Errorf("Arguments() error = %v, want ErrSpec about %q", err, test.wantIn)
			}
		})
	}
	if _, err := Arguments(good); err != nil {
		t.Errorf("Arguments() of a good spec: error = %v", err)
	}
}
