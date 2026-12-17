package wingui

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"frostroot/internal/form"
	"frostroot/internal/gui"
)

// fakeHost is a Host that shows nothing: it keeps the page it was shown
// and what was changed in it, answers the dialogs from what a test set,
// and runs posted functions in place.
type fakeHost struct {
	page     Page
	shown    int
	texts    map[string]string
	appended map[string]string
	banners  map[string]Block
	options  map[string][]Option
	progress map[string]int
	timers   map[string]func()
	// folder and file are what the pickers answer; "" backs out.
	folder, file, savePath string
	answers                []Answer
	asked                  []Question
	hidden, closed         bool
	attention              int
	// whileAsking runs, by the question's number from 0, inside Ask, as
	// the window's message loop runs what was posted while a question is
	// open.
	whileAsking map[int]func()
}

func newFakeHost() *fakeHost {
	return &fakeHost{texts: map[string]string{}, appended: map[string]string{}, banners: map[string]Block{}, options: map[string][]Option{}, progress: map[string]int{}, timers: map[string]func(){}}
}

func (h *fakeHost) Show(page Page) {
	h.page, h.shown = page, h.shown+1
	h.texts, h.appended, h.banners = map[string]string{}, map[string]string{}, map[string]Block{}
}
func (h *fakeHost) SetText(id, text string)    { h.texts[id] = text }
func (h *fakeHost) AppendText(id, text string) { h.appended[id] += text }
func (h *fakeHost) SetBanner(id string, tone Tone, label, text string) {
	h.banners[id] = Block{Kind: BlockBanner, Tone: tone, Label: label, Text: text}
}
func (h *fakeHost) SetProgress(id string, permille int) { h.progress[id] = permille }
func (h *fakeHost) SetOptions(id string, options []Option, _ string) {
	h.options[id] = options
}
func (h *fakeHost) PickFolder(string) (string, bool)           { return h.folder, h.folder != "" }
func (h *fakeHost) PickFile(string, []FileType) (string, bool) { return h.file, h.file != "" }
func (h *fakeHost) SaveFile(string, string) (string, bool)     { return h.savePath, h.savePath != "" }
func (h *fakeHost) Ask(question Question) Answer {
	h.asked = append(h.asked, question)
	if run := h.whileAsking[len(h.asked)-1]; run != nil {
		run()
	}
	if len(h.answers) == 0 {
		return AnswerOK
	}
	answer := h.answers[0]
	h.answers = h.answers[1:]
	return answer
}
func (h *fakeHost) Post(run func())                               { run() }
func (h *fakeHost) After(key string, _ time.Duration, run func()) { h.timers[key] = run }
func (h *fakeHost) Hide()                                         { h.hidden = true }
func (h *fakeHost) Attention()                                    { h.attention++ }
func (h *fakeHost) Close()                                        { h.closed = true }

// fire runs the timer key, as if its delay had passed.
func (h *fakeHost) fire(t *testing.T, key string) {
	t.Helper()
	run, pending := h.timers[key]
	if !pending {
		t.Fatalf("no timer %q is pending; there are %v", key, keysOf(h.timers))
	}
	delete(h.timers, key)
	run()
}

func keysOf[V any](values map[string]V) []string {
	keys := []string{}
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// scriptedCommands is the demo's gui.Commands with what a test puts in
// place of a job, and a record of what was asked of it.
type scriptedCommands struct {
	*Demo
	build   func(ctx context.Context, request gui.BuildRequest, report func(gui.Event)) gui.Outcome
	builds  []gui.BuildRequest
	vendors []gui.VendorRequest
	imports []gui.ImportRequest
	fetches []gui.GuestFetchRequest
	written []form.Values
	form    func(dir string) (gui.Form, error)
	// removeErr is what RemoveImage fails with, when it is set.
	removeErr error
}

func (s *scriptedCommands) RemoveImage(dir string) (gui.Removed, error) {
	if s.removeErr != nil {
		return gui.Removed{}, s.removeErr
	}
	return s.Demo.RemoveImage(dir)
}

func (s *scriptedCommands) Build(ctx context.Context, request gui.BuildRequest, report func(gui.Event)) gui.Outcome {
	s.builds = append(s.builds, request)
	if s.build != nil {
		return s.build(ctx, request, report)
	}
	return s.Demo.Build(ctx, request, report)
}

func (s *scriptedCommands) Vendor(ctx context.Context, request gui.VendorRequest, report func(gui.Event)) gui.Outcome {
	s.vendors = append(s.vendors, request)
	return s.Demo.Vendor(ctx, request, report)
}

func (s *scriptedCommands) Import(ctx context.Context, request gui.ImportRequest, report func(gui.Event)) gui.Outcome {
	s.imports = append(s.imports, request)
	return s.Demo.Import(ctx, request, report)
}

func (s *scriptedCommands) GuestFetch(ctx context.Context, request gui.GuestFetchRequest, report func(gui.Event)) gui.Outcome {
	s.fetches = append(s.fetches, request)
	return s.Demo.GuestFetch(ctx, request, report)
}

func (s *scriptedCommands) WriteAnswers(ctx context.Context, dir string, answers form.Values) (gui.Written, error) {
	s.written = append(s.written, answers)
	return s.Demo.WriteAnswers(ctx, dir, answers)
}

func (s *scriptedCommands) Form(dir string) (gui.Form, error) {
	if s.form != nil {
		return s.form(dir)
	}
	return s.Demo.Form(dir)
}

// newWindow returns a Controller on the demo's images that has shown
// home, with everything run in place.
func newWindow(t *testing.T) (*Controller, *fakeHost, *scriptedCommands) {
	t.Helper()
	host := newFakeHost()
	commands := &scriptedCommands{Demo: NewDemo()}
	c := NewController(Options{
		Commands: commands, Host: host, Location: time.UTC,
		Now:   func() time.Time { return time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC) },
		Spawn: func(run func()) { run() },
	})
	c.Start()
	return c, host, commands
}

// actionIDs returns the IDs of every button of the page.
func actionIDs(page Page) []string {
	ids := []string{}
	for _, action := range page.AllActions() {
		ids = append(ids, action.ID)
	}
	return ids
}

// actionOf returns the button of the page with id.
func actionOf(t *testing.T, page Page, id string) Action {
	t.Helper()
	for _, action := range page.AllActions() {
		if action.ID == id {
			return action
		}
	}
	t.Fatalf("the page has no button %q; it has %v", id, actionIDs(page))
	return Action{}
}

// primaryOf returns the ID of the page's default button, or "".
func primaryOf(page Page) string {
	for _, action := range page.AllActions() {
		if action.Primary {
			return action.ID
		}
	}
	return ""
}

// wordsOf returns every word the page shows, for a test that looks for a
// sentence wherever the page puts it.
func wordsOf(page Page) string {
	var words strings.Builder
	var walk func(blocks []Block)
	walk = func(blocks []Block) {
		for _, block := range blocks {
			words.WriteString(block.Label + "\n" + block.Help + "\n" + block.Text + "\n")
			for _, row := range block.Rows {
				words.WriteString(row[0] + ": " + row[1] + "\n")
			}
			for _, option := range block.Options {
				words.WriteString(option.Label + " " + option.Detail + "\n")
			}
			for _, tab := range block.Tabs {
				words.WriteString(tab.Title + "\n")
				walk(tab.Blocks)
			}
		}
	}
	walk(page.Blocks)
	return words.String()
}

func expectWords(t *testing.T, page Page, wanted ...string) {
	t.Helper()
	words := wordsOf(page)
	for _, want := range wanted {
		if !strings.Contains(words, want) {
			t.Errorf("the page does not say %q; it says:\n%s", want, words)
		}
	}
}

func TestHomeListsTheImagesAndShowsTheFirst(t *testing.T) {
	_, host, _ := newWindow(t)
	side := host.page.Side
	if side == nil {
		t.Fatal("home has no list of images")
	}
	var states []string
	for _, row := range side.Rows {
		states = append(states, row.Label+"="+row.Detail)
	}
	want := []string{"lab=built", "course=rebuildable offline", "router=not built", "old=cannot be read"}
	if !slices.Equal(states, want) {
		t.Errorf("the list says %v, want %v", states, want)
	}
	if side.Selected != demoLab {
		t.Errorf("the chosen image is %q, want the first, %q", side.Selected, demoLab)
	}
	expectWords(t, host.page, "Built 2026-12-07 09:14", "Ubuntu 24.04, for WSL", "student, with passwordless sudo", "build-essential, python3, git, htop", "412 MB")
}

func TestHomeSaysAnImageStartsAsRoot(t *testing.T) {
	c, host, _ := newWindow(t)
	if words := wordsOf(host.page); strings.Contains(words, "starts as root") {
		t.Errorf("home says an image that starts as its user starts as root:\n%s", words)
	}
	c.Chose("images", demoCourse)
	expectWords(t, host.page, "student, with passwordless sudo, starts as root")
}

func TestHomeOffersWhatAnImageNeedsNext(t *testing.T) {
	cases := []struct {
		name, dir, primary string
		also               []string
		absent             []string
	}{
		{"built and not vendored", demoLab, "make-it-rebuildable-offline", []string{"import-into-wsl", "build-again", "change"}, []string{"rebuild-exactly"}},
		{"vendored", demoCourse, "rebuild-exactly", []string{"import-into-wsl", "update-packages-and-rebuild"}, []string{"build"}},
		{"a disk image never built", demoRouter, "build", []string{"change"}, []string{"import-into-wsl"}},
		{"unreadable", demoBroken, "", []string{"show-in-folder"}, []string{"build", "change"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			c, host, _ := newWindow(t)
			c.Chose("images", test.dir)
			if got := primaryOf(host.page); got != test.primary {
				t.Errorf("the default button is %q, want %q", got, test.primary)
			}
			ids := actionIDs(host.page)
			for _, id := range test.also {
				if !slices.Contains(ids, id) {
					t.Errorf("the page lacks the button %q; it has %v", id, ids)
				}
			}
			for _, id := range test.absent {
				if slices.Contains(ids, id) {
					t.Errorf("the page has the button %q, which this image has no use for", id)
				}
			}
		})
	}
}

func TestHomeSaysTheOneThingMissing(t *testing.T) {
	cases := []struct{ screen, title, fix string }{
		{"setup-guest", "The guest image: no guest image at", "get-the-guest-image"},
		{"setup-qemu", "QEMU: qemu-system-x86_64.exe was not found", "check-again"},
	}
	for _, test := range cases {
		t.Run(test.screen, func(t *testing.T) {
			c, host, commands := newWindow(t)
			c.openDemoScreen(commands.Demo, test.screen)
			expectWords(t, host.page, "Get ready to build", test.title, "Nothing here needs an administrator")
			actionOf(t, host.page, test.fix)
		})
	}
}

func TestNewImageStartsFromTheGUIsDefaultsAndIsSaved(t *testing.T) {
	c, host, commands := newWindow(t)
	c.Act("new-image")
	tabs := host.page.Find(formTabsID)
	if tabs == nil {
		t.Fatalf("the form has no tabs; the page says:\n%s", wordsOf(host.page))
	}
	var titles []string
	for _, tab := range tabs.Tabs {
		titles = append(titles, tab.Title)
	}
	want := []string{"Image", "User", "System", "Sources", "Packages", "Other packages", "Python packages", "Trust", "frostroot.toml"}
	if !slices.Equal(titles, want) {
		t.Errorf("the tabs are %v, want %v", titles, want)
	}
	packages := host.page.Find(fieldID(form.KeyPackages))
	if packages == nil || !slices.Equal(packages.Checked, []string{"build-essential", "python3", "git"}) {
		t.Errorf("the packages ticked are %+v, want build-essential, python3 and git", packages)
	}
	if zone := host.page.Find(fieldID(form.KeyTimezone)); zone == nil || zone.Selected != "Europe/Istanbul" {
		t.Errorf("the timezone is %+v, want the one frostroot read from this PC", zone)
	}
	c.Changed(fieldID(form.KeyImageName), "thesis")
	host.fire(t, "check")
	if !strings.Contains(host.texts["preview"], "thesis") {
		t.Errorf("the preview does not name the image: %q", host.texts["preview"])
	}
	c.Act("only-save-it")
	if len(commands.written) != 1 || commands.written[0].String(form.KeyImageName) != "thesis" {
		t.Fatalf("what was written is %v, want one image called thesis", commands.written)
	}
	if host.page.Side == nil || !strings.HasSuffix(host.page.Side.Selected, "thesis") {
		t.Errorf("after the save the window is not on the new image: %+v", host.page.Side)
	}
	if len(commands.builds) != 0 {
		t.Errorf("Only save it built: %v", commands.builds)
	}
}

// A saved form stays on screen while the window reads the images again, so
// what the person types or presses there in that time must be dropped: the
// form is no longer the window's, and once answered a keystroke with a nil
// form, crashing frostroot.
func TestFormLeftForASaveAnswersNothing(t *testing.T) {
	c, host, commands := newWindow(t)
	c.Act("new-image")
	var held []func()
	c.spawn = func(run func()) { held = append(held, run) }
	c.Changed(fieldID(form.KeyImageName), "thesis")
	c.Act("only-save-it")
	for len(held) > 0 && len(commands.written) == 0 {
		run := held[0]
		held = held[1:]
		run()
	}
	if len(commands.written) != 1 {
		t.Fatalf("what was written is %v, want one save", commands.written)
	}
	// The save has come back, and the images are being read again: that
	// work is held.
	if len(held) == 0 {
		t.Fatal("nothing is being read after the save")
	}
	c.Changed(fieldID(form.KeyImageName), "thesis2")
	c.Changed(fieldID(form.KeyPackages), []string{"git"})
	c.Act("only-save-it")
	c.Act("create-and-build")
	for _, run := range host.timers {
		run()
	}
	for len(held) > 0 {
		run := held[0]
		held = held[1:]
		run()
	}
	if len(commands.written) != 1 || len(commands.builds) != 0 {
		t.Errorf("after the save, the old form wrote %v and built %v", commands.written[1:], commands.builds)
	}
	if host.page.Side == nil || !strings.HasSuffix(host.page.Side.Selected, "thesis") {
		t.Errorf("after the save the window is not on the new image: %+v", host.page.Side)
	}
}

// Looking at this PC again takes seconds on a real one, and home waited
// for it: a Cancel on the form seemed to do nothing, and what was typed in
// the form meanwhile reached a form that was gone.
func TestCancelShowsHomeAtOnce(t *testing.T) {
	for _, test := range []struct{ name, open string }{
		{"a new image", "new-image"},
		{"a change", "change"},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, host, commands := newWindow(t)
			c.Act(test.open)
			if host.page.Find(formTabsID) == nil {
				t.Fatalf("%s did not open the form; the page says:\n%s", test.open, wordsOf(host.page))
			}
			var held []func()
			c.spawn = func(run func()) { held = append(held, run) }
			c.Act("cancel")
			if host.page.Find(formTabsID) != nil || host.page.Side == nil {
				t.Errorf("Cancel left the form up until this PC was looked at; the page says:\n%s", wordsOf(host.page))
			}
			c.Changed(fieldID(form.KeyImageName), "typed late")
			c.Act("only-save-it")
			for len(held) > 0 {
				run := held[0]
				held = held[1:]
				run()
			}
			if len(commands.written) != 0 {
				t.Errorf("the form left by Cancel wrote %v", commands.written)
			}
			if host.page.Side == nil {
				t.Errorf("after looking at this PC the window is not home; the page says:\n%s", wordsOf(host.page))
			}
		})
	}
}

func TestCreateAndBuildBuilds(t *testing.T) {
	c, host, commands := newWindow(t)
	c.Act("new-image")
	c.Changed(fieldID(form.KeyImageName), "thesis")
	c.Act("create-and-build")
	if len(commands.builds) != 1 || !strings.HasSuffix(commands.builds[0].Dir, "thesis") || commands.builds[0].Offline {
		t.Fatalf("the builds are %+v, want one online build of thesis", commands.builds)
	}
	expectWords(t, host.page, "thesis is ready.")
}

func TestFormSaysWhatKeepsItFromBeingSaved(t *testing.T) {
	c, host, commands := newWindow(t)
	c.Act("new-image")
	c.Changed(fieldID(form.KeyImageName), "Not A Name")
	host.fire(t, "check")
	problems := host.banners["problems"]
	if problems.Label != "Before it can be saved:" || !strings.Contains(problems.Text, "Image name:") {
		t.Errorf("the problems banner is %+v, want the form's own words about the name", problems)
	}
	c.Act("only-save-it")
	if refused := host.banners["problems"]; refused.Label != "Nothing was saved." {
		t.Errorf("after a refused save the banner is %+v", refused)
	}
	if got := len(commands.Images()); got != 4 {
		t.Errorf("there are %d images after a refused save, want the 4 there were", got)
	}
}

func TestFormKeepsAQuestionItCannotDraw(t *testing.T) {
	c, host, commands := newWindow(t)
	commands.form = func(dir string) (gui.Form, error) {
		questions, err := commands.Demo.Form(dir)
		questions.Fields = append(questions.Fields, form.Field{Key: "hologram", Page: "Future", Title: "Hologram", Kind: form.Kind(99)})
		questions.Values["hologram"] = "blue"
		return questions, err
	}
	c.Act("new-image")
	expectWords(t, host.page, "Future", "Hologram", "cannot ask this question yet", `"blue"`)
	c.Act("only-save-it")
	if len(commands.written) != 1 || commands.written[0].String("hologram") != "blue" {
		t.Errorf("the answer of the question the window cannot draw was not sent on: %v", commands.written)
	}
}

func TestSwitchingTheFamilyAsksItsQuestions(t *testing.T) {
	c, host, _ := newWindow(t)
	c.Act("new-image")
	c.Changed(fieldID(form.KeyDistro), "fedora")
	tabs := host.page.Find(formTabsID)
	var titles []string
	for _, tab := range tabs.Tabs {
		titles = append(titles, tab.Title)
	}
	if slices.Contains(titles, "Python packages") || slices.Contains(titles, "Sources") || slices.Contains(titles, "Trust") {
		t.Errorf("Fedora's tabs are %v, with a tab only Ubuntu's questions fill", titles)
	}
	release := host.page.Find(fieldID(form.KeyRelease))
	if release == nil || release.Label != "Fedora release" || !slices.ContainsFunc(release.Options, func(option Option) bool { return option.Value == release.Selected }) {
		t.Errorf("the release question is %+v, want Fedora's with one of its releases chosen", release)
	}
}

// TestMatchRowsSayEverythingTheIndexSaid: a row of a search shows every
// field of a match, the repository it comes from among them, so that a
// field added to gui.Match cannot be left off the window unnoticed.
func TestMatchRowsSayEverythingTheIndexSaid(t *testing.T) {
	match := gui.Match{}
	fields := reflect.ValueOf(&match).Elem()
	for i := range fields.NumField() {
		fields.Field(i).SetString("the-" + strings.ToLower(fields.Type().Field(i).Name))
	}
	rows := matchOptions([]gui.Match{match})
	if len(rows) != 1 {
		t.Fatalf("one match made %d rows", len(rows))
	}
	for i := range fields.NumField() {
		if said := fields.Field(i).String(); !strings.Contains(rows[0].Label+" "+rows[0].Detail, said) {
			t.Errorf("the row %q, %q does not say %s", rows[0].Label, rows[0].Detail, said)
		}
	}
	plain := matchOptions([]gui.Match{{Name: "tmux", Version: "3.4", Description: "terminal multiplexer"}})
	if plain[0].Detail != "3.4  terminal multiplexer" {
		t.Errorf("a match of the archive reads %q", plain[0].Detail)
	}
}

func TestSearchAddsWhatItFinds(t *testing.T) {
	c, host, _ := newWindow(t)
	c.Act("new-image")
	c.Changed("find:"+form.KeyOtherPackages, "tm")
	host.fire(t, "search:"+form.KeyOtherPackages)
	found := host.options["found:"+form.KeyOtherPackages]
	if len(found) != 1 || found[0].Value != "tmux" {
		t.Fatalf("the search found %+v, want tmux", found)
	}
	if about := host.texts["about:"+form.KeyOtherPackages]; !strings.Contains(about, "1 found") {
		t.Errorf("the search says %q", about)
	}
	c.Opened("found:"+form.KeyOtherPackages, "tmux")
	c.Opened("found:"+form.KeyOtherPackages, "tmux")
	if got := host.texts[fieldID(form.KeyOtherPackages)]; got != "tmux" {
		t.Errorf("the names are %q, want tmux once", got)
	}
	c.Changed("find:"+form.KeyOtherPackages, "my-own-package")
	c.Act("add")
	if got := host.texts[fieldID(form.KeyOtherPackages)]; got != "tmux my-own-package" {
		t.Errorf("the names are %q, want the typed name added", got)
	}
}

func TestChoosingAFolderForANewImage(t *testing.T) {
	cases := []struct {
		name, folder, says, button string
	}{
		{"an empty folder is used", `D:\new\thesis`, `D:\new\thesis`, ""},
		{"a folder with an image is offered to open", demoCourse, "That folder already has an image.", "open-it"},
		{"a folder with other files gets a new folder in it", `D:\full`, "That folder holds other files.", "use-the-new-folder"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			c, host, _ := newWindow(t)
			c.Act("new-image")
			host.folder = test.folder
			c.Act("choose-a-folder")
			expectWords(t, host.page, test.says)
			if test.button != "" {
				actionOf(t, host.page, test.button)
			}
		})
	}
}

func TestABuildShowsItsProgressAndEnds(t *testing.T) {
	c, host, commands := newWindow(t)
	commands.build = func(_ context.Context, request gui.BuildRequest, report func(gui.Event)) gui.Outcome {
		report(gui.Event{Kind: gui.EventStarted, Phases: []string{"Download", "Unpack"}, Text: "frostroot build: building lab\n"})
		report(gui.Event{Kind: gui.EventPhaseStarted, Phase: "Download"})
		report(gui.Event{Kind: gui.EventProgress, Phase: "Download", Done: 1, Total: 2, Summary: "1 of 2 files"})
		report(gui.Event{Kind: gui.EventLog, Text: "Get:1 something\n"})
		if host.page.Title != "A build (lab)" || host.page.Find("bar") == nil {
			t.Errorf("while it runs the page is %q:\n%s", host.page.Title, wordsOf(host.page))
		}
		expectWords(t, host.page, "Building lab")
		if host.progress["bar"] != 250 {
			t.Errorf("half of the first of two phases shows %d of 1000, want 250", host.progress["bar"])
		}
		if host.texts["label"] != "Download: 1 of 2 files" {
			t.Errorf("the line under the bar is %q", host.texts["label"])
		}
		if !strings.Contains(host.appended["log"], "Get:1 something\r\n") {
			t.Errorf("the log got %q", host.appended["log"])
		}
		if steps := host.options["steps"]; len(steps) != 2 || steps[0].Detail != "now" {
			t.Errorf("the checklist is %+v", steps)
		}
		if c.startVendor(demoLab) {
			t.Error("a second job started while the build ran")
		}
		expectWords(t, host.page, "One thing at a time.")
		return commands.Demo.Build(context.Background(), request, func(gui.Event) {})
	}
	c.Act("build-again")
	expectWords(t, host.page, "lab is ready.", "512 packages")
	if got := primaryOf(host.page); got != "import-into-wsl" {
		t.Errorf("after a build on Windows the default button is %q, want the import", got)
	}
	if host.attention != 1 {
		t.Errorf("the window asked for attention %d times when the build ended, want once", host.attention)
	}
	c.Act("back-to-lab")
	expectWords(t, host.page, "A build (lab) finished 2026-12-08 10:00.")
}

func TestCancelStopsABuildAndSaysSo(t *testing.T) {
	c, host, commands := newWindow(t)
	commands.build = func(ctx context.Context, _ gui.BuildRequest, _ func(gui.Event)) gui.Outcome {
		c.Act("cancel-the-build")
		if ctx.Err() == nil {
			t.Error("Cancel did not end the build's context")
		}
		expectWords(t, host.page, "Stopping…", "There is nothing to press.")
		if slices.Contains(actionIDs(host.page), "cancel-the-build") {
			t.Error("a build that is stopping still offers Cancel")
		}
		return interrupted()
	}
	c.Act("build-again")
	expectWords(t, host.page, "Build stopped", "Nothing was written.")
	if got := primaryOf(host.page); got != "build-again" {
		t.Errorf("the default button is %q, want Build again", got)
	}
}

func TestAnImportSaysWhenItCannotBeCanceled(t *testing.T) {
	c, host, commands := newWindow(t)
	c.Act("import-into-wsl")
	if model := host.page.Find("wsl-name"); model == nil || model.Text != "lab" {
		t.Fatalf("the import page asks for %+v, want the image's name", model)
	}
	if actionOf(t, host.page, "import").Disabled {
		t.Error("Import is disabled for a free name")
	}
	c.Changed("wsl-name", "Ubuntu")
	host.fire(t, "import-name")
	if !actionOf(t, host.page, "import").Disabled {
		t.Error("Import is enabled for a name WSL has")
	}
	expectWords(t, host.page, "WSL already has a distribution called Ubuntu.", "Use Ubuntu-2, or choose another name.")
	c.Act("use-ubuntu-2")
	if actionOf(t, host.page, "import").Disabled {
		t.Error("Import is disabled after the suggested name was taken up")
	}
	c.Act("import")
	if len(commands.imports) != 1 || commands.imports[0].Name != "Ubuntu-2" || commands.imports[0].Dir != demoLab {
		t.Fatalf("the imports are %+v", commands.imports)
	}
	expectWords(t, host.page, "Ubuntu-2 is in WSL.")
}

func TestAJobThatCannotBeCanceledOffersNoCancel(t *testing.T) {
	c, host, _ := newWindow(t)
	checked := false
	c.startJob(gui.JobImport, demoLab, func(_ context.Context, report func(gui.Event)) gui.Outcome {
		actionOf(t, host.page, "cancel")
		report(gui.Event{Kind: gui.EventCannotCancel, Text: "Windows is registering the distribution, which cannot be interrupted"})
		if slices.Contains(actionIDs(host.page), "cancel") {
			t.Error("Cancel is still offered once the job said it cannot be canceled")
		}
		expectWords(t, host.page, "Windows is registering the distribution, which cannot be interrupted.")
		c.cancelJob()
		if c.job.job.State != gui.JobRunning {
			t.Errorf("a job that cannot be canceled is %s after Cancel", c.job.job.State)
		}
		checked = true
		return gui.Outcome{Result: &gui.Result{Name: "lab"}}
	})
	if !checked {
		t.Fatal("the job did not run")
	}
}

func TestEveryFailureOffersItsFix(t *testing.T) {
	cases := []struct {
		screen, primary string
		says            []string
	}{
		{"fail-package", "remove-it-and-build", []string{"Remove libfoo-dev?", "a package no repository has."}},
		{"fail-guest", "get-the-guest-image", []string{"this frostroot needs its guest image"}},
		{"fail-qemu", "try-again", []string{"frostroot cannot find QEMU.", "qemu-system-x86_64.exe was not found"}},
		{"fail-disk", "try-again", []string{"not enough free disk", "has 1.8 GB free"}},
		{"fail-archive", "use-this-mirror-and-build", []string{"Does this network have its own Ubuntu mirror?", "Mirror address"}},
		{"fail-mirror", "try-again", []string{"the mirror this image names did not answer"}},
		{"fail-certificate", "choose-the-certificate-file", []string{"The download was stopped by this network."}},
		{"fail-certificate-store", "use-it", []string{"This PC already trusts your network's certificate", "Example Corp Inspection Root CA", "Or choose a certificate file"}},
		{"fail-build", "show-the-log", []string{"The build failed.", "mmdebstrap exited 25", "frostroot kept /var/tmp/frostroot-work/lab and"}},
		{"fail-in-guest", "change", []string{"The build in the guest stopped on something you can fix."}},
		{"fail-lock", "build", []string{"The image changed since its last build."}},
		{"fail-pool", "make-it-rebuildable-offline", []string{"The offline copy is not complete."}},
		{"fail-recipe", "change", []string{"The image's description has a problem.", "is not a user name"}},
		{"fail-fixable", "try-again", []string{"something to fix first", "another frostroot is working in"}},
	}
	covered := []string{}
	for _, test := range cases {
		covered = append(covered, test.screen)
		t.Run(test.screen, func(t *testing.T) {
			c, host, commands := newWindow(t)
			c.openDemoScreen(commands.Demo, test.screen)
			if got := primaryOf(host.page); got != test.primary {
				t.Errorf("the default button is %q, want %q; the page has %v", got, test.primary, actionIDs(host.page))
			}
			expectWords(t, host.page, test.says...)
			actionOf(t, host.page, "back-to-lab")
		})
	}
	for screen := range demoFailures {
		if !slices.Contains(covered, screen) {
			t.Errorf("the failure screen %s has no case here", screen)
		}
	}
}

func TestRemovingTheMissingPackageBuildsWithoutIt(t *testing.T) {
	c, host, commands := newWindow(t)
	c.openDemoScreen(commands.Demo, "fail-package")
	c.Act("remove-it-and-build")
	if len(commands.written) != 1 {
		t.Fatalf("the answers were written %d times, want once", len(commands.written))
	}
	written := commands.written[0]
	if got := written.String(form.KeyOtherPackages); got != "htop" {
		t.Errorf("the other packages written are %q, want htop without %s", got, demoMissing)
	}
	if got := written.Strings(form.KeyPackages); !slices.Equal(got, []string{"build-essential", "python3", "git"}) {
		t.Errorf("the catalog packages written are %v", got)
	}
	if len(commands.builds) != 2 {
		t.Fatalf("there were %d builds, want the failed one and the one after the fix", len(commands.builds))
	}
	expectWords(t, host.page, "lab is ready.")
}

func TestTheMirrorIsWrittenAndBuilt(t *testing.T) {
	c, host, commands := newWindow(t)
	c.openDemoScreen(commands.Demo, "fail-archive")
	c.Changed("mirror", " http://mirror.example.internal/ubuntu ")
	c.Act("use-this-mirror-and-build")
	if len(commands.written) != 1 || commands.written[0].String(form.KeyArchiveURL) != "http://mirror.example.internal/ubuntu" {
		t.Fatalf("what was written is %v, want the mirror alone", commands.written)
	}
	expectWords(t, host.page, "lab is ready.")
}

// storeSavingCommands are scriptedCommands that save the certificate this
// PC's store offers to a file, which the demo refuses to do.
type storeSavingCommands struct {
	*scriptedCommands
}

func (storeSavingCommands) SaveStoreCertificate(string) (string, error) {
	return `C:\Users\you\AppData\Local\Temp\inspection-root.crt`, nil
}

// A fix that changes files is several steps off the window's thread, and a
// step that came back to a page drawn again meanwhile, by "Show the log"
// or anything else, was dropped: the certificate was copied into the
// folder, and the recipe was never written and nothing built, without a
// word.
func TestAFixFinishesWhateverIsDrawnMeanwhile(t *testing.T) {
	saveFromStore := func(c *Controller, commands *scriptedCommands) { c.commands = storeSavingCommands{commands} }
	typeMirror := func(c *Controller, _ *scriptedCommands) { c.Changed("mirror", "http://mirror.example.internal/ubuntu") }
	nothing := func(*Controller, *scriptedCommands) {}
	cases := []struct {
		name, screen, press string
		prepare             func(c *Controller, commands *scriptedCommands)
		key, value          string
	}{
		{"the store's certificate", "fail-certificate-store", "use-it", saveFromStore, form.KeyCertificates, "certs/inspection-root.pem"},
		{"the mirror", "fail-archive", "use-this-mirror-and-build", typeMirror, form.KeyArchiveURL, "http://mirror.example.internal/ubuntu"},
		{"the missing package", "fail-package", "remove-it-and-build", nothing, form.KeyOtherPackages, "htop"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			c, host, commands := newWindow(t)
			c.openDemoScreen(commands.Demo, test.screen)
			test.prepare(c, commands)
			var held []func()
			c.spawn = func(run func()) { held = append(held, run) }
			c.Act(test.press)
			if len(held) == 0 {
				t.Fatalf("%s started nothing", test.press)
			}
			for steps := 0; len(held) > 0; steps++ {
				if steps > 20 {
					t.Fatal("the fix never ends")
				}
				c.render() // the page is drawn again before each step comes back
				run := held[0]
				held = held[1:]
				run()
			}
			if len(commands.written) != 1 || commands.written[0].String(test.key) != test.value {
				t.Fatalf("what was written is %v, want %s = %q", commands.written, test.key, test.value)
			}
			if len(commands.builds) != 2 {
				t.Fatalf("there were %d builds, want the failed one and the one after the fix", len(commands.builds))
			}
			expectWords(t, host.page, "lab is ready.")
		})
	}
}

// A fix that stops says why: on its failure's page while that is shown,
// and in a window of its own once the person has gone elsewhere, never on
// a page it did not begin on.
func TestAFixThatStopsSaysWhyWhereverTheWindowIs(t *testing.T) {
	const refused = "this is a demo: no certificate is written"
	for _, test := range []struct {
		name  string
		leave bool
	}{
		{"on its page", false},
		{"after going home", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, host, commands := newWindow(t)
			c.openDemoScreen(commands.Demo, "fail-certificate-store")
			var held []func()
			c.spawn = func(run func()) { held = append(held, run) }
			c.Act("use-it")
			if test.leave {
				c.Act("back-to-lab")
			} else {
				c.render()
			}
			for len(held) > 0 {
				run := held[0]
				held = held[1:]
				run()
			}
			if test.leave {
				if len(host.asked) != 1 || host.asked[0].Text != refused {
					t.Errorf("after going home the window asked %+v, want it to say %q", host.asked, refused)
				}
				if host.texts["status"] != "" {
					t.Errorf("home's status says %q", host.texts["status"])
				}
				return
			}
			if host.texts["status"] != refused || len(host.asked) != 0 {
				t.Errorf("the status says %q and the window asked %+v; want the status to say %q", host.texts["status"], host.asked, refused)
			}
		})
	}
}

func TestACertificateFileGoesIntoAnUbuntuImage(t *testing.T) {
	c, host, commands := newWindow(t)
	c.openDemoScreen(commands.Demo, "fail-certificate")
	host.file = `C:\Users\you\Downloads\proxy-root.crt`
	c.Act("choose-the-certificate-file")
	if len(commands.written) != 1 || commands.written[0].String(form.KeyCertificates) != "certs/proxy-root.pem" {
		t.Fatalf("what was written is %v, want the certificate named in the recipe", commands.written)
	}
	if last := commands.builds[len(commands.builds)-1]; last.CABundle != "" {
		t.Errorf("the build after it was given --ca-bundle %q; the recipe names the certificate", last.CABundle)
	}
}

func TestACertificateForGuestFetchIsForOneRun(t *testing.T) {
	c, host, commands := newWindow(t)
	failure := demoFailures["fail-certificate"]
	commands.outcome = &gui.Outcome{Failure: &failure}
	c.startGuestFetch(gui.GuestFetchRequest{})
	expectWords(t, host.page, "downloaded without checking the connection")
	host.file = `C:\proxy-root.pem`
	c.Act("choose-the-certificate-file")
	if len(commands.fetches) != 2 || commands.fetches[1].CABundle != `C:\proxy-root.pem` {
		t.Fatalf("the fetches are %+v, want a second with the certificate", commands.fetches)
	}
	if len(commands.written) != 0 {
		t.Errorf("a certificate for guest fetch changed a recipe: %v", commands.written)
	}
}

func TestSavingTheLogWritesWhatTheJobSaid(t *testing.T) {
	c, host, commands := newWindow(t)
	saved := map[string]string{}
	c.writeFile = func(path string, content []byte) error {
		saved[path] = string(content)
		return nil
	}
	c.openDemoScreen(commands.Demo, "fail-build")
	host.savePath = `C:\Users\you\Desktop\frostroot-build.log`
	c.Act("save-the-log-for-it")
	log := saved[host.savePath]
	for _, want := range []string{"frostroot build: checking this PC\r\n", "mmdebstrap exited 25", "work directory: /var/tmp/frostroot-work/lab"} {
		if !strings.Contains(log, want) {
			t.Errorf("the saved log lacks %q", want)
		}
	}
	if host.texts["status"] != "Saved as "+host.savePath+"." {
		t.Errorf("the page says %q after the save", host.texts["status"])
	}
}

func TestClosingWhileAJobRuns(t *testing.T) {
	t.Run("kept running, the window hides and comes back", func(t *testing.T) {
		c, host, commands := newWindow(t)
		commands.build = func(ctx context.Context, _ gui.BuildRequest, _ func(gui.Event)) gui.Outcome {
			host.answers = []Answer{AnswerYes}
			if c.CloseRequested() {
				t.Error("the window closed under a running build")
			}
			if !host.hidden || ctx.Err() != nil {
				t.Errorf("hidden is %v and the build's context %v, want a hidden window and a build that runs", host.hidden, ctx.Err())
			}
			return gui.Outcome{Result: &gui.Result{Output: "x"}}
		}
		c.Act("build-again")
		if host.attention != 1 || host.closed {
			t.Errorf("when the build ended the window asked for attention %d times and closed is %v", host.attention, host.closed)
		}
	})
	t.Run("stopped, the window closes once the job has cleaned up", func(t *testing.T) {
		c, host, commands := newWindow(t)
		commands.build = func(ctx context.Context, _ gui.BuildRequest, _ func(gui.Event)) gui.Outcome {
			host.answers = []Answer{AnswerNo}
			if c.CloseRequested() {
				t.Error("the window closed before the build cleaned up")
			}
			if ctx.Err() == nil {
				t.Error("the build was not canceled")
			}
			if host.closed {
				t.Error("the window closed before the build returned")
			}
			return interrupted()
		}
		c.Act("build-again")
		if !host.closed {
			t.Error("the window did not close after the build returned")
		}
	})
	// The question's loop runs what was posted meanwhile, the job's end
	// among it: an answer that came after the end left the window hidden
	// for good, or waiting to close for a job that was over.
	t.Run("the job ends while it is asked", func(t *testing.T) {
		cases := []struct {
			name         string
			answers      []Answer
			cancellable  bool
			endsInAnswer int
		}{
			{"kept running", []Answer{AnswerYes}, true, 0},
			{"stopped", []Answer{AnswerNo}, true, 0},
			{"stopped once it cannot be", []Answer{AnswerNo, AnswerOK}, false, 1},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				c, host, commands := newWindow(t)
				var pending []func()
				c.spawn = func(run func()) { pending = append(pending, run) }
				commands.build = func(context.Context, gui.BuildRequest, func(gui.Event)) gui.Outcome {
					return gui.Outcome{Result: &gui.Result{Output: "x"}}
				}
				c.Act("build-again")
				if len(pending) != 1 || !c.jobRunning() {
					t.Fatalf("the build did not start: %d spawned", len(pending))
				}
				c.job.job.Cancellable = tc.cancellable
				host.asked, host.answers = nil, tc.answers
				host.whileAsking = map[int]func(){tc.endsInAnswer: pending[0]}
				if !c.CloseRequested() {
					t.Error("the window stayed open after the job it asked about ended")
				}
				if host.hidden {
					t.Error("the window was hidden with no job left to show it again")
				}
			})
		}
	})
	t.Run("canceled, the window stays", func(t *testing.T) {
		c, host, commands := newWindow(t)
		var pending []func()
		c.spawn = func(run func()) { pending = append(pending, run) }
		commands.build = func(context.Context, gui.BuildRequest, func(gui.Event)) gui.Outcome {
			return gui.Outcome{Result: &gui.Result{Output: "x"}}
		}
		c.Act("build-again")
		host.asked, host.answers = nil, []Answer{AnswerCancel}
		if c.CloseRequested() || host.hidden || c.closing {
			t.Error("Cancel did not leave the window as it was")
		}
	})
	t.Run("with no job it closes", func(t *testing.T) {
		c, host, _ := newWindow(t)
		if !c.CloseRequested() || len(host.asked) != 0 {
			t.Errorf("an idle window did not simply close: asked %v", host.asked)
		}
	})
}

func TestEveryDemoScreenOpens(t *testing.T) {
	// The screens of a job that never ends are a build's own pages, which
	// the tests above drive from inside the job.
	endless := []string{"build", "stopping", "guest-fetch"}
	for _, screen := range DemoScreens() {
		if slices.Contains(endless, screen) {
			continue
		}
		t.Run(screen, func(t *testing.T) {
			c, host, commands := newWindow(t)
			c.openDemoScreen(commands.Demo, screen)
			if len(host.page.Blocks) == 0 {
				t.Fatal("the screen shows nothing")
			}
			seen := map[string]bool{}
			for _, action := range host.page.AllActions() {
				if seen[action.ID] {
					t.Errorf("two buttons are called %q", action.ID)
				}
				seen[action.ID] = true
				if _, answered := c.actions[action.ID]; !answered {
					t.Errorf("nothing answers the button %q", action.ID)
				}
				if action.Label == "" {
					t.Errorf("the button %q says nothing", action.ID)
				}
			}
		})
	}
}

func TestParseDemo(t *testing.T) {
	cases := []struct {
		spec    string
		want    DemoSpec
		refused bool
	}{
		{"", DemoSpec{Screen: "home"}, false},
		{"1", DemoSpec{}, true},
		{"screen=fail-package", DemoSpec{Screen: "fail-package"}, false},
		{"screen=build, dpi=144", DemoSpec{Screen: "build", DPI: 144}, false},
		{"screen=new,tab=Other packages", DemoSpec{Screen: "new", Tab: "Other packages"}, false},
		{"screen=nowhere", DemoSpec{}, true},
		{"dpi=12", DemoSpec{}, true},
	}
	for _, test := range cases {
		got, err := ParseDemo(test.spec)
		if (err != nil) != test.refused || got != test.want {
			t.Errorf("ParseDemo(%q) = %+v, %v; want %+v, refused %v", test.spec, got, err, test.want, test.refused)
		}
	}
}

func TestJobModelFollowsABuildInTheGuest(t *testing.T) {
	model := newJobModel(gui.JobBuild)
	events := []gui.Event{
		{Kind: gui.EventStep, Step: "start-guest", Text: "frostroot build: starting the Linux guest\n"},
		{Kind: gui.EventNote, Text: "frostroot build: the guest answers\n"},
		{Kind: gui.EventStep, Step: "build", Text: "frostroot build: building in the guest\n"},
		{Kind: gui.EventStarted, Phases: []string{"Download", "Unpack"}},
		{Kind: gui.EventNote, Text: "frostroot build: user.name is not a user name\n"},
		{Kind: gui.EventPhaseStarted, Phase: "Download"},
		{Kind: gui.EventPhaseFinished, Phase: "Download"},
		{Kind: gui.EventLogFile, Text: "/var/tmp/x/build.log\n"},
	}
	for _, event := range events {
		model.apply(event)
	}
	var rows []string
	for _, row := range model.checklist() {
		rows = append(rows, row.Label+"|"+row.Detail)
	}
	want := []string{"starting the Linux guest|done", "building in the guest|now", "    Download|done", "    Unpack|"}
	if !slices.Equal(rows, want) {
		t.Errorf("the checklist is %q, want %q", rows, want)
	}
	if got := model.permille(); got != 500 {
		t.Errorf("one of two phases done is %d of 1000, want 500", got)
	}
	if !slices.Equal(model.guestNotes, []string{"frostroot build: user.name is not a user name"}) {
		t.Errorf("the guest's own lines are %q", model.guestNotes)
	}
	if model.logFile != "The whole log goes to /var/tmp/x/build.log." {
		t.Errorf("the log file is said as %q", model.logFile)
	}
}

func TestJobModelReadsGuestFetchsPercent(t *testing.T) {
	model := newJobModel(gui.JobGuestFetch)
	model.apply(gui.Event{Kind: gui.EventNote, Text: "frostroot guest fetch: 40% of 311 MB\n"})
	if got := model.permille(); got != 400 {
		t.Errorf("40%% is %d of 1000", got)
	}
	if model.label != "40% of 311 MB" {
		t.Errorf("the line under the bar is %q", model.label)
	}
}

func TestWords(t *testing.T) {
	if got := formatBytes(412 << 20); got != "412 MB" {
		t.Errorf("formatBytes(412 MB) = %q", got)
	}
	if got := formatBytes(1500 << 20); got != "1.5 GB" {
		t.Errorf("formatBytes(1500 MB) = %q", got)
	}
	if got := formatBytes(12); got != "12 bytes" {
		t.Errorf("formatBytes(12) = %q", got)
	}
	ids := map[string]string{"&Build": "build", "Change…": "change", "Use frostroot's own &folder": "use-frostroots-own-folder", "&Save the log for IT…": "save-the-log-for-it"}
	for label, want := range ids {
		if got := actionID(label); got != want {
			t.Errorf("actionID(%q) = %q, want %q", label, got, want)
		}
	}
	if got := stripped("frostroot guest fetch: 40% of 311 MB\n"); got != "40% of 311 MB" {
		t.Errorf("stripped = %q", got)
	}
	if got := baseName(`C:\a\b\lab`); got != "lab" {
		t.Errorf("baseName of a Windows path = %q", got)
	}
	if got := joinPath(`C:\a`, "b"); got != `C:\a\b` {
		t.Errorf("joinPath = %q", got)
	}
}

// TestNewImageWhileAJobRunsIsOnlySaved: while a job runs the form offers
// "Create it", which saves the image and builds nothing, then or when the
// job ends; what the form says must not promise a build after it.
func TestNewImageWhileAJobRunsIsOnlySaved(t *testing.T) {
	c, host, commands := newWindow(t)
	var held []func()
	c.spawn = func(run func()) { held = append(held, run) }
	c.Act("build-again")
	if len(held) != 1 || !c.jobRunning() {
		t.Fatalf("the build did not start: %d spawned", len(held))
	}
	building := held[0]
	held = nil
	// New image… is on the side of home, which the job's page has not.
	c.navigate(route{name: routeForm})
	for len(held) > 0 { // the form's questions are read off the window's thread
		run := held[0]
		held = held[1:]
		run()
	}
	words := wordsOf(host.page)
	if strings.Contains(words, "built after") || !strings.Contains(words, "only saved now") {
		t.Errorf("the form does not say the image is only saved:\n%s", words)
	}
	c.Changed(fieldID(form.KeyImageName), "thesis")
	c.Act("create-it")
	for len(held) > 0 {
		run := held[0]
		held = held[1:]
		run()
	}
	if len(commands.written) != 1 {
		t.Fatalf("what was written is %v, want one image", commands.written)
	}
	building()
	for len(held) > 0 {
		run := held[0]
		held = held[1:]
		run()
	}
	if len(commands.builds) != 1 {
		t.Errorf("builds are %v, want only the one that was running", commands.builds)
	}
}
