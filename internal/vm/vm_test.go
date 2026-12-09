package vm

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// version11 is what QEMU 11.1.0 for Windows prints for --version.
const version11 = "QEMU emulator version 11.1.0 (v11.1.0-12130-ge470268ff4)\r\nCopyright (c) 2003-2026 Fabrice Bellard and the QEMU Project developers\r\n"

// fakeInfo is the fs.FileInfo fakeFiles returns, of a regular file or a
// directory.
type fakeInfo struct {
	name      string
	directory bool
}

func (f fakeInfo) Name() string     { return f.name }
func (fakeInfo) Size() int64        { return 0 }
func (fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool      { return f.directory }
func (fakeInfo) Sys() any           { return nil }

func (f fakeInfo) Mode() fs.FileMode {
	if f.directory {
		return fs.ModeDir | 0o755
	}
	return 0o644
}

// fakeFiles is a Finder.Stat over a set of paths: a path ending in a
// separator is a directory, any other a regular file.
func fakeFiles(paths ...string) func(string) (fs.FileInfo, error) {
	return func(path string) (fs.FileInfo, error) {
		for _, known := range paths {
			if strings.HasSuffix(known, string(filepath.Separator)) && filepath.Clean(known) == path {
				return fakeInfo{name: filepath.Base(path), directory: true}, nil
			}
			if known == path {
				return fakeInfo{name: filepath.Base(path)}, nil
			}
		}
		return nil, &fs.PathError{Op: "stat", Path: path, Err: fs.ErrNotExist}
	}
}

// windowsInstallation returns the files of QEMU for Windows in directory.
func windowsInstallation(directory string) []string {
	return []string{
		filepath.Join(directory, "qemu-system-x86_64.exe"),
		filepath.Join(directory, "qemu-img.exe"),
		filepath.Join(directory, "share", "edk2-x86_64-code.fd"),
		filepath.Join(directory, "share", "edk2-i386-vars.fd"),
	}
}

// environment is a Finder.Getenv over a map.
func environment(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

// versionPrinter is a Finder.Output that answers --version with printed
// and records the programs it was asked to run.
type versionPrinter struct {
	printed string
	err     error
	ran     []string
}

func (p *versionPrinter) output(_ context.Context, program string, args ...string) ([]byte, error) {
	p.ran = append(p.ran, program+" "+strings.Join(args, " "))
	return []byte(p.printed), p.err
}

func TestFindLooksInOrder(t *testing.T) {
	root := t.TempDir()
	// Names a Windows user's directories can have: spaces, an apostrophe,
	// a comma and letters outside ASCII.
	named := filepath.Join(root, "QEMU for Şükrü's tools, 11")
	onPath := filepath.Join(root, "Program Files (x86)", "qemu on path")
	programFiles := filepath.Join(root, "Program Files")
	inProgramFiles := filepath.Join(programFiles, "qemu")
	emptyOnPath := filepath.Join(root, "empty")
	// frostroot unzipped with its QEMU, and unzipped alone: a qemu
	// directory that holds no QEMU, such as one security software emptied.
	unzipped := filepath.Join(root, "frostroot 1.0")
	unzippedAlone := filepath.Join(root, "frostroot alone")
	bundled := filepath.Join(unzipped, "qemu")
	all := slices.Concat(windowsInstallation(named), windowsInstallation(bundled), windowsInstallation(onPath), windowsInstallation(inProgramFiles),
		// A relative PATH entry is the directory frostroot runs in, whatever it holds.
		windowsInstallation("relative"),
		// So is a relative binary directory, which no caller should give.
		windowsInstallation(filepath.Join("relative binary", "qemu")),
		[]string{filepath.Join(unzippedAlone, "qemu") + string(filepath.Separator), filepath.Join(unzippedAlone, "qemu", "README.txt")})
	path := strings.Join([]string{"relative", emptyOnPath, onPath}, string(filepath.ListSeparator))
	tests := []struct {
		name      string
		variables map[string]string
		binaryDir string
		want      string
	}{
		{"FROSTROOT_QEMU first", map[string]string{"FROSTROOT_QEMU": named, "PATH": path, "ProgramFiles": programFiles}, unzipped, named},
		{"then the qemu beside the binary", map[string]string{"PATH": path, "ProgramFiles": programFiles}, unzipped, bundled},
		{"then PATH, past a qemu beside the binary without QEMU", map[string]string{"PATH": path, "ProgramFiles": programFiles}, unzippedAlone, onPath},
		{"then PATH, skipping a relative entry", map[string]string{"PATH": path, "ProgramFiles": programFiles}, "", onPath},
		{"then PATH, beside a relative binary directory", map[string]string{"PATH": path, "ProgramFiles": programFiles}, "relative binary", onPath},
		{"then Program Files", map[string]string{"PATH": emptyOnPath, "ProgramFiles": programFiles}, unzippedAlone, inProgramFiles},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			printer := &versionPrinter{printed: version11}
			finder := Finder{Getenv: environment(test.variables), Stat: fakeFiles(all...), Output: printer.output, GOOS: "windows", BinaryDir: test.binaryDir}
			got, err := finder.Find(context.Background())
			if err != nil {
				t.Fatalf("Find() error = %v", err)
			}
			want := QEMU{
				System:            filepath.Join(test.want, "qemu-system-x86_64.exe"),
				Image:             filepath.Join(test.want, "qemu-img.exe"),
				FirmwareCode:      filepath.Join(test.want, "share", "edk2-x86_64-code.fd"),
				FirmwareVariables: filepath.Join(test.want, "share", "edk2-i386-vars.fd"),
				Version:           Version{Major: 11, Minor: 1, Patch: 0},
			}
			if got != want {
				t.Errorf("Find() = %+v, want %+v", got, want)
			}
			if wantRan := []string{want.System + " --version"}; !slices.Equal(printer.ran, wantRan) {
				t.Errorf("Find() ran %q, want %q", printer.ran, wantRan)
			}
		})
	}
}

func TestFindInProgramFilesOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip(`C:\Program Files is an absolute path only on Windows`)
	}
	printer := &versionPrinter{printed: version11}
	finder := Finder{
		Getenv: environment(map[string]string{"ProgramFiles": `C:\Program Files`}),
		Stat:   fakeFiles(windowsInstallation(`C:\Program Files\qemu`)...),
		Output: printer.output,
	}
	got, err := finder.Find(context.Background())
	if err != nil {
		t.Fatalf("Find() error = %v", err)
	}
	if want := `C:\Program Files\qemu\qemu-system-x86_64.exe`; got.System != want {
		t.Errorf("Find().System = %q, want %q", got.System, want)
	}
}

func TestFindNamesWhatIsMissing(t *testing.T) {
	root := t.TempDir()
	named := filepath.Join(root, "named qemu")
	onPath := filepath.Join(root, "on path")
	programFiles := filepath.Join(root, "Program Files")
	binaryDir := filepath.Join(root, "frostroot")
	bundled := filepath.Join(binaryDir, "qemu")
	complete := windowsInstallation(filepath.Join(programFiles, "qemu"))
	tests := []struct {
		name      string
		variables map[string]string
		files     []string
		wantIn    []string
	}{
		{
			name:      "the QEMU beside the binary lacks the firmware, and PATH is not looked at",
			variables: map[string]string{"PATH": onPath, "ProgramFiles": programFiles},
			files:     slices.Concat(windowsInstallation(bundled)[:2], windowsInstallation(onPath), complete),
			wantIn:    []string{"beside frostroot", filepath.Join(bundled, "share", "edk2-x86_64-code.fd")},
		},
		{
			name:      "FROSTROOT_QEMU lacks the firmware, and nothing else is looked at",
			variables: map[string]string{"FROSTROOT_QEMU": named, "ProgramFiles": programFiles},
			files:     append(windowsInstallation(named)[:2], complete...),
			wantIn:    []string{"FROSTROOT_QEMU", filepath.Join(named, "share", "edk2-x86_64-code.fd"), filepath.Join(named, "share", "edk2-i386-vars.fd")},
		},
		{
			name:      "FROSTROOT_QEMU is relative",
			variables: map[string]string{"FROSTROOT_QEMU": "qemu", "ProgramFiles": programFiles},
			files:     complete,
			wantIn:    []string{"FROSTROOT_QEMU", `"qemu"`, "not an absolute path"},
		},
		{
			name:      "the QEMU on PATH lacks qemu-img",
			variables: map[string]string{"PATH": onPath, "ProgramFiles": programFiles},
			files:     append([]string{filepath.Join(onPath, "qemu-system-x86_64.exe")}, complete...),
			wantIn:    []string{"PATH", filepath.Join(onPath, "qemu-img.exe")},
		},
		{
			name:      "none anywhere",
			variables: map[string]string{"PATH": onPath, "ProgramFiles": programFiles},
			wantIn:    []string{bundled + " or PATH or " + filepath.Join(programFiles, "qemu"), "frostroot's Windows zip", "unzip all of it again", qemuInstallerURL, "without admin rights", "FROSTROOT_QEMU"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			printer := &versionPrinter{printed: version11}
			finder := Finder{Getenv: environment(test.variables), Stat: fakeFiles(test.files...), Output: printer.output, GOOS: "windows", BinaryDir: binaryDir}
			_, err := finder.Find(context.Background())
			if !errors.Is(err, ErrNoQEMU) {
				t.Fatalf("Find() error = %v, want ErrNoQEMU", err)
			}
			for _, want := range test.wantIn {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Find() error = %q, which does not say %q", err, want)
				}
			}
			if len(printer.ran) != 0 {
				t.Errorf("Find() ran %q for an installation it refused", printer.ran)
			}
		})
	}
}

func TestFindSkipsADirectoryOnPath(t *testing.T) {
	root := t.TempDir()
	onPath := filepath.Join(root, "bin")
	// A directory named like the program is not the program.
	files := append([]string{filepath.Join(root, "first", "qemu-system-x86_64") + string(filepath.Separator)}, filepath.Join(onPath, "qemu-system-x86_64"),
		filepath.Join(onPath, "qemu-img"), filepath.Join(onPath, "share", "edk2-x86_64-code.fd"), filepath.Join(onPath, "share", "edk2-i386-vars.fd"))
	path := filepath.Join(root, "first") + string(filepath.ListSeparator) + onPath
	finder := Finder{Getenv: environment(map[string]string{"PATH": path}), Stat: fakeFiles(files...), Output: (&versionPrinter{printed: version11}).output, GOOS: "linux"}
	got, err := finder.Find(context.Background())
	if err != nil {
		t.Fatalf("Find() error = %v", err)
	}
	if want := filepath.Join(onPath, "qemu-system-x86_64"); got.System != want {
		t.Errorf("Find().System = %q, want %q", got.System, want)
	}
}

func TestFindChecksTheVersion(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "qemu")
	tests := []struct {
		name    string
		printed string
		err     error
		wantErr error
		wantIn  string
	}{
		{name: "the measured one", printed: version11},
		{name: "older", printed: "QEMU emulator version 8.2.2 (Debian 1:8.2.2+ds-0ubuntu1.4)\n", wantErr: ErrQEMUVersion, wantIn: "is QEMU 8.2.2, and frostroot was measured with 11.1.0"},
		{name: "newer", printed: "QEMU emulator version 11.2.0\n", wantErr: ErrQEMUVersion, wantIn: "is QEMU 11.2.0"},
		{name: "unreadable", printed: "qemu-system-x86_64: unknown option\n", wantErr: ErrQEMUVersion, wantIn: "does not say a version"},
		{name: "does not run", err: errors.New("exit status 1"), wantErr: ErrQEMUVersion, wantIn: "exit status 1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			printer := &versionPrinter{printed: test.printed, err: test.err}
			finder := Finder{
				Getenv: environment(map[string]string{"FROSTROOT_QEMU": directory}),
				Stat:   fakeFiles(windowsInstallation(directory)...),
				Output: printer.output,
				GOOS:   "windows",
			}
			_, err := finder.Find(context.Background())
			if !errors.Is(err, test.wantErr) || (test.wantErr == nil && err != nil) {
				t.Fatalf("Find() error = %v, want %v", err, test.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), test.wantIn) {
				t.Errorf("Find() error = %q, which does not say %q", err, test.wantIn)
			}
		})
	}
}

// TestFindChecksTheVersionBesideTheBinary: a QEMU beside the binary is
// held to the measured versions as any other, and one it refuses is not
// passed over for the one on PATH.
func TestFindChecksTheVersionBesideTheBinary(t *testing.T) {
	root := t.TempDir()
	binaryDir, onPath := filepath.Join(root, "frostroot"), filepath.Join(root, "on path")
	printer := &versionPrinter{printed: "QEMU emulator version 8.2.2\n"}
	finder := Finder{
		Getenv:    environment(map[string]string{"PATH": onPath}),
		Stat:      fakeFiles(slices.Concat(windowsInstallation(filepath.Join(binaryDir, "qemu")), windowsInstallation(onPath))...),
		Output:    printer.output,
		GOOS:      "windows",
		BinaryDir: binaryDir,
	}
	_, err := finder.Find(context.Background())
	if !errors.Is(err, ErrQEMUVersion) {
		t.Fatalf("Find() error = %v, want ErrQEMUVersion", err)
	}
	if want := []string{filepath.Join(binaryDir, "qemu", "qemu-system-x86_64.exe") + " --version"}; !slices.Equal(printer.ran, want) {
		t.Errorf("Find() ran %q, want %q", printer.ran, want)
	}
}

func TestParseVersion(t *testing.T) {
	tests := []struct {
		output string
		want   Version
		wantOK bool
	}{
		{version11, Version{11, 1, 0}, true},
		{"QEMU emulator version 8.2.2 (Debian 1:8.2.2+ds-0ubuntu1.4)\n", Version{8, 2, 2}, true},
		{"\nQEMU emulator version 9.1\n", Version{9, 1, 0}, true},
		{"QEMU emulator version 11.1.0", Version{11, 1, 0}, true},
		// The zip's QEMU, built from the release tarball: nothing after
		// the version.
		{"QEMU emulator version 11.1.0\r\nCopyright (c) 2003-2026 Fabrice Bellard and the QEMU Project developers\r\n", Version{11, 1, 0}, true},
		{"QEMU emulator version 11.1.0rc2\n", Version{}, false},
		{"qemu-img version 11.1.0\n", Version{}, false},
		{"QEMU emulator version 99999999999999999999.1.0\n", Version{}, false},
		{"", Version{}, false},
	}
	for _, test := range tests {
		got, ok := parseVersion(test.output)
		if got != test.want || ok != test.wantOK {
			t.Errorf("parseVersion(%q) = %v, %t, want %v, %t", test.output, got, ok, test.want, test.wantOK)
		}
	}
}

func TestRunVersionRunsAProgram(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperEnvironment, helperPrintVersion)
	printed, err := runVersion(context.Background(), executable, "--version")
	if err != nil {
		t.Fatalf("runVersion() error = %v", err)
	}
	if version, ok := parseVersion(string(printed)); !ok || version != (Version{11, 1, 0}) {
		t.Errorf("runVersion() printed %q, which is not QEMU 11.1.0", printed)
	}
}
