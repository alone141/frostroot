package wingui

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"frostroot/internal/form"
	"frostroot/internal/gui"
)

// Host is the window, as the Controller sees it: something that shows
// pages, changes a block of the page it shows, asks the person for a file
// or an answer, and runs a function on the thread the window belongs to.
// Every method but Post is called on that thread.
type Host interface {
	// Show replaces what the window shows with page.
	Show(page Page)
	// SetText replaces the text of the block id, and AppendText adds to the
	// end of a BlockMono's.
	SetText(id, text string)
	AppendText(id, text string)
	// SetBanner changes a banner; one with neither label nor text is not
	// shown.
	SetBanner(id string, tone Tone, label, text string)
	SetProgress(id string, permille int)
	// SetOptions replaces the rows of a list.
	SetOptions(id string, options []Option, selected string)
	// PickFolder and PickFile ask for a folder or a file that exists, and
	// SaveFile for where to write one; ok is false when the person backed
	// out.
	PickFolder(title string) (path string, ok bool)
	PickFile(title string, types []FileType) (path string, ok bool)
	SaveFile(title, name string) (path string, ok bool)
	// Ask shows a question in a window of its own and returns the answer.
	Ask(question Question) Answer
	// Post runs a function on the window's thread, later. It is the one
	// method any goroutine may call.
	Post(run func())
	// After runs a function on the window's thread once delay has passed;
	// a second call with the same key takes the place of the first.
	After(key string, delay time.Duration, run func())
	// Hide takes the window off the screen without ending the program, and
	// Attention brings it back, without taking the focus, and flashes it.
	Hide()
	Attention()
	// Close ends the window, and with it the program.
	Close()
}

// FileType is a kind of file a file dialog offers: "Certificates", and the
// patterns its names match, such as "*.pem".
type FileType struct {
	Name     string
	Patterns []string
}

// Question is something Ask asks.
type Question struct {
	Title string
	Text  string
	// YesNoCancel asks for one of the three; otherwise there is one button,
	// OK.
	YesNoCancel bool
	// Warning shows the warning icon instead of the information one.
	Warning bool
}

// Answer is what the person answered to a Question.
type Answer int

// The answers.
const (
	AnswerOK Answer = iota
	AnswerYes
	AnswerNo
	AnswerCancel
)

// Options are what a Controller is made from.
type Options struct {
	// Commands is frostroot.
	Commands gui.Commands
	// Host is the window.
	Host Host
	// Version is frostroot's version, shown in the title of home.
	Version string
	// Location is the zone times are said in; nil means the system's.
	Location *time.Location
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Spawn runs a function off the window's thread; nil means a goroutine.
	// Tests run it in place.
	Spawn func(run func())
	// WriteFile writes the log a person asked to save; nil means
	// os.WriteFile.
	WriteFile func(path string, content []byte) error
	// Screen is the screen the window opens on, for the demo; "" is home.
	Screen string
}

// The screens.
const (
	routeHome   = "home"
	routeForm   = "form"
	routeJob    = "job"
	routeGuest  = "guest"
	routeImport = "import"
)

// route is the screen the window is on: its name, and the image it is
// about.
type route struct {
	name string
	dir  string
}

// runningJob is the one job: the job as it stands, what it has told, and
// what ends its context.
type runningJob struct {
	job    gui.Job
	model  *jobModel
	cancel context.CancelFunc
}

// queuedEvent is an event a job told that the window has not taken in yet.
type queuedEvent struct {
	run   *runningJob
	event gui.Event
}

// Controller is the window's every screen and every decision: it asks
// frostroot through gui.Commands, builds the pages, and answers what the
// person does. Its methods are called on the window's thread.
type Controller struct {
	commands  gui.Commands
	host      Host
	version   string
	location  *time.Location
	now       func() time.Time
	spawn     func(run func())
	writeFile func(path string, content []byte) error
	// ctx is the window's: it ends when the window closes.
	ctx  context.Context
	stop context.CancelFunc

	// actions, changes, chosen and opened are what the page that is shown
	// answers with, by the ID of a button or a block.
	actions map[string]func()
	changes map[string]func(value any)
	chosen  map[string]func(value string)
	opened  map[string]func(value string)

	// generation counts the screens drawn, so that an answer that comes
	// back for a screen that has been left is dropped.
	generation int
	route      route
	// notice is said once, at the top of the next page.
	notice *Block

	// readiness, images and loaded are what the window knows of this PC:
	// loaded is false until the first answer.
	readiness gui.Readiness
	images    []gui.Image
	loaded    bool
	// selected is the folder of the image home shows, and selectedValues
	// the answers of the image in valuesDir, which is selected once they
	// have been read.
	selected       string
	selectedValues form.Values
	valuesDir      string
	// removing is the image whose Delete was pressed and not yet answered.
	removing string

	job *runningJob
	// thenBuild is the image to build once the guest image is in place.
	thenBuild string
	// offer is the certificate this PC's store offers for the last
	// failure; status the line under a failure's buttons; mirrorAsked
	// whether the mirror's address is asked for, and mirror what was typed.
	offer       *gui.StoreCertificate
	offerAsked  bool
	status      string
	mirrorAsked bool
	mirror      string
	logShown    bool

	form *formModel
	// firstTab is the tab a form opens on, for the demo; "" is its first.
	firstTab   string
	importing  *importModel
	closing    bool
	hidden     bool
	mutex      sync.Mutex
	queue      []queuedEvent
	queuedPost bool
}

// NewController returns the Controller of a window. Start shows its first
// page.
func NewController(options Options) *Controller {
	c := &Controller{
		commands:  options.Commands,
		host:      options.Host,
		version:   options.Version,
		location:  options.Location,
		now:       options.Now,
		spawn:     options.Spawn,
		writeFile: options.WriteFile,
		route:     route{name: routeHome},
	}
	if c.location == nil {
		c.location = time.Local
	}
	if c.now == nil {
		c.now = time.Now
	}
	if c.spawn == nil {
		c.spawn = func(run func()) { go run() }
	}
	if c.writeFile == nil {
		c.writeFile = func(path string, content []byte) error { return os.WriteFile(path, content, 0o644) }
	}
	c.ctx, c.stop = context.WithCancel(context.Background())
	c.beginPage()
	return c
}

// Start shows the first page.
func (c *Controller) Start() {
	c.navigate(route{name: routeHome})
}

// Act answers a button.
func (c *Controller) Act(id string) {
	if run, known := c.actions[id]; known {
		run()
	}
}

// Changed answers a change of a block: a string for an input or a select,
// a bool for a check box, and the ticked values, as a []string, for a
// checklist.
func (c *Controller) Changed(id string, value any) {
	if run, known := c.changes[id]; known {
		run(value)
	}
}

// Chose answers a row chosen in a list, and Opened a row double-clicked.
func (c *Controller) Chose(id, value string) {
	if run, known := c.chosen[id]; known {
		run(value)
	}
}

// Opened answers a row of a list that was double-clicked, or Enter on it.
func (c *Controller) Opened(id, value string) {
	if run, known := c.opened[id]; known {
		run(value)
	}
}

// TabChanged records the tab the person turned to, so that a page drawn
// again opens on it.
func (c *Controller) TabChanged(id string, index int) {
	if c.form != nil && id == formTabsID && index >= 0 && index < len(c.form.tabTitles) {
		c.form.tab = c.form.tabTitles[index]
	}
}

// ShowAgain is called when the window comes back after it was hidden, or
// a second frostroot asked for it.
func (c *Controller) ShowAgain() {
	c.hidden = false
}

// CloseRequested answers the window's close button: true closes it now.
// While a job runs it asks whether the job goes on without the window,
// which is then hidden and shown again when the job ends, or is stopped
// first.
func (c *Controller) CloseRequested() bool {
	if !c.jobRunning() {
		c.stop()
		return true
	}
	if c.closing {
		return false // waiting for the job to clean up
	}
	sentence := jobSentence(c.job.job, c.imageName(c.job.job.Dir))
	answer := c.host.Ask(Question{
		Title:       "frostroot",
		Text:        sentence + " is running.\n\nYes keeps it running: the window closes, and comes back when it is done or when you start frostroot again.\n\nNo stops it and closes frostroot.",
		YesNoCancel: true,
		Warning:     true,
	})
	// The question's own message loop runs what was posted meanwhile, so
	// the job may have ended while it was asked: then the window closes as
	// either answer meant, since nothing is left to show it again or to
	// close it.
	if answer != AnswerYes && answer != AnswerNo {
		return false
	}
	if !c.jobRunning() {
		c.stop()
		return true
	}
	if answer == AnswerYes {
		c.hidden = true
		c.host.Hide()
		return false
	}
	if !c.job.job.Cancellable {
		c.host.Ask(Question{Title: "frostroot", Text: cannotCancelSentence(c.job.job) + " frostroot closes when it is done.", Warning: true})
		if !c.jobRunning() {
			c.stop()
			return true
		}
		c.closing = true
		return false
	}
	c.closing = true
	c.cancelJob()
	return false
}

// Interrupted closes the window as an interrupt ends a command: at once
// when nothing runs, and otherwise once the job, which is stopped as
// Cancel stops it, has cleaned up; a job that can no longer be stopped is
// waited for.
func (c *Controller) Interrupted() {
	if !c.jobRunning() {
		c.stop()
		c.host.Close()
		return
	}
	c.closing = true
	if c.job.job.Cancellable {
		c.cancelJob()
	}
}

// beginPage forgets what the last page answered with.
func (c *Controller) beginPage() {
	c.actions = map[string]func(){}
	c.changes = map[string]func(value any){}
	c.chosen = map[string]func(value string){}
	c.opened = map[string]func(value string){}
}

// action makes a button that runs run. Its ID is made from its label; a
// second button with the same label on one page gets a number.
func (c *Controller) action(label string, run func()) Action {
	id := actionID(label)
	for number := 2; ; number++ {
		if _, taken := c.actions[id]; !taken {
			break
		}
		id = actionID(label) + "-" + strconv.Itoa(number)
	}
	c.actions[id] = run
	return Action{ID: id, Label: label}
}

// primary makes action the page's default button, escape the one Esc
// presses, and disabledIf grays it out.
func primary(action Action) Action {
	action.Primary = true
	return action
}

func escape(action Action) Action {
	action.Cancel = true
	return action
}

func disabledIf(disabled bool, action Action) Action {
	action.Disabled = disabled
	return action
}

// buttons is a row of buttons, without the ones left out: a button with no
// ID is one a page decided not to offer.
func buttons(actions ...Action) Block {
	block := Block{Kind: BlockButtons}
	for _, action := range actions {
		if action.ID != "" {
			block.Actions = append(block.Actions, action)
		}
	}
	return block
}

// The small blocks.
func heading(text string) Block { return Block{Kind: BlockHeading, Text: text} }
func para(words string) Block   { return Block{Kind: BlockText, Text: words} }
func note(words string) Block   { return Block{Kind: BlockNote, Text: words} }

func banner(tone Tone, label, words string, actions ...Action) Block {
	return Block{Kind: BlockBanner, Tone: tone, Label: label, Text: words, Actions: actions}
}

// mono is text to read in a fixed-width font, which takes the room left.
func mono(id, label, words string) Block {
	return Block{Kind: BlockMono, ID: id, Label: label, Text: toWindowsLines(words), Grow: true}
}

// toWindowsLines gives every line the line break an edit control breaks
// at.
func toWindowsLines(words string) string {
	return strings.ReplaceAll(strings.ReplaceAll(words, "\r\n", "\n"), "\n", "\r\n")
}

// setNotice keeps something to say at the top of the next page.
func (c *Controller) setNotice(tone Tone, label, words string) {
	c.notice = &Block{Kind: BlockBanner, Tone: tone, Label: label, Text: words}
}

// show shows page, with the notice at its top.
func (c *Controller) show(page Page) {
	if c.notice != nil {
		page.Blocks = append([]Block{*c.notice}, page.Blocks...)
		c.notice = nil
	}
	c.host.Show(page)
}

// navigate goes to a screen.
func (c *Controller) navigate(to route) {
	c.route = to
	c.form, c.importing = nil, nil
	c.removing = ""
	// The screen left may stay up while the next is read; what is typed or
	// pressed in it meanwhile answers nothing.
	c.beginPage()
	c.render()
}

// render draws the screen the window is on.
func (c *Controller) render() {
	c.generation++
	switch c.route.name {
	case routeForm:
		c.renderForm()
	case routeJob:
		c.renderJob()
	case routeGuest:
		c.renderGuest()
	case routeImport:
		c.renderImport()
	default:
		c.renderHome(true)
	}
}

// async runs work off the window's thread, and what it returns on it,
// unless the screen was left meanwhile.
func (c *Controller) async(work func() func()) {
	mine := c.generation
	c.spawn(func() {
		done := work()
		c.host.Post(func() {
			if mine == c.generation && done != nil {
				done()
			}
		})
	})
}

// asyncChained is async for a step of an action that changes files, such
// as writing a recipe and then building it: what work returns runs even
// when the screen was drawn again meanwhile, so that the action is not
// dropped half done. Its rest says what it has to through sayChained, and
// draws only by starting the next job.
func (c *Controller) asyncChained(work func() func()) {
	c.spawn(func() {
		done := work()
		c.host.Post(func() {
			if done != nil {
				done()
			}
		})
	})
}

// sayChained says why an action asyncChained began for the failed job run
// stopped: on the line under the failure's buttons while that failure is
// shown, and otherwise in a window of its own, since the page it began on
// is gone.
func (c *Controller) sayChained(run *runningJob, words string) {
	if c.route.name == routeJob && c.job == run {
		c.status = words
		c.host.SetText("status", c.status)
		return
	}
	c.host.Ask(Question{Title: "frostroot", Text: words, Warning: true})
}

// imageOf returns the image in dir, if the window knows one.
func (c *Controller) imageOf(dir string) (gui.Image, bool) {
	for _, image := range c.images {
		if image.Dir == dir {
			return image, true
		}
	}
	return gui.Image{}, false
}

// imageName is what the image in dir is called: its name, or its folder's.
func (c *Controller) imageName(dir string) string {
	if image, known := c.imageOf(dir); known && image.Name != "" {
		return image.Name
	}
	return baseName(dir)
}

// onWindows reports whether builds run in the guest, which is where
// import is offered.
func (c *Controller) onWindows() bool { return c.readiness.InGuest }

// jobRunning reports whether a job runs or is stopping.
func (c *Controller) jobRunning() bool {
	return c.job != nil && (c.job.job.State == gui.JobRunning || c.job.job.State == gui.JobStopping)
}

// showInFolder opens the file manager at path, and says why when it did
// not.
func (c *Controller) showInFolder(path string) {
	if err := c.commands.ShowInFolder(path); err != nil {
		c.host.Ask(Question{Title: "frostroot", Text: err.Error(), Warning: true})
	}
}

// ---- Home ----

// setupTitles name what a build needs, by the kind of what is missing.
var setupTitles = map[gui.FailureKind]string{
	gui.FailureNoQEMU:               "QEMU",
	gui.FailureQEMUVersion:          "QEMU",
	gui.FailureNoGuest:              "The guest image",
	gui.FailureNoLinuxBinary:        "frostroot for Linux",
	gui.FailureNoRoom:               "Free disk",
	gui.FailureNoMmdebstrap:         "mmdebstrap and Ubuntu's signing keys",
	gui.FailureNoKeyring:            "Ubuntu's signing keys",
	gui.FailureNotLinux:             "A system frostroot builds on",
	gui.FailureWSL1:                 "WSL 2",
	gui.FailureUserNamespacesOff:    "Building as yourself",
	gui.FailureNoUserNamespaces:     "Building as yourself",
	gui.FailureVMSetting:            "The guest's settings",
	gui.FailureProxyValue:           "The proxy",
	gui.FailureBadWorkRoot:          "The work folder",
	gui.FailurePackageCacheConflict: "The package cache",
	gui.FailureBadSourceDateEpoch:   "SOURCE_DATE_EPOCH",
	gui.FailureNoFedoraTool:         "Fedora's tools",
	gui.FailureMkosiVersion:         "mkosi",
	gui.FailureNoDiskTool:           "The disk tools",
	gui.FailureCannotMount:          "Mounting",
	gui.FailureNoMount:              "Mounting",
}

// renderHome draws home: the images, and the one that is chosen. With
// refresh it asks frostroot what this PC has again; without, only the
// images, which is what choosing another one needs.
func (c *Controller) renderHome(refresh bool) {
	switch {
	case !c.loaded:
		c.beginPage()
		c.host.Show(Page{Blocks: []Block{heading("frostroot"), note("Looking at this PC…")}})
	case refresh && c.valuesDir == c.selected:
		// Home is drawn at once from what the window knows, and again when
		// this PC has been looked at, which can take seconds: until then a
		// Cancel seemed to do nothing. A notice is kept for that second draw.
		notice := c.notice
		c.show(c.homePage())
		c.notice = notice
	}
	selected := c.selected
	c.async(func() func() {
		readiness := c.readiness
		if refresh || !c.loaded {
			readiness = c.commands.Readiness(c.ctx)
		}
		images := c.commands.Images()
		if selected == "" && len(images) > 0 {
			selected = images[0].Dir
		}
		values := c.valuesOf(selected, images)
		return func() {
			c.readiness, c.images, c.loaded = readiness, images, true
			c.selected, c.selectedValues, c.valuesDir = selected, values, selected
			if _, known := c.imageOf(selected); !known {
				c.selected, c.selectedValues, c.valuesDir = "", nil, ""
				if len(images) > 0 {
					// The chosen image is gone: show the first, whose answers
					// the next draw fetches.
					c.selected = images[0].Dir
					c.renderHome(false)
					return
				}
			}
			c.show(c.homePage())
		}
	})
}

// valuesOf returns the answers of the image in dir, or nil when it is not
// one of images or its recipe cannot be read.
func (c *Controller) valuesOf(dir string, images []gui.Image) form.Values {
	for _, image := range images {
		if image.Dir == dir && image.Problem == "" {
			if questions, err := c.commands.Form(dir); err == nil {
				return questions.Values
			}
		}
	}
	return nil
}

// reloadImages asks frostroot for the images again and then runs then.
func (c *Controller) reloadImages(then func()) {
	selected := c.selected
	c.async(func() func() {
		images := c.commands.Images()
		values := c.valuesOf(selected, images)
		return func() {
			c.images, c.selectedValues, c.valuesDir = images, values, selected
			then()
		}
	})
}

// imageState is the one word the list says of an image.
func imageState(image gui.Image) string {
	switch {
	case image.Problem != "":
		return "cannot be read"
	case image.Changed:
		return "changed since built"
	case image.Vendored:
		return "rebuildable offline"
	case image.Built:
		return "built"
	}
	return "not built"
}

// homeLead is what home says an image is.
const homeLead = "An image is a Linux system you describe once and can build again, the same, whenever you need it."

// homePage builds home from what the window knows.
func (c *Controller) homePage() Page {
	c.beginPage()
	side := &Side{
		ID:       "images",
		Title:    "Your images",
		Columns:  [2]string{"Image", "State"},
		Selected: c.selected,
		Empty:    "No images yet.",
	}
	for _, image := range c.images {
		name := image.Name
		if name == "" {
			name = baseName(image.Dir)
		}
		side.Rows = append(side.Rows, Option{Value: image.Dir, Label: name, Detail: imageState(image)})
	}
	c.chosen[side.ID] = func(dir string) {
		if dir != c.selected && dir != "" {
			c.selected, c.removing = dir, ""
			c.generation++
			c.renderHome(false)
		}
	}
	ready := c.readiness.Ready || c.readiness.Missing == nil
	newImage := c.action("&New image…", func() { c.navigate(route{name: routeForm}) })
	side.Actions = []Action{newImage, c.action("&Open an image folder…", c.openFolder)}
	page := Page{Side: side}
	if running := c.jobBanner(); running != nil {
		page.Blocks = append(page.Blocks, *running)
	}
	if !ready {
		page.Blocks = append(page.Blocks, c.setupBlocks()...)
	}
	image, known := c.imageOf(c.selected)
	if !known {
		page.Blocks = append(page.Blocks, heading("Your images"), para(homeLead),
			note("No images yet. Your first takes a name, a few ticks and one button."),
			buttons(primary(c.action("New &image…", func() { c.navigate(route{name: routeForm}) }))))
		return page
	}
	page.Blocks = append(page.Blocks, c.imageBlocks(image)...)
	return page
}

// setupBlocks say what this PC lacks for a build, in frostroot's words,
// and offer what gets it.
func (c *Controller) setupBlocks() []Block {
	missing := c.readiness.Missing
	lead := "frostroot builds on this computer, and it needs something it does not have yet."
	if c.readiness.InGuest {
		lead = "Windows can't make a Linux image by itself, so frostroot builds it inside a small Linux machine on this PC. Nothing here needs an administrator."
	}
	title := setupTitles[missing.Kind]
	if title == "" {
		title = "This computer"
	}
	fix := c.action("Check a&gain", c.render)
	if missing.Kind == gui.FailureNoGuest {
		fix = c.action("&Get the guest image…", func() { c.navigate(route{name: routeGuest}) })
	}
	words := lead + "\n\n" + title + ": " + stripped(missing.Message) +
		"\n\nfrostroot checks one thing at a time, as a build does: once this is in place, it says whether anything else is missing. You can answer the questions for an image now and build it later."
	if missing.Kind == gui.FailureNoMmdebstrap || missing.Kind == gui.FailureNoKeyring {
		words += "\n\nTo install it yourself, in a terminal: sudo apt install mmdebstrap ubuntu-keyring"
	}
	return []Block{banner(ToneWarn, "Get ready to build", words, fix)}
}

// jobNouns name a job as a sentence starts with it.
var jobNouns = map[gui.JobName]string{
	gui.JobBuild:        "A build",
	gui.JobOfflineBuild: "An offline rebuild",
	gui.JobVendor:       "Making an image rebuildable offline",
	gui.JobGuestFetch:   "Getting the guest image",
	gui.JobImport:       "An import into WSL",
}

// jobSentence names a job and the image it is of.
func jobSentence(job gui.Job, imageName string) string {
	noun := jobNouns[job.Name]
	if noun == "" {
		noun = string(job.Name)
	}
	if job.Dir != "" {
		noun += " (" + imageName + ")"
	}
	return noun
}

// jobBanner says the job that runs, or how the last one ended, with the
// way to it; nil before the first job.
func (c *Controller) jobBanner() *Block {
	if c.job == nil {
		return nil
	}
	job := c.job.job
	sentence := jobSentence(job, c.imageName(job.Dir))
	show := c.action("&Show it", func() { c.navigate(route{name: routeJob}) })
	var made Block
	switch {
	case c.jobRunning():
		made = banner(ToneInfo, sentence+" is running.", "", show)
	case job.Outcome != nil && job.Outcome.Result != nil:
		made = banner(ToneOK, sentence+" finished "+formatWhen(job.Ended, c.location)+".", "", show)
	case job.Outcome != nil && job.Outcome.Failure != nil && job.Outcome.Failure.Kind == gui.FailureInterrupted:
		made = banner(ToneWarn, sentence+" was stopped "+formatWhen(job.Ended, c.location)+".", "", show)
	default:
		made = banner(ToneBad, sentence+" did not finish "+formatWhen(job.Ended, c.location)+".", "", show)
	}
	return &made
}

// openFolder asks for a folder that holds an image and adds it.
func (c *Controller) openFolder() {
	dir, ok := c.host.PickFolder("Open an image folder: one that holds a frostroot.toml")
	if !ok {
		return
	}
	c.openImage(dir)
}

// openImage adds the image folder dir and shows it.
func (c *Controller) openImage(dir string) {
	c.async(func() func() {
		_, err := c.commands.OpenFolder(dir)
		return func() {
			if err != nil {
				c.setNotice(ToneBad, "That folder holds no image.", err.Error())
			} else {
				c.selected = dir
			}
			c.navigate(route{name: routeHome})
		}
	})
}

// packagesOf are the packages the answers name: the catalog's and the
// typed ones.
func packagesOf(values form.Values) []string {
	return append(append([]string{}, values.Strings(form.KeyPackages)...), splitNames(values.String(form.KeyOtherPackages))...)
}

// imageBlocks show an image: what it is, what was made of it, and what
// can be done with it next.
func (c *Controller) imageBlocks(image gui.Image) []Block {
	dir := image.Dir
	name := c.imageName(dir)
	busy := c.jobRunning()
	blocks := []Block{heading(name)}
	if image.Problem != "" {
		blocks = append(blocks,
			banner(ToneBad, "frostroot cannot read this image's recipe.", image.Problem),
			buttons(c.action("Show in &folder", func() { c.showInFolder(dir) }), c.removeAction(image, busy)))
		return append(blocks, c.removeBlocks(image)...)
	}
	lead := "Not built yet."
	if image.Built {
		lead = "Built " + formatWhen(image.LockedAt, c.location)
		if image.Vendored {
			lead += " · rebuildable offline"
		}
	}
	blocks = append(blocks, para(lead))
	if image.Changed {
		blocks = append(blocks, banner(ToneWarn, "Changed since the last build.",
			"Build it to get the changes; the next build downloads what it needs again. An exact rebuild would refuse the changed description.\n\nWhat frostroot said: "+stripped(image.ChangedBecause)))
	}
	values := c.selectedValues
	rows := [][2]string{{"System", describeImage(image)}}
	if user := values.String(form.KeyUserName); user != "" {
		if values.Bool(form.KeySudo) {
			user += ", with passwordless sudo"
		} else {
			user += ", without sudo"
		}
		// As the summary says it: a WSL image that starts as root.
		if values.Bool(form.KeyStartAsRoot) {
			user += ", starts as root"
		}
		rows = append(rows, [2]string{"User", user})
	}
	packages := "none"
	if names := packagesOf(values); len(names) > 0 {
		packages = strings.Join(names, ", ")
	}
	rows = append(rows, [2]string{"Packages", packages})
	if image.Built {
		rows = append(rows, [2]string{"Built file", baseName(image.Output) + ", " + formatBytes(image.OutputSize)})
	}
	if image.Vendored {
		copySize := ""
		if image.VendoredBytes > 0 {
			copySize = ", " + formatBytes(image.VendoredBytes)
		}
		rows = append(rows, [2]string{"Offline copy", "every package" + copySize + ", in the image's folder"})
	}
	rows = append(rows, [2]string{"Folder", dir})
	blocks = append(blocks, Block{Kind: BlockGrid, Rows: rows})

	build := func() { c.startBuild(dir, false) }
	importable := c.onWindows() && image.Target != "disk" && image.Built
	importAction := Action{}
	if importable {
		importAction = c.action("&Import into WSL…", func() { c.navigate(route{name: routeImport, dir: dir}) })
	}
	change := c.action("&Change…", func() { c.navigate(route{name: routeForm, dir: dir}) })
	show := c.action("Show in &folder", func() {
		if image.Built {
			c.showInFolder(joinPath(dir, image.Output))
			return
		}
		c.showInFolder(dir)
	})
	var after string
	switch {
	case !image.Built || image.Changed || !image.Locked:
		blocks = append(blocks, buttons(disabledIf(busy, primary(c.action("&Build", build))), change, show, c.removeAction(image, busy)))
		if !image.Built {
			after = "A build takes 5 to 15 minutes; frostroot says when it is done."
		}
	case image.Vendored:
		blocks = append(blocks, buttons(
			disabledIf(busy, primary(c.action("&Rebuild exactly", func() { c.startBuild(dir, true) }))),
			importAction,
			disabledIf(busy, c.action("&Update packages and rebuild", build)),
			change, show, c.removeAction(image, busy)))
		after = "\"Rebuild exactly\" needs no network and makes the same file, byte for byte. \"Update packages and rebuild\" gets the newest versions instead, online."
	default:
		blocks = append(blocks, buttons(
			disabledIf(busy, primary(c.action("&Make it rebuildable offline", func() { c.startVendor(dir) }))),
			importAction,
			disabledIf(busy, c.action("&Build again", build)),
			change, show, c.removeAction(image, busy)))
		after = "\"Make it rebuildable offline\" downloads every package this build used into the image's folder, so it can be built again, byte for byte, years from now or on a machine with no network."
	}
	blocks = append(blocks, c.removeBlocks(image)...)
	if after != "" {
		blocks = append(blocks, note(after))
	}
	return blocks
}

// answersOf returns the answers a form may send: those of the questions,
// and the mirror, which no question asks. What the form carries for itself
// stays frostroot's.
func answersOf(fields []form.Field, values form.Values) form.Values {
	answers := form.Values{}
	for _, field := range fields {
		if value, present := values[field.Key]; present && field.Kind != form.KindNote {
			answers[field.Key] = value
		}
	}
	if value, present := values[form.KeyArchiveURL]; present {
		answers[form.KeyArchiveURL] = value
	}
	return answers
}
