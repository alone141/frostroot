package cli

import (
	"context"

	"frostroot/internal/builder"
	"frostroot/internal/remote"
)

// readiness is where checkReadiness looked for what a build needs of this
// host, so that what is missing can be put there.
type readiness struct {
	// inGuest is true where the build runs in the Linux guest: on Windows.
	inGuest bool
	// mmdebstrap is the mmdebstrap a build on Linux runs, as found on PATH.
	mmdebstrap string
	// linuxBinary is where the Linux frostroot goes, beside this one;
	// guestDir where guest fetch puts the guest image; workRoot where the
	// guest's overlay goes, whose disk the free space is measured on.
	linuxBinary, guestDir, workRoot string
}

// checkReadiness checks what a build needs of this host before anything
// starts, as build checks it, and returns the first thing missing as build
// says it. On Windows: the Linux frostroot beside this one and its pin,
// QEMU and its version, the guest image and its pin, and the free disk
// against remote's floors; launcher and request are the build's, or nil
// and nothing for a page that asks before there is a build, which is then
// checked as a tarball's that reads no files. On Linux: mmdebstrap on PATH.
// It lives here, not in remote, because it chooses between the two, and
// remote does not import builder; the floors and the pins stay in remote
// and in the build of this binary.
func (a *App) checkReadiness(ctx context.Context, launcher *remote.Launcher, request remote.Request) (readiness, error) {
	switch a.GOOS {
	case "linux":
		bootstrapper, isMmdebstrap := a.Builder.Bootstrapper.(*builder.Mmdebstrap)
		if !isMmdebstrap {
			return readiness{}, nil // a test's, which needs nothing
		}
		path, err := bootstrapper.Installed()
		return readiness{mmdebstrap: path}, err
	case "windows":
	default:
		return readiness{}, fixable(errBuildNeedsLinux)
	}
	ready := readiness{
		inGuest:  true,
		guestDir: remote.GuestImageDir(a.Getenv, a.GOOS),
		workRoot: remote.GuestWorkRoot(a.Getenv, a.GOOS),
	}
	if launcher == nil {
		resources, err := remote.GuestResources(a.Getenv, 0)
		if err != nil {
			return ready, err
		}
		linuxBinary, err := a.linuxBinaryPath()
		if err != nil {
			return ready, fixable(err)
		}
		launcher = &remote.Launcher{Backend: a.guestBuildBackend(resources)}
		request = remote.Request{LinuxBinary: linuxBinary, LinuxBinarySHA256: a.pinnedLinuxBinary()}
	}
	ready.linuxBinary = request.LinuxBinary
	return ready, launcher.CheckHost(ctx, request)
}
