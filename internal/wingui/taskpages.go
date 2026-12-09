package wingui

import (
	"strings"
	"time"

	"frostroot/internal/form"
	"frostroot/internal/gui"
)

// nameCheckDelay is how long the import page waits after the last
// keystroke before it asks whether the name is free.
const nameCheckDelay = 300 * time.Millisecond

// renderGuest draws the page that gets the guest image: by a download, or
// from a file brought over.
func (c *Controller) renderGuest() {
	c.beginPage()
	busy := c.jobRunning()
	sizes := ""
	if c.readiness.GuestDownloadBytes > 0 && c.readiness.GuestDiskBytes > 0 {
		sizes = " It is " + formatBytes(c.readiness.GuestDownloadBytes) + " to download and takes " + formatBytes(c.readiness.GuestDiskBytes) + " on this PC."
	}
	page := Page{Title: "Guest image"}
	if running := c.jobBanner(); busy && running != nil {
		page.Blocks = append(page.Blocks, *running)
	}
	page.Blocks = append(page.Blocks,
		heading("Get the guest image"),
		para("The guest image is the Linux machine frostroot builds in."+sizes+" It is checked against the checksum this version of frostroot expects, so a broken or altered download is never used."),
		heading("No internet on this PC?"),
		para("Download the guest image's .img.gz for this version of frostroot from its release page on another computer, bring it over on a USB stick, and choose it with \"Choose the file\"."),
	)
	page.Actions = []Action{
		disabledIf(busy, primary(c.action("&Download it", func() { c.startGuestFetch(gui.GuestFetchRequest{}) }))),
		disabledIf(busy, c.action("&Choose the file…", func() {
			file, ok := c.host.PickFile("Choose the guest image file: the .img.gz from frostroot's release page", []FileType{
				{Name: "Guest images", Patterns: []string{"*.img.gz"}}, {Name: "All files", Patterns: []string{"*.*"}},
			})
			if ok {
				c.startGuestFetch(gui.GuestFetchRequest{From: file})
			}
		})),
		escape(c.backHome("Back to &images", "")),
	}
	c.show(page)
}

// importModel is the import page as it stands: the name asked for, where
// the files go, and what import's own check says of the name.
type importModel struct {
	dir        string
	name       string
	installDir string
	userName   string
	check      gui.NameCheck
	checked    bool
	checks     int
}

// renderImport opens the import page on the image's own name.
func (c *Controller) renderImport() {
	if c.importing != nil {
		c.show(c.importPage())
		return
	}
	dir := c.route.dir
	c.async(func() func() {
		userName := ""
		if questions, err := c.commands.Form(dir); err == nil {
			userName = questions.Values.String(form.KeyUserName)
		}
		return func() {
			c.importing = &importModel{dir: dir, name: c.imageName(dir), userName: userName}
			c.show(c.importPage())
			c.checkImportName()
		}
	})
}

// importPage builds the import page.
func (c *Controller) importPage() Page {
	c.beginPage()
	model := c.importing
	imageName := c.imageName(model.dir)
	lead := "It appears in WSL under this name."
	if model.userName != "" {
		lead = "It appears in WSL under this name, and starts as " + model.userName + "."
	}
	page := Page{Title: "Import " + imageName}
	page.Blocks = append(page.Blocks, heading("Import "+imageName+" into WSL"), para(lead))
	name := Block{Kind: BlockInput, ID: "wsl-name", Label: "Name in WSL", Text: model.name}
	c.changes[name.ID] = func(value any) {
		model.name, _ = value.(string)
		model.checked = false
		c.host.After("import-name", nameCheckDelay, c.checkImportName)
	}
	page.Blocks = append(page.Blocks, name)
	free := model.checked && model.check.Free
	if model.checked && !model.check.Free {
		words := stripped(model.check.Problem)
		refused := banner(ToneWarn, "", words)
		if suggestion := model.check.Suggestion; suggestion != "" {
			refused.Text = words + " Use " + suggestion + ", or choose another name."
			refused.Actions = []Action{c.action("&Use "+suggestion, func() {
				model.name, model.checked = suggestion, false
				c.show(c.importPage())
				c.checkImportName()
			})}
		}
		page.Blocks = append(page.Blocks, refused)
	}
	where := model.installDir
	if where == "" {
		where = "A new folder named after it, in frostroot's own folder in your user folder."
	}
	page.Blocks = append(page.Blocks,
		Block{Kind: BlockText, Label: "Where its files go", Help: "WSL keeps the Linux files in one folder; it must be new or empty.", Text: where},
		buttons(
			c.action("C&hoose a folder…", func() {
				if picked, ok := c.host.PickFolder("Where its files go: choose an empty folder"); ok {
					model.installDir = picked
					c.show(c.importPage())
				}
			}),
			c.action("Use &frostroot's own folder", func() {
				model.installDir = ""
				c.show(c.importPage())
			}),
		),
		note("A name WSL already has is refused, and nothing is changed."),
	)
	page.Actions = []Action{
		disabledIf(c.jobRunning() || !free, primary(c.action("&Import", func() {
			c.startImport(gui.ImportRequest{Dir: model.dir, Name: strings.TrimSpace(model.name), InstallDir: model.installDir})
		}))),
		escape(c.backHome("&Not now", model.dir)),
	}
	return page
}

// checkImportName asks import's own check whether the name is free, before
// the button is pressed.
func (c *Controller) checkImportName() {
	model := c.importing
	if model == nil {
		return
	}
	model.checks++
	mine := model.checks
	asked := strings.TrimSpace(model.name)
	c.async(func() func() {
		check := c.commands.CheckImportName(asked)
		return func() {
			if c.importing != model || mine != model.checks {
				return
			}
			model.check, model.checked = check, true
			c.show(c.importPage())
		}
	})
}
