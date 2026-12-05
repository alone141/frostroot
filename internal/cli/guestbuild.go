package cli

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"

	"frostroot/internal/builder"
	"frostroot/internal/distro"
	"frostroot/internal/recipe"
	"frostroot/internal/remote"
	"frostroot/internal/vm"
)

// linuxBinarySHA256 is the SHA-256 of the Linux frostroot released beside
// this one, in lower-case hex. The release sets it with
// -ldflags "-X frostroot/internal/cli.linuxBinarySHA256=HEX", after it built
// the Linux binary; a frostroot built any other way pins no Linux binary,
// and its build on Windows says so and exits 1.
var linuxBinarySHA256 string

// linuxBinaryName is the Linux frostroot's file name, beside frostroot.exe:
// the release's zip holds both.
const linuxBinaryName = "frostroot-linux-amd64"

// interruptedLinePrefix begins what an interrupted build says, on Linux and
// so in the guest: reportBuildFailure's line, or the one that says
// mmdebstrap is still cleaning up.
const interruptedLinePrefix = "frostroot: build interrupted"

// guestBuildFlags are the build command's flags a build in the guest
// passes on.
type guestBuildFlags struct {
	mirrorURL, caBundlePath     string
	offline, keepWork, insecure bool
}

// runBuildInGuest builds on Windows: the recipe's files go into a Linux
// guest under QEMU, the Linux frostroot builds there, and the lock and the
// output come back into this recipe directory. It prints as --plain does,
// and exits as the build in the guest did.
func (a *App) runBuildInGuest(flags guestBuildFlags) int {
	imageRecipe, ok := a.loadRecipe()
	if !ok {
		return exitUserError
	}
	family, err := distro.FamilyOf(imageRecipe.Image.Distro)
	if err != nil { // unreachable after validation, but never ignore an error
		a.stderrf("frostroot: %v\n", err)
		return exitUserError
	}
	if family == distro.Fedora && flags.mirrorURL != "" {
		a.stderrf("frostroot: --mirror replaces Ubuntu's archive; a Fedora build finds Fedora's mirrors through its metalinks\n")
		return exitUserError
	}
	outputNames, err := guestOutputNames(imageRecipe)
	if err != nil { // unreachable after validation, but never ignore an error
		a.stderrf("frostroot: %v\n", err)
		return exitUserError
	}
	disk := imageRecipe.Target() == recipe.TargetDisk
	outputNoun := "tarball"
	if disk {
		outputNoun = "image"
	}
	// What the guest is sent is checked here as the build checks it there,
	// so that a recipe the build would refuse never starts a guest.
	inputs, err := builder.InputFiles(a.RecipeDir, imageRecipe, flags.offline)
	if err != nil {
		return a.reportGuestBuildFailure(err, false, imageRecipe, outputNoun, remote.Result{})
	}
	caBundle, ok := a.readCABundle(flags.caBundlePath)
	if !ok {
		return exitUserError
	}
	environment, rewrites, err := remote.GuestEnvironment(a.Getenv)
	if err != nil {
		return a.reportGuestBuildFailure(err, false, imageRecipe, outputNoun, remote.Result{})
	}
	resources, err := remote.GuestResources(a.Getenv, 0)
	if err != nil {
		return a.reportGuestBuildFailure(err, false, imageRecipe, outputNoun, remote.Result{})
	}
	linuxBinary, err := a.linuxBinaryPath()
	if err != nil {
		a.stderrf("frostroot: %v\n", err)
		return exitUserError
	}
	for _, rewrite := range rewrites {
		a.stderrf("frostroot: %s names this machine's loopback, which the guest reaches at %s; the build there uses that\n", rewrite.Name, rewrite.Address)
	}

	// From here until the outputs are placed, no other build or vendor of
	// this user runs in the recipe directory, as on Linux.
	hold, err := builder.HoldRecipeDir(a.Getenv, a.holdRoot, a.RecipeDir, "build")
	if err != nil {
		return a.reportGuestBuildFailure(err, false, imageRecipe, outputNoun, remote.Result{})
	}
	defer hold.Release()

	ctx, abandoned, stopSignalHandling := a.guestInterrupts()
	defer stopSignalHandling()
	if flags.offline {
		// The pool is checked here as the build checks it there, so that
		// a file vendor has not fetched, or one changed since, is found
		// before a guest starts and the pool crosses into it, not minutes
		// after.
		a.stderrf("frostroot: checking the vendored files against %s\n", builder.LockFileName)
		if err := builder.VerifyPool(ctx, a.RecipeDir, imageRecipe); err != nil {
			return a.reportGuestBuildFailure(err, ctx.Err() != nil, imageRecipe, outputNoun, remote.Result{})
		}
	}
	pin := a.linuxBinaryPin
	if pin == "" {
		pin = linuxBinarySHA256
	}
	// Whether the guest's own frostroot said the build was interrupted,
	// which this one then does not say again.
	var guestSaidInterrupted atomic.Bool
	request := remote.Request{
		RecipeDir:         a.RecipeDir,
		Inputs:            inputs,
		CABundle:          caBundle,
		LockName:          outputNames[0],
		OutputName:        outputNames[1],
		OutputNoun:        outputNoun,
		Disk:              disk,
		Lock:              remote.LockIdentity{Distro: string(family), Release: imageRecipe.Image.Release, Arch: imageRecipe.Image.Arch},
		LogNames:          builder.LogNames(),
		LogRoot:           remote.GuestLogRoot(a.Getenv, a.GOOS),
		Offline:           flags.offline,
		Insecure:          flags.insecure,
		KeepWork:          flags.keepWork,
		MirrorURL:         flags.mirrorURL,
		Environment:       environment,
		LinuxBinary:       linuxBinary,
		LinuxBinarySHA256: pin,
		Abandoned:         abandoned,
		OnStep:            func(step remote.Step) { a.reportGuestStep(step, len(inputs), outputNoun) },
		OnGuestLine: func(line string) {
			if strings.HasPrefix(line, interruptedLinePrefix) {
				guestSaidInterrupted.Store(true)
			}
			a.stderrf("%s\n", line)
		},
	}
	a.stderrf("frostroot: building %s in a Linux guest under QEMU\n", imageRecipe.Image.Name)
	launcher := remote.Launcher{Backend: a.guestBuildBackend(resources)}
	result, err := launcher.Build(ctx, request)
	if err != nil {
		var exitErr *remote.GuestExitError
		if errors.As(err, &exitErr) && exitErr.Code == exitInterrupted && guestSaidInterrupted.Load() {
			// The guest's frostroot said so in the lines relayed above.
			a.reportGuestLogs(result)
			return exitInterrupted
		}
		return a.reportGuestBuildFailure(err, ctx.Err() != nil, imageRecipe, outputNoun, result)
	}
	reproducible := flags.offline && result.Lock.SourceDateEpoch != 0
	buildResult := builder.Result{
		LockPath:              result.LockPath,
		InstalledPackageCount: len(result.Lock.Packages),
		Offline:               flags.offline,
		PythonPackageCount:    len(result.Lock.PyPI),
		SourceDateEpoch:       result.Lock.SourceDateEpoch,
		Reproducible:          reproducible,
		CleanupErr:            result.CleanupErr,
	}
	if disk {
		buildResult.ImagePath = result.OutputPath
	} else {
		buildResult.TarballPath = result.OutputPath
	}
	a.reportBuildSuccess(imageRecipe, buildResult)
	if result.KeptWorkspace != "" {
		a.stderrf("frostroot: the guest's overlay is kept at %s\n", result.KeptWorkspace)
	}
	return exitSuccess
}

// guestBuildBackend returns what the guest runs in: QEMU on this machine,
// unless a test gave a fake.
func (a *App) guestBuildBackend(resources remote.Resources) remote.Backend {
	if a.guestBackend != nil {
		return a.guestBackend
	}
	guestImage := remote.Guest
	if a.guestImage != nil {
		guestImage = *a.guestImage
	}
	return &remote.QEMUBackend{
		Finder:    vm.Finder{Getenv: a.Getenv, GOOS: a.GOOS},
		Image:     guestImage,
		GuestDir:  remote.GuestImageDir(a.Getenv, a.GOOS),
		WorkRoot:  remote.GuestWorkRoot(a.Getenv, a.GOOS),
		Resources: resources,
	}
}

// linuxBinaryPath returns where the Linux frostroot is: beside this one.
func (a *App) linuxBinaryPath() (string, error) {
	executable, err := a.executable()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(executable), linuxBinaryName), nil
}

// guestInterrupts returns the context the first Ctrl-C ends, which
// interrupts the build in the guest as a Ctrl-C interrupts it on Linux, and
// the channel the second closes, which ends the guest at once. SIGTERM and
// SIGHUP count as Ctrl-C.
func (a *App) guestInterrupts() (context.Context, <-chan struct{}, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	abandoned := make(chan struct{})
	if a.interruptContext != nil {
		// A test ends the build itself.
		testCtx, testCancel := a.interruptContext()
		return testCtx, abandoned, func() { testCancel(); cancel() }
	}
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for interrupts := 0; ; {
			select {
			case <-done:
				return
			case <-signals:
			}
			interrupts++
			if interrupts == 1 {
				a.stderrf("\nfrostroot: interrupted; waiting for the build in the guest to clean up (Ctrl-C again to end the guest at once)\n")
				cancel()
				continue
			}
			a.stderrf("\nfrostroot: ending the guest\n")
			close(abandoned)
			return
		}
	}()
	return ctx, abandoned, func() {
		signal.Stop(signals)
		close(done)
		<-finished
		cancel()
	}
}

// reportGuestStep prints the step of a build in the guest that starts.
func (a *App) reportGuestStep(step remote.Step, inputCount int, outputNoun string) {
	switch step {
	case remote.StepCheckHost:
		a.stderrf("frostroot: checking QEMU, the guest image and the free disk\n")
	case remote.StepStartGuest:
		a.stderrf("frostroot: starting the guest; without the Windows Hypervisor Platform that takes about a minute\n")
	case remote.StepInstallBinary:
		a.stderrf("frostroot: putting the Linux frostroot into the guest\n")
	case remote.StepSendFiles:
		a.stderrf("frostroot: sending the build's %s into the guest\n", fileCount(inputCount))
	case remote.StepBuild:
		a.stderrf("frostroot: building in the guest\n")
	case remote.StepFetchOutputs:
		a.stderrf("frostroot: bringing %s and the %s back\n", builder.LockFileName, outputNoun)
	case remote.StepPlace:
		a.stderrf("frostroot: placing the %s\n", outputNoun)
	case remote.StepFetchLogs:
		a.stderrf("frostroot: bringing the build's logs back\n")
	}
}

// fileCount renders "1 file" or "N files".
func fileCount(count int) string {
	if count == 1 {
		return "1 file"
	}
	return strconv.Itoa(count) + " files"
}

// reportGuestBuildFailure explains a build in the guest that failed, and
// returns its exit code: the guest's own, when the build there ran and
// failed, and otherwise as reportBuildFailure decides.
func (a *App) reportGuestBuildFailure(err error, interrupted bool, imageRecipe recipe.Recipe, outputNoun string, result remote.Result) int {
	defer a.reportGuestLogs(result)
	var exitErr *remote.GuestExitError
	if errors.As(err, &exitErr) {
		switch exitErr.Code {
		case exitInterrupted:
			a.stderrf("frostroot: build interrupted; no lock or %s was written\n", outputNoun)
			return exitInterrupted
		case exitUserError, exitBuildFailed:
			// The guest's frostroot said why, in the lines relayed above.
			a.stderrf("frostroot: no lock or %s was written\n", outputNoun)
			return exitErr.Code
		}
		a.stderrf("frostroot: build failed: %v\n", err)
		return exitBuildFailed
	}
	return a.reportBuildFailure(err, interrupted, imageRecipe, "", "")
}

// reportGuestLogs says where what came back of a failed build is, and
// where the overlay was kept.
func (a *App) reportGuestLogs(result remote.Result) {
	if result.LogsDir != "" {
		a.stderrf("frostroot: the build's logs and the guest's console are in %s\n", result.LogsDir)
	}
	if result.KeptWorkspace != "" {
		a.stderrf("frostroot: the guest's overlay is kept at %s\n", result.KeptWorkspace)
	}
}
