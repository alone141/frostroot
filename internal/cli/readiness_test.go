package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"frostroot/internal/builder"
	"frostroot/internal/remote"
	"frostroot/internal/vm"
)

// recordingGuestBackend is fakeGuestBackend that records the free disk the
// host check asks for.
type recordingGuestBackend struct {
	*fakeGuestBackend
	needBytes int64
}

func (b *recordingGuestBackend) CheckHost(ctx context.Context, needBytes int64) error {
	b.needBytes = needBytes
	return b.fakeGuestBackend.CheckHost(ctx, needBytes)
}

// TestCheckReadinessSaysWhatTheBuildSays: each piece a build on Windows
// needs, missing, gives the error the build itself gives for it, said the
// same way and with the same exit code, whether a page asks before there
// is a build or the build asks at its first step.
func TestCheckReadinessSaysWhatTheBuildSays(t *testing.T) {
	cases := []struct {
		name    string
		arrange func(build *windowsBuild)
		want    error
	}{
		{"no Linux frostroot", func(b *windowsBuild) {
			emptyDir := t.TempDir()
			b.app.executable = func() (string, error) { return filepath.Join(emptyDir, "frostroot.exe"), nil }
		}, remote.ErrNoLinuxBinary},
		{"another Linux frostroot", func(b *windowsBuild) { b.app.linuxBinaryPin = strings.Repeat("0", 64) }, remote.ErrNoLinuxBinary},
		{"no QEMU", func(b *windowsBuild) { b.backend.checkErr = fmt.Errorf("%w: no qemu-system-x86_64.exe", vm.ErrNoQEMU) }, vm.ErrNoQEMU},
		{"another QEMU", func(b *windowsBuild) { b.backend.checkErr = fmt.Errorf("%w: QEMU 9.0.0", vm.ErrQEMUVersion) }, vm.ErrQEMUVersion},
		{"no guest image", func(b *windowsBuild) {
			b.backend.checkErr = fmt.Errorf("%w: no guest.img; run frostroot guest fetch", remote.ErrNoGuest)
		}, remote.ErrNoGuest},
		{"too little free disk", func(b *windowsBuild) { b.backend.checkErr = fmt.Errorf("%w: 1 GiB free", remote.ErrNoRoom) }, remote.ErrNoRoom},
		{"an unusable memory size", func(b *windowsBuild) { withEnvironment(b.app, remote.MemoryVariable, "lots") }, remote.ErrVMSetting},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			build := newWindowsBuild(t, "valid.toml")
			testCase.arrange(build)
			_, readinessErr := build.app.checkReadiness(t.Context(), nil, remote.Request{})
			if !errors.Is(readinessErr, testCase.want) {
				t.Fatalf("checkReadiness = %v, want %v", readinessErr, testCase.want)
			}
			exitCode := build.app.Run([]string{"build"})
			if want := classifyFailure(readinessErr).exitCode(); exitCode != want {
				t.Errorf("build exited %d, and checkReadiness's error exits %d", exitCode, want)
			}
			lines := strings.Split(strings.TrimSuffix(build.stderr.String(), "\n"), "\n")
			if got, want := lines[len(lines)-1], "frostroot: "+readinessErr.Error(); got != want {
				t.Errorf("build said\n  %s\nand checkReadiness\n  %s", got, want)
			}
		})
	}
}

// TestCheckReadinessAsksForTheFloor: before there is a build, the free
// disk asked for is a tarball's floor; a build asks at its first step
// through the same check, for its own.
func TestCheckReadinessAsksForTheFloor(t *testing.T) {
	build := newWindowsBuild(t, "valid.toml")
	backend := &recordingGuestBackend{fakeGuestBackend: build.backend}
	build.app.guestBackend = backend
	ready, err := build.app.checkReadiness(t.Context(), nil, remote.Request{})
	if err != nil {
		t.Fatalf("checkReadiness: %v", err)
	}
	if backend.needBytes != 4<<30 {
		t.Errorf("checkReadiness asked for %d bytes free, want a tarball's floor, %d", backend.needBytes, int64(4<<30))
	}
	if !ready.inGuest || filepath.Base(ready.linuxBinary) != linuxBinaryName || ready.guestDir == "" || ready.workRoot == "" {
		t.Errorf("readiness = %+v, want where the Linux frostroot, the guest image and the overlay go", ready)
	}
	backend.needBytes = 0
	if exitCode := build.app.Run([]string{"build"}); exitCode != exitSuccess {
		t.Fatalf("build: exit code %d: %s", exitCode, build.stderr.String())
	}
	if backend.needBytes <= 4<<30 {
		t.Errorf("the build asked for %d bytes free, want its floor and its files", backend.needBytes)
	}
}

// TestCheckReadinessOnLinuxLooksForMmdebstrap: on Linux, what is missing
// is mmdebstrap, said as the build's preflight says it.
func TestCheckReadinessOnLinuxLooksForMmdebstrap(t *testing.T) {
	missing := &App{GOOS: "linux", Builder: &builder.Builder{Bootstrapper: &builder.Mmdebstrap{
		LookPath: func(string) (string, error) { return "", errors.New("not found") },
	}}}
	if _, err := missing.checkReadiness(t.Context(), nil, remote.Request{}); !errors.Is(err, builder.ErrNoMmdebstrap) || !strings.Contains(err.Error(), "sudo apt install mmdebstrap") {
		t.Errorf("checkReadiness = %v, want ErrNoMmdebstrap with how to install it", err)
	}
	present := &App{GOOS: "linux", Builder: &builder.Builder{Bootstrapper: &builder.Mmdebstrap{
		LookPath: func(string) (string, error) { return "/usr/bin/mmdebstrap", nil },
	}}}
	ready, err := present.checkReadiness(t.Context(), nil, remote.Request{})
	if err != nil || ready.mmdebstrap != "/usr/bin/mmdebstrap" || ready.inGuest {
		t.Errorf("checkReadiness = %+v, %v; want mmdebstrap found on PATH", ready, err)
	}
}
