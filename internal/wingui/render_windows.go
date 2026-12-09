//go:build windows

package wingui

import (
	"slices"
	"unsafe"
)

// role is what a control is to the page: a block's own control, a button,
// or the side list.
type role int

const (
	roleMain role = iota
	roleButton
	roleSide
)

// controlRef says what a control is, by its handle.
type controlRef struct {
	item   *item
	role   role
	action string
}

// buttonView is a button and the action it presses.
type buttonView struct {
	handle uintptr
	id     int
	action Action
}

// sideView is the side list as controls.
type sideView struct {
	side    *Side
	title   uintptr
	list    uintptr
	buttons []buttonView
}

// stripe is the colored bar at the left of a banner, which the window
// paints itself.
type stripe struct {
	area rect
	tone Tone
}

// item is a block as controls: its label and help above, its text, its
// own control, and what belongs to it.
type item struct {
	block             *Block
	label, help, body uintptr
	main              uintptr
	buttons           []buttonView
	cells             [][2]uintptr
	tabs              [][]*item
	measured          int
}

// The class names of Windows' controls.
const (
	classStatic   = "STATIC"
	classButton   = "BUTTON"
	classEdit     = "EDIT"
	classCombo    = "COMBOBOX"
	classList     = "SysListView32"
	classTabs     = "SysTabControl32"
	classProgress = "msctls_progress32"
)

// maxLogCharacters is how much text a log's edit control holds before its
// first half is dropped: the whole log is in the file frostroot names.
const maxLogCharacters = 1 << 20

// control makes a child control, not yet shown; layout shows it where it
// goes. Each is created after the one before it, which is the order Tab
// moves through them.
func (w *window) control(class, text string, style, exStyle, font uintptr) uintptr {
	w.nextID++
	handle := w.api.user("CreateWindowExW", exStyle, uintptr(unsafe.Pointer(utf16(class))), uintptr(unsafe.Pointer(utf16(text))),
		style|wsChild, 0, 0, 0, 0, w.handle, uintptr(firstControlID+w.nextID), w.api.kernel("GetModuleHandleW", 0), 0)
	w.api.send(handle, wmSetFont, font, 0)
	w.controls = append(w.controls, handle)
	return handle
}

// static makes a line or a paragraph of text; gray is text that matters
// less.
func (w *window) static(text string, font uintptr, gray bool) uintptr {
	handle := w.control(classStatic, text, ssNoPrefix, 0, font)
	if gray {
		w.gray[handle] = true
	}
	return handle
}

// button makes a push button for an action.
func (w *window) button(it *item, action Action) buttonView {
	style := uintptr(wsTabStop)
	if action.Primary {
		style |= bsDefPush
	}
	handle := w.control(classButton, action.Label, style, 0, w.fontText)
	if action.Disabled {
		w.api.user("EnableWindow", handle, 0)
	}
	w.byControl[handle] = controlRef{item: it, role: roleButton, action: action.ID}
	view := buttonView{handle: handle, id: firstControlID + w.nextID, action: action}
	if action.Primary && !action.Disabled && w.defaultID == 0 {
		w.defaultID = view.id
	}
	if action.Cancel && w.cancelID == "" {
		w.cancelID = action.ID
	}
	return view
}

func (w *window) buttonsOf(it *item, actions []Action) []buttonView {
	var views []buttonView
	for _, action := range actions {
		views = append(views, w.button(it, action))
	}
	return views
}

// labels makes the help and the label of a block. The label is made last,
// just before the control it names, which is where a screen reader looks
// for a control's name.
func (w *window) labels(it *item) {
	if it.block.Help != "" {
		it.help = w.static(it.block.Help, w.fontText, true)
	}
	if it.block.Label != "" {
		it.label = w.static(it.block.Label, w.fontBold, false)
	}
}

// listView makes a list in columns, with a check box on each row when
// checks.
func (w *window) listView(columns [2]string, checks bool) uintptr {
	style := uintptr(wsTabStop | lvsReport | lvsSingleSel | lvsShowSelAlways | lvsNoSortHeader)
	if columns[0] == "" {
		style |= lvsNoColumnHeader
	}
	handle := w.control(classList, "", style, wsExClientEdge, w.fontText)
	extended := uintptr(lvsExFullRowSelect | lvsExDoubleBuffer | lvsExLabelTip)
	if checks {
		extended |= lvsExCheckBoxes
	}
	w.api.send(handle, lvmSetExtStyle, 0, extended)
	for index, title := range columns {
		column := listViewColumn{mask: lvcfText | lvcfWidth, width: int32(w.scale(160)), text: utf16(title)}
		w.api.send(handle, lvmInsertColumnW, uintptr(index), uintptr(unsafe.Pointer(&column)))
	}
	return handle
}

// fill puts rows in a list: each option's label and detail, under its
// group's heading when it has one, ticked when it is among checked and
// chosen when it is selected.
func (w *window) fill(handle uintptr, options []Option, selected string, checked []string, checks bool) {
	w.setting++
	defer func() { w.setting-- }()
	w.api.send(handle, lvmDeleteAllItems, 0, 0)
	groups := map[string]int32{}
	for _, option := range options {
		if _, known := groups[option.Group]; option.Group == "" || known {
			continue
		}
		if len(groups) == 0 {
			w.api.send(handle, lvmEnableGroupView, 1, 0)
		}
		groups[option.Group] = int32(len(groups) + 1)
		group := listViewGroup{mask: lvgfHeader | lvgfGroupID, header: utf16(option.Group), groupID: groups[option.Group]}
		group.size = uint32(unsafe.Offsetof(group.align) + unsafe.Sizeof(group.align))
		w.api.send(handle, lvmInsertGroup, minusOne, uintptr(unsafe.Pointer(&group)))
	}
	for index, option := range options {
		row := listViewItem{mask: lvifText, item: int32(index), text: utf16(option.Label)}
		if id, grouped := groups[option.Group]; grouped {
			row.mask |= lvifGroupID
			row.groupID = id
		}
		w.api.send(handle, lvmInsertItemW, 0, uintptr(unsafe.Pointer(&row)))
		detail := listViewItem{subItem: 1, text: utf16(option.Detail)}
		w.api.send(handle, lvmSetItemTextW, uintptr(index), uintptr(unsafe.Pointer(&detail)))
		if checks {
			state := listViewItem{stateMask: lvisStateImageMask, state: 1 << 12}
			if slices.Contains(checked, option.Value) {
				state.state = 2 << 12
			}
			w.api.send(handle, lvmSetItemState, uintptr(index), uintptr(unsafe.Pointer(&state)))
		}
		if selected != "" && option.Value == selected {
			state := listViewItem{stateMask: lvisSelected | lvisFocused, state: lvisSelected | lvisFocused}
			w.api.send(handle, lvmSetItemState, uintptr(index), uintptr(unsafe.Pointer(&state)))
			w.api.send(handle, lvmEnsureVisible, uintptr(index), 0)
		}
	}
}

// listSelection returns the Value of the row chosen in a list, or "".
func (w *window) listSelection(handle uintptr, options []Option) string {
	index := int(int32(w.api.send(handle, lvmGetNextItem, minusOne, lvniSelected)))
	if index < 0 || index >= len(options) {
		return ""
	}
	return options[index].Value
}

// listChecked returns the Values of the rows ticked in a checklist.
func (w *window) listChecked(handle uintptr, options []Option) []string {
	checked := []string{}
	for index, option := range options {
		if w.api.send(handle, lvmGetItemState, uintptr(index), lvisStateImageMask)>>12 == 2 {
			checked = append(checked, option.Value)
		}
	}
	return checked
}

// build makes the controls of a block.
func (w *window) build(block *Block) *item {
	it := &item{block: block}
	if block.ID != "" {
		w.byID[block.ID] = it
	}
	switch block.Kind {
	case BlockHeading:
		it.body = w.static(block.Text, w.fontHeading, false)
	case BlockText, BlockNote:
		w.labels(it)
		it.body = w.static(block.Text, w.fontText, block.Kind == BlockNote)
	case BlockBanner:
		it.label = w.static(block.Label, w.fontBold, false)
		it.body = w.static(block.Text, w.fontText, false)
		it.buttons = w.buttonsOf(it, block.Actions)
	case BlockMono:
		w.labels(it)
		it.main = w.control(classEdit, "", wsTabStop|wsVScroll|esMultiline|esAutoVScroll|esReadOnly, wsExClientEdge, w.fontMono)
		w.api.send(it.main, emSetLimit, 0, 0)
		w.api.setWindowText(it.main, block.Text)
	case BlockInput:
		w.labels(it)
		it.main = w.control(classEdit, block.Text, wsTabStop|esAutoHScroll, wsExClientEdge, w.fontText)
		if block.Placeholder != "" {
			w.api.send(it.main, emSetCue, 0, uintptr(unsafe.Pointer(utf16(block.Placeholder))))
		}
		it.buttons = w.buttonsOf(it, block.Actions)
	case BlockSelect:
		w.labels(it)
		it.main = w.control(classCombo, "", wsTabStop|wsVScroll|cbsDropDownList, 0, w.fontText)
		for index, option := range block.Options {
			w.api.send(it.main, cbAddString, 0, uintptr(unsafe.Pointer(utf16(option.Label))))
			if option.Value == block.Selected {
				w.api.send(it.main, cbSetCurSel, uintptr(index), 0)
			}
		}
	case BlockChecks, BlockList:
		w.labels(it)
		it.main = w.listView(block.Columns, block.Kind == BlockChecks)
		w.fill(it.main, block.Options, block.Selected, block.Checked, block.Kind == BlockChecks)
	case BlockConfirm:
		if block.Help != "" {
			it.help = w.static(block.Help, w.fontText, true)
		}
		it.main = w.control(classButton, block.Text, wsTabStop|bsAutoCheckBox, 0, w.fontText)
		if block.On {
			w.api.send(it.main, bmSetCheck, 1, 0)
		}
	case BlockProgress:
		it.main = w.control(classProgress, "", 0, 0, w.fontText)
		w.api.send(it.main, pbmSetRange32, 0, 1000)
		w.api.send(it.main, pbmSetPos, uintptr(block.Permille), 0)
	case BlockGrid:
		for _, row := range block.Rows {
			it.cells = append(it.cells, [2]uintptr{w.static(row[0], w.fontText, true), w.static(row[1], w.fontText, false)})
		}
	case BlockButtons:
		it.buttons = w.buttonsOf(it, block.Actions)
	case BlockTabs:
		it.main = w.control(classTabs, "", wsTabStop, 0, w.fontText)
		for index := range block.Tabs {
			tab := tabItem{mask: tcifText, text: utf16(block.Tabs[index].Title)}
			w.api.send(it.main, tcmInsertItemW, uintptr(index), uintptr(unsafe.Pointer(&tab)))
		}
		w.api.send(it.main, tcmSetCurSel, uintptr(block.Tab), 0)
		for index := range block.Tabs {
			var page []*item
			for inner := range block.Tabs[index].Blocks {
				page = append(page, w.build(&block.Tabs[index].Blocks[inner]))
			}
			it.tabs = append(it.tabs, page)
		}
	}
	if it.main != 0 {
		w.byControl[it.main] = controlRef{item: it, role: roleMain}
		if block.Disabled {
			w.api.user("EnableWindow", it.main, 0)
		}
	}
	return it
}

// Show implements Host: every control of the page before is destroyed and
// the new page's are made. The control that had the keyboard keeps it when
// the new page has a block of the same ID.
func (w *window) Show(page Page) {
	focused := ""
	if ref, known := w.byControl[w.api.user("GetFocus")]; known && ref.role == roleMain {
		focused = ref.item.block.ID
	}
	w.setting++
	w.api.send(w.handle, wmSetRedraw, 0, 0)
	for _, handle := range w.controls {
		w.api.user("DestroyWindow", handle)
	}
	w.controls, w.items, w.bottom, w.side = nil, nil, nil, nil
	w.byControl, w.byID, w.gray = map[uintptr]controlRef{}, map[string]*item{}, map[uintptr]bool{}
	w.defaultID, w.cancelID = 0, ""
	w.page = page
	if w.page.Side != nil {
		side := w.page.Side
		view := &sideView{side: side, title: w.static(side.Title, w.fontBold, false)}
		view.list = w.listView(side.Columns, false)
		w.fill(view.list, side.Rows, side.Selected, nil, false)
		w.byControl[view.list] = controlRef{role: roleSide}
		view.buttons = w.buttonsOf(nil, side.Actions)
		w.side = view
	}
	for index := range w.page.Blocks {
		w.items = append(w.items, w.build(&w.page.Blocks[index]))
	}
	w.bottom = w.buttonsOf(nil, w.page.Actions)
	w.setting--
	w.layout()
	w.api.send(w.handle, wmSetRedraw, 1, 0)
	w.api.user("RedrawWindow", w.handle, 0, 0, rdwErase|rdwInvalidate|rdwAllChildren|rdwFrame)
	w.api.setWindowText(w.handle, windowTitle(w.page))
	w.focus(focused)
}

// focus gives the keyboard to the block that had it, or to the first
// control of the page that takes it: the side list, a control of a block
// that is shown, the default button.
func (w *window) focus(id string) {
	if it, known := w.byID[id]; known && id != "" && it.main != 0 && w.api.user("IsWindowVisible", it.main) != 0 {
		w.api.user("SetFocus", it.main)
		if it.block.Kind == BlockInput {
			end := uintptr(len(it.block.Text))
			w.api.send(it.main, emSetSel, end, end)
		}
		return
	}
	if w.side != nil {
		w.api.user("SetFocus", w.side.list)
		return
	}
	for _, handle := range w.controls {
		ref, known := w.byControl[handle]
		if !known || ref.role != roleMain || w.api.user("IsWindowVisible", handle) == 0 {
			continue
		}
		switch ref.item.block.Kind {
		case BlockInput, BlockSelect, BlockChecks, BlockConfirm:
			w.api.user("SetFocus", handle)
			return
		}
	}
	if w.defaultID != 0 {
		w.api.user("SetFocus", w.api.user("GetDlgItem", w.handle, uintptr(w.defaultID)))
	}
}

// capture reads what the person typed back into the page, so that the
// page can be made again as it stands: for another DPI.
func (w *window) capture() {
	for _, it := range w.byID {
		// An input's text is what was typed, and a log's what was added to
		// it since the page was shown.
		if it.block.Kind == BlockInput || it.block.Kind == BlockMono {
			it.block.Text = w.api.windowText(it.main)
		}
	}
}

// SetText implements Host.
func (w *window) SetText(id, text string) {
	it, known := w.byID[id]
	if !known || it.block.Text == text {
		return
	}
	it.block.Text = text
	w.setting++
	defer func() { w.setting-- }()
	switch it.block.Kind {
	case BlockInput, BlockMono:
		w.api.setWindowText(it.main, text)
	default:
		w.api.setWindowText(it.body, text)
		if w.arrange(it, 0, 0, w.contentWidth(), 0, false) != it.measured {
			w.layout()
		}
	}
}

// AppendText implements Host: the text goes at the end of a log, which
// scrolls to it. A log grown past what its control should hold loses its
// first half, at a line's start.
func (w *window) AppendText(id, text string) {
	it, known := w.byID[id]
	if !known || it.block.Kind != BlockMono {
		return
	}
	length := w.api.user("GetWindowTextLengthW", it.main)
	if length > maxLogCharacters {
		lines := w.api.send(it.main, emGetLineCnt, 0, 0)
		if cut := w.api.send(it.main, emLineIndex, lines/2, 0); cut != minusOne && cut > 0 {
			w.api.send(it.main, emSetSel, 0, cut)
			w.api.send(it.main, emReplaceSel, 0, uintptr(unsafe.Pointer(utf16(""))))
			length = w.api.user("GetWindowTextLengthW", it.main)
		}
	}
	// The log follows its end while its end is in sight. Someone who
	// scrolled back to read is left where they are: the text is added with
	// drawing off, and the first line they saw is put back.
	following := w.atEnd(it.main)
	first := w.api.send(it.main, emGetFirstVisible, 0, 0)
	if !following {
		w.api.send(it.main, wmSetRedraw, 0, 0)
	}
	w.api.send(it.main, emSetSel, length, length)
	w.api.send(it.main, emReplaceSel, 0, uintptr(unsafe.Pointer(utf16(text))))
	if following {
		w.api.send(it.main, emScrollCaret, 0, 0)
		return
	}
	now := w.api.send(it.main, emGetFirstVisible, 0, 0)
	w.api.send(it.main, emLineScroll, 0, first-now)
	w.api.send(it.main, wmSetRedraw, 1, 0)
	w.api.user("InvalidateRect", it.main, 0, 1)
}

// scrollInfo is SCROLLINFO.
type scrollInfo struct {
	size     uint32
	mask     uint32
	minimum  int32
	maximum  int32
	page     uint32
	position int32
	track    int32
}

// atEnd reports whether a text box shows its last line: it has no scroll
// bar to scroll, or the bar is at its end.
func (w *window) atEnd(edit uintptr) bool {
	const vertical, all = 1, 0x17 // SB_VERT, SIF_ALL
	info := scrollInfo{mask: all}
	info.size = uint32(unsafe.Sizeof(info))
	if w.api.user("GetScrollInfo", edit, vertical, uintptr(unsafe.Pointer(&info))) == 0 {
		return true
	}
	return info.maximum <= info.minimum || int(info.position)+int(info.page) >= int(info.maximum)-1
}

// SetBanner implements Host.
func (w *window) SetBanner(id string, tone Tone, label, text string) {
	it, known := w.byID[id]
	if !known || it.block.Kind != BlockBanner {
		return
	}
	it.block.Tone, it.block.Label, it.block.Text = tone, label, text
	w.api.setWindowText(it.label, label)
	w.api.setWindowText(it.body, text)
	w.layout()
}

// SetProgress implements Host.
func (w *window) SetProgress(id string, permille int) {
	if it, known := w.byID[id]; known && it.block.Kind == BlockProgress {
		it.block.Permille = permille
		w.api.send(it.main, pbmSetPos, uintptr(permille), 0)
	}
}

// SetOptions implements Host.
func (w *window) SetOptions(id string, options []Option, selected string) {
	it, known := w.byID[id]
	if !known || (it.block.Kind != BlockList && it.block.Kind != BlockChecks) {
		return
	}
	it.block.Options, it.block.Selected = options, selected
	w.fill(it.main, options, selected, it.block.Checked, it.block.Kind == BlockChecks)
	w.sizeColumns(it.main) // more rows may have brought a scroll bar
}

// command answers WM_COMMAND: a button pressed, an edit changed, a choice
// made. What it tells the Controller is posted, never called from inside
// the message: the Controller may answer by replacing every control.
func (w *window) command(id, code int, control uintptr) {
	if control == 0 {
		// IsDialogMessageW's Enter and Esc when it finds no button for them.
		if id == idCancel && w.cancelID != "" {
			w.act(w.cancelID)
		}
		return
	}
	ref, known := w.byControl[control]
	if !known {
		return
	}
	if ref.role == roleButton {
		if code == bnClicked && w.api.user("IsWindowEnabled", control) != 0 {
			w.act(ref.action)
		}
		return
	}
	if ref.role != roleMain || w.setting > 0 {
		return
	}
	block := ref.item.block
	blockID := block.ID
	switch {
	case block.Kind == BlockInput && code == enChange:
		typed := w.api.windowText(control)
		block.Text = typed
		w.Post(func() { w.controller.Changed(blockID, typed) })
	case block.Kind == BlockSelect && code == cbnSelChange:
		index := int(int32(w.api.send(control, cbGetCurSel, 0, 0)))
		if index >= 0 && index < len(block.Options) {
			value := block.Options[index].Value
			block.Selected = value
			w.Post(func() { w.controller.Changed(blockID, value) })
		}
	case block.Kind == BlockConfirm && code == bnClicked:
		on := w.api.send(control, bmGetCheck, 0, 0) == 1
		block.On = on
		w.Post(func() { w.controller.Changed(blockID, on) })
	}
}

// notify answers WM_NOTIFY: a tab turned to, a row chosen, ticked or
// double-clicked.
func (w *window) notify(header *notifyHeader, lParam uintptr) {
	ref, known := w.byControl[header.from]
	if !known || w.setting > 0 {
		return
	}
	if ref.role == roleSide {
		if header.code == lvnItemChanged && newlySelected((*listViewNotify)(pointerOf(lParam))) {
			id, value := w.side.side.ID, w.listSelection(header.from, w.side.side.Rows)
			w.side.side.Selected = value
			w.Post(func() { w.controller.Chose(id, value) })
		}
		return
	}
	if ref.role != roleMain {
		return
	}
	block := ref.item.block
	blockID := block.ID
	switch {
	case block.Kind == BlockTabs && header.code == tcnSelChange:
		index := int(int32(w.api.send(header.from, tcmGetCurSel, 0, 0)))
		block.Tab = index
		w.layout()
		w.Post(func() { w.controller.TabChanged(blockID, index) })
	case block.Kind == BlockList && header.code == lvnItemChanged:
		if newlySelected((*listViewNotify)(pointerOf(lParam))) {
			value := w.listSelection(header.from, block.Options)
			block.Selected = value
			w.Post(func() { w.controller.Chose(blockID, value) })
		}
	case block.Kind == BlockList && header.code == nmDblClk:
		if value := w.listSelection(header.from, block.Options); value != "" {
			w.Post(func() { w.controller.Opened(blockID, value) })
		}
	case block.Kind == BlockChecks && header.code == lvnItemChanged:
		change := (*listViewNotify)(pointerOf(lParam))
		// A row's first state, as it is inserted, is no tick of the
		// person's.
		if change.changed&lvifState != 0 && (change.newState^change.oldState)&lvisStateImageMask != 0 && change.oldState&lvisStateImageMask != 0 {
			checked := w.listChecked(header.from, block.Options)
			block.Checked = checked
			w.Post(func() { w.controller.Changed(blockID, checked) })
		}
	}
}

// newlySelected reports whether a list's notification says a row became
// the chosen one.
func newlySelected(change *listViewNotify) bool {
	return change.changed&lvifState != 0 && change.newState&lvisSelected != 0 && change.oldState&lvisSelected == 0
}

// colorStatic answers WM_CTLCOLORSTATIC: text on the window's own
// background, in the system's colors.
func (w *window) colorStatic(dc, control uintptr) uintptr {
	color := colorWindowText
	if w.gray[control] {
		color = colorGrayText
	}
	w.api.gdi("SetTextColor", dc, w.api.user("GetSysColor", uintptr(color)))
	w.api.gdi("SetBkColor", dc, w.api.user("GetSysColor", colorWindow))
	return w.api.user("GetSysColorBrush", colorWindow)
}

// toneColors are the colors of a banner's bar, as Windows takes a color:
// blue, green and red from the high byte down.
var toneColors = map[Tone]uintptr{
	ToneInfo: 0x00C8640A,
	ToneOK:   0x003E8E1E,
	ToneWarn: 0x000077C7,
	ToneBad:  0x002828C6,
}

// paint draws what is no control: the line beside the side list and the
// bars of the banners. In high contrast the bars are the text's color.
func (w *window) paint() {
	var painting paintStruct
	dc := w.api.user("BeginPaint", w.handle, uintptr(unsafe.Pointer(&painting)))
	if w.separator.width() > 0 {
		w.api.user("FillRect", dc, uintptr(unsafe.Pointer(&w.separator)), w.api.user("GetSysColorBrush", color3DLight))
	}
	for index := range w.stripes {
		brush := w.api.user("GetSysColorBrush", colorWindowText)
		if !w.highContrast {
			tone := w.stripes[index].tone
			if w.toneBrushes[tone] == 0 {
				w.toneBrushes[tone] = w.api.gdi("CreateSolidBrush", toneColors[tone])
			}
			brush = w.toneBrushes[tone]
		}
		w.api.user("FillRect", dc, uintptr(unsafe.Pointer(&w.stripes[index].area)), brush)
	}
	w.api.user("EndPaint", w.handle, uintptr(unsafe.Pointer(&painting)))
}
