package cli

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"frostroot/internal/builder"
	"frostroot/internal/distro"
	"frostroot/internal/form"
	"frostroot/internal/gui"
	"frostroot/internal/pool"
	"frostroot/internal/recipe"
	"frostroot/internal/remote"
)

// guiCommands is gui.Commands answered by frostroot's own commands: a page
// runs the bodies init, edit, build, vendor, guest fetch and import run,
// each on a copy of the App made for its folder, so that no two requests
// share an App's per-run state and the App the gui command runs in is never
// changed.
type guiCommands struct {
	app *App
	// dataDir is where the GUI keeps its images and the folders it was
	// asked to open; "" when the environment names no such place.
	dataDir string
	// showInFolder opens the file manager at a path.
	showInFolder func(path string) error
	// runInstalledCopy is what import runs its second stage with; nil means
	// a process, as import does. Tests run the stage in this one.
	runInstalledCopy func(ctx context.Context, executablePath string, args []string) (int, error)

	mutex sync.Mutex
	// indexes are the package indexes the form's searches opened, by the
	// image and the trust they were opened with, kept for the server's life
	// as one form keeps them for its own.
	indexes map[string]*packageIndexes
	// storeOffers are the certificates StoreCertificate offered, by their
	// SHA-256, which SaveStoreCertificate takes no other.
	storeOffers map[string]*x509.Certificate

	// rootStore is this machine's store of trusted authorities; nil means
	// Windows' ROOT stores. Tests fake it.
	rootStore rootStore
	// readChain reads the certificates a host presents; nil means
	// pki.PresentedChain. Tests answer it.
	readChain func(ctx context.Context, host string) ([]*x509.Certificate, error)
	// clock is the time a certificate's validity is judged at; nil means
	// the system's.
	clock func() time.Time
	// recycle moves a folder to the Recycle Bin; nil means Windows' own
	// way. Tests record it.
	recycle func(dir string) error
}

// newGuiCommands returns the commands for the App the gui command runs in.
func newGuiCommands(a *App, showInFolder func(path string) error) *guiCommands {
	return &guiCommands{
		app:          a,
		dataDir:      guiDataDir(a.Getenv, a.GOOS),
		showInFolder: showInFolder,
		indexes:      map[string]*packageIndexes{},
		storeOffers:  map[string]*x509.Certificate{},
	}
}

// guiDataDir returns where the GUI keeps what it keeps: under
// %LOCALAPPDATA%, which OneDrive never syncs and which needs no
// administrator, on Windows, and $XDG_DATA_HOME, or ~/.local/share, on
// Linux; "" when none of them is an absolute path.
func guiDataDir(getenv func(string) string, goos string) string {
	if goos == "windows" {
		if localAppData := getenv("LOCALAPPDATA"); filepath.IsAbs(localAppData) {
			return filepath.Join(localAppData, "frostroot")
		}
		return ""
	}
	if dataHome := getenv("XDG_DATA_HOME"); filepath.IsAbs(dataHome) {
		return filepath.Join(dataHome, "frostroot")
	}
	if home := getenv("HOME"); filepath.IsAbs(home) {
		return filepath.Join(home, ".local", "share", "frostroot")
	}
	return ""
}

// imagesDirName is the folder under the data directory new images go in,
// each in a folder named after it.
const imagesDirName = "images"

// openedFileName is the file under the data directory that lists the
// folders the GUI was asked to open, wherever they are.
const openedFileName = "opened.json"

// appFor returns a copy of the App the gui command runs in, for one request
// in dir: what it would print goes to output, line by line, and it reads
// nothing from standard input.
func (c *guiCommands) appFor(dir string, output *lineWriter) *App {
	copied := *c.app
	copied.RecipeDir = dir
	copied.Stdin = strings.NewReader("")
	copied.Stdout = output
	copied.Stderr = output
	// What the App bound to itself is bound to the copy, so that the second
	// stage of an import prints where the copy does.
	copied.runInstalledCopy = c.runInstalledCopy
	if copied.runInstalledCopy == nil {
		copied.runInstalledCopy = copied.startInstalledCopy
	}
	return &copied
}

// lineWriter is what a copied App prints to: each line it completes is
// told, and with flush the rest. Several goroutines may write to it: the
// output of import's second stage is copied by its own.
type lineWriter struct {
	tell    func(line string)
	mutex   sync.Mutex
	partial []byte
}

// Write implements io.Writer.
func (w *lineWriter) Write(data []byte) (int, error) {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	w.partial = append(w.partial, data...)
	for {
		end := slices.Index(w.partial, '\n')
		if end < 0 {
			return len(data), nil
		}
		line := string(w.partial[:end+1])
		w.partial = w.partial[end+1:]
		if w.tell != nil {
			w.tell(line)
		}
	}
}

// flush tells what is left of a line.
func (w *lineWriter) flush() {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	if len(w.partial) > 0 && w.tell != nil {
		w.tell(string(w.partial) + "\n")
	}
	w.partial = nil
}

// notes returns a lineWriter that tells each line as a note.
func notes(report func(gui.Event)) *lineWriter {
	return &lineWriter{tell: func(line string) { report(gui.Event{Kind: gui.EventNote, Text: line}) }}
}

// collected returns a lineWriter that keeps each line in lines.
func collected(lines *[]string) *lineWriter {
	var mutex sync.Mutex
	return &lineWriter{tell: func(line string) {
		mutex.Lock()
		defer mutex.Unlock()
		*lines = append(*lines, line)
	}}
}

// guiSink is a body's sink for a page: everything the body tells becomes an
// event, in the command line's words.
type guiSink struct {
	report func(gui.Event)
}

// unitNames are the units of progress as a page reads them.
var unitNames = map[builder.Unit]string{
	builder.UnitNone:  "",
	builder.UnitBytes: "bytes",
	builder.UnitFiles: "files",
	builder.UnitSteps: "steps",
}

// eventKinds are the kinds of progress event as a page reads them.
var eventKinds = map[builder.EventKind]gui.EventKind{
	builder.EventPhaseStarted:  gui.EventPhaseStarted,
	builder.EventProgress:      gui.EventProgress,
	builder.EventLogLine:       gui.EventLog,
	builder.EventPhaseFinished: gui.EventPhaseFinished,
	builder.EventLogFile:       gui.EventLogFile,
}

// Report implements sink.
func (s *guiSink) Report(event builder.ProgressEvent) {
	told := gui.Event{Kind: eventKinds[event.Kind], Phase: event.Phase.Title()}
	switch event.Kind {
	case builder.EventProgress:
		told.Done, told.Total, told.Unit, told.Summary = event.Done, event.Total, unitNames[event.Unit], event.Summary()
	case builder.EventLogLine, builder.EventLogFile:
		told.Text = event.Line
	}
	s.report(told)
}

// Start implements sink.
func (s *guiSink) Start(work workStart) {
	phases := []string{}
	for _, phase := range work.screen.Phases {
		phases = append(phases, phase.Title())
	}
	s.report(gui.Event{Kind: gui.EventStarted, Title: work.screen.Subtitle, Phases: phases, Text: work.line})
}

// guestStepNames are the steps of a build in the guest as a page reads
// them.
var guestStepNames = map[remote.Step]string{
	remote.StepCheckHost:     "check-host",
	remote.StepStartGuest:    "start-guest",
	remote.StepInstallBinary: "install-binary",
	remote.StepSendFiles:     "send-files",
	remote.StepBuild:         "build",
	remote.StepFetchOutputs:  "fetch-outputs",
	remote.StepPlace:         "place",
	remote.StepFetchLogs:     "fetch-logs",
}

// GuestStep implements sink.
func (s *guiSink) GuestStep(step guestStep) {
	s.report(gui.Event{Kind: gui.EventStep, Step: guestStepNames[step.step], Text: guestStepLine(step)})
}

// Note implements sink.
func (s *guiSink) Note(text string) { s.report(gui.Event{Kind: gui.EventNote, Text: text}) }

// Result implements sink.
func (s *guiSink) Result(text string) { s.report(gui.Event{Kind: gui.EventResult, Text: text}) }

// linesSink keeps what a body tells as lines, for an answer that is not a
// job's: what init or edit would have printed.
type linesSink struct {
	guiSink
}

// newLinesSink returns a sink that keeps every line it is told in lines.
func newLinesSink(lines *[]string) *linesSink {
	var mutex sync.Mutex
	return &linesSink{guiSink{report: func(event gui.Event) {
		if event.Text == "" {
			return
		}
		mutex.Lock()
		defer mutex.Unlock()
		*lines = append(*lines, event.Text)
	}}}
}

// guiFailureKinds are the classifier's kinds as a page reads them.
var guiFailureKinds = map[failureKind]gui.FailureKind{
	failureBuildFailed:              gui.FailureFailed,
	failureInterrupted:              gui.FailureInterrupted,
	failurePackageMissing:           gui.FailurePackageMissing,
	failureArchiveUnreachable:       gui.FailureArchiveUnreachable,
	failureMirrorUnreachable:        gui.FailureMirrorUnreachable,
	failureRecipe:                   gui.FailureRecipe,
	failureFixable:                  gui.FailureFixable,
	failureCertificate:              gui.FailureCertificate,
	failureCannotMount:              gui.FailureCannotMount,
	failureDiskTooSmall:             gui.FailureDiskTooSmall,
	failurePackageCacheConflict:     gui.FailurePackageCacheConflict,
	failureNotLinux:                 gui.FailureNotLinux,
	failureNoMmdebstrap:             gui.FailureNoMmdebstrap,
	failureNoMount:                  gui.FailureNoMount,
	failureNoFedoraTool:             gui.FailureNoFedoraTool,
	failureMkosiVersion:             gui.FailureMkosiVersion,
	failureFedoraOption:             gui.FailureFedoraOption,
	failureUserNamespacesRestricted: gui.FailureUserNamespacesOff,
	failureNoUserNamespaces:         gui.FailureNoUserNamespaces,
	failureWSL1:                     gui.FailureWSL1,
	failureNoDiskTool:               gui.FailureNoDiskTool,
	failureNoKeyring:                gui.FailureNoKeyring,
	failureBadWorkRoot:              gui.FailureBadWorkRoot,
	failureUnwritableOutput:         gui.FailureUnwritableOutput,
	failureNoLock:                   gui.FailureNoLock,
	failureRecipeDirBusy:            gui.FailureRecipeDirBusy,
	failureLockMismatch:             gui.FailureLockMismatch,
	failurePoolIncomplete:           gui.FailurePoolIncomplete,
	failureSourceKey:                gui.FailureSourceKey,
	failureBadSourceDateEpoch:       gui.FailureBadSourceDateEpoch,
	failureNoChecksums:              gui.FailureNoChecksums,
	failureBadLock:                  gui.FailureBadLock,
	failurePoolRead:                 gui.FailurePoolRead,
	failureNoQEMU:                   gui.FailureNoQEMU,
	failureQEMUVersion:              gui.FailureQEMUVersion,
	failureNoGuest:                  gui.FailureNoGuest,
	failureNoLinuxBinary:            gui.FailureNoLinuxBinary,
	failureNoRoom:                   gui.FailureNoRoom,
	failureVMSetting:                gui.FailureVMSetting,
	failureProxyValue:               gui.FailureProxyValue,
	failureOutputInTheWay:           gui.FailureOutputInTheWay,
	failureMissingInput:             gui.FailureMissingInput,
}

// failureOf returns err as a page reads it: the classifier's kind, the exit
// code the command line gives it, and frostroot's words.
func failureOf(err error, kind failureKind) *gui.Failure {
	failure := &gui.Failure{Kind: guiFailureKinds[kind], ExitCode: kind.exitCode(), Message: err.Error(), Host: certificateHost(err)}
	var explained *aptError
	if errors.As(err, &explained) {
		failure.Explanation, failure.Missing = explained.explanation, explained.missing
	}
	return failure
}

// isCertificateFailure reports whether err is a TLS certificate that was
// not trusted, which a page answers by asking for the network's
// certificate authority.
func isCertificateFailure(err error) bool {
	var verification *tls.CertificateVerificationError
	var unknownAuthority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var hostname x509.HostnameError
	return errors.As(err, &verification) || errors.As(err, &unknownAuthority) || errors.As(err, &invalid) || errors.As(err, &hostname)
}

// Readiness implements gui.Commands with the check build makes first.
func (c *guiCommands) Readiness(ctx context.Context) gui.Readiness {
	app := c.appFor("", &lineWriter{})
	ready, err := app.checkReadiness(ctx, nil, remote.Request{})
	answer := gui.Readiness{
		Ready:       err == nil,
		InGuest:     ready.inGuest,
		Mmdebstrap:  ready.mmdebstrap,
		LinuxBinary: ready.linuxBinary,
		GuestDir:    ready.guestDir,
		WorkRoot:    ready.workRoot,
	}
	if err != nil {
		answer.Missing = failureOf(err, classifyFailure(err))
	}
	if ready.inGuest {
		answer.GuestDownloadBytes, answer.GuestDiskBytes = app.pinnedGuestSizes()
	}
	return answer
}

// Images implements gui.Commands: the image folders under the data
// directory, then the folders the GUI was asked to open, each once.
func (c *guiCommands) Images() []gui.Image {
	var dirs []string
	if c.dataDir != "" {
		imagesDir := filepath.Join(c.dataDir, imagesDirName)
		entries, err := os.ReadDir(imagesDir)
		if err == nil {
			for _, entry := range entries {
				dir := filepath.Join(imagesDir, entry.Name())
				if _, err := os.Stat(filepath.Join(dir, recipeFileName)); err == nil && entry.IsDir() {
					dirs = append(dirs, dir)
				}
			}
		}
	}
	for _, dir := range c.openedFolders() {
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	images := []gui.Image{}
	for _, dir := range dirs {
		images = append(images, c.describeImage(dir))
	}
	return images
}

// openedFolders returns the folders the GUI was asked to open.
func (c *guiCommands) openedFolders() []string {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.readOpenedFolders()
}

// readOpenedFolders is openedFolders for a caller that holds c.mutex, so
// that a change to the list is read, made and written under one hold:
// OpenFolder and RemoveImage run concurrently, and a list read before
// another's write would put back what that write removed or drop what it
// added.
func (c *guiCommands) readOpenedFolders() []string {
	if c.dataDir == "" {
		return nil
	}
	content, err := os.ReadFile(filepath.Join(c.dataDir, openedFileName))
	if err != nil {
		return nil
	}
	var dirs []string
	if json.Unmarshal(content, &dirs) != nil {
		return nil // a file that is not the list is no list
	}
	return dirs
}

// describeImage returns what an image folder holds: its recipe, and what
// was made from it.
func (c *guiCommands) describeImage(dir string) gui.Image {
	image := gui.Image{Dir: dir, Opened: !c.madeHere(dir)}
	imageRecipe, err := c.appFor(dir, &lineWriter{}).readRecipe(false)
	if err != nil {
		image.Problem = err.Error()
		return image
	}
	outputNames, err := guestOutputNames(imageRecipe)
	if err != nil { // unreachable after validation, but never ignore an error
		image.Problem = err.Error()
		return image
	}
	family, err := distro.FamilyOf(imageRecipe.Image.Distro)
	if err != nil { // unreachable after validation, but never ignore an error
		image.Problem = err.Error()
		return image
	}
	image.Name, image.Distro, image.Release, image.Target = imageRecipe.Image.Name, string(family), imageRecipe.Image.Release, imageRecipe.Target()
	image.Output = filepath.FromSlash(outputNames[1])
	if outputInfo, err := os.Stat(filepath.Join(dir, image.Output)); err == nil && outputInfo.Mode().IsRegular() {
		image.Built, image.OutputSize = true, outputInfo.Size()
	}
	lockPath := filepath.Join(dir, builder.LockFileName)
	lockInfo, err := os.Stat(lockPath)
	if err != nil {
		return image
	}
	image.Locked, image.LockedAt = true, lockInfo.ModTime().UTC().Format(time.RFC3339)
	image.Vendored, image.VendoredBytes = vendoredPool(dir, lockPath)
	image.Changed, image.ChangedBecause = changedSinceLock(dir, imageRecipe)
	return image
}

// vendoredPool reports whether every file the lock names is in its pool
// with the size the lock records: what an offline build reads. The
// checksums are build --offline's to check. Its size is the sum of the
// sizes the lock records, 0 when it leaves one out: nothing is measured.
func vendoredPool(dir, lockPath string) (bool, int64) {
	lock, err := recipe.LoadLock(lockPath)
	if err != nil {
		return false, 0
	}
	entries, err := pool.Manifest(lock)
	if err != nil || len(entries) == 0 {
		return false, 0
	}
	wheels, err := pool.WheelManifest(lock)
	if err != nil {
		return false, 0
	}
	pools := []struct {
		dir     string
		entries []pool.Entry
	}{
		{filepath.Join(dir, filepath.FromSlash(pool.DirName(lock))), entries},
		{filepath.Join(dir, filepath.FromSlash(pool.WheelsDirName)), wheels},
	}
	total, sized := int64(0), true
	for _, vendored := range pools {
		for _, entry := range vendored.entries {
			info, err := os.Stat(filepath.Join(vendored.dir, entry.FileName))
			if err != nil || !info.Mode().IsRegular() || (entry.Size > 0 && info.Size() != entry.Size) {
				return false, 0
			}
			total += entry.Size
			sized = sized && entry.Size > 0
		}
	}
	if !sized {
		total = 0
	}
	return true, total
}

// OpenFolder implements gui.Commands: a folder with a frostroot.toml is
// remembered, so that Images lists it from now on.
func (c *guiCommands) OpenFolder(dir string) (gui.Image, error) {
	if _, err := os.Stat(filepath.Join(dir, recipeFileName)); err != nil {
		return gui.Image{}, fmt.Errorf("no %s in %s; open the folder an image's recipe is in", recipeFileName, dir)
	}
	if c.dataDir == "" {
		return gui.Image{}, errors.New("there is nowhere to remember the folder: neither LOCALAPPDATA, XDG_DATA_HOME nor HOME is an absolute path")
	}
	if err := c.rememberFolder(dir); err != nil {
		return gui.Image{}, err
	}
	return c.describeImage(dir), nil
}

// rememberFolder adds dir to the opened folders unless it is listed or
// under the images folder, reading and writing the list under one hold of
// c.mutex.
func (c *guiCommands) rememberFolder(dir string) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	opened := c.readOpenedFolders()
	if slices.Contains(opened, dir) || filepath.Dir(dir) == filepath.Join(c.dataDir, imagesDirName) {
		return nil
	}
	content, err := json.MarshalIndent(append(opened, dir), "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.dataDir, 0o755); err != nil {
		return err
	}
	return writeFileAtomically(filepath.Join(c.dataDir, openedFileName), string(content)+"\n")
}

// madeHere reports whether dir is an image folder the GUI made under its
// data directory, rather than one the person's: a folder its own, whose
// whole content may go to the Recycle Bin.
func (c *guiCommands) madeHere(dir string) bool {
	return c.dataDir != "" && filepath.IsAbs(dir) && filepath.Clean(dir) == dir &&
		filepath.Dir(dir) == filepath.Join(c.dataDir, imagesDirName)
}

// RemoveImage implements gui.Commands. A folder the GUI made goes to the
// Recycle Bin, never deleted outright, and only when it is an image's,
// with its recipe in it; an opened folder is only taken off the list.
func (c *guiCommands) RemoveImage(dir string) (gui.Removed, error) {
	if c.madeHere(dir) {
		if _, err := os.Stat(filepath.Join(dir, recipeFileName)); err != nil {
			return gui.Removed{}, fmt.Errorf("no %s in %s, so it is not an image's folder; nothing was moved", recipeFileName, dir)
		}
		recycle := c.recycle
		if recycle == nil {
			recycle = recycleFolder
		}
		if err := recycle(dir); err != nil {
			return gui.Removed{}, fmt.Errorf("moving %s to the Recycle Bin: %w", dir, err)
		}
		return gui.Removed{Recycled: true}, nil
	}
	c.mutex.Lock()
	defer c.mutex.Unlock()
	opened := c.readOpenedFolders()
	if !slices.Contains(opened, dir) {
		return gui.Removed{}, fmt.Errorf("%s is not in the list", dir)
	}
	rest := slices.DeleteFunc(slices.Clone(opened), func(known string) bool { return known == dir })
	content, err := json.MarshalIndent(append([]string{}, rest...), "", "  ")
	if err != nil {
		return gui.Removed{}, err
	}
	if err := writeFileAtomically(filepath.Join(c.dataDir, openedFileName), string(content)+"\n"); err != nil {
		return gui.Removed{}, err
	}
	return gui.Removed{}, nil
}

// guiDefaultPackages returns the packages a new image made in the GUI
// starts with ticked, by the owner's decision of 2026-12-04: init starts
// with none, the GUI with what a course's first lab needs. They are names
// of Ubuntu's catalog; a switch to Fedora keeps python3 and git, which
// Fedora's catalog has too, as it keeps any selection.
func guiDefaultPackages() []string {
	return []string{"build-essential", "python3", "git"}
}

// newImageValues returns the answers a new image made in the GUI starts
// from: init's, which take the timezone from this machine as init does,
// with guiDefaultPackages ticked. The person can untick each one.
func newImageValues(host form.Host) form.Values {
	values := form.Defaults(host)
	values[form.KeyPackages] = guiDefaultPackages()
	return values
}

// startingValues returns the answers the form starts from: the recipe's in
// dir, as edit starts, or a new image's, as init does with the GUI's
// defaults.
func (c *guiCommands) startingValues(app *App, dir string) (form.Values, error) {
	if dir == "" {
		return newImageValues(app.host()), nil
	}
	imageRecipe, err := app.readRecipe(false)
	if err != nil {
		return nil, err
	}
	return form.FromRecipe(imageRecipe), nil
}

// Form implements gui.Commands: every family's and every target's
// questions, as the full-screen form asks them, and the answers they start
// from.
func (c *guiCommands) Form(dir string) (gui.Form, error) {
	app := c.appFor(dir, &lineWriter{})
	values, err := c.startingValues(app, dir)
	if err != nil {
		return gui.Form{}, err
	}
	fields := form.KeepCurrentChoices(form.Fields(app.host()), values)
	return gui.Form{Fields: fields, Values: values}, nil
}

// answered returns the starting answers with answers in place of theirs.
func answered(start, answers form.Values) form.Values {
	merged := start.Clone()
	for key, value := range answers {
		merged[key] = value
	}
	return merged
}

// newImageDir returns the folder a new image of that name goes in, or ""
// when the name cannot be an image's or there is no data directory.
func (c *guiCommands) newImageDir(imageName string) string {
	if c.dataDir == "" || recipe.CheckImageName(imageName) != nil {
		return ""
	}
	return filepath.Join(c.dataDir, imagesDirName, imageName)
}

// answerProblems returns what the form would refuse of the answers: each
// answer of the questions their family and target ask, then the recipe
// they make.
func answerProblems(fields []form.Field, values form.Values) []string {
	problems := []string{}
	asked := form.FieldsFor(fields, form.VariantOf(values), form.Fixed{Family: true, Target: true})
	for _, field := range asked {
		if field.Validate == nil || (field.Kind != form.KindInput && field.Kind != form.KindSearch) {
			continue
		}
		if err := field.Validate(values.String(field.Key)); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", field.Title, err))
		}
	}
	return append(problems, recipe.Validate(form.ToRecipe(values))...)
}

// CheckAnswers implements gui.Commands: what the form's last page shows,
// without writing anything.
func (c *guiCommands) CheckAnswers(dir string, answers form.Values) (gui.Check, error) {
	app := c.appFor(dir, &lineWriter{})
	start, err := c.startingValues(app, dir)
	if err != nil {
		return gui.Check{}, err
	}
	values := answered(start, answers)
	recipePath := ""
	if dir != "" {
		recipePath = filepath.Join(dir, recipeFileName)
	} else if newDir := c.newImageDir(values.String(form.KeyImageName)); newDir != "" {
		recipePath = filepath.Join(newDir, recipeFileName)
	}
	shown := recipePreview(recipePath, c.indexesFor(app, dir))(values)
	return gui.Check{
		Problems:  answerProblems(form.Fields(app.host()), values),
		Heading:   shown.Heading,
		Text:      shown.Text,
		Warning:   shown.Warning,
		Unchanged: shown.Unchanged,
	}, nil
}

// WriteAnswers implements gui.Commands: what init writes for a new image,
// in a folder of its own under the data directory, and edit for one that
// has a recipe, once the form's answers are in.
func (c *guiCommands) WriteAnswers(ctx context.Context, dir string, answers form.Values) (gui.Written, error) {
	if dir != "" {
		return c.writeAnswersIn(ctx, dir, false, "", answers)
	}
	imageName, _ := answers[form.KeyImageName].(string)
	if err := recipe.CheckImageName(imageName); err != nil {
		return gui.Written{Problems: []string{"Image name: " + err.Error()}}, nil
	}
	if c.dataDir == "" {
		return gui.Written{}, errors.New("there is nowhere to put a new image: neither LOCALAPPDATA, XDG_DATA_HOME nor HOME is an absolute path")
	}
	dir = c.newImageDir(imageName)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return gui.Written{}, err
	}
	createdDir := ""
	if err := os.Mkdir(dir, 0o755); err == nil {
		createdDir = dir
	} else if !errors.Is(err, os.ErrExist) {
		return gui.Written{}, err
	}
	return c.writeAnswersIn(ctx, dir, true, createdDir, answers)
}

// writeAnswersIn writes the recipe the answers make into dir: as init
// writes a new image's, which never replaces a recipe, when isNew, and as
// edit rewrites one otherwise. createdDir is the folder made for it, which
// is removed again when nothing was written.
func (c *guiCommands) writeAnswersIn(ctx context.Context, dir string, isNew bool, createdDir string, answers form.Values) (gui.Written, error) {
	var lines []string
	output := collected(&lines)
	command, replace, startDir := "edit", true, dir
	if isNew {
		command, replace, startDir = "init", false, ""
	}
	app := c.appFor(dir, output)
	start, err := c.startingValues(app, startDir)
	if err != nil {
		return gui.Written{Problems: []string{err.Error()}}, nil
	}
	values := answered(start, answers)
	if problems := answerProblems(form.Fields(app.host()), values); len(problems) > 0 {
		removeEmptyDir(createdDir)
		return gui.Written{Problems: problems}, nil
	}
	indexes := c.indexesFor(app, dir)
	if indexes == nil {
		app.ensureKeyClient(nil, false)
	}
	sink := newLinesSink(&lines)
	wrote, err := app.writeAnswers(ctx, recipeAnswers{
		command:    command,
		values:     values,
		recipePath: filepath.Join(dir, recipeFileName),
		replace:    replace,
		indexes:    indexes,
	}, sink)
	output.flush()
	written := gui.Written{Wrote: wrote, Lines: lines}
	if err != nil {
		var problemsErr *recipeError
		if errors.As(err, &problemsErr) && len(problemsErr.problems) > 0 {
			written.Problems = problemsErr.problems
		} else {
			written.Problems = []string{err.Error()}
		}
	}
	if !wrote {
		removeEmptyDir(createdDir)
		return written, nil
	}
	image := c.describeImage(dir)
	written.Image = &image
	return written, nil
}

// removeEmptyDir removes a folder a new image was to go in, which the image
// did not get to fill: os.Remove takes only an empty one.
func removeEmptyDir(dir string) {
	if dir != "" {
		_ = os.Remove(dir) // best effort: what is left is an empty folder
	}
}

// indexesFor returns the package indexes for the image in dir, opened as
// edit opens them: from the mirror the recipe names, its Python index, and
// trusting the certificates it names. It sets app's key client as they do.
// nil when the certificates cannot be read, which app's output has said.
func (c *guiCommands) indexesFor(app *App, dir string) *packageIndexes {
	flags := indexFlags{}
	if dir != "" {
		if imageRecipe, err := app.readRecipe(false); err == nil {
			flags.mirror = imageRecipe.ArchiveURL()
			flags.pythonIndex = imageRecipe.PythonIndexURL()
			flags.certificates = imageRecipe.CertificatePaths()
		}
	}
	key := strings.Join(append([]string{dir, flags.mirror, flags.pythonIndex}, flags.certificates...), "\x00")
	c.mutex.Lock()
	cached := c.indexes[key]
	c.mutex.Unlock()
	if cached != nil {
		app.ensureKeyClient(cached.options.RootCAs, cached.insecure)
		return cached
	}
	opened, ok := app.packageIndexes(&flags)
	if !ok {
		return nil
	}
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.indexes[key] = opened
	return opened
}

// Search implements gui.Commands: the index the form's picker searches,
// which the answers so far choose.
func (c *guiCommands) Search(ctx context.Context, request gui.SearchRequest) (gui.SearchResult, error) {
	app := c.appFor(request.Dir, &lineWriter{})
	start, err := c.startingValues(app, request.Dir)
	if err != nil {
		return gui.SearchResult{}, err
	}
	values := answered(start, request.Answers)
	indexes := c.indexesFor(app, request.Dir)
	if indexes == nil {
		return gui.SearchResult{}, errors.New("the certificates the recipe names cannot be read, so no index is fetched")
	}
	var index form.PackageIndex
	switch request.Field {
	case form.KeyOtherPackages:
		index, err = indexes.Open(ctx, form.IndexRequestFor(values), nil)
	case form.KeyPythonPackages:
		index, err = indexes.OpenPython(ctx, form.IndexRequest{}, nil)
	default:
		return gui.SearchResult{}, fmt.Errorf("%q is no search field", request.Field)
	}
	if err != nil {
		return gui.SearchResult{}, err
	}
	matches, total := index.Search(request.Query, request.Section, request.Limit)
	found := gui.SearchResult{Matches: []gui.Match{}, Total: total, Index: index.Describe()}
	summaries, hasSummaries := index.(form.PackageSummaries)
	for _, match := range matches {
		description := match.Description
		if hasSummaries && description == "" {
			description, _ = summaries.Summary(match.Name)
		}
		found.Matches = append(found.Matches, gui.Match{
			Name: match.Name, Version: match.Version, Component: match.Component,
			Section: match.Section, Description: description, Origin: match.Origin,
		})
	}
	for _, section := range index.SectionsMatching(request.Query) {
		found.Sections = append(found.Sections, gui.Section{Name: section.Name, Count: section.Count})
	}
	if repositories, isRepositories := index.(form.PackageRepositories); isRepositories {
		_, found.Unread = repositories.Sources()
	}
	return found, nil
}

// absoluteOrEmpty refuses a file a page names that is not an absolute
// path: the server's working directory is no folder the person chose.
func absoluteOrEmpty(path, what string) error {
	if path != "" && !filepath.IsAbs(path) {
		return fixable(fmt.Errorf("%s %s is not an absolute path", what, path))
	}
	return nil
}

// Build implements gui.Commands with build's body.
func (c *guiCommands) Build(ctx context.Context, request gui.BuildRequest, report func(gui.Event)) gui.Outcome {
	watch := &certificateWatch{}
	outcome := c.build(ctx, request, watch.watching(report))
	if outcome.Failure != nil && outcome.Failure.Host == "" {
		outcome.Failure.Host = watch.failedHost()
	}
	return outcome
}

// build is Build, without the watch over its lines.
func (c *guiCommands) build(ctx context.Context, request gui.BuildRequest, report func(gui.Event)) gui.Outcome {
	output := notes(report)
	defer output.flush()
	if err := absoluteOrEmpty(request.CABundle, "--ca-bundle"); err != nil {
		return gui.Outcome{Failure: failureOf(err, classifyFailure(err))}
	}
	app := c.appFor(request.Dir, output)
	outcome, err := app.build(ctx, buildOptions{offline: request.Offline, caBundlePath: request.CABundle}, &guiSink{report: report})
	if err != nil {
		return gui.Outcome{Failure: buildFailure(err, outcome, ctx.Err() != nil)}
	}
	result := outcome.result
	built := &gui.Result{
		Output: result.TarballPath, Noun: "tarball", LockPath: result.LockPath,
		Packages: result.InstalledPackageCount, PythonPackages: result.PythonPackageCount,
		Offline: result.Offline, Reproducible: result.Reproducible,
		KeptWorkDir: result.WorkDir, KeptOverlay: outcome.guest.KeptWorkspace,
	}
	if result.ImagePath != "" {
		built.Output, built.Noun = result.ImagePath, "image"
	}
	if result.SourceDateEpoch != 0 {
		built.FrozenAt = formatInstant(result.SourceDateEpoch)
	}
	if result.Offline && !result.Reproducible {
		built.Warnings = append(built.Warnings, fmt.Sprintf("frostroot.lock was written before frostroot 0.6 and records no instant to freeze at, so this %s is not byte-identical with other builds. Run frostroot build online once more, then frostroot vendor, and it will be.", built.Noun))
	}
	if result.CleanupErr != nil {
		built.Warnings = append(built.Warnings, fmt.Sprintf("could not remove the work directory: %v", result.CleanupErr))
	}
	return gui.Outcome{Result: built}
}

// buildFailure returns a failed build as a page reads it, with the exit
// code build gives it. A build in the guest that ran and failed says why in
// the guest's own lines, relayed as notes, and its exit code crosses; its
// kind does when the guest's frostroot told it, and is in-guest otherwise.
func buildFailure(err error, outcome buildOutcome, ctxDone bool) *gui.Failure {
	kind := classifyFailure(err)
	if outcome.started && ctxDone {
		kind = failureInterrupted
	}
	failure := failureOf(err, kind)
	var exitErr *remote.GuestExitError
	var reported *guestFailureError
	if errors.As(err, &exitErr) {
		switch {
		case exitErr.Code == exitInterrupted:
			failure.Kind, failure.ExitCode = gui.FailureInterrupted, exitInterrupted
		case errors.As(err, &reported):
			// Its exit code is the guest's, which the kind was checked
			// against.
			failure = failureOf(err, reported.kind)
		case exitErr.Code == exitUserError:
			failure.Kind, failure.ExitCode = gui.FailureInGuest, exitUserError
		default:
			failure.Kind, failure.ExitCode = gui.FailureFailed, exitBuildFailed
		}
	}
	failure.KeptWorkDir, failure.LogsDir = outcome.result.WorkDir, outcome.guest.LogsDir
	return failure
}

// Vendor implements gui.Commands with vendor's body.
func (c *guiCommands) Vendor(ctx context.Context, request gui.VendorRequest, report func(gui.Event)) gui.Outcome {
	output := notes(report)
	defer output.flush()
	if err := absoluteOrEmpty(request.CABundle, "--ca-bundle"); err != nil {
		return gui.Outcome{Failure: failureOf(err, classifyFailure(err))}
	}
	app := c.appFor(request.Dir, output)
	outcome, err := app.vendor(ctx, vendorOptions{caBundlePath: request.CABundle, prune: request.Prune}, &guiSink{report: report})
	if err != nil {
		return gui.Outcome{Failure: vendorFailure(err, outcome, ctx.Err() != nil)}
	}
	run := outcome.run
	vendored := &gui.Result{
		Output:         filepath.Join(request.Dir, "vendor"),
		Packages:       len(run.entries),
		PythonPackages: len(run.wheelEntries),
		Pruned:         run.pruned,
	}
	for _, summary := range run.summaryByPool {
		vendored.Downloaded += summary.Fetched
		vendored.Present += summary.Present
	}
	return gui.Outcome{Result: vendored}
}

// vendorFailure returns a failed vendor run as a page reads it, with the
// kind and exit code classifyVendorFailure gives it.
func vendorFailure(err error, outcome vendorOutcome, ctxDone bool) *gui.Failure {
	kind := classifyVendorFailure(err, outcome.run != nil, ctxDone)
	failure := failureOf(err, kind)
	if kind == failureBuildFailed && isCertificateFailure(err) {
		failure.Kind = gui.FailureCertificate // a download's, which still exits 2
	}
	if kind == failureBuildFailed && errors.Is(err, pool.ErrNotFound) {
		failure.Explanation = supersededExplanation(outcome.run)
	}
	return failure
}

// GuestFetch implements gui.Commands with guest fetch's body. Its progress
// is the command's own: a note at every tenth.
func (c *guiCommands) GuestFetch(ctx context.Context, request gui.GuestFetchRequest, report func(gui.Event)) gui.Outcome {
	output := notes(report)
	defer output.flush()
	for _, path := range []struct{ path, what string }{{request.From, "--from"}, {request.CABundle, "--ca-bundle"}} {
		if err := absoluteOrEmpty(path.path, path.what); err != nil {
			return gui.Outcome{Failure: failureOf(err, classifyFailure(err))}
		}
	}
	app := c.appFor("", output)
	outcome, err := app.guestFetch(ctx, guestFetchOptions{fromPath: request.From, caBundlePath: request.CABundle, insecure: request.Insecure}, &guiSink{report: report})
	if err != nil {
		return gui.Outcome{Failure: guestFetchFailure(err, outcome, ctx.Err() != nil, request.From != "")}
	}
	return gui.Outcome{Result: &gui.Result{Output: outcome.result.Path, Noun: "guest image", AlreadyThere: outcome.result.AlreadyThere}}
}

// guestFetchFailure returns a failed guest fetch as a page reads it, with
// the kind and exit code classifyGuestFetchFailure gives it.
func guestFetchFailure(err error, outcome guestFetchOutcome, ctxDone, fromFile bool) *gui.Failure {
	kind := classifyGuestFetchFailure(err, outcome.fetching, fromFile, ctxDone)
	failure := failureOf(err, kind)
	switch {
	case kind == failureBuildFailed && isCertificateFailure(err):
		failure.Kind = gui.FailureCertificate // a download's, which still exits 2
	case fromFileRefused(err, outcome.fetching, fromFile, ctxDone):
		failure.Explanation = fromFileExplanation
	}
	return failure
}

// importCannotCancel is what a page is told once import's second stage
// starts: Windows registers the distribution, which nothing interrupts, and
// a failure is undone by the stage itself.
const importCannotCancel = "Windows is registering the distribution, which cannot be interrupted; if it fails, it is unregistered again"

// Import implements gui.Commands with import's body: the tarball the image
// built, registered under %LOCALAPPDATA%\frostroot\wsl\NAME.
func (c *guiCommands) Import(ctx context.Context, request gui.ImportRequest, report func(gui.Event)) gui.Outcome {
	output := notes(report)
	defer output.flush()
	app := c.appFor(request.Dir, output)
	if app.GOOS != "windows" {
		err := fixable(errImportNeedsWindows())
		return gui.Outcome{Failure: failureOf(err, failureFixable)}
	}
	if err := absoluteOrEmpty(request.InstallDir, "the install folder"); err != nil {
		return gui.Outcome{Failure: failureOf(err, failureFixable)}
	}
	imageRecipe, err := app.readRecipe(false)
	if err != nil {
		return gui.Outcome{Failure: failureOf(err, classifyFailure(err))}
	}
	if imageRecipe.Target() != recipe.TargetWSL {
		err := fixable(errors.New("a disk image is written to a disk or attached to a VM; only a WSL tarball is imported"))
		return gui.Outcome{Failure: failureOf(err, failureFixable)}
	}
	outputNames, err := guestOutputNames(imageRecipe)
	if err != nil {
		return gui.Outcome{Failure: failureOf(err, failureFixable)}
	}
	name := request.Name
	if name == "" {
		name = imageRecipe.Image.Name
	}
	installDir := request.InstallDir
	if installDir == "" {
		wslDir := filepath.Join(c.dataDir, "wsl")
		if c.dataDir == "" {
			err := fixable(errors.New("LOCALAPPDATA is not an absolute path, and the distribution goes under it"))
			return gui.Outcome{Failure: failureOf(err, failureFixable)}
		}
		if err := os.MkdirAll(wslDir, 0o755); err != nil {
			return gui.Outcome{Failure: failureOf(fixable(err), failureFixable)}
		}
		installDir = filepath.Join(wslDir, name)
	}
	secondStage := app.runInstalledCopy
	app.runInstalledCopy = func(ctx context.Context, executablePath string, args []string) (int, error) {
		report(gui.Event{Kind: gui.EventCannotCancel, Text: importCannotCancel})
		return secondStage(ctx, executablePath, args)
	}
	outcome, err := app.importTarball(ctx, importOptions{
		name:       name,
		installDir: installDir,
		tarball:    filepath.Join(request.Dir, filepath.FromSlash(outputNames[1])),
	}, &guiSink{report: report})
	if err != nil {
		return gui.Outcome{Failure: importFailure(err, outcome)}
	}
	var warnings []string
	for _, line := range outcome.leftovers {
		warnings = append(warnings, strings.TrimSuffix(line, "\n"))
	}
	return gui.Outcome{Result: &gui.Result{Name: name, Output: installDir, Warnings: warnings}}
}

// importFailure returns a failed import as a page reads it, with its exit
// code. When the second stage failed, it said why in the lines relayed as
// notes.
func importFailure(err error, outcome importOutcome) *gui.Failure {
	code := exitBuildFailed
	message := err.Error()
	var failure *importError
	if errors.As(err, &failure) {
		code = failure.code
		if failure.err == nil {
			message = fmt.Sprintf("import's second stage exited %d; its lines above say why", failure.code)
		}
	}
	kind := gui.FailureFailed
	switch code {
	case exitInterrupted:
		kind = gui.FailureInterrupted
	case exitUserError:
		kind = gui.FailureFixable
	}
	for _, line := range outcome.leftovers {
		message += "\n" + strings.TrimSuffix(line, "\n")
	}
	return &gui.Failure{Kind: kind, ExitCode: code, Message: message}
}

// ShowInFolder implements gui.Commands.
func (c *guiCommands) ShowInFolder(path string) error {
	if c.showInFolder == nil {
		return errors.New("there is no file manager to show it in")
	}
	return c.showInFolder(path)
}

// guiCommands is what the gui command serves.
var _ gui.Commands = (*guiCommands)(nil)
