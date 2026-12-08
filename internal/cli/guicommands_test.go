package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"frostroot/internal/builder"
	"frostroot/internal/form"
	"frostroot/internal/gui"
	"frostroot/internal/recipe"
)

// eventLog records what a job tells a page.
type eventLog struct {
	mutex  sync.Mutex
	events []gui.Event
}

func (l *eventLog) report(event gui.Event) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.events = append(l.events, event)
}

// ofKind returns the events of kind.
func (l *eventLog) ofKind(kind gui.EventKind) []gui.Event {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	var found []gui.Event
	for _, event := range l.events {
		if event.Kind == kind {
			found = append(found, event)
		}
	}
	return found
}

// newGuiApp returns an App on Linux whose GUI keeps its images under a
// temporary data directory, and the commands it serves.
func newGuiApp(t *testing.T, stdout, stderr *bytes.Buffer) (*App, *guiCommands) {
	t.Helper()
	dataHome, cacheHome := t.TempDir(), t.TempDir()
	app := &App{
		Stdout: stdout,
		Stderr: stderr,
		GOOS:   "linux",
		Getenv: environmentWith(map[string]string{"XDG_DATA_HOME": dataHome, "XDG_CACHE_HOME": cacheHome}),
		ReadFile: func(string) ([]byte, error) {
			return nil, os.ErrNotExist
		},
		Builder:  &builder.Builder{Bootstrapper: &fakeBootstrapper{}, Tools: &fakeToolRunner{}},
		holdRoot: t.TempDir(),
		// No Edge or Chrome: gui opens a tab, which a test records, and
		// never a real browser's window.
		browserHost: noBrowserHost(),
	}
	app.withDefaults()
	return app, newGuiCommands(app, nil)
}

// TestGuiFailureKindsCoverEveryKind: every kind the classifier returns
// reaches a page as a kind of its own.
func TestGuiFailureKindsCoverEveryKind(t *testing.T) {
	seen := map[gui.FailureKind]failureKind{}
	for kind := failureBuildFailed; kind <= failureMissingInput; kind++ {
		shown, mapped := guiFailureKinds[kind]
		if !mapped || shown == "" {
			t.Errorf("failure kind %d has no kind a page reads", kind)
			continue
		}
		if other, taken := seen[shown]; taken {
			t.Errorf("failure kinds %d and %d both reach a page as %s", other, kind, shown)
		}
		seen[shown] = kind
	}
	if len(guiFailureKinds) != int(failureMissingInput)+1 {
		t.Errorf("guiFailureKinds has %d kinds, want %d: one that the classifier no longer has", len(guiFailureKinds), failureMissingInput+1)
	}
}

// TestGuiBuildRunsBuildsBody: a page's build is build's body: the same
// start and phases, the tarball and the lock, and nothing printed on the
// gui command's own streams.
func TestGuiBuildRunsBuildsBody(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app, commands := newGuiApp(t, &stdout, &stderr)
	recipeDir := newRecipeDir(t, "valid.toml")
	events := &eventLog{}
	outcome := commands.Build(t.Context(), gui.BuildRequest{Dir: recipeDir}, events.report)
	if outcome.Failure != nil || outcome.Result == nil {
		t.Fatalf("Build = %+v, want a result", outcome.Failure)
	}
	result := outcome.Result
	wantOutput := filepath.Join(recipeDir, "dist", "cpp-lab-ubuntu-22.04-amd64.tar.gz")
	if result.Output != wantOutput || result.Noun != "tarball" || result.LockPath != filepath.Join(recipeDir, builder.LockFileName) || result.Packages == 0 || result.FrozenAt == "" {
		t.Errorf("result = %+v, want the tarball %s and the lock", result, wantOutput)
	}
	if _, err := os.Stat(wantOutput); err != nil {
		t.Errorf("the tarball is not there: %v", err)
	}
	started := events.ofKind(gui.EventStarted)
	if len(started) != 1 || !slices.Contains(started[0].Phases, builder.PhaseCreateTarball.Title()) || !strings.Contains(started[0].Text, "frostroot: building cpp-lab") {
		t.Errorf("started = %+v, want one, with the build's phases and line", started)
	}
	if len(events.ofKind(gui.EventPhaseFinished)) == 0 {
		t.Error("no phase finished")
	}
	if stdout.Len() != 0 || stderr.Len() != 0 || app.RecipeDir == recipeDir {
		t.Errorf("the gui command's App changed or printed: %q %q %q", app.RecipeDir, stdout.String(), stderr.String())
	}
}

// TestGuiBuildFailureIsClassified: a failed build reaches a page with the
// classifier's kind and build's exit code.
func TestGuiBuildFailureIsClassified(t *testing.T) {
	_, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	outcome := commands.Build(t.Context(), gui.BuildRequest{Dir: t.TempDir()}, (&eventLog{}).report)
	if failure := outcome.Failure; failure == nil || failure.Kind != gui.FailureRecipe || failure.ExitCode != exitUserError || !strings.Contains(failure.Message, "frostroot init") {
		t.Errorf("a build without a recipe = %+v, want a recipe failure, exit 1", failure)
	}
	outcome = commands.Build(t.Context(), gui.BuildRequest{Dir: newRecipeDir(t, "valid.toml"), CABundle: "relative.pem"}, (&eventLog{}).report)
	if failure := outcome.Failure; failure == nil || failure.Kind != gui.FailureFixable || failure.ExitCode != exitUserError {
		t.Errorf("a relative --ca-bundle = %+v, want it refused, exit 1", failure)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	outcome = commands.Build(ctx, gui.BuildRequest{Dir: newRecipeDir(t, "valid.toml")}, (&eventLog{}).report)
	if failure := outcome.Failure; failure == nil || failure.Kind != gui.FailureInterrupted || failure.ExitCode != exitInterrupted {
		t.Errorf("a canceled build = %+v, want it interrupted, exit 130", failure)
	}
}

// TestGuiWritesANewImageAndListsIt: New image writes what init writes, in
// a folder of its own named after the image, which Images then lists; a
// second image of that name, and a name that is no image's, write nothing.
func TestGuiWritesANewImageAndListsIt(t *testing.T) {
	_, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	written, err := commands.WriteAnswers(t.Context(), "", form.Values{form.KeyImageName: "lab2", form.KeyPackages: []string{"git"}})
	if err != nil || !written.Wrote || written.Image == nil {
		t.Fatalf("WriteAnswers = %+v, %v; want it written", written, err)
	}
	dir := filepath.Join(commands.dataDir, imagesDirName, "lab2")
	imageRecipe, err := recipe.Load(filepath.Join(dir, recipeFileName))
	if err != nil {
		t.Fatal(err)
	}
	if imageRecipe.Image.Name != "lab2" || !slices.Equal(imageRecipe.Packages.Include, []string{"git"}) || imageRecipe.User.Name != "student" {
		t.Errorf("the recipe = %+v, want init's defaults with the answers", imageRecipe)
	}
	if !slices.ContainsFunc(written.Lines, func(line string) bool { return strings.Contains(line, "Wrote frostroot.toml.") }) {
		t.Errorf("lines = %q, want init's", written.Lines)
	}
	images := commands.Images()
	if len(images) != 1 || images[0].Dir != dir || images[0].Name != "lab2" || images[0].Distro != "ubuntu" || images[0].Built || images[0].Locked {
		t.Errorf("Images = %+v, want the new image, not built", images)
	}
	again, err := commands.WriteAnswers(t.Context(), "", form.Values{form.KeyImageName: "lab2"})
	if err != nil || again.Wrote || len(again.Problems) == 0 {
		t.Errorf("a second lab2 = %+v, %v; want it refused", again, err)
	}
	if _, err := os.Stat(filepath.Join(dir, recipeFileName)); err != nil {
		t.Errorf("the first lab2's recipe is gone: %v", err)
	}
	for _, name := range []string{"../escape", "Bad Name", ""} {
		refused, err := commands.WriteAnswers(t.Context(), "", form.Values{form.KeyImageName: name})
		if err != nil || refused.Wrote || len(refused.Problems) == 0 {
			t.Errorf("an image named %q = %+v, %v; want it refused", name, refused, err)
		}
	}
	if entries, _ := os.ReadDir(filepath.Dir(dir)); len(entries) != 1 {
		t.Errorf("the images folder holds %d folders, want the one image's", len(entries))
	}
	refused, err := commands.WriteAnswers(t.Context(), "", form.Values{form.KeyImageName: "lab3", form.KeyUserName: "Not A User"})
	if err != nil || refused.Wrote || len(refused.Problems) == 0 {
		t.Errorf("a bad user name = %+v, %v; want it refused", refused, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "lab3")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused image left its folder: %v", err)
	}
}

// TestGuiEditsAnOpenedFolder: a folder opened from anywhere is listed, and
// a write changes only what was answered, as edit does; the check says
// what the last page of the form says.
func TestGuiEditsAnOpenedFolder(t *testing.T) {
	_, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	recipeDir := newRecipeDir(t, "valid.toml")
	if _, err := commands.OpenFolder(t.TempDir()); err == nil {
		t.Error("a folder without a recipe was opened")
	}
	image, err := commands.OpenFolder(recipeDir)
	if err != nil || image.Name != "cpp-lab" {
		t.Fatalf("OpenFolder = %+v, %v", image, err)
	}
	if _, err := commands.OpenFolder(recipeDir); err != nil {
		t.Fatal(err)
	}
	if images := commands.Images(); len(images) != 1 || images[0].Dir != recipeDir {
		t.Errorf("Images = %+v, want the opened folder once", images)
	}
	check, err := commands.CheckAnswers(recipeDir, form.Values{form.KeyUserName: "Not A User"})
	if err != nil || len(check.Problems) == 0 {
		t.Errorf("CheckAnswers of a bad user = %+v, %v; want a problem", check, err)
	}
	check, err = commands.CheckAnswers(recipeDir, form.Values{form.KeyUserName: "pat"})
	if err != nil || len(check.Problems) != 0 || check.Unchanged || !strings.Contains(check.Text, "pat") {
		t.Errorf("CheckAnswers of a new user = %+v, %v; want the change shown", check, err)
	}
	written, err := commands.WriteAnswers(t.Context(), recipeDir, form.Values{form.KeyUserName: "pat"})
	if err != nil || !written.Wrote {
		t.Fatalf("WriteAnswers = %+v, %v", written, err)
	}
	imageRecipe, err := recipe.Load(filepath.Join(recipeDir, recipeFileName))
	if err != nil {
		t.Fatal(err)
	}
	if imageRecipe.User.Name != "pat" || !slices.Equal(imageRecipe.Packages.Include, []string{"git", "build-essential", "cmake"}) || imageRecipe.Image.Release != "22.04" {
		t.Errorf("the recipe = %+v, want only the user changed", imageRecipe)
	}
	check, err = commands.CheckAnswers(recipeDir, form.Values{})
	if err != nil || len(check.Problems) != 0 || !check.Unchanged {
		t.Errorf("CheckAnswers with no change = %+v, %v; want nothing to change", check, err)
	}
	questions, err := commands.Form(recipeDir)
	if err != nil || questions.Values.String(form.KeyUserName) != "pat" || len(questions.Fields) != len(form.Fields(form.Host{})) {
		t.Errorf("Form = %d fields, user %q, %v; want every field and the recipe's answers", len(questions.Fields), questions.Values.String(form.KeyUserName), err)
	}
}

// TestGuiReadiness: a Linux host with mmdebstrap's stand-in is ready; one
// that builds nowhere says what it lacks, as build would.
func TestGuiReadiness(t *testing.T) {
	app, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	if ready := commands.Readiness(t.Context()); !ready.Ready || ready.InGuest || ready.Missing != nil {
		t.Errorf("Readiness = %+v, want ready", ready)
	}
	app.GOOS = "darwin"
	ready := commands.Readiness(t.Context())
	if ready.Ready || ready.Missing == nil || ready.Missing.Kind != gui.FailureFixable || ready.Missing.ExitCode != exitUserError || ready.Missing.Message != errBuildNeedsLinux.Error() {
		t.Errorf("Readiness elsewhere = %+v, want build's refusal", ready)
	}
}

// TestGuiImportIsWindowsOnly: import, as the command does, refuses where
// there is no WSL to register with.
func TestGuiImportIsWindowsOnly(t *testing.T) {
	_, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	outcome := commands.Import(t.Context(), gui.ImportRequest{Dir: newRecipeDir(t, "valid.toml")}, (&eventLog{}).report)
	if failure := outcome.Failure; failure == nil || failure.ExitCode != exitUserError || !strings.Contains(failure.Message, windowsBinaryName) {
		t.Errorf("Import on Linux = %+v, want import's refusal", failure)
	}
}

// TestGuiVendorFillsThePoolAndSaysSo: a page's vendor is vendor's body,
// and the image is then vendored; without a lock it is the person's to fix.
func TestGuiVendorFillsThePoolAndSaysSo(t *testing.T) {
	fixture := newVendorFixture(t)
	app := newVendorApp(fixture, &bytes.Buffer{}, &bytes.Buffer{})
	app.withDefaults()
	commands := newGuiCommands(app, nil)
	lockPath := filepath.Join(fixture.recipeDir, builder.LockFileName)
	if vendored, _ := vendoredPool(fixture.recipeDir, lockPath); vendored {
		t.Error("an empty pool counts as vendored")
	}
	events := &eventLog{}
	outcome := commands.Vendor(t.Context(), gui.VendorRequest{Dir: fixture.recipeDir}, events.report)
	if outcome.Failure != nil || outcome.Result == nil || outcome.Result.Packages != 2 || outcome.Result.Downloaded != 2 {
		t.Fatalf("Vendor = %+v %+v, want two packages downloaded", outcome.Result, outcome.Failure)
	}
	if len(events.ofKind(gui.EventStarted)) != 1 {
		t.Error("vendor did not say it started")
	}
	vendored, vendoredBytes := vendoredPool(fixture.recipeDir, lockPath)
	if !vendored {
		t.Error("a full pool does not count as vendored")
	}
	if want := lockedPoolBytes(t, lockPath); vendoredBytes != want || want == 0 {
		t.Errorf("the vendored pool's size = %d, want the lock's sizes summed, %d", vendoredBytes, want)
	}
	if err := os.Remove(filepath.Join(fixture.poolDir(), "curl_1_amd64.deb")); err != nil {
		t.Fatal(err)
	}
	if vendored, _ := vendoredPool(fixture.recipeDir, lockPath); vendored {
		t.Error("a pool without a file counts as vendored")
	}
	outcome = commands.Vendor(t.Context(), gui.VendorRequest{Dir: t.TempDir()}, events.report)
	if failure := outcome.Failure; failure == nil || failure.Kind != gui.FailureNoLock || failure.ExitCode != exitUserError || !strings.Contains(failure.Message, "run frostroot build first") {
		t.Errorf("Vendor without a lock = %+v, want vendor's refusal, kind no-lock, exit 1", failure)
	}
}

// TestLineWriterTellsWholeLines: what a copied App prints reaches a page a
// line at a time, the last one too.
func TestLineWriterTellsWholeLines(t *testing.T) {
	var lines []string
	writer := collected(&lines)
	for _, chunk := range []string{"frostroot: reg", "istering lab\nfrostroot: ", "done\nno newline"} {
		if _, err := writer.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	writer.flush()
	if want := []string{"frostroot: registering lab\n", "frostroot: done\n", "no newline\n"}; !slices.Equal(lines, want) {
		t.Errorf("lines = %q, want %q", lines, want)
	}
}

// TestGuiNewImageStartsWithTheGUIDefaults: a new image made in the GUI
// starts with build-essential, python3 and git ticked and the timezone of
// the machine it runs on, by the owner's decision; init still starts with
// no package.
func TestGuiNewImageStartsWithTheGUIDefaults(t *testing.T) {
	app, commands := newGuiApp(t, &bytes.Buffer{}, &bytes.Buffer{})
	app.ReadFile = func(name string) ([]byte, error) {
		if name == "/etc/timezone" {
			return []byte("Europe/Istanbul\n"), nil
		}
		return nil, os.ErrNotExist
	}
	questions, err := commands.Form("")
	if err != nil {
		t.Fatal(err)
	}
	if got := questions.Values.Strings(form.KeyPackages); !slices.Equal(got, []string{"build-essential", "python3", "git"}) {
		t.Errorf("a new image's packages = %q, want build-essential, python3 and git", got)
	}
	if got := questions.Values.String(form.KeyTimezone); got != "Europe/Istanbul" {
		t.Errorf("a new image's timezone = %q, want this machine's", got)
	}
	if got := form.Defaults(app.host()).Strings(form.KeyPackages); len(got) != 0 {
		t.Errorf("init's defaults changed too: %q", got)
	}
	written, err := commands.WriteAnswers(t.Context(), "", form.Values{form.KeyImageName: "course"})
	if err != nil || !written.Wrote {
		t.Fatalf("WriteAnswers = %+v, %v", written, err)
	}
	imageRecipe, err := recipe.Load(filepath.Join(written.Image.Dir, recipeFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(imageRecipe.Packages.Include, []string{"build-essential", "python3", "git"}) || imageRecipe.Locale.Timezone != "Europe/Istanbul" {
		t.Errorf("the recipe = %+v, want the GUI's defaults", imageRecipe)
	}
	unticked, err := commands.WriteAnswers(t.Context(), "", form.Values{form.KeyImageName: "bare", form.KeyPackages: []string{}})
	if err != nil || !unticked.Wrote {
		t.Fatalf("WriteAnswers = %+v, %v", unticked, err)
	}
	imageRecipe, err = recipe.Load(filepath.Join(unticked.Image.Dir, recipeFileName))
	if err != nil {
		t.Fatal(err)
	}
	if len(imageRecipe.Packages.Include) != 0 {
		t.Errorf("unticked packages were written: %q", imageRecipe.Packages.Include)
	}
}
