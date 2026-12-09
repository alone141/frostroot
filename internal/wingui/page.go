// Package wingui is frostroot's window on Windows: a Win32 window with
// Windows' own controls, no browser and no server. It does nothing of its
// own. Every question, every recipe, every build and every failure is
// frostroot's, reached through gui.Commands, which internal/cli implements
// with the commands' own bodies, as it does for the pages frostroot gui
// serves.
//
// The package has two halves. This one is plain Go and runs anywhere: a
// Page says what a screen shows, as blocks, and the Controller builds the
// pages and answers what the person does, through a Host. The other half,
// in the files that end in _windows.go, is the Host: it turns a Page into
// controls and reports what was pressed, and decides nothing.
//
// It imports gui, for Commands and its types, form, and the standard
// library only. It never prints and never exits.
package wingui

// Page is what the window shows: one screen.
type Page struct {
	// Title names the screen in the window's title bar; "" is home.
	Title string
	// Side is the list at the left of the window, or nil for a page that
	// takes the whole window.
	Side *Side
	// Blocks are what the page holds, from the top.
	Blocks []Block
	// Actions are the buttons along the bottom, from the left.
	Actions []Action
}

// Side is the list at the left of home: the images.
type Side struct {
	// ID names the list in Controller.Chose.
	ID    string
	Title string
	// Columns are the headings of a row's Label and its Detail.
	Columns [2]string
	Rows    []Option
	// Selected is the Value of the row that is chosen, or "".
	Selected string
	// Empty is said in place of the rows when there are none.
	Empty   string
	Actions []Action
}

// BlockKind says what a block is.
type BlockKind int

// The kinds of block.
const (
	// BlockHeading is a title in a larger font.
	BlockHeading BlockKind = iota
	// BlockText is a paragraph, and BlockNote a paragraph that matters
	// less.
	BlockText
	BlockNote
	// BlockBanner is something to notice: Label in bold, Text after it,
	// in the tone of Tone, with its Actions under them.
	BlockBanner
	// BlockMono is text to read in a fixed-width font, with scroll bars:
	// frostroot's own words, a log, a recipe.
	BlockMono
	// BlockInput is one line of text to type, under Label and Help.
	BlockInput
	// BlockSelect is one of Options, in a drop-down list.
	BlockSelect
	// BlockChecks is any number of Options, each with a check box.
	BlockChecks
	// BlockConfirm is one check box.
	BlockConfirm
	// BlockList is rows to choose one of: search results, the steps of a
	// job.
	BlockList
	// BlockProgress is a progress bar at Permille of its length.
	BlockProgress
	// BlockGrid is rows of a name and its value.
	BlockGrid
	// BlockButtons is a row of buttons.
	BlockButtons
	// BlockTabs is one of Tabs at a time.
	BlockTabs
)

// Tone is what a banner is about.
type Tone int

// The tones of a banner.
const (
	ToneInfo Tone = iota
	ToneOK
	ToneWarn
	ToneBad
)

// Block is one thing a page shows.
type Block struct {
	Kind BlockKind
	// ID names the block for a change of it, and in what the Controller is
	// told of it; "" for a block that neither changes nor answers.
	ID string
	// Label is the line above an input, a choice or a list, and the bold
	// start of a banner.
	Label string
	// Help is the line under Label that explains it.
	Help string
	// Text is the heading, the paragraph, the banner's words, the text to
	// read, an input's text or a check box's words.
	Text string
	// Placeholder is shown in an empty input.
	Placeholder string
	Tone        Tone
	// Options are the choices of a select, the boxes of a checklist and
	// the rows of a list.
	Options []Option
	// Selected is the Value chosen in a select or a list.
	Selected string
	// Checked are the Values ticked in a checklist.
	Checked []string
	// On is whether a check box is ticked.
	On bool
	// Columns are the headings of a list's Label and Detail; none shows no
	// headings.
	Columns [2]string
	// Rows are a grid's names and values.
	Rows [][2]string
	// Actions are a buttons row's buttons, a banner's, and the buttons
	// beside an input.
	Actions []Action
	// Tabs are a tabs block's, and Tab the index of the one shown.
	Tabs []Tab
	Tab  int
	// Permille is how far a progress bar is, of 1000.
	Permille int
	// Grow says the block takes the height the others leave, shared among
	// the blocks that grow by Weight, which counts as 1 when 0.
	Grow   bool
	Weight int
	// Disabled grays the block out.
	Disabled bool
}

// Tab is one page of a tabs block.
type Tab struct {
	Title  string
	Blocks []Block
}

// Option is a choice, a box or a row.
type Option struct {
	Value string
	Label string
	// Detail is what is said beside the label: a description, a state.
	Detail string
	// Group is the heading a checklist puts the option under.
	Group string
}

// Action is a button.
type Action struct {
	// ID names the button in Controller.Act.
	ID string
	// Label is what it says; an ampersand comes before the letter Alt
	// presses it with.
	Label string
	// Primary is the page's default button, which Enter presses, and
	// Cancel the one Esc presses.
	Primary  bool
	Cancel   bool
	Disabled bool
}

// find returns the block with id among blocks and those of their tabs, or
// nil.
func find(blocks []Block, id string) *Block {
	for index := range blocks {
		if blocks[index].ID == id {
			return &blocks[index]
		}
		for tab := range blocks[index].Tabs {
			if found := find(blocks[index].Tabs[tab].Blocks, id); found != nil {
				return found
			}
		}
	}
	return nil
}

// Find returns the block of the page with id, or nil.
func (p *Page) Find(id string) *Block {
	return find(p.Blocks, id)
}

// AllActions returns every button of the page: the bottom row's, the side
// list's, and those of its blocks, the blocks of every tab among them.
func (p *Page) AllActions() []Action {
	all := append([]Action{}, p.Actions...)
	if p.Side != nil {
		all = append(all, p.Side.Actions...)
	}
	var walk func(blocks []Block)
	walk = func(blocks []Block) {
		for _, block := range blocks {
			all = append(all, block.Actions...)
			for _, tab := range block.Tabs {
				walk(tab.Blocks)
			}
		}
	}
	walk(p.Blocks)
	return all
}
