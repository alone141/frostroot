//go:build windows

package wingui

import (
	"strings"
	"unsafe"
)

// The sizes of the layout, at 100%.
const (
	marginSize    = 16
	gapSize       = 10
	sideWidth     = 290
	contentMax    = 920
	growMinimum   = 84
	bannerIndent  = 14
	gridNameWidth = 110
)

// swpShowWindow is SetWindowPos's SWP_SHOWWINDOW.
const swpShowWindow = 0x0040

// put places a control and shows it.
func (w *window) put(handle uintptr, x, y, width, height int) {
	if handle == 0 {
		return
	}
	w.api.user("SetWindowPos", handle, 0, uintptr(x), uintptr(y), uintptr(max(width, 0)), uintptr(max(height, 0)), swpNoZOrder|swpNoActivate|swpShowWindow)
}

// hide takes controls off the page.
func (w *window) hide(handles ...uintptr) {
	for _, handle := range handles {
		if handle != 0 {
			w.api.user("ShowWindow", handle, swHide)
		}
	}
}

// hideItem takes every control of a block off the page.
func (w *window) hideItem(it *item) {
	w.hide(it.label, it.help, it.body, it.main)
	for _, view := range it.buttons {
		w.hide(view.handle)
	}
	for _, cell := range it.cells {
		w.hide(cell[0], cell[1])
	}
	for _, page := range it.tabs {
		for _, inner := range page {
			w.hideItem(inner)
		}
	}
}

// textSize measures text in font: its height when wrapped at width, or
// its width on one line when width is 0.
func (w *window) textSize(font uintptr, text string, width int) (measuredWidth, measuredHeight int) {
	if text == "" {
		return 0, 0
	}
	dc := w.api.user("GetDC", w.handle)
	previous := w.api.gdi("SelectObject", dc, font)
	area := rect{right: int32(width)}
	format := uintptr(dtCalcRect | dtNoPrefix)
	if width > 0 {
		format |= dtWordBreak | dtEditControl
	}
	w.api.user("DrawTextW", dc, uintptr(unsafe.Pointer(utf16(text))), minusOne, uintptr(unsafe.Pointer(&area)), format)
	w.api.gdi("SelectObject", dc, previous)
	w.api.user("ReleaseDC", w.handle, dc)
	return int(area.width()), int(area.height())
}

// textHeight is the height of text wrapped at width.
func (w *window) textHeight(font uintptr, text string, width int) int {
	_, height := w.textSize(font, text, max(width, 1))
	return height
}

// The sizes of the controls, which follow the font.
func (w *window) editHeight() int   { return w.lineHeight + w.scale(8) }
func (w *window) buttonHeight() int { return w.lineHeight + w.scale(10) }

func (w *window) buttonWidth(action Action) int {
	// The ampersand before the letter Alt presses the button with is not
	// drawn.
	width, _ := w.textSize(w.fontText, strings.ReplaceAll(action.Label, "&", ""), 0)
	return max(width+w.scale(28), w.scale(84))
}

// contentWidth is the width the page's blocks are laid out in.
func (w *window) contentWidth() int {
	var client rect
	w.api.user("GetClientRect", w.handle, uintptr(unsafe.Pointer(&client)))
	width := int(client.width()) - 2*w.scale(marginSize)
	if w.side != nil {
		width -= w.scale(sideWidth) + w.scale(24)
	}
	return min(max(width, w.scale(200)), w.scale(contentMax))
}

// layout places every control of the page for the window's size.
func (w *window) layout() {
	var client rect
	w.api.user("GetClientRect", w.handle, uintptr(unsafe.Pointer(&client)))
	if client.width() == 0 || client.height() == 0 {
		return // minimized
	}
	margin := w.scale(marginSize)
	x, bottom := margin, int(client.height())-margin
	w.stripes, w.separator = nil, rect{}
	if w.side != nil {
		w.layoutSide(margin, bottom)
		x += w.scale(sideWidth) + w.scale(24)
		line := int32(margin + w.scale(sideWidth) + w.scale(12))
		w.separator = rect{line, int32(margin), line + int32(max(w.scale(1), 1)), int32(bottom)}
	}
	width := w.contentWidth()
	if len(w.bottom) > 0 {
		height := w.buttonHeight()
		at := x + width
		for index := len(w.bottom) - 1; index >= 0; index-- {
			buttonWidth := w.buttonWidth(w.bottom[index].action)
			at -= buttonWidth
			w.put(w.bottom[index].handle, at, bottom-height, buttonWidth, height)
			at -= w.scale(8)
		}
		bottom -= height + w.scale(14)
	}
	w.stack(w.items, x, margin, width, bottom-margin)
	w.api.user("InvalidateRect", w.handle, 0, 1)
}

// layoutSide places the side list: its title, the list, and its buttons
// under it, each as wide as the list.
func (w *window) layoutSide(margin, bottom int) {
	width := w.scale(sideWidth)
	w.put(w.side.title, margin, margin, width, w.lineHeight+w.scale(2))
	top := margin + w.lineHeight + w.scale(8)
	height := w.buttonHeight()
	for index := len(w.side.buttons) - 1; index >= 0; index-- {
		bottom -= height
		w.put(w.side.buttons[index].handle, margin, bottom, width, height)
		bottom -= w.scale(6)
	}
	w.put(w.side.list, margin, top, width, bottom-w.scale(4)-top)
	w.sizeColumns(w.side.list)
}

// sizeColumns gives a list's first column a share of the width its rows
// have, which is less by a scroll bar when there is one, and the second
// the rest, so that the list never scrolls sideways.
func (w *window) sizeColumns(list uintptr) {
	var client rect
	w.api.user("GetClientRect", list, uintptr(unsafe.Pointer(&client)))
	width := int(client.width())
	if width <= 0 {
		return // not placed yet
	}
	first := min(max(w.scale(150), width*45/100), width*70/100)
	w.api.send(list, lvmSetColumnWidth, 0, uintptr(first))
	w.api.send(list, lvmSetColumnWidth, 1, uintptr(width-first))
}

// stack places blocks one under the other in the area given. A block that
// grows takes its share of the height the others leave; one with nothing
// to show takes none and is hidden.
func (w *window) stack(items []*item, x, y, width, height int) {
	gap := w.scale(gapSize)
	heights := make([]int, len(items))
	fixed, weights, shown := 0, 0, 0
	for index, it := range items {
		heights[index] = w.arrange(it, x, y, width, 0, false)
		if heights[index] == 0 {
			continue
		}
		shown++
		fixed += heights[index]
		if it.block.Grow {
			weights += max(it.block.Weight, 1)
		}
	}
	spare := max(height-fixed-gap*max(shown-1, 0), 0)
	for index, it := range items {
		if heights[index] == 0 {
			w.hideItem(it)
			continue
		}
		given := heights[index]
		if it.block.Grow {
			given += spare * max(it.block.Weight, 1) / weights
		}
		it.measured = heights[index]
		w.arrange(it, x, y, width, given, true)
		y += given + gap
	}
}

// flow places buttons in a row from the left, onto another row when one
// is full, and returns the height they take.
func (w *window) flow(views []buttonView, x, y, width int, place bool) int {
	if len(views) == 0 {
		return 0
	}
	height, between := w.buttonHeight(), w.scale(8)
	at, row := x, 0
	for _, view := range views {
		buttonWidth := w.buttonWidth(view.action)
		if at > x && at+buttonWidth > x+width {
			at = x
			row++
		}
		if place {
			w.put(view.handle, at, y+row*(height+between), buttonWidth, height)
		}
		at += buttonWidth + between
	}
	return (row+1)*height + row*between
}

// arrange lays one block out at x and y in width. Without place it only
// returns the height the block needs, which for one that grows is the
// least it takes; with place it puts the controls there, in height.
func (w *window) arrange(it *item, x, y, width, height int, place bool) int {
	block := it.block
	top := y
	line := func(handle, font uintptr, words string, after int) {
		if handle == 0 || words == "" {
			if place {
				w.hide(handle)
			}
			return
		}
		tall := w.textHeight(font, words, width)
		if place {
			w.put(handle, x, y, width, tall)
		}
		y += tall + w.scale(after)
	}
	labels := func() {
		line(it.label, w.fontBold, block.Label, 2)
		line(it.help, w.fontText, block.Help, 4)
	}
	switch block.Kind {
	case BlockHeading:
		line(it.body, w.fontHeading, block.Text, 2)
	case BlockText, BlockNote:
		if block.Text == "" && block.Label == "" {
			return 0
		}
		labels()
		line(it.body, w.fontText, block.Text, 0)
	case BlockBanner:
		if block.Label == "" && block.Text == "" && len(it.buttons) == 0 {
			return 0
		}
		indent := w.scale(bannerIndent)
		x, width = x+indent, width-indent
		y += w.scale(6)
		line(it.label, w.fontBold, block.Label, 3)
		line(it.body, w.fontText, block.Text, 3)
		if len(it.buttons) > 0 {
			y += w.scale(4)
			y += w.flow(it.buttons, x, y, width, place) + w.scale(3)
		}
		y += w.scale(3)
		if place {
			w.stripes = append(w.stripes, stripe{area: rect{int32(x - indent), int32(top), int32(x - indent + w.scale(4)), int32(y)}, tone: block.Tone})
		}
	case BlockMono, BlockChecks, BlockList:
		labels()
		least := w.scale(growMinimum)
		if !place {
			return y - top + least
		}
		w.put(it.main, x, y, width, max(top+height-y, least))
		if block.Kind != BlockMono {
			w.sizeColumns(it.main)
		}
		return height
	case BlockInput, BlockSelect:
		labels()
		control := w.editHeight()
		field := width
		for _, view := range it.buttons {
			field -= w.buttonWidth(view.action) + w.scale(8)
		}
		field = min(field, w.scale(560))
		if place {
			drop := control
			if block.Kind == BlockSelect {
				drop = w.scale(320) // a combo box's height is its list's when it drops
			}
			w.put(it.main, x, y, field, drop)
			at := x + field + w.scale(8)
			for _, view := range it.buttons {
				buttonWidth := w.buttonWidth(view.action)
				w.put(view.handle, at, y-w.scale(1), buttonWidth, control+w.scale(2))
				at += buttonWidth + w.scale(8)
			}
		}
		y += control
	case BlockConfirm:
		box := w.lineHeight + w.scale(6)
		if place {
			w.put(it.main, x, y, width, box)
		}
		y += box
		if it.help != 0 {
			tall := w.textHeight(w.fontText, block.Help, width-w.scale(18))
			if place {
				w.put(it.help, x+w.scale(18), y, width-w.scale(18), tall)
			}
			y += tall
		}
	case BlockProgress:
		if place {
			w.put(it.main, x, y, width, w.scale(18))
		}
		y += w.scale(18)
	case BlockGrid:
		name := w.scale(gridNameWidth)
		for index, cell := range it.cells {
			tall := max(w.textHeight(w.fontText, block.Rows[index][1], width-name-w.scale(8)), w.lineHeight)
			if place {
				w.put(cell[0], x, y, name, tall)
				w.put(cell[1], x+name+w.scale(8), y, width-name-w.scale(8), tall)
			}
			y += tall + w.scale(5)
		}
		y -= w.scale(5)
	case BlockButtons:
		y += w.flow(it.buttons, x, y, width, place)
	case BlockTabs:
		strip := w.tabStrip(it.main, width)
		if !place {
			return strip + w.scale(gapSize) + w.scale(140)
		}
		w.put(it.main, x, y, width, strip)
		for index, page := range it.tabs {
			if index != block.Tab {
				for _, inner := range page {
					w.hideItem(inner)
				}
				continue
			}
			w.stack(page, x+w.scale(4), y+strip+w.scale(gapSize+2), width-w.scale(8), height-strip-w.scale(gapSize+2))
		}
		return height
	}
	return y - top
}

// tabStrip is the height of a tab control's row of tabs: the control is
// given no more, so that the page's blocks lie on the window itself.
func (w *window) tabStrip(tabs uintptr, width int) int {
	area := rect{right: int32(width), bottom: int32(w.scale(200))}
	w.api.send(tabs, tcmAdjustRect, 0, uintptr(unsafe.Pointer(&area)))
	if area.top <= 0 {
		return w.lineHeight + w.scale(10)
	}
	return int(area.top)
}
