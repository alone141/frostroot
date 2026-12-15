package wingui

import (
	"fmt"
	"slices"
	"strings"

	"frostroot/internal/form"
	"frostroot/internal/gui"
)

// runningLeads say what a job that runs means for the person.
var runningLeads = map[gui.JobName]string{
	gui.JobBuild:        "You can keep working; frostroot tells you when it's done.",
	gui.JobOfflineBuild: "From the packages in its folder. Nothing is downloaded.",
	gui.JobVendor:       "Every package goes into the image's folder, checked against the versions written down at the build. If you stop, the next run picks up where this one stopped.",
	gui.JobGuestFetch:   "You can keep using the PC. It is checked against the checksum this frostroot expects; nothing is kept if it stops halfway.",
	gui.JobImport:       "Windows is unpacking it. This takes a minute or so.",
}

// runningTitle names a job that runs.
func runningTitle(job gui.Job, imageName string) string {
	switch job.Name {
	case gui.JobBuild:
		return "Building " + imageName
	case gui.JobOfflineBuild:
		return "Rebuilding " + imageName + " exactly"
	case gui.JobVendor:
		return "Making " + imageName + " rebuildable offline"
	case gui.JobGuestFetch:
		return "Getting the guest image"
	case gui.JobImport:
		return "Importing " + imageName + " into WSL"
	}
	return "Working"
}

// renderJob draws the job: as it runs, or how it ended.
func (c *Controller) renderJob() {
	c.show(c.jobPage())
	c.askStoreOffer()
}

// backHome is the button that leaves for home, on the image dir when
// there is one.
func (c *Controller) backHome(label, dir string) Action {
	return c.action(label, func() {
		if dir != "" {
			c.selected = dir
		}
		c.navigate(route{name: routeHome})
	})
}

// backTo is the button back to the image a job was of, or to the images.
func (c *Controller) backTo(dir string) Action {
	if dir == "" {
		return c.backHome("Back to &images", "")
	}
	return c.backHome("Back to "+c.imageName(dir), dir)
}

// jobPage builds the job's page from the job as it stands.
func (c *Controller) jobPage() Page {
	c.beginPage()
	if c.job == nil {
		return Page{Title: "Nothing is running", Blocks: []Block{heading("Nothing is running")}, Actions: []Action{primary(c.backHome("Back to &images", ""))}}
	}
	job := c.job.job
	page := Page{Title: jobSentence(job, c.imageName(job.Dir))}
	switch {
	case c.jobRunning():
		c.runningPage(&page)
	case job.Outcome != nil && job.Outcome.Result != nil:
		c.succeededPage(&page, *job.Outcome.Result)
	case job.Outcome != nil && job.Outcome.Failure != nil && job.Outcome.Failure.Kind == gui.FailureInterrupted:
		c.interruptedPage(&page, *job.Outcome.Failure)
	case job.Outcome != nil && job.Outcome.Failure != nil:
		c.failedPage(&page, *job.Outcome.Failure)
	}
	return page
}

// runningPage is a job as it runs: how far it is, what it does, what it
// prints, and the way to stop it, when it can be stopped.
func (c *Controller) runningPage(page *Page) {
	job, model := c.job.job, c.job.model
	name := c.imageName(job.Dir)
	stopping := job.State == gui.JobStopping
	if stopping {
		page.Blocks = append(page.Blocks, heading("Stopping…"),
			para("frostroot is cleaning up after itself so that nothing half-made is left behind. This takes a few seconds, sometimes a minute."))
	} else {
		lead := runningLeads[job.Name]
		if job.Name == gui.JobBuild || job.Name == gui.JobOfflineBuild {
			lead += " Closing this window asks whether the build goes on without it."
		}
		page.Blocks = append(page.Blocks, heading(runningTitle(job, name)), para(lead))
	}
	page.Blocks = append(page.Blocks,
		Block{Kind: BlockProgress, ID: "bar", Permille: model.permille()},
		Block{Kind: BlockText, ID: "label", Text: model.label},
		Block{Kind: BlockList, ID: "steps", Label: "Steps", Options: model.checklist(), Selected: model.currentRow(), Columns: [2]string{"Step", "State"}, Grow: true, Weight: 2},
		Block{Kind: BlockMono, ID: "log", Label: "Details", Text: model.logText(), Grow: true, Weight: 3},
		Block{Kind: BlockNote, ID: "log-file", Text: model.logFile},
	)
	back := c.backTo(job.Dir)
	switch {
	case stopping:
		page.Blocks = append(page.Blocks, note("Waiting for it to clean up. There is nothing to press."))
		page.Actions = []Action{back}
	case !job.Cancellable:
		page.Blocks = append(page.Blocks, note(cannotCancelSentence(job)))
		page.Actions = []Action{back}
	default:
		stop := "&Cancel the build"
		switch job.Name {
		case gui.JobVendor:
			stop = "&Stop"
		case gui.JobGuestFetch, gui.JobImport:
			stop = "&Cancel"
		}
		page.Actions = []Action{c.action(stop, c.cancelJob), back}
	}
}

// warningsBlocks are what frostroot said on standard error of a job that
// succeeded.
func warningsBlocks(result gui.Result) []Block {
	if len(result.Warnings) == 0 {
		return nil
	}
	return []Block{banner(ToneWarn, "frostroot says:", strings.Join(result.Warnings, "\n"))}
}

// succeededPage is a job that made what it was asked for, and what comes
// next.
func (c *Controller) succeededPage(page *Page, result gui.Result) {
	job := c.job.job
	dir := job.Dir
	name := c.imageName(dir)
	image, known := c.imageOf(dir)
	isDisk := known && image.Target == targetDisk
	importable := c.onWindows() && !isDisk
	importAction := func() Action {
		return c.action("&Import into WSL…", func() { c.navigate(route{name: routeImport, dir: dir}) })
	}
	vendorAction := func() Action {
		return c.action("&Make it rebuildable offline", func() { c.startVendor(dir) })
	}
	switch job.Name {
	case gui.JobBuild, gui.JobOfflineBuild:
		if job.Name == gui.JobBuild {
			counted := "Every"
			if result.Packages > 0 {
				counted = fmt.Sprintf("%d packages, every", result.Packages)
			}
			page.Blocks = append(page.Blocks, banner(ToneOK, name+" is ready.", counted+" exact version written down, so it can be built the same again."))
		} else {
			words := "Every package as written down."
			if result.Reproducible {
				words += " Every offline build of " + name + " makes this same file, byte for byte."
			}
			page.Blocks = append(page.Blocks, banner(ToneOK, name+" is rebuilt, exactly as before.", words))
		}
		page.Blocks = append(page.Blocks, warningsBlocks(result)...)
		rows := [][2]string{{"Built file", baseName(result.Output)}}
		if known && image.Built {
			rows = append(rows, [2]string{"Size", formatBytes(image.OutputSize)})
		}
		rows = append(rows, [2]string{"Where", "in the image's folder, " + dir})
		if result.FrozenAt != "" {
			rows = append(rows, [2]string{"Frozen at", result.FrozenAt})
		}
		page.Blocks = append(page.Blocks, Block{Kind: BlockGrid, Rows: rows})
		show := c.action("Show in &folder", func() { c.showInFolder(result.Output) })
		switch {
		case importable:
			page.Blocks = append(page.Blocks, note("\"Import into WSL\" adds "+name+" to this PC's WSL, as its own Linux, next to any you have."))
			page.Actions = append(page.Actions, primary(importAction()), show)
		case isDisk:
			page.Blocks = append(page.Blocks, note("Write it to a disk, or attach it to a VM, and boot with Secure Boot on."))
			page.Actions = append(page.Actions, primary(show))
		default:
			page.Actions = append(page.Actions, show)
		}
		if job.Name == gui.JobBuild && (!known || !image.Vendored) {
			page.Blocks = append(page.Blocks, note("\"Make it rebuildable offline\" downloads every package this build used into the image's folder, so it can be built again, byte for byte, years from now or on a machine with no network."))
			page.Actions = append(page.Actions, vendorAction())
		}
		back := c.backTo(dir)
		if !importable && !isDisk {
			back = primary(back)
		}
		page.Actions = append(page.Actions, escape(back))
	case gui.JobVendor:
		counted := plural(result.Packages, "package", "packages")
		if result.PythonPackages > 0 {
			counted += " and " + plural(result.PythonPackages, "Python package", "Python packages")
		}
		page.Blocks = append(page.Blocks, banner(ToneOK, name+" can now be rebuilt without the network.",
			fmt.Sprintf("%s are in the image's folder (%d downloaded now). Copy the whole folder to another computer, or commit it, and it builds there the same, byte for byte.", counted, result.Downloaded)))
		page.Actions = []Action{
			primary(escape(c.backTo(dir))),
			c.action("Show in &folder", func() { c.showInFolder(joinPath(dir, "vendor")) }),
		}
	case gui.JobGuestFetch:
		label := "The guest image is in place."
		if result.AlreadyThere {
			label = "The guest image was already in place."
		}
		page.Blocks = append(page.Blocks, banner(ToneOK, label, "frostroot can build on this PC now."))
		then := c.thenBuild
		if _, wanted := c.imageOf(then); wanted && then != "" {
			page.Actions = []Action{
				primary(c.action("&Build "+c.imageName(then), func() {
					c.thenBuild = ""
					c.startBuild(then, false)
				})),
				escape(c.backHome("Back to &images", "")),
			}
			return
		}
		page.Actions = []Action{primary(escape(c.backHome("Back to &images", "")))}
	case gui.JobImport:
		imported := cmpOr(result.Name, name)
		page.Blocks = append(page.Blocks, banner(ToneOK, imported+" is in WSL.", "You can open it from the Start menu's WSL entries or with wsl -d "+imported+"."))
		page.Blocks = append(page.Blocks, warningsBlocks(result)...)
		page.Actions = []Action{primary(escape(c.backTo(dir)))}
		if known && !image.Vendored {
			page.Actions = append(page.Actions, vendorAction())
		}
	}
}

// interruptedPage is a job that was stopped, and what is left of it.
func (c *Controller) interruptedPage(page *Page, failure gui.Failure) {
	job := c.job.job
	dir := job.Dir
	back := escape(c.backTo(dir))
	switch job.Name {
	case gui.JobBuild, gui.JobOfflineBuild:
		page.Blocks = append(page.Blocks, heading("Build stopped"), para("Nothing was written. Your image and any earlier build of it are as they were."))
		page.Actions = []Action{primary(c.action("&Build again", func() { c.startBuild(dir, job.Name == gui.JobOfflineBuild) })), back}
	case gui.JobVendor:
		page.Blocks = append(page.Blocks, heading("Stopped"), para("What was downloaded stays in the image's folder; the next run picks up where this one stopped."))
		page.Actions = []Action{primary(c.action("&Go on", func() { c.startVendor(dir) })), back}
	case gui.JobGuestFetch:
		page.Blocks = append(page.Blocks, heading("Stopped"), para("Nothing of the guest image was kept."))
		page.Actions = []Action{primary(c.action("&Get the guest image…", func() { c.navigate(route{name: routeGuest}) })), back}
	default:
		page.Blocks = append(page.Blocks, heading("Stopped"), para(stripped(failure.Message)))
		page.Actions = []Action{primary(back)}
	}
}

// saidBlock is frostroot's own words under the page that rewords them.
func saidBlock(failure gui.Failure) Block {
	words := failure.Message
	if failure.Explanation != "" {
		words += "\n" + failure.Explanation
	}
	return mono("said", "What frostroot said", words)
}

// logOf returns everything the job said, and how it failed, as the file a
// person saves for IT holds it.
func (c *Controller) logOf() string {
	lines := slices.Clone(c.job.model.log)
	if outcome := c.job.job.Outcome; outcome != nil && outcome.Failure != nil {
		failure := outcome.Failure
		lines = append(lines, "", failure.Message)
		if failure.Explanation != "" {
			lines = append(lines, failure.Explanation)
		}
		if failure.KeptWorkDir != "" {
			lines = append(lines, "work directory: "+failure.KeptWorkDir)
		}
		if failure.LogsDir != "" {
			lines = append(lines, "logs: "+failure.LogsDir)
		}
	}
	return strings.Join(lines, "\r\n") + "\r\n"
}

// saveLog asks where the job's log goes and writes it there.
func (c *Controller) saveLog() {
	path, ok := c.host.SaveFile("Save the log", "frostroot-"+string(c.job.job.Name)+".log")
	if !ok {
		return
	}
	if err := c.writeFile(path, []byte(c.logOf())); err != nil {
		c.status = err.Error()
	} else {
		c.status = "Saved as " + path + "."
	}
	c.host.SetText("status", c.status)
}

// failedPage is a job that failed, by the kind of its failure, each with
// the fix it offers.
func (c *Controller) failedPage(page *Page, failure gui.Failure) {
	run := c.job
	job := run.job
	dir := job.Dir
	name := c.imageName(dir)
	image, known := c.imageOf(dir)
	isBuild := job.Name == gui.JobBuild || job.Name == gui.JobOfflineBuild
	nothing := ""
	if isBuild {
		nothing = "Nothing was written; an earlier build of " + name + " is as it was."
	}
	tryAgain := func() Action { return c.action("&Try again", func() { c.retryJob(job) }) }
	change := func(label string) Action {
		if dir == "" {
			return Action{}
		}
		return c.action(label, func() { c.navigate(route{name: routeForm, dir: dir}) })
	}
	back := escape(c.backTo(dir))
	status := Block{Kind: BlockNote, ID: "status", Text: c.status}
	add := func(blocks ...Block) { page.Blocks = append(page.Blocks, blocks...) }
	act := func(actions ...Action) {
		for _, action := range actions {
			if action.ID != "" {
				page.Actions = append(page.Actions, action)
			}
		}
		page.Actions = append(page.Actions, back)
	}
	switch failure.Kind {
	case gui.FailureNoGuest:
		add(banner(ToneBad, "The build didn't start: this frostroot needs its guest image.", "Nothing was written."),
			heading("Get the guest image"),
			para("The Linux machine frostroot builds in is missing, or is the one an older frostroot used. Get the one this version expects; then build again."),
			saidBlock(failure))
		act(primary(c.action("&Get the guest image…", func() {
			c.thenBuild = dir
			c.navigate(route{name: routeGuest})
		})))
	case gui.FailureNoQEMU, gui.FailureQEMUVersion:
		label := "The build didn't start: frostroot cannot find QEMU."
		if failure.Kind == gui.FailureQEMUVersion {
			label = "The build didn't start: this QEMU is not the version frostroot needs."
		}
		add(banner(ToneBad, label, "Nothing was written."), heading("QEMU"),
			para("frostroot builds inside a Linux machine that QEMU runs. Put QEMU where frostroot says, then build again."),
			saidBlock(failure))
		act(primary(tryAgain()))
	case gui.FailureNoRoom, gui.FailureDiskTooSmall:
		add(banner(ToneBad, "The build didn't start: not enough free disk.", "Nothing was written."), heading("Free up some disk"),
			para("A build needs room while it runs, and gives it back when it ends. Empty the Recycle Bin, or remove large files you don't need, then try again. frostroot's own words say how much:"),
			mono("said", "", stripped(failure.Message)))
		act(primary(tryAgain()))
	case gui.FailurePackageMissing:
		missing := failure.Missing
		what, them, one := "packages no repository has.", "them", "them"
		if len(missing) == 1 {
			what, them, one = "a package no repository has.", missing[0], "it"
		}
		add(banner(ToneBad, "The build stopped: "+what, "Nothing was written."), heading("Remove "+them+"?"),
			para("It may be spelled differently, belong to another release, or come from a software source the image doesn't have. Remove it and build, or change the packages."),
			Block{Kind: BlockGrid, Rows: [][2]string{{"Not found", strings.Join(missing, ", ")}}},
			status, saidBlock(failure))
		act(primary(c.action("&Remove "+one+" and build", func() { c.removeMissingAndBuild(run, dir, missing) })), change("&Change packages…"))
	case gui.FailureArchiveUnreachable, gui.FailureMirrorUnreachable:
		c.unreachablePage(page, failure, known && image.Distro == familyUbuntu && image.Target != targetDisk, status, tryAgain, back)
	case gui.FailureCertificate:
		add(banner(ToneWarn, "The download was stopped by this network.", "This network puts its own certificate on secure connections, which many company networks do to inspect traffic. frostroot doesn't trust that certificate yet."))
		offered := c.storeOfferBlocks()
		add(offered...)
		title := "Choose your network's certificate"
		if len(offered) > 0 {
			title = "Or choose a certificate file"
		}
		add(heading(title),
			para("Your IT department has it: ask for the root certificate of the proxy, as a .pem, .crt or .cer file. frostroot keeps trusting everything it trusted before and adds this one."),
			status)
		choose := c.action("&Choose the certificate file…", c.certificateFromFile)
		if len(offered) == 0 {
			choose = primary(choose)
		}
		actions := []Action{choose, tryAgain()}
		if job.Name == gui.JobGuestFetch {
			// guest fetch --insecure: only for the guest image, whose pinned
			// checksum decides what is kept; never for a build.
			add(note("If you can't get the certificate, the guest image can be downloaded without checking the connection. The image itself is still checked against the checksum this frostroot expects, so a changed image is refused either way. Builds will still need the certificate later."))
			actions = append(actions, c.action("&Download without checking the connection", func() {
				c.startGuestFetch(gui.GuestFetchRequest{Insecure: true})
			}))
		}
		add(saidBlock(failure))
		act(actions...)
	case gui.FailureInGuest:
		lines := c.job.model.guestNotes
		words := stripped(failure.Message)
		if len(lines) > 0 {
			words = strings.Join(lines, "\n")
		}
		add(banner(ToneBad, "The build in the guest stopped on something you can fix.", nothing))
		add(c.storeOfferBlocks()...)
		add(status, heading("What frostroot said in the guest"), para("These are its own lines; the fix is in them."), mono("said", "", words))
		if dir != "" {
			act(primary(change("&Change…")), tryAgain())
		} else {
			act(primary(tryAgain()))
		}
	case gui.FailureLockMismatch, gui.FailureNoLock:
		label := "The image changed since its last build."
		if failure.Kind == gui.FailureNoLock {
			label = "There is no build to rebuild exactly yet."
		}
		add(banner(ToneWarn, label, "An exact rebuild needs the versions a build wrote down."), heading("Build it first"),
			para("A build gets the packages and writes their versions down; then it can be rebuilt exactly."), saidBlock(failure))
		act(primary(c.action("&Build", func() { c.startBuild(dir, false) })), change("&Change…"))
	case gui.FailurePoolIncomplete, gui.FailurePoolRead:
		add(banner(ToneWarn, "The offline copy is not complete.", "Nothing was written."), heading("Make it rebuildable offline again"),
			para("Some packages the exact rebuild needs are missing from the image's folder. Fetching them again needs the network once."), saidBlock(failure))
		act(primary(c.action("&Make it rebuildable offline", func() { c.startVendor(dir) })))
	case gui.FailureRecipe:
		add(banner(ToneBad, "The image's description has a problem.", nothing), heading("Change "+name), mono("said", "", stripped(failure.Message)))
		if dir != "" {
			act(primary(change("&Change…")), tryAgain())
		} else {
			act(primary(tryAgain()))
		}
	case gui.FailureFailed:
		label, title := "It failed.", "It did not finish"
		if isBuild {
			label, title = "The build failed.", "The build failed"
		}
		add(banner(ToneBad, label, nothing))
		add(c.storeOfferBlocks()...)
		add(heading(title))
		if c.logShown {
			add(mono("said", "Everything it said", c.logOf()))
		} else {
			words := failure.Message
			if failure.Explanation != "" {
				words += "\n" + failure.Explanation
			}
			add(mono("said", "What frostroot said", words))
		}
		add(status)
		kept := []string{}
		for _, path := range []string{failure.KeptWorkDir, failure.LogsDir} {
			if path != "" {
				kept = append(kept, path)
			}
		}
		if len(kept) > 0 {
			add(note("frostroot kept " + strings.Join(kept, " and ") + " to look at."))
		}
		showLog := "Show the &log"
		if c.logShown {
			showLog = "Show &less"
		}
		act(primary(c.action(showLog, func() {
			c.logShown = !c.logShown
			c.render()
		})), tryAgain(), c.action("&Save the log for IT…", c.saveLog))
	default:
		label := "Something to fix first."
		if isBuild {
			label = "The build didn't finish: something to fix first."
		}
		words := stripped(failure.Message)
		if failure.Explanation != "" {
			words += "\n" + failure.Explanation
		}
		add(banner(ToneBad, label, nothing), mono("said", "What frostroot said", words))
		act(primary(tryAgain()), change("&Change…"))
	}
}

// unreachablePage is a build that could not reach the archive, or the
// mirror the recipe names: for an Ubuntu image for WSL it asks for the
// network's own mirror.
func (c *Controller) unreachablePage(page *Page, failure gui.Failure, mirrorable bool, status Block, tryAgain func() Action, back Action) {
	run := c.job
	job := run.job
	dir := job.Dir
	name := c.imageName(dir)
	named := failure.Kind == gui.FailureMirrorUnreachable
	label := "The build stopped: the archive can't be reached from this network."
	if named {
		label = "The build stopped: the mirror this image names did not answer, or lacks its release."
	}
	title, lead := "The packages can't be fetched", "Check that this PC is on the network the image needs (or its VPN), then try again."
	if mirrorable && !named {
		title = "Does this network have its own Ubuntu mirror?"
		lead = "Networks without the internet often keep a copy of Ubuntu's archive. Ask IT for its address, enter it once, and every build of " + name + " uses it."
	}
	page.Blocks = append(page.Blocks, banner(ToneBad, label, "Nothing was written."), heading(title), para(lead))
	if !mirrorable {
		page.Blocks = append(page.Blocks, saidBlock(failure))
		page.Actions = []Action{primary(tryAgain()), back}
		return
	}
	asked := !named || c.mirrorAsked
	if asked {
		mirror := Block{
			Kind: BlockInput, ID: "mirror", Label: "Mirror address", Text: c.mirror,
			Help: "The address IT gives you, starting with http or https. The mirror is yours to trust: no signature on it is checked, in the build or in the image.",
		}
		c.changes[mirror.ID] = func(value any) { c.mirror, _ = value.(string) }
		page.Blocks = append(page.Blocks, mirror)
	}
	page.Blocks = append(page.Blocks, status, saidBlock(failure))
	use := c.action("&Use this mirror and build", func() {
		if !asked {
			c.mirrorAsked = true
			c.render()
			return
		}
		c.writeThenBuild(run, dir, form.Values{form.KeyArchiveURL: strings.TrimSpace(c.mirror)})
	})
	if named {
		page.Actions = []Action{primary(tryAgain()), use, back}
		return
	}
	page.Actions = []Action{primary(use), tryAgain(), back}
}

// writeThenBuild changes the image's answers, as edit does, and builds:
// a fix for the failed job run, which a redraw meanwhile does not drop.
func (c *Controller) writeThenBuild(run *runningJob, dir string, answers form.Values) {
	c.asyncChained(func() func() {
		written, err := c.commands.WriteAnswers(c.ctx, dir, answers)
		return func() {
			if err != nil || !written.Wrote {
				words := strings.Join(written.Problems, "\n")
				if err != nil {
					words = err.Error()
				}
				c.sayChained(run, words)
				return
			}
			c.startBuild(dir, false)
		}
	})
}

// removeMissingAndBuild takes the packages no repository has out of the
// image's answers and builds, for the failed job run.
func (c *Controller) removeMissingAndBuild(run *runningJob, dir string, missing []string) {
	c.asyncChained(func() func() {
		questions, err := c.commands.Form(dir)
		if err != nil {
			return func() { c.sayChained(run, err.Error()) }
		}
		answers := form.Values{}
		if _, asked := questions.Values[form.KeyPackages]; asked {
			answers[form.KeyPackages] = slices.DeleteFunc(slices.Clone(questions.Values.Strings(form.KeyPackages)), func(name string) bool {
				return slices.Contains(missing, name)
			})
		}
		if _, asked := questions.Values[form.KeyOtherPackages].(string); asked {
			answers[form.KeyOtherPackages] = strings.Join(slices.DeleteFunc(splitNames(questions.Values.String(form.KeyOtherPackages)), func(name string) bool {
				return slices.Contains(missing, name)
			}), " ")
		}
		return func() { c.writeThenBuild(run, dir, answers) }
	})
}

// certificateIntoImage reports whether a certificate chosen after the
// job's failure goes into the image: for a build of an Ubuntu image, whose
// recipe names certificates. Otherwise it is used for one run, as
// --ca-bundle.
func (c *Controller) certificateIntoImage(job gui.Job) bool {
	image, known := c.imageOf(job.Dir)
	return (job.Name == gui.JobBuild || job.Name == gui.JobOfflineBuild) && known && image.Distro == familyUbuntu
}

// askStoreOffer asks, once for a failure that names a host, whether this
// PC's own store holds the authority that signed what the host presented,
// and draws the page again when it does.
func (c *Controller) askStoreOffer() {
	if c.job == nil || c.jobRunning() || c.offerAsked {
		return
	}
	outcome := c.job.job.Outcome
	if outcome == nil || outcome.Failure == nil || outcome.Failure.Host == "" {
		return
	}
	switch outcome.Failure.Kind {
	case gui.FailureCertificate, gui.FailureInGuest, gui.FailureFailed:
	default:
		return
	}
	c.offerAsked = true
	host, run := outcome.Failure.Host, c.job
	c.async(func() func() {
		offer, err := c.commands.StoreCertificate(c.ctx, host)
		return func() {
			if err != nil || !offer.Found || c.job != run {
				return
			}
			c.offer = &offer
			c.render()
		}
	})
}

// storeOfferBlocks offer the certificate this PC's store holds, said as
// text, before a file is asked for. Using it does what choosing its file
// does.
func (c *Controller) storeOfferBlocks() []Block {
	offer := c.offer
	if offer == nil {
		return nil
	}
	run := c.job
	use := "It is used for this run only."
	if c.certificateIntoImage(run.job) {
		use = "It is copied into the image's folder, and the image trusts it too."
	}
	return []Block{
		heading("This PC already trusts your network's certificate"),
		para("Your network re-signs secure connections with a certificate called " + offer.Subject + ", which this PC already trusts. Use it for frostroot too? " + use),
		{Kind: BlockGrid, Rows: [][2]string{
			{"Subject", offer.Subject},
			{"Issued by", offer.Issuer},
			{"Valid", formatWhen(offer.NotBefore, c.location) + " to " + formatWhen(offer.NotAfter, c.location)},
			{"SHA-256", offer.SHA256},
			{"Seen on", offer.Host},
		}},
		buttons(primary(c.action("&Use it", func() {
			sha256 := offer.SHA256
			c.asyncChained(func() func() {
				file, err := c.commands.SaveStoreCertificate(sha256)
				return func() {
					if err != nil {
						c.sayChained(run, err.Error())
						return
					}
					c.useCertificateFile(run, file)
				}
			})
		}))),
	}
}

// certificateFromFile asks for the network's certificate as a file.
func (c *Controller) certificateFromFile() {
	title := "Choose your network's certificate: it is used for this run only"
	if c.certificateIntoImage(c.job.job) {
		title = "Choose your network's certificate: it is copied into the image's folder"
	}
	if file, ok := c.host.PickFile(title, certificateTypes()); ok {
		c.useCertificateFile(c.job, file)
	}
}

// useCertificateFile trusts the certificate in file as the failed job run
// needs it: copied into an Ubuntu image's folder and named in its recipe,
// or for this run.
func (c *Controller) useCertificateFile(run *runningJob, file string) {
	job := run.job
	if !c.certificateIntoImage(job) {
		switch job.Name {
		case gui.JobVendor:
			c.startVendorWith(gui.VendorRequest{Dir: job.Dir, CABundle: file})
		case gui.JobGuestFetch:
			c.startGuestFetch(gui.GuestFetchRequest{CABundle: file})
		default:
			c.startBuildWith(gui.BuildRequest{Dir: job.Dir, Offline: job.Name == gui.JobOfflineBuild, CABundle: file})
		}
		return
	}
	dir := job.Dir
	c.asyncChained(func() func() {
		path, err := c.commands.AddCertificate(dir, file)
		if err != nil {
			return func() { c.sayChained(run, err.Error()) }
		}
		names := []string{}
		if questions, err := c.commands.Form(dir); err == nil {
			names = splitNames(questions.Values.String(form.KeyCertificates))
		}
		if !slices.Contains(names, path) {
			names = append(names, path)
		}
		return func() { c.writeThenBuild(run, dir, form.Values{form.KeyCertificates: strings.Join(names, " ")}) }
	})
}
