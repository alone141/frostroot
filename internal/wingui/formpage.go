package wingui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"frostroot/internal/form"
	"frostroot/internal/gui"
)

// The family and the targets as answers name them, which decide what the
// window offers: the mirror for Ubuntu, import for WSL.
const (
	familyUbuntu = "ubuntu"
	targetWSL    = "wsl"
	targetDisk   = "disk"
)

// How long the form waits after the last keystroke before it asks
// frostroot to check the answers, or to search.
const (
	checkDelay  = 450 * time.Millisecond
	searchDelay = 300 * time.Millisecond
)

// formTabsID names the form's tabs, and previewTab the last of them.
const (
	formTabsID = "form-tabs"
	previewTab = "frostroot.toml"
)

// searchLimit is how many names a search shows.
const searchLimit = 50

// formModel is the form as it stands: the questions, the answers so far,
// and what frostroot said of them.
type formModel struct {
	// dir is the image that is changed, "" for a new one.
	dir    string
	fields []form.Field
	values form.Values
	// tab is the title of the tab that is shown, and tabTitles the tabs in
	// order.
	tab       string
	tabTitles []string
	// folder is where a new image is kept, "" for a folder of its own under
	// frostroot's, and folderNote what was said of a folder that was
	// refused.
	folder      string
	folderOffer *folderOffer
	check       gui.Check
	// refused is why nothing was saved.
	refused string
	// certificateNote is what adding a certificate file said.
	certificateNote string
	searches        map[string]*searchModel
	checks          int
}

// folderOffer is what frostroot made of a folder chosen for a new image
// that it cannot simply use.
type folderOffer struct {
	// open is true for a folder that holds an image already, which is
	// opened instead; inside for a folder with other files, in which a new
	// folder can be made. Neither is a folder that is refused.
	open, inside bool
	folder       string
	words        string
}

// searchModel is one search field's search: what was typed, and what the
// index found.
type searchModel struct {
	query    string
	matches  []gui.Match
	about    string
	selected string
	asked    int
}

// editing reports whether the form changes an image that exists.
func (m *formModel) editing() bool { return m.dir != "" }

// renderForm opens the form: on a new image's answers, or on those of the
// image the screen is about.
func (c *Controller) renderForm() {
	if c.form != nil {
		c.show(c.formPage())
		return
	}
	dir := c.route.dir
	c.async(func() func() {
		questions, err := c.commands.Form(dir)
		return func() {
			if err != nil {
				c.setNotice(ToneBad, "frostroot could not do that.", err.Error())
				c.navigate(route{name: routeHome})
				return
			}
			c.form = &formModel{dir: dir, fields: questions.Fields, values: questions.Values.Clone(), searches: map[string]*searchModel{}, tab: c.firstTab}
			c.show(c.formPage())
			c.checkForm()
		}
	})
}

// askedFields returns the questions of the family and the target the
// answers are for, with a select's answer made one of its options: after a
// switch of family the release is the new family's.
func (m *formModel) askedFields() []form.Field {
	variant := form.VariantOf(m.values)
	var asked []form.Field
	for _, field := range m.fields {
		if !field.AskedFor(variant) {
			continue
		}
		if field.Kind == form.KindSelect && len(field.Options) > 0 {
			current := m.values.String(field.Key)
			if !slices.ContainsFunc(field.Options, func(option form.Option) bool { return option.Value == current }) {
				m.values[field.Key] = field.Options[len(field.Options)-1].Value
			}
		}
		asked = append(asked, field)
	}
	return asked
}

// fieldID names the block that asks a field.
func fieldID(key string) string { return "field:" + key }

// formPage builds the form: a tab for each page of the questions, one for
// each search field, and a last one with what frostroot.toml will say.
func (c *Controller) formPage() Page {
	c.beginPage()
	model := c.form
	name := c.imageName(model.dir)
	page := Page{Title: "New image"}
	if model.editing() {
		page.Title = "Change " + name
		page.Blocks = append(page.Blocks, heading("Change "+name),
			para("These are "+name+"'s answers. Change what you need and save; the next build uses them."))
	} else {
		page.Blocks = append(page.Blocks, heading("New image"),
			para("Name it and pick what goes in. Everything else already has a sensible answer; the tabs hold the rest."))
	}
	var tabs []Tab
	tabOf := func(title string) *Tab {
		for index := range tabs {
			if tabs[index].Title == title {
				return &tabs[index]
			}
		}
		tabs = append(tabs, Tab{Title: title})
		return &tabs[len(tabs)-1]
	}
	for _, field := range model.askedFields() {
		title := field.Page
		if field.Kind == form.KindSearch {
			title = field.Title
		}
		if title == "" {
			title = "More"
		}
		tab := tabOf(title)
		tab.Blocks = append(tab.Blocks, c.fieldBlocks(field)...)
	}
	if !model.editing() {
		image := tabOf(form.PageImage)
		image.Blocks = append(image.Blocks, c.folderBlocks()...)
	}
	if c.mirrorAskedInForm() {
		trust := tabOf(form.PageTrust)
		trust.Blocks = append(trust.Blocks, c.input(form.KeyArchiveURL, "This network's own mirror of Ubuntu",
			"Leave it empty to use Ubuntu's archive. The mirror is yours to trust: no signature on it is checked, in the build or in the image.", ""))
	}
	previewLabel := model.check.Heading
	if previewLabel == "" {
		previewLabel = "What frostroot.toml will say"
	}
	tabs = append(tabs, Tab{Title: previewTab, Blocks: []Block{mono("preview", previewLabel, model.check.Text)}})
	model.tabTitles = nil
	shown := 0
	for index, tab := range tabs {
		model.tabTitles = append(model.tabTitles, tab.Title)
		if tab.Title == model.tab {
			shown = index
		}
	}
	model.tab = model.tabTitles[shown]
	page.Blocks = append(page.Blocks, Block{Kind: BlockTabs, ID: formTabsID, Tabs: tabs, Tab: shown, Grow: true})
	problems, warning := c.formBanners()
	page.Blocks = append(page.Blocks, problems, warning)

	back := func() {
		if model.editing() {
			c.selected = model.dir
		}
		c.navigate(route{name: routeHome})
	}
	if model.editing() {
		page.Actions = []Action{primary(c.action("&Save", c.saveEdit)), escape(c.action("Cancel", back))}
		return page
	}
	if c.jobRunning() {
		page.Blocks = append(page.Blocks, note(jobSentence(c.job.job, c.imageName(c.job.job.Dir))+" is running, so this image is only saved now: build it from its page once that is done."))
		page.Actions = []Action{primary(c.action("&Create it", func() { c.saveNew(false) })), escape(c.action("Cancel", back))}
		return page
	}
	page.Actions = []Action{
		primary(c.action("&Create and build", func() { c.saveNew(true) })),
		c.action("Only &save it", func() { c.saveNew(false) }),
		escape(c.action("Cancel", back)),
	}
	return page
}

// mirrorAskedInForm reports whether the form shows the mirror the recipe
// names, which no question asks: when an Ubuntu image for WSL is changed,
// as edit --mirror changes it.
func (c *Controller) mirrorAskedInForm() bool {
	model := c.form
	_, carried := model.values[form.KeyArchiveURL]
	variant := form.VariantOf(model.values)
	return model.editing() && carried && string(variant.Family) == familyUbuntu && variant.Target == targetWSL
}

// formBanners are the two banners under the tabs: what keeps the answers
// from being saved, and what frostroot warns of.
func (c *Controller) formBanners() (problems, warning Block) {
	model := c.form
	problems = Block{Kind: BlockBanner, ID: "problems", Tone: ToneBad}
	switch {
	case model.refused != "":
		problems.Label, problems.Text = "Nothing was saved.", model.refused
	case len(model.check.Problems) > 0:
		problems.Label, problems.Text = "Before it can be saved:", strings.Join(model.check.Problems, "\n")
	}
	warning = Block{Kind: BlockBanner, ID: "warning", Tone: ToneWarn, Text: model.check.Warning}
	return problems, warning
}

// input is an input block for the answer key, which is kept as it is
// typed.
func (c *Controller) input(key, label, help, placeholder string) Block {
	model := c.form
	block := Block{Kind: BlockInput, ID: fieldID(key), Label: label, Help: help, Placeholder: placeholder, Text: model.values.String(key)}
	c.changes[block.ID] = func(value any) {
		typed, _ := value.(string)
		if key == form.KeyArchiveURL {
			typed = strings.TrimSpace(typed)
		}
		model.values[key] = typed
		c.answersChanged()
	}
	return block
}

// answersChanged asks frostroot to check the answers, once the person has
// stopped typing.
func (c *Controller) answersChanged() {
	c.form.refused = ""
	c.host.After("check", checkDelay, c.checkForm)
}

// fieldBlocks draw one question by its kind. A kind the window does not
// know is shown with its answer, which is kept: a new recipe field is
// never dropped unseen.
func (c *Controller) fieldBlocks(field form.Field) []Block {
	model := c.form
	key := field.Key
	switch field.Kind {
	case form.KindInput:
		block := c.input(key, field.Title, field.Description, field.Placeholder)
		if key != form.KeyCertificates {
			return []Block{block}
		}
		if !model.editing() {
			return []Block{block, note("To add a certificate file, save the image first, then use Change: the file is copied into the image's folder.")}
		}
		block.Actions = []Action{c.action("&Add a certificate file…", c.addCertificateFile)}
		return []Block{block, {Kind: BlockNote, ID: "certificate-note", Text: model.certificateNote}}
	case form.KindSelect:
		block := Block{Kind: BlockSelect, ID: fieldID(key), Label: field.Title, Help: field.Description, Selected: model.values.String(key)}
		for _, option := range field.Options {
			label := shortLabel(option.DisplayLabel())
			if detail := cmpOr(option.Description, restOfLabel(option.DisplayLabel())); detail != "" {
				label += ": " + detail
			}
			block.Options = append(block.Options, Option{Value: option.Value, Label: label})
		}
		c.changes[block.ID] = func(value any) {
			selected, _ := value.(string)
			if selected == model.values.String(key) {
				return
			}
			model.values[key] = selected
			switch key {
			case form.KeyDistro:
				model.values = form.ForFamily(model.values, form.Family(model.values))
				c.show(c.formPage())
			case form.KeyTarget:
				c.show(c.formPage())
			}
			c.answersChanged()
		}
		return []Block{block}
	case form.KindMultiSelect:
		block := Block{Kind: BlockChecks, ID: fieldID(key), Label: field.Title, Checked: slices.Clone(model.values.Strings(key)), Grow: true, Columns: [2]string{"Name", "What it is"}}
		for _, option := range field.Options {
			block.Options = append(block.Options, Option{
				Value: option.Value, Label: shortLabel(option.DisplayLabel()),
				Detail: restOfLabel(option.DisplayLabel()), Group: option.Description,
			})
		}
		c.changes[block.ID] = func(value any) {
			ticked, _ := value.([]string)
			model.values[key] = keepOrder(model.values.Strings(key), ticked)
			c.answersChanged()
		}
		return []Block{block}
	case form.KindConfirm:
		block := Block{Kind: BlockConfirm, ID: fieldID(key), Text: field.Title, Help: field.Description, On: model.values.Bool(key)}
		c.changes[block.ID] = func(value any) {
			model.values[key], _ = value.(bool)
			c.answersChanged()
		}
		return []Block{block}
	case form.KindNote:
		return []Block{{Kind: BlockText, Label: field.Title, Text: field.Description}}
	case form.KindSearch:
		return c.searchBlocks(field)
	}
	return []Block{{
		Kind: BlockNote, Label: field.Title, Help: field.Description,
		Text: fmt.Sprintf("This window cannot ask this question yet (kind %d); its answer stays %q. frostroot edit asks it in a terminal.", field.Kind, fmt.Sprint(model.values[key])),
	}}
}

// cmpOr returns first, or second when first is empty.
func cmpOr(first, second string) string {
	if first != "" {
		return first
	}
	return second
}

// keepOrder returns the ticked names in the order they were chosen: those
// that were ticked before in their order, then the new ones.
func keepOrder(before, ticked []string) []string {
	kept := []string{}
	for _, name := range before {
		if slices.Contains(ticked, name) {
			kept = append(kept, name)
		}
	}
	for _, name := range ticked {
		if !slices.Contains(kept, name) {
			kept = append(kept, name)
		}
	}
	return kept
}

// searchBlocks draw a search field: the names it holds, as text, and under
// it a search of the index frostroot opens, whose finds are added to them.
func (c *Controller) searchBlocks(field form.Field) []Block {
	model := c.form
	key := field.Key
	search := model.searches[key]
	if search == nil {
		search = &searchModel{}
		model.searches[key] = search
	}
	// The form's own description says what the field's index holds, and for
	// some fields ends in a key of the terminal's picker, which is not this
	// window's.
	described := strings.TrimSuffix(field.Description, "; Space adds")
	if described != "" {
		described = strings.ToUpper(described[:1]) + described[1:]
	}
	answer := c.input(key, field.Title, described+". The names are separated by spaces.", field.Placeholder)
	findID, foundID, aboutID := "find:"+key, "found:"+key, "about:"+key
	add := func(names []string) {
		current := splitNames(model.values.String(key))
		for _, name := range names {
			if !slices.Contains(current, name) {
				current = append(current, name)
			}
		}
		model.values[key] = strings.Join(current, " ")
		c.host.SetText(fieldID(key), model.values.String(key))
		c.answersChanged()
	}
	addChosen := func() {
		if search.selected != "" {
			add([]string{search.selected})
			return
		}
		add(splitNames(search.query))
		search.query = ""
		c.host.SetText(findID, "")
	}
	find := Block{
		Kind: BlockInput, ID: findID, Label: "Search", Text: search.query,
		Help:        "Double-click a name that is found to add it, or choose it and press Add. A name typed here is added as it is.",
		Placeholder: "two letters or more", Actions: []Action{c.action("&Add", addChosen)},
	}
	c.changes[findID] = func(value any) {
		search.query, _ = value.(string)
		search.selected = ""
		c.host.After("search:"+key, searchDelay, func() { c.search(key) })
	}
	found := Block{Kind: BlockList, ID: foundID, Options: matchOptions(search.matches), Selected: search.selected, Grow: true, Columns: [2]string{"Name", "What it is"}}
	c.chosen[foundID] = func(name string) { search.selected = name }
	c.opened[foundID] = func(name string) { add([]string{name}) }
	return []Block{answer, find, found, {Kind: BlockNote, ID: aboutID, Text: search.about}}
}

// matchOptions are an index's finds as a list's rows. A row says everything
// the index said of the package: its version, then the recipe source it
// comes from, its component and its section, then what it is.
// TestMatchRowsSayEverythingTheIndexSaid holds it to that.
func matchOptions(matches []gui.Match) []Option {
	options := make([]Option, 0, len(matches))
	for _, match := range matches {
		var said []string
		for _, part := range []string{match.Origin, match.Component, match.Section, match.Description} {
			if part != "" {
				said = append(said, part)
			}
		}
		detail := strings.Join(said, " · ")
		if match.Version != "" {
			detail = strings.TrimSpace(match.Version + "  " + detail)
		}
		options = append(options, Option{Value: match.Name, Label: match.Name, Detail: detail})
	}
	return options
}

// search asks the index of a search field for what was typed in it.
func (c *Controller) search(key string) {
	model := c.form
	if model == nil {
		return
	}
	search := model.searches[key]
	if search == nil {
		return
	}
	query := strings.TrimSpace(search.query)
	search.asked++
	mine := search.asked
	if len(query) < 2 {
		search.matches, search.about = nil, ""
		c.host.SetOptions("found:"+key, nil, "")
		c.host.SetText("about:"+key, "")
		return
	}
	request := gui.SearchRequest{Dir: model.dir, Answers: answersOf(model.fields, model.values), Field: key, Query: query, Limit: searchLimit}
	c.host.SetText("about:"+key, "Searching…")
	c.async(func() func() {
		found, err := c.commands.Search(c.ctx, request)
		return func() {
			if c.form != model || mine != search.asked {
				return
			}
			if err != nil {
				search.matches = nil
				search.about = "No index to search (" + err.Error() + "). Type a name above, or here and press Add."
			} else {
				search.matches = found.Matches
				search.about = fmt.Sprintf("Searched %s: %d found.", cmpOr(found.Index, "the index"), found.Total)
				if len(found.Unread) > 0 {
					search.about += " Not read: " + strings.Join(found.Unread, ", ") + "."
				}
				if found.Total > len(found.Matches) {
					search.about += fmt.Sprintf(" The first %d are shown.", len(found.Matches))
				}
			}
			search.selected = ""
			c.host.SetOptions("found:"+key, matchOptions(search.matches), "")
			c.host.SetText("about:"+key, search.about)
		}
	})
}

// checkForm asks frostroot what is wrong with the answers and what the
// recipe they make would say, and shows both.
func (c *Controller) checkForm() {
	model := c.form
	if model == nil {
		return
	}
	model.checks++
	mine := model.checks
	answers := answersOf(model.fields, model.values)
	c.async(func() func() {
		check, err := c.commands.CheckAnswers(model.dir, answers)
		return func() {
			if c.form != model || mine != model.checks {
				return
			}
			if err != nil {
				c.host.SetBanner("problems", ToneBad, "These answers cannot be checked.", err.Error())
				return
			}
			model.check = check
			problems, warning := c.formBanners()
			c.host.SetBanner(problems.ID, problems.Tone, problems.Label, problems.Text)
			c.host.SetBanner(warning.ID, warning.Tone, warning.Label, warning.Text)
			c.host.SetText("preview", toWindowsLines(check.Text))
		}
	})
}

// certificateTypes are the files a certificate is chosen among.
func certificateTypes() []FileType {
	return []FileType{{Name: "Certificates", Patterns: []string{"*.pem", "*.crt", "*.cer", "*.der"}}, {Name: "All files", Patterns: []string{"*.*"}}}
}

// addCertificateFile copies a certificate file into the image's folder and
// names it in the answer: the recipe takes only files beside it.
func (c *Controller) addCertificateFile() {
	model := c.form
	file, ok := c.host.PickFile("Choose the certificate file: the root certificate of your network's proxy", certificateTypes())
	if !ok {
		return
	}
	c.async(func() func() {
		path, err := c.commands.AddCertificate(model.dir, file)
		return func() {
			if c.form != model {
				return
			}
			if err != nil {
				model.certificateNote = err.Error()
			} else {
				names := splitNames(model.values.String(form.KeyCertificates))
				if !slices.Contains(names, path) {
					names = append(names, path)
				}
				model.values[form.KeyCertificates] = strings.Join(names, " ")
				model.certificateNote = "Copied as " + path + "."
				c.host.SetText(fieldID(form.KeyCertificates), model.values.String(form.KeyCertificates))
				c.answersChanged()
			}
			c.host.SetText("certificate-note", model.certificateNote)
		}
	})
}

// folderBlocks say where a new image is kept and let another folder be
// chosen: a folder of its own under frostroot's, unless the person chooses
// one, which must be new or empty; one that holds an image is opened
// instead.
func (c *Controller) folderBlocks() []Block {
	model := c.form
	where := model.folder
	if where == "" {
		where = "A new folder named after the image, in frostroot's own folder"
	}
	blocks := []Block{
		{Kind: BlockText, Label: "Where it is kept", Text: where},
		buttons(c.action("C&hoose a folder…", c.chooseImageFolder), c.action("&Use frostroot's own folder", func() {
			model.folder, model.folderOffer = "", nil
			c.show(c.formPage())
		})),
	}
	offer := model.folderOffer
	switch {
	case offer == nil:
	case offer.open:
		blocks = append(blocks, banner(ToneWarn, "That folder already has an image.", offer.words,
			c.action("&Open it", func() { c.openImage(offer.folder) })))
	case offer.inside:
		blocks = append(blocks, banner(ToneInfo, "That folder holds other files.", "frostroot can make a new folder for the image in it: "+offer.folder,
			c.action("Use the &new folder", func() {
				model.folder, model.folderOffer = offer.folder, nil
				c.show(c.formPage())
			})))
	default:
		blocks = append(blocks, banner(ToneBad, "That folder cannot take a new image.", offer.words))
	}
	return blocks
}

// chooseImageFolder asks for the folder of a new image and says what
// frostroot makes of it.
func (c *Controller) chooseImageFolder() {
	model := c.form
	dir, ok := c.host.PickFolder("Where should the image live? Choose an empty folder, or one to make a new folder in")
	if !ok {
		return
	}
	name := strings.TrimSpace(model.values.String(form.KeyImageName))
	c.async(func() func() {
		check := c.commands.CheckFolder(dir)
		var inside *gui.FolderCheck
		if !check.Usable && !check.HasImage && name != "" {
			made := c.commands.CheckFolder(joinPath(dir, name))
			inside = &made
		}
		return func() {
			if c.form != model {
				return
			}
			model.folderOffer = nil
			switch {
			case check.Usable:
				model.folder = check.Folder
			case check.HasImage:
				model.folderOffer = &folderOffer{open: true, folder: check.Folder, words: stripped(check.Problem)}
			case inside != nil && inside.Usable:
				model.folderOffer = &folderOffer{inside: true, folder: inside.Folder}
			case inside != nil && inside.HasImage:
				model.folderOffer = &folderOffer{open: true, folder: inside.Folder, words: stripped(inside.Problem)}
			default:
				model.folderOffer = &folderOffer{words: stripped(check.Problem)}
			}
			c.show(c.formPage())
		}
	})
}

// saveNew writes a new image's recipe, as init does, and builds it when
// asked.
func (c *Controller) saveNew(andBuild bool) {
	model := c.form
	answers := answersOf(model.fields, model.values)
	folder := model.folder
	c.async(func() func() {
		var written gui.Written
		var err error
		if folder != "" {
			written, err = c.commands.WriteNewImage(c.ctx, folder, answers)
		} else {
			written, err = c.commands.WriteAnswers(c.ctx, "", answers)
		}
		return func() { c.saved(model, written, err, andBuild) }
	})
}

// saveEdit writes the answers of an image that exists, as edit does.
func (c *Controller) saveEdit() {
	model := c.form
	answers := answersOf(model.fields, model.values)
	c.async(func() func() {
		written, err := c.commands.WriteAnswers(c.ctx, model.dir, answers)
		return func() { c.saved(model, written, err, false) }
	})
}

// saved shows what a save did: the image, or why nothing was saved.
func (c *Controller) saved(model *formModel, written gui.Written, err error, andBuild bool) {
	if c.form != model {
		return
	}
	if err != nil || !written.Wrote || written.Image == nil {
		model.refused = strings.Join(written.Problems, "\n")
		if err != nil {
			model.refused = err.Error()
		}
		if model.refused == "" {
			model.refused = "frostroot wrote nothing and did not say why."
		}
		c.host.SetBanner("problems", ToneBad, "Nothing was saved.", model.refused)
		return
	}
	if len(written.Problems) > 0 {
		c.setNotice(ToneWarn, "Saved, with something to look at.", strings.Join(written.Problems, "\n"))
	}
	dir := written.Image.Dir
	c.selected = dir
	// The form stays on screen while the images are read again; what is
	// typed or pressed in it meanwhile answers nothing.
	c.form = nil
	c.beginPage()
	c.route = route{name: routeHome}
	c.generation++
	c.reloadImages(func() {
		if andBuild && c.startBuild(dir, false) {
			return
		}
		c.navigate(route{name: routeHome})
	})
}
