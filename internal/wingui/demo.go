package wingui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"frostroot/internal/form"
	"frostroot/internal/gui"
)

// DemoSpec is what FROSTROOT_WINDOW_DEMO asks for: the screen the window
// opens on, against a gui.Commands that builds nothing, and the DPI it is
// laid out for, 0 for the monitor's.
type DemoSpec struct {
	Screen string
	DPI    int
	// Tab is the title of the tab the form opens on, "" for its first.
	Tab string
}

// ParseDemo reads a demo's spec: "screen=new,tab=Packages,dpi=144", each
// part optional.
func ParseDemo(spec string) (DemoSpec, error) {
	parsed := DemoSpec{Screen: "home"}
	for _, part := range strings.Split(spec, ",") {
		name, value, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch name {
		case "":
		case "screen":
			if !slices.Contains(DemoScreens(), value) {
				return DemoSpec{}, fmt.Errorf("no demo screen is called %q; there are %s", value, strings.Join(DemoScreens(), ", "))
			}
			parsed.Screen = value
		case "dpi":
			dpi, err := strconv.Atoi(value)
			if err != nil || dpi < 96 || dpi > 480 {
				return DemoSpec{}, fmt.Errorf("dpi=%s is not a DPI between 96 and 480", value)
			}
			parsed.DPI = dpi
		case "tab":
			parsed.Tab = value
		default:
			return DemoSpec{}, fmt.Errorf("a demo has screen=, tab= and dpi=, not %q", name)
		}
	}
	return parsed, nil
}

// DemoScreens returns the screens a demo can open on.
func DemoScreens() []string {
	return []string{
		"home", "home-empty", "setup-guest", "setup-qemu", "new", "edit",
		"build", "stopping", "done", "canceled", "vendor-done", "offline-done",
		"guest", "guest-fetch", "guest-done", "import", "import-taken", "import-done",
		"fail-package", "fail-guest", "fail-qemu", "fail-disk", "fail-archive", "fail-mirror",
		"fail-certificate", "fail-certificate-store", "fail-build", "fail-in-guest",
		"fail-lock", "fail-pool", "fail-recipe", "fail-fixable",
		"delete", "remove",
	}
}

// The demo's images.
const (
	demoLab     = `C:\Users\you\AppData\Local\frostroot\images\lab`
	demoCourse  = `C:\Users\you\AppData\Local\frostroot\images\course`
	demoRouter  = `D:\work\router`
	demoBroken  = `D:\work\old`
	demoOutput  = `dist\lab-ubuntu-24.04-amd64.tar.gz`
	demoMissing = "libfoo-dev"
)

// Demo is a gui.Commands that builds nothing and touches nothing: it
// answers from what it holds, and its jobs tell made-up events. It is what
// the window runs against with FROSTROOT_WINDOW_DEMO, so that every screen
// can be looked at without a build.
type Demo struct {
	// Pace is how long a job waits between two events; 0 tells them all at
	// once.
	Pace time.Duration

	mutex     sync.Mutex
	readiness gui.Readiness
	images    []gui.Image
	values    map[string]form.Values
	// outcome is how the next job ends, when it is not left to succeed,
	// and endless makes a job run until it is canceled.
	outcome *gui.Outcome
	endless bool
	// quick makes the next job tell its events without waiting between
	// them: a screen that shows how a job ended is opened on that end.
	quick bool
	// storeFound makes StoreCertificate offer a certificate.
	storeFound bool
}

// NewDemo returns a demo with three images: one built, one built and
// vendored, one a disk image never built, and a folder whose recipe does
// not read.
func NewDemo() *Demo {
	demo := &Demo{
		readiness: gui.Readiness{Ready: true, InGuest: true, GuestDownloadBytes: 311 << 20, GuestDiskBytes: 2 << 30},
		values:    map[string]form.Values{},
	}
	lab := form.Defaults(form.Host{})
	lab[form.KeyPackages] = []string{"build-essential", "python3", "git"}
	lab[form.KeyOtherPackages] = "htop " + demoMissing
	lab[form.KeyTimezone] = "Europe/Istanbul"
	lab[form.KeyRelease] = "24.04"
	lab[form.KeyArchiveURL] = ""
	course := lab.Clone()
	course[form.KeyImageName], course[form.KeyUserName], course[form.KeyOtherPackages] = "course", "student", "tmux"
	course[form.KeyStartAsRoot] = true
	router := lab.Clone()
	router[form.KeyImageName], router[form.KeyTarget], router[form.KeyPackages], router[form.KeyOtherPackages] = "router", targetDisk, []string{}, "nftables"
	demo.values[demoLab], demo.values[demoCourse], demo.values[demoRouter] = lab, course, router
	demo.images = []gui.Image{
		{Dir: demoLab, Name: "lab", Distro: familyUbuntu, Release: "24.04", Target: targetWSL, Locked: true, LockedAt: "2026-12-07T09:14:00Z", Output: demoOutput, Built: true, OutputSize: 412 << 20},
		{Dir: demoCourse, Name: "course", Distro: familyUbuntu, Release: "24.04", Target: targetWSL, Locked: true, LockedAt: "2026-11-30T15:02:00Z", Output: `dist\course-ubuntu-24.04-amd64.tar.gz`, Built: true, OutputSize: 398 << 20, Vendored: true, VendoredBytes: 356 << 20},
		{Dir: demoRouter, Opened: true, Name: "router", Distro: familyUbuntu, Release: "26.04", Target: targetDisk, Output: `dist\router-ubuntu-26.04-amd64.img`},
		{Dir: demoBroken, Opened: true, Problem: `frostroot.toml: toml: line 4: expected "=" after the key`},
	}
	return demo
}

// Readiness implements gui.Commands.
func (d *Demo) Readiness(context.Context) gui.Readiness {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	return d.readiness
}

// Images implements gui.Commands.
func (d *Demo) Images() []gui.Image {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	return slices.Clone(d.images)
}

// OpenFolder implements gui.Commands: every folder holds an image called
// after it.
func (d *Demo) OpenFolder(dir string) (gui.Image, error) {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	for _, image := range d.images {
		if image.Dir == dir {
			return image, nil
		}
	}
	values := form.Defaults(form.Host{})
	values[form.KeyImageName] = baseName(dir)
	image := d.putLocked(dir, values)
	image.Opened = true
	d.images[len(d.images)-1].Opened = true
	return image, nil
}

// RemoveImage implements gui.Commands: the image leaves the list, and an
// image of the demo's own folder is said to be in the Recycle Bin.
func (d *Demo) RemoveImage(dir string) (gui.Removed, error) {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	for index, image := range d.images {
		if image.Dir == dir {
			d.images = slices.Delete(d.images, index, index+1)
			delete(d.values, dir)
			return gui.Removed{Recycled: !image.Opened}, nil
		}
	}
	return gui.Removed{}, fmt.Errorf("%s is not in the list", dir)
}

// putLocked keeps values as the answers of the image in dir, and returns
// the image they describe.
func (d *Demo) putLocked(dir string, values form.Values) gui.Image {
	d.values[dir] = values
	image := gui.Image{
		Dir: dir, Name: values.String(form.KeyImageName), Distro: string(form.Family(values)),
		Release: values.String(form.KeyRelease), Target: form.Target(values),
	}
	for index, known := range d.images {
		if known.Dir == dir {
			image.Locked, image.LockedAt, image.Built, image.Output, image.OutputSize = known.Locked, known.LockedAt, known.Built, known.Output, known.OutputSize
			image.Changed, image.ChangedBecause = known.Locked, "frostroot.toml changed since frostroot.lock was written; run frostroot build"
			image.Opened = known.Opened
			d.images[index] = image
			return image
		}
	}
	d.images = append(d.images, image)
	return image
}

// Form implements gui.Commands with the form's own questions.
func (d *Demo) Form(dir string) (gui.Form, error) {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	fields := form.Fields(form.Host{})
	if dir == "" {
		values := form.Defaults(form.Host{})
		values[form.KeyPackages] = []string{"build-essential", "python3", "git"}
		values[form.KeyTimezone] = "Europe/Istanbul"
		return gui.Form{Fields: fields, Values: values}, nil
	}
	values, known := d.values[dir]
	if !known {
		return gui.Form{}, fmt.Errorf("no frostroot.toml in %s", dir)
	}
	return gui.Form{Fields: form.KeepCurrentChoices(fields, values), Values: values.Clone()}, nil
}

// mergedLocked returns the answers of dir, or a new image's, with answers
// in place of theirs.
func (d *Demo) mergedLocked(dir string, answers form.Values) form.Values {
	merged := form.Defaults(form.Host{})
	if known, has := d.values[dir]; has {
		merged = known.Clone()
	}
	for key, value := range answers {
		merged[key] = value
	}
	return merged
}

// problemsOf returns what the form's own checks refuse of values.
func problemsOf(values form.Values) []string {
	problems := []string{}
	for _, field := range form.FieldsFor(form.Fields(form.Host{}), form.VariantOf(values), form.Fixed{Family: true, Target: true}) {
		if field.Validate == nil || (field.Kind != form.KindInput && field.Kind != form.KindSearch) {
			continue
		}
		if err := field.Validate(values.String(field.Key)); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", field.Title, err))
		}
	}
	return problems
}

// CheckAnswers implements gui.Commands with the form's own checks and its
// summary in place of the recipe.
func (d *Demo) CheckAnswers(dir string, answers form.Values) (gui.Check, error) {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	values := d.mergedLocked(dir, answers)
	check := gui.Check{Problems: problemsOf(values), Heading: "What frostroot.toml will say", Text: form.Summary(values)}
	if slices.Contains(splitNames(values.String(form.KeyOtherPackages)), demoMissing) {
		check.Warning = demoMissing + " is not in Ubuntu " + values.String(form.KeyRelease) + "'s archive. The build will say so if no source has it."
	}
	return check, nil
}

// WriteAnswers implements gui.Commands: the answers are kept, and nothing
// is written.
func (d *Demo) WriteAnswers(_ context.Context, dir string, answers form.Values) (gui.Written, error) {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	values := d.mergedLocked(dir, answers)
	if problems := problemsOf(values); len(problems) > 0 {
		return gui.Written{Problems: problems}, nil
	}
	if dir == "" {
		dir = `C:\Users\you\AppData\Local\frostroot\images\` + values.String(form.KeyImageName)
		if _, taken := d.values[dir]; taken {
			return gui.Written{Problems: []string{"frostroot.toml already exists in " + dir + "; frostroot init never replaces one"}}, nil
		}
	}
	image := d.putLocked(dir, values)
	return gui.Written{Wrote: true, Image: &image, Lines: []string{"wrote frostroot.toml\n"}}, nil
}

// WriteNewImage implements gui.Commands.
func (d *Demo) WriteNewImage(ctx context.Context, folder string, answers form.Values) (gui.Written, error) {
	if folder == "" {
		return d.WriteAnswers(ctx, "", answers)
	}
	d.mutex.Lock()
	defer d.mutex.Unlock()
	values := d.mergedLocked("", answers)
	if problems := problemsOf(values); len(problems) > 0 {
		return gui.Written{Problems: problems}, nil
	}
	image := d.putLocked(folder, values)
	return gui.Written{Wrote: true, Image: &image}, nil
}

// demoIndex is what the demo's searches find.
var demoIndex = []gui.Match{
	{Name: "htop", Version: "3.3.0-4build1", Description: "interactive processes viewer"},
	{Name: "hyperfine", Version: "1.18.0-2build1", Description: "command-line benchmarking tool"},
	{Name: "tmux", Version: "3.4-1ubuntu0.1", Description: "terminal multiplexer"},
	{Name: "tree", Version: "2.1.1-2ubuntu3", Description: "displays an indented directory tree, in color"},
	{Name: "ripgrep", Version: "14.1.0-1", Description: "recursively searches directories for a regex pattern"},
	{Name: "requests", Description: "Python HTTP for Humans."},
	{Name: "numpy", Description: "Fundamental package for array computing in Python"},
}

// Search implements gui.Commands over a handful of names.
func (d *Demo) Search(_ context.Context, request gui.SearchRequest) (gui.SearchResult, error) {
	found := gui.SearchResult{Matches: []gui.Match{}, Index: "Ubuntu's archive (a demo's handful of names)"}
	for _, match := range demoIndex {
		if strings.Contains(match.Name, strings.ToLower(request.Query)) {
			found.Matches = append(found.Matches, match)
		}
	}
	found.Total = len(found.Matches)
	return found, nil
}

// tell tells event and waits pace, or less when ctx ends.
func tell(ctx context.Context, report func(gui.Event), event gui.Event, pace time.Duration) {
	report(event)
	if pace > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(pace):
		}
	}
}

// interrupted is how a job that was canceled ends.
func interrupted() gui.Outcome {
	return gui.Outcome{Failure: &gui.Failure{Kind: gui.FailureInterrupted, ExitCode: 130, Message: "frostroot build: interrupted; nothing was written"}}
}

// run tells a job's events, then ends as the demo was told to end the next
// job, or with result.
func (d *Demo) run(ctx context.Context, report func(gui.Event), events []gui.Event, result gui.Result) gui.Outcome {
	d.mutex.Lock()
	outcome, endless, pace := d.outcome, d.endless, d.Pace
	if d.quick {
		pace = 0
	}
	d.outcome, d.endless, d.quick = nil, false, false
	d.mutex.Unlock()
	for _, event := range events {
		if ctx.Err() != nil {
			return interrupted()
		}
		tell(ctx, report, event, pace)
	}
	if endless {
		<-ctx.Done()
		// A real build cleans up before it returns.
		if pace > 0 {
			time.Sleep(10 * pace)
		}
		return interrupted()
	}
	if outcome != nil {
		return *outcome
	}
	return gui.Outcome{Result: &result}
}

// buildEvents are what a build in the guest tells, with a log long enough
// to scroll.
func buildEvents() []gui.Event {
	events := []gui.Event{
		{Kind: gui.EventStep, Step: "check-host", Text: "frostroot build: checking this PC\n"},
		{Kind: gui.EventStep, Step: "start-guest", Text: "frostroot build: starting the Linux guest\n"},
		{Kind: gui.EventNote, Text: "frostroot build: the guest answers after 41 s\n"},
		{Kind: gui.EventStep, Step: "install-binary", Text: "frostroot build: installing frostroot in the guest\n"},
		{Kind: gui.EventStep, Step: "send-files", Text: "frostroot build: sending the recipe\n"},
		{Kind: gui.EventStep, Step: "build", Text: "frostroot build: building in the guest\n"},
		{Kind: gui.EventStarted, Title: "lab", Phases: []string{"Resolving packages", "Downloading packages", "Unpacking", "Configuring", "Python packages", "Writing the tarball"}},
		{Kind: gui.EventLogFile, Text: "/var/tmp/frostroot-work/lab/build.log\n"},
		{Kind: gui.EventPhaseStarted, Phase: "Resolving packages"},
	}
	for index := 1; index <= 40; index++ {
		events = append(events, gui.Event{Kind: gui.EventLog, Phase: "Resolving packages", Text: fmt.Sprintf("Get:%d http://archive.ubuntu.com/ubuntu noble/main amd64 Packages [%d kB]\n", index, 1200+index*17)})
	}
	events = append(events, gui.Event{Kind: gui.EventPhaseFinished, Phase: "Resolving packages"}, gui.Event{Kind: gui.EventPhaseStarted, Phase: "Downloading packages"})
	for index := 1; index <= 60; index++ {
		events = append(events,
			gui.Event{Kind: gui.EventProgress, Phase: "Downloading packages", Done: int64(index) * 3 << 20, Total: 180 << 20, Unit: "bytes", Summary: fmt.Sprintf("%d of 180 MB", index*3)},
			gui.Event{Kind: gui.EventLog, Phase: "Downloading packages", Text: fmt.Sprintf("Get:%d http://archive.ubuntu.com/ubuntu noble/main amd64 libexample%d amd64 1.%d-1ubuntu2 [%d kB]\n", index, index, index, 300+index*9)})
	}
	return append(events, gui.Event{Kind: gui.EventPhaseFinished, Phase: "Downloading packages"}, gui.Event{Kind: gui.EventPhaseStarted, Phase: "Unpacking"},
		gui.Event{Kind: gui.EventLog, Phase: "Unpacking", Text: "I: extracting archives...\n"})
}

// Build implements gui.Commands: the image is built once the events are
// told, unless the demo was told how the job ends.
func (d *Demo) Build(ctx context.Context, request gui.BuildRequest, report func(gui.Event)) gui.Outcome {
	outcome := d.run(ctx, report, buildEvents(), gui.Result{
		Output: joinPath(request.Dir, demoOutput), Noun: "tarball", Packages: 512, PythonPackages: 3,
		Offline: request.Offline, Reproducible: request.Offline, FrozenAt: "2026-12-08 09:14:00 UTC",
	})
	if outcome.Result != nil {
		d.mutex.Lock()
		for index := range d.images {
			if d.images[index].Dir == request.Dir {
				d.images[index].Built, d.images[index].Locked, d.images[index].Changed = true, true, false
				d.images[index].LockedAt, d.images[index].OutputSize = "2026-12-08T09:14:00Z", 412<<20
			}
		}
		d.mutex.Unlock()
	}
	return outcome
}

// Vendor implements gui.Commands.
func (d *Demo) Vendor(ctx context.Context, request gui.VendorRequest, report func(gui.Event)) gui.Outcome {
	events := []gui.Event{
		{Kind: gui.EventStarted, Title: "lab", Phases: []string{"Downloading packages", "Downloading wheels"}},
		{Kind: gui.EventPhaseStarted, Phase: "Downloading packages"},
	}
	for index := 1; index <= 20; index++ {
		events = append(events, gui.Event{Kind: gui.EventProgress, Phase: "Downloading packages", Done: int64(index * 25), Total: 512, Unit: "files", Summary: fmt.Sprintf("%d of 512 files", index*25)})
	}
	outcome := d.run(ctx, report, events, gui.Result{Output: joinPath(request.Dir, "vendor"), Packages: 512, PythonPackages: 3, Downloaded: 498, Present: 17})
	if outcome.Result != nil {
		d.mutex.Lock()
		for index := range d.images {
			if d.images[index].Dir == request.Dir {
				d.images[index].Vendored, d.images[index].VendoredBytes = true, 356<<20
			}
		}
		d.mutex.Unlock()
	}
	return outcome
}

// GuestFetch implements gui.Commands with guest fetch's own notes: one at
// every tenth.
func (d *Demo) GuestFetch(ctx context.Context, _ gui.GuestFetchRequest, report func(gui.Event)) gui.Outcome {
	events := []gui.Event{{Kind: gui.EventNote, Text: "frostroot guest fetch: downloading frostroot-guest-0.9.0.img.gz, 311 MB\n"}}
	for tenth := 1; tenth <= 9; tenth++ {
		events = append(events, gui.Event{Kind: gui.EventNote, Text: fmt.Sprintf("frostroot guest fetch: %d%% of 311 MB\n", tenth*10)})
	}
	outcome := d.run(ctx, report, events, gui.Result{Output: `C:\Users\you\AppData\Local\frostroot\guest\frostroot-guest.img`, Noun: "guest image"})
	if outcome.Result != nil {
		d.mutex.Lock()
		d.readiness.Ready, d.readiness.Missing = true, nil
		d.mutex.Unlock()
	}
	return outcome
}

// Import implements gui.Commands.
func (d *Demo) Import(ctx context.Context, request gui.ImportRequest, report func(gui.Event)) gui.Outcome {
	events := []gui.Event{
		{Kind: gui.EventNote, Text: "frostroot import: copying the tarball\n"},
		{Kind: gui.EventCannotCancel, Text: "Windows is registering the distribution, which cannot be interrupted; if it fails, it is unregistered again"},
		{Kind: gui.EventNote, Text: "frostroot import: registering " + request.Name + "\n"},
	}
	return d.run(ctx, report, events, gui.Result{Name: request.Name, Output: request.InstallDir})
}

// ShowInFolder implements gui.Commands: a demo opens nothing.
func (d *Demo) ShowInFolder(path string) error {
	return fmt.Errorf("this is a demo: there is no %s to show", path)
}

// AddCertificate implements gui.Commands.
func (d *Demo) AddCertificate(_, file string) (string, error) {
	return "certs/" + strings.TrimSuffix(strings.TrimSuffix(baseName(file), ".crt"), ".cer") + ".pem", nil
}

// CheckFolder implements gui.Commands: a folder called "full" holds other
// files, and one of the demo's images holds an image.
func (d *Demo) CheckFolder(folder string) gui.FolderCheck {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	if _, known := d.values[folder]; known {
		return gui.FolderCheck{Folder: folder, HasImage: true, Problem: "frostroot.toml already exists in " + folder}
	}
	if baseName(folder) == "full" {
		return gui.FolderCheck{Folder: folder, Problem: folder + " holds other files"}
	}
	return gui.FolderCheck{Folder: folder, Usable: true}
}

// CheckImportName implements gui.Commands: "Ubuntu" is taken.
func (d *Demo) CheckImportName(name string) gui.NameCheck {
	switch {
	case name == "":
		return gui.NameCheck{Name: name, Offered: true, Problem: "frostroot import: a distribution needs a name"}
	case strings.EqualFold(name, "ubuntu"), name == "taken":
		return gui.NameCheck{Name: name, Offered: true, Problem: "frostroot import: WSL already has a distribution called " + name + ".", Suggestion: name + "-2"}
	}
	return gui.NameCheck{Name: name, Offered: true, Free: true}
}

// StoreCertificate implements gui.Commands.
func (d *Demo) StoreCertificate(_ context.Context, host string) (gui.StoreCertificate, error) {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	if !d.storeFound {
		return gui.StoreCertificate{Host: host, Problem: "no authority in this PC's store signed it"}, nil
	}
	return gui.StoreCertificate{
		Host: host, Found: true, Subject: "CN=Example Corp Inspection Root CA, O=Example Corp", Issuer: "CN=Example Corp Inspection Root CA, O=Example Corp",
		NotBefore: "2024-01-15T00:00:00Z", NotAfter: "2034-01-12T23:59:59Z",
		SHA256: "9f2b4c1d7e8a60355b1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a",
	}, nil
}

// SaveStoreCertificate implements gui.Commands.
func (d *Demo) SaveStoreCertificate(string) (string, error) {
	return "", errors.New("this is a demo: no certificate is written")
}

// Demo is a gui.Commands.
var _ gui.Commands = (*Demo)(nil)

// demoFailures are the failures a demo's screens show, by the screen's
// name.
var demoFailures = map[string]gui.Failure{
	"fail-package": {Kind: gui.FailurePackageMissing, ExitCode: 1, Message: "frostroot build: E: Unable to locate package " + demoMissing,
		Explanation: demoMissing + " is in none of the repositories this image uses: Ubuntu 24.04's archive (main, universe).", Missing: []string{demoMissing}},
	"fail-guest":   {Kind: gui.FailureNoGuest, ExitCode: 1, Message: `frostroot build: no guest image at C:\Users\you\AppData\Local\frostroot\guest; get it with: frostroot guest fetch`},
	"fail-qemu":    {Kind: gui.FailureNoQEMU, ExitCode: 1, Message: `frostroot build: qemu-system-x86_64.exe was not found beside frostroot.exe, in qemu\ beside it, or on PATH; unpack QEMU 9 or newer into C:\Users\you\frostroot\qemu`},
	"fail-disk":    {Kind: gui.FailureNoRoom, ExitCode: 1, Message: `frostroot build: C:\Users\you\AppData\Local\frostroot has 1.8 GB free and a build needs 4 GB; free some, or set XDG_CACHE_HOME to a folder on a larger disk`},
	"fail-archive": {Kind: gui.FailureArchiveUnreachable, ExitCode: 1, Message: "frostroot build: E: Failed to fetch http://archive.ubuntu.com/ubuntu/dists/noble/InRelease  Could not connect to archive.ubuntu.com:80", Explanation: "The archive was not reached: archive.ubuntu.com."},
	"fail-mirror":  {Kind: gui.FailureMirrorUnreachable, ExitCode: 1, Message: "frostroot build: the mirror http://mirror.example.internal/ubuntu did not answer: dial tcp: lookup mirror.example.internal: no such host"},
	"fail-certificate": {Kind: gui.FailureCertificate, ExitCode: 2, Host: "archive.ubuntu.com:443",
		Message: "frostroot build: fetching https://archive.ubuntu.com/ubuntu/dists/noble/InRelease: tls: failed to verify certificate: x509: certificate signed by unknown authority"},
	"fail-build": {Kind: gui.FailureFailed, ExitCode: 2, Message: "frostroot build: mmdebstrap exited 25: E: setup failed: E: command exited with status 100",
		KeptWorkDir: "/var/tmp/frostroot-work/lab", LogsDir: `C:\Users\you\AppData\Local\frostroot\logs\lab-20261208-091400`},
	"fail-in-guest": {Kind: gui.FailureInGuest, ExitCode: 1, Message: "frostroot build: the build in the guest exited 1; its lines above say why"},
	"fail-lock":     {Kind: gui.FailureLockMismatch, ExitCode: 1, Message: "frostroot build: frostroot.toml changed since frostroot.lock was written: packages added: htop; build online to write a new lock"},
	"fail-pool":     {Kind: gui.FailurePoolIncomplete, ExitCode: 1, Message: "frostroot build: vendor/debs lacks 3 of the 512 files frostroot.lock names: libssl3t64_3.0.13-0ubuntu3.4_amd64.deb, …; run frostroot vendor"},
	"fail-recipe":   {Kind: gui.FailureRecipe, ExitCode: 1, Message: `frostroot build: user.name "Student" is not a user name: lowercase letters, digits, - and _, starting with a letter`},
	"fail-fixable":  {Kind: gui.FailureRecipeDirBusy, ExitCode: 1, Message: `frostroot build: another frostroot is working in C:\Users\you\AppData\Local\frostroot\images\lab; wait for it, or stop it`},
}

// openDemoScreen takes the window to a demo's screen, by doing with the
// Controller what a person would have done to get there.
func (c *Controller) openDemoScreen(demo *Demo, screen string) {
	demo.mutex.Lock()
	demo.quick = true
	demo.mutex.Unlock()
	if failure, fails := demoFailures[screen]; fails {
		demo.mutex.Lock()
		demo.outcome = &gui.Outcome{Failure: &failure}
		demo.mutex.Unlock()
		c.startBuild(demoLab, false)
		return
	}
	switch screen {
	case "home-empty":
		demo.mutex.Lock()
		demo.images = nil
		demo.mutex.Unlock()
		c.selected = ""
		c.navigate(route{name: routeHome})
	case "setup-guest", "setup-qemu":
		missing := demoFailures["fail-guest"]
		if screen == "setup-qemu" {
			missing = demoFailures["fail-qemu"]
		}
		demo.mutex.Lock()
		demo.readiness.Ready, demo.readiness.Missing = false, &missing
		demo.mutex.Unlock()
		c.navigate(route{name: routeHome})
	case "new":
		c.navigate(route{name: routeForm})
	case "edit":
		c.navigate(route{name: routeForm, dir: demoLab})
	case "build", "stopping":
		demo.mutex.Lock()
		demo.endless = true
		demo.mutex.Unlock()
		c.startBuild(demoLab, false)
		if screen == "stopping" {
			c.host.After("demo-stop", 2*time.Second, c.cancelJob)
		}
	case "canceled":
		outcome := interrupted()
		demo.mutex.Lock()
		demo.outcome = &outcome
		demo.mutex.Unlock()
		c.startBuild(demoLab, false)
	case "done":
		c.startBuild(demoLab, false)
	case "offline-done":
		c.startBuild(demoCourse, true)
	case "vendor-done":
		c.startVendor(demoLab)
	case "guest":
		c.navigate(route{name: routeGuest})
	case "guest-fetch":
		demo.mutex.Lock()
		demo.endless = true
		demo.mutex.Unlock()
		c.startGuestFetch(gui.GuestFetchRequest{})
	case "guest-done":
		c.thenBuild = demoLab
		c.startGuestFetch(gui.GuestFetchRequest{})
	case "import":
		c.navigate(route{name: routeImport, dir: demoLab})
	case "import-taken":
		c.navigate(route{name: routeImport, dir: demoLab})
		var rename func()
		rename = func() {
			if c.importing == nil {
				c.host.After("demo-import", 20*time.Millisecond, rename)
				return
			}
			c.Changed("wsl-name", "Ubuntu")
			c.checkImportName()
		}
		rename()
	case "import-done":
		c.startImport(gui.ImportRequest{Dir: demoLab, Name: "lab"})
	case "delete", "remove":
		c.selected = demoLab
		if screen == "remove" {
			c.selected = demoRouter
		}
		c.removing = c.selected
		c.render()
	case "fail-certificate-store":
		failure := demoFailures["fail-certificate"]
		demo.mutex.Lock()
		demo.outcome, demo.storeFound = &gui.Outcome{Failure: &failure}, true
		demo.mutex.Unlock()
		c.startBuild(demoLab, false)
	}
}

// StartDemo shows the first page and then goes to the demo's screen, once
// home knows the images.
func (c *Controller) StartDemo(demo *Demo, spec DemoSpec) {
	screen := spec.Screen
	c.firstTab = spec.Tab
	c.Start()
	var open func()
	open = func() {
		if !c.loaded {
			c.host.After("demo-open", 20*time.Millisecond, open)
			return
		}
		c.openDemoScreen(demo, screen)
	}
	c.host.Post(open)
}
