package cli

import (
	"context"
	"errors"
	"fmt"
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

// runBuildInGuest builds on Windows: the recipe's files go into a Linux
// guest under QEMU, the Linux frostroot builds there, and the lock and the
// output come back into this recipe directory. It prints as --plain does,
// and exits as the build in the guest did.
func (a *App) runBuildInGuest(options buildOptions) int {
	ctx, abandoned, stopSignalHandling := a.guestInterrupts()
	defer stopSignalHandling()
	options.abandoned = abandoned
	outcome, err := a.build(ctx, options, a.lines())
	if err != nil {
		var exitErr *remote.GuestExitError
		if errors.As(err, &exitErr) && exitErr.Code == exitInterrupted && outcome.guestSaidInterrupted {
			// The guest's frostroot said so in the lines relayed above.
			a.reportGuestLogs(outcome.guest)
			return exitInterrupted
		}
		return a.reportGuestBuildFailure(err, outcome.started && ctx.Err() != nil, outcome.outputNoun, outcome.guest)
	}
	a.reportBuildSuccess(outcome.imageRecipe, outcome.result)
	if outcome.guest.KeptWorkspace != "" {
		a.stderrf("frostroot: the guest's overlay is kept at %s\n", outcome.guest.KeptWorkspace)
	}
	return exitSuccess
}

// buildInGuest is build on Windows.
func (a *App) buildInGuest(ctx context.Context, options buildOptions, out sink) (buildOutcome, error) {
	outcome := buildOutcome{inGuest: true}
	imageRecipe, err := a.readRecipe(true)
	if err != nil {
		return outcome, err
	}
	outcome.imageRecipe = imageRecipe
	family, err := distro.FamilyOf(imageRecipe.Image.Distro)
	if err != nil { // unreachable after validation, but never ignore an error
		return outcome, fixable(err)
	}
	if family == distro.Fedora && options.mirrorURL != "" {
		return outcome, fixable(errFedoraMirror)
	}
	outputNames, err := guestOutputNames(imageRecipe)
	if err != nil { // unreachable after validation, but never ignore an error
		return outcome, fixable(err)
	}
	disk := imageRecipe.Target() == recipe.TargetDisk
	outcome.outputNoun = "tarball"
	if disk {
		outcome.outputNoun = "image"
	}
	// What the guest is sent is checked here as the build checks it there,
	// so that a recipe the build would refuse never starts a guest.
	inputs, err := builder.InputFiles(a.RecipeDir, imageRecipe, options.offline)
	if err != nil {
		return outcome, err
	}
	caBundle, err := readCABundle(options.caBundlePath)
	if err != nil {
		return outcome, err
	}
	if !options.offline && !options.insecure {
		// An offline build fetches nothing, and --insecure verifies nothing.
		caBundle = a.withWindowsRoots(out, caBundle)
	}
	environment, rewrites, err := remote.GuestEnvironment(a.Getenv)
	if err != nil {
		return outcome, err
	}
	resources, err := remote.GuestResources(a.Getenv, 0)
	if err != nil {
		return outcome, err
	}
	linuxBinary, err := a.linuxBinaryPath()
	if err != nil {
		return outcome, fixable(err)
	}
	for _, rewrite := range rewrites {
		out.Note(fmt.Sprintf("frostroot: %s names this machine's loopback, which the guest reaches at %s; the build there uses that\n", rewrite.Name, rewrite.Address))
	}

	// From here until the outputs are placed, no other build or vendor of
	// this user runs in the recipe directory, as on Linux.
	hold, err := builder.HoldRecipeDir(a.Getenv, a.holdRoot, a.RecipeDir, "build")
	if err != nil {
		return outcome, err
	}
	defer hold.Release()

	outcome.started = true
	if options.offline {
		// The pool is checked here as the build checks it there, so that
		// a file vendor has not fetched, or one changed since, is found
		// before a guest starts and the pool crosses into it, not minutes
		// after.
		out.Note(fmt.Sprintf("frostroot: checking the vendored files against %s\n", builder.LockFileName))
		if err := builder.VerifyPool(ctx, a.RecipeDir, imageRecipe); err != nil {
			return outcome, err
		}
	}
	// Whether the guest's own frostroot said the build was interrupted.
	var guestSaidInterrupted atomic.Bool
	// The last line in which the guest's frostroot told a failure's kind.
	var failureLine atomic.Pointer[string]
	request := remote.Request{
		RecipeDir:         a.RecipeDir,
		Inputs:            inputs,
		CABundle:          caBundle,
		LockName:          outputNames[0],
		OutputName:        outputNames[1],
		OutputNoun:        outcome.outputNoun,
		Disk:              disk,
		Lock:              remote.LockIdentity{Distro: string(family), Release: imageRecipe.Image.Release, Arch: imageRecipe.Image.Arch},
		LogNames:          builder.LogNames(),
		LogRoot:           remote.GuestLogRoot(a.Getenv, a.GOOS),
		Offline:           options.offline,
		Insecure:          options.insecure,
		KeepWork:          options.keepWork,
		MirrorURL:         options.mirrorURL,
		Environment:       environment,
		LinuxBinary:       linuxBinary,
		LinuxBinarySHA256: a.pinnedLinuxBinary(),
		Abandoned:         options.abandoned,
		OnStep: func(step remote.Step) {
			out.GuestStep(guestStep{step: step, inputCount: len(inputs), outputNoun: outcome.outputNoun})
		},
		OnGuestLine: func(line string) {
			if strings.HasPrefix(line, guestFailurePrefix) {
				// For the launcher, not the person: the guest's own words
				// for the failure came before it.
				failureLine.Store(&line)
				return
			}
			if strings.HasPrefix(line, interruptedLinePrefix) {
				guestSaidInterrupted.Store(true)
			}
			out.Note(line + "\n")
		},
	}
	out.Note(fmt.Sprintf("frostroot: building %s in a Linux guest under QEMU\n", imageRecipe.Image.Name))
	launcher := remote.Launcher{Backend: a.guestBuildBackend(resources)}
	// The host is checked at the build's first step by the check a page
	// makes before a build, which is the launcher's own.
	launcher.HostCheck = func(ctx context.Context, request remote.Request) error {
		_, err := a.checkReadiness(ctx, &launcher, request)
		return err
	}
	result, err := launcher.Build(ctx, request)
	outcome.guest = result
	outcome.guestSaidInterrupted = guestSaidInterrupted.Load()
	if err != nil {
		if line := failureLine.Load(); line != nil {
			err = withGuestFailureKind(err, *line)
		}
		return outcome, err
	}
	outcome.result = builder.Result{
		LockPath:              result.LockPath,
		InstalledPackageCount: len(result.Lock.Packages),
		Offline:               options.offline,
		PythonPackageCount:    len(result.Lock.PyPI),
		SourceDateEpoch:       result.Lock.SourceDateEpoch,
		Reproducible:          options.offline && result.Lock.SourceDateEpoch != 0,
		CleanupErr:            result.CleanupErr,
	}
	if disk {
		outcome.result.ImagePath = result.OutputPath
	} else {
		outcome.result.TarballPath = result.OutputPath
	}
	return outcome, nil
}

// guestBuildBackend returns what the guest runs in: QEMU on this machine,
// looked for in the qemu directory beside this binary too, where a release
// zip puts it, unless a test gave a fake.
func (a *App) guestBuildBackend(resources remote.Resources) remote.Backend {
	if a.guestBackend != nil {
		return a.guestBackend
	}
	guestImage := remote.Guest
	if a.guestImage != nil {
		guestImage = *a.guestImage
	}
	// A program that cannot say where it is looks for QEMU beside no
	// binary; linuxBinaryPath reports that failure, for the Linux binary.
	binaryDir := ""
	if executable, err := a.executable(); err == nil {
		binaryDir = filepath.Dir(executable)
	}
	return &remote.QEMUBackend{
		Finder:    vm.Finder{Getenv: a.Getenv, GOOS: a.GOOS, BinaryDir: binaryDir},
		Image:     guestImage,
		GuestDir:  remote.GuestImageDir(a.Getenv, a.GOOS),
		WorkRoot:  remote.GuestWorkRoot(a.Getenv, a.GOOS),
		Resources: resources,
	}
}

// pinnedLinuxBinary returns the Linux frostroot's SHA-256 this one pins, or
// "" for none.
func (a *App) pinnedLinuxBinary() string {
	if a.linuxBinaryPin != "" {
		return a.linuxBinaryPin
	}
	return linuxBinarySHA256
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

// guestStepLine is the line that says a step of a build in the guest
// starts, or "" for a step it does not know.
func guestStepLine(step guestStep) string {
	switch step.step {
	case remote.StepCheckHost:
		return "frostroot: checking QEMU, the guest image and the free disk\n"
	case remote.StepStartGuest:
		return "frostroot: starting the guest; without the Windows Hypervisor Platform that takes about a minute\n"
	case remote.StepInstallBinary:
		return "frostroot: putting the Linux frostroot into the guest\n"
	case remote.StepSendFiles:
		return fmt.Sprintf("frostroot: sending the build's %s into the guest\n", fileCount(step.inputCount))
	case remote.StepBuild:
		return "frostroot: building in the guest\n"
	case remote.StepFetchOutputs:
		return fmt.Sprintf("frostroot: bringing %s and the %s back\n", builder.LockFileName, step.outputNoun)
	case remote.StepPlace:
		return fmt.Sprintf("frostroot: placing the %s\n", step.outputNoun)
	case remote.StepFetchLogs:
		return "frostroot: bringing the build's logs back\n"
	}
	return ""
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
func (a *App) reportGuestBuildFailure(err error, interrupted bool, outputNoun string, result remote.Result) int {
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
	return a.reportBuildFailure(err, interrupted, "")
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
