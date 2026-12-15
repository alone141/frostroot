//go:build windows

package wingui

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// The window's own messages: wake takes in what was posted, and the
// message a second frostroot asks the first to show itself with is
// registered by name.
const (
	messageWake     = wmApp + 1
	showMessageName = "frostroot.window.show"
)

// firstControlID is the ID of the first control; IDs below it are
// Windows' own, such as IDOK and IDCANCEL.
const firstControlID = 1000

// window is the Host: the Win32 window, the controls of the page it
// shows, and what waits to run on its thread.
type window struct {
	api        *api
	options    RunOptions
	controller *Controller
	handle     uintptr
	className  *uint16
	dpi        int

	fontText, fontBold, fontHeading, fontMono uintptr
	lineHeight                                int
	highContrast                              bool
	toneBrushes                               map[Tone]uintptr

	// page is what is shown, and the rest what it was made into.
	page       Page
	side       *sideView
	items      []*item
	bottom     []buttonView
	controls   []uintptr
	gray       map[uintptr]bool
	byControl  map[uintptr]controlRef
	byID       map[string]*item
	nextID     int
	stripes    []stripe
	separator  rect
	defaultID  int
	cancelID   string
	setting    int
	showAgain  uint32
	destroying bool

	mutex  sync.Mutex
	queue  []func()
	timers map[string]uintptr
	timed  map[uintptr]func()
	timer  uintptr
}

// errnoAlreadyExists is what CreateMutexW says of a mutex another process
// made first.
const errnoAlreadyExists = syscall.Errno(errorAlreadyExists)

// Run opens the window and returns when it is closed. When a window of
// the same data directory is open already, it asks that one to show
// itself and returns true at once.
func Run(options RunOptions) (alreadyRunning bool, err error) {
	// A window belongs to the thread that made it, and so do its messages.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	loaded, err := loadAPI()
	if err != nil {
		return false, err
	}
	w := &window{
		api: loaded, options: options,
		byControl: map[uintptr]controlRef{}, byID: map[string]*item{}, gray: map[uintptr]bool{},
		timers: map[string]uintptr{}, timed: map[uintptr]func(){}, toneBrushes: map[Tone]uintptr{},
	}
	w.setDPIAwareness()
	controls := commonControls{icc: iccListViewClasses | iccTabClasses | iccProgressClass | iccStandardClasses}
	controls.size = uint32(unsafe.Sizeof(controls))
	loaded.call("comctl32", "InitCommonControlsEx", uintptr(unsafe.Pointer(&controls)))
	w.showAgain = uint32(loaded.user("RegisterWindowMessageW", uintptr(unsafe.Pointer(utf16(showMessageName)))))

	key := instanceKey(options.DataDir)
	w.className = utf16("frostroot.window." + key)
	mutex, mutexErr := loaded.callErr("kernel32", "CreateMutexW", 0, 0, uintptr(unsafe.Pointer(utf16(`Local\frostroot-window-`+key))))
	if mutex != 0 {
		defer loaded.kernel("CloseHandle", mutex)
	}
	if mutex != 0 && errors.Is(mutexErr, errnoAlreadyExists) {
		w.showOther()
		return true, nil
	}

	// The folder and file dialogs are COM objects of a single-threaded
	// apartment.
	const apartmentThreaded, disableOLE1DDE = 0x2, 0x4
	if result := loaded.call("ole32", "CoInitializeEx", 0, apartmentThreaded|disableOLE1DDE); int32(result) >= 0 {
		defer loaded.call("ole32", "CoUninitialize")
	}
	if err := w.create(); err != nil {
		return false, err
	}
	defer w.release()
	if options.Done != nil {
		go func() {
			<-options.Done
			w.Post(func() { w.controller.Interrupted() })
		}()
	}
	w.loop()
	return false, nil
}

// setDPIAwareness tells Windows that the window lays itself out for the
// DPI of the monitor it is on, by the newest way this Windows has: without
// it Windows stretches the window's picture, which blurs it.
func (w *window) setDPIAwareness() {
	const perMonitorV2, perMonitor = ^uintptr(3), ^uintptr(2) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4), _PER_MONITOR_AWARE (-3)
	if w.api.user("SetProcessDpiAwarenessContext", perMonitorV2) != 0 {
		return
	}
	if w.api.user("SetProcessDpiAwarenessContext", perMonitor) != 0 {
		return
	}
	w.api.user("SetProcessDPIAware")
}

// showOther asks the window that is open already to show itself. It may
// still be starting, so it is looked for a few times.
func (w *window) showOther() {
	for range 40 {
		if other := w.api.user("FindWindowW", uintptr(unsafe.Pointer(w.className)), 0); other != 0 {
			const anyProcess = minusOne // ASFW_ANY
			w.api.user("AllowSetForegroundWindow", anyProcess)
			w.api.user("PostMessageW", other, uintptr(w.showAgain), 0, 0)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// create registers the window's class, makes the window where it was last
// closed, and shows the first page.
func (w *window) create() error {
	instance := w.api.kernel("GetModuleHandleW", 0)
	class := windowClass{
		wndProc:    syscall.NewCallback(w.wndProc),
		instance:   instance,
		cursor:     w.api.user("LoadCursorW", 0, idcArrow),
		background: colorWindow + 1,
		className:  w.className,
	}
	class.size = uint32(unsafe.Sizeof(class))
	if atom, err := w.api.callErr("user32", "RegisterClassExW", uintptr(unsafe.Pointer(&class))); atom == 0 {
		return fmt.Errorf("registering the window's class: %w", err)
	}
	const useDefault = 0x80000000 // CW_USEDEFAULT
	handle, err := w.api.callErr("user32", "CreateWindowExW", wsExControlParent,
		uintptr(unsafe.Pointer(w.className)), uintptr(unsafe.Pointer(utf16("frostroot"))),
		wsOverlappedWindow|wsClipChildren, useDefault, useDefault, useDefault, useDefault, 0, 0, instance, 0)
	if handle == 0 {
		return fmt.Errorf("creating the window: %w", err)
	}
	w.handle = handle
	w.dpi = w.windowDPI()
	w.makeFonts()
	w.readHighContrast()
	w.setIcon()
	show := w.place()
	options := Options{Commands: w.options.Commands, Host: w, Version: w.options.Version, Spawn: w.options.Spawn}
	if w.options.Demo != nil {
		options.Commands = w.options.Demo
	}
	w.controller = NewController(options)
	if w.options.Demo != nil {
		w.controller.StartDemo(w.options.Demo, w.options.Spec)
	} else {
		w.controller.Start()
	}
	if !w.options.Hidden {
		if w.options.Demo != nil && show == swShowNormal {
			show = swShowNoActivate // a demo is looked at, often by a script: it takes no focus
		}
		w.api.user("ShowWindow", w.handle, uintptr(show))
		w.api.user("UpdateWindow", w.handle)
	}
	if w.options.Ready != nil {
		w.options.Ready(w.handle, w.controller)
	}
	return nil
}

// windowDPI is the DPI the window is laid out for: the demo's, when it
// names one, and the monitor's otherwise.
func (w *window) windowDPI() int {
	if w.options.Spec.DPI != 0 {
		return w.options.Spec.DPI
	}
	if dpi := int(w.api.user("GetDpiForWindow", w.handle)); dpi != 0 {
		return dpi
	}
	return baseDPI
}

// scale returns a size written for 100% at the window's DPI.
func (w *window) scale(value int) int { return scaled(value, w.dpi) }

// place puts the window where it was last closed, when that is still on a
// monitor, and otherwise gives it its first size where Windows put it. It
// returns how the window is to be shown.
func (w *window) place() int {
	if placement, ok := loadPlacement(w.options.DataDir); ok {
		placement = placement.forDPI(w.dpi)
		normal := rect{int32(placement.X), int32(placement.Y), int32(placement.X + placement.Width), int32(placement.Y + placement.Height)}
		if w.api.user("MonitorFromRect", uintptr(unsafe.Pointer(&normal)), monitorDefaultToNull) != 0 {
			w.api.user("SetWindowPos", w.handle, 0, uintptr(placement.X), uintptr(placement.Y), uintptr(placement.Width), uintptr(placement.Height), swpNoZOrder|swpNoActivate)
			if placement.Maximized {
				return swShowMaximized
			}
			return swShowNormal
		}
	}
	// Its first size, where Windows put it; on a monitor too small for
	// that, as much of the monitor as there is.
	width, height, flags := w.scale(defaultWidth), w.scale(defaultHeight), uintptr(swpNoMove|swpNoZOrder|swpNoActivate)
	x, y := 0, 0
	monitor := monitorInfo{}
	monitor.size = uint32(unsafe.Sizeof(monitor))
	if nearest := w.api.user("MonitorFromWindow", w.handle, monitorDefaultToNearest); nearest != 0 && w.api.user("GetMonitorInfoW", nearest, uintptr(unsafe.Pointer(&monitor))) != 0 {
		var placed rect
		w.api.user("GetWindowRect", w.handle, uintptr(unsafe.Pointer(&placed)))
		work := monitor.work
		width, height = min(width, int(work.width())), min(height, int(work.height()))
		if int(placed.left)+width > int(work.right) || int(placed.top)+height > int(work.bottom) {
			x, y = int(work.right)-width, int(work.bottom)-height
			x, y = min(x, int(work.left)+(int(work.width())-width)/2), min(y, int(work.top)+(int(work.height())-height)/2)
			flags &^= swpNoMove
		}
	}
	w.api.user("SetWindowPos", w.handle, 0, uintptr(x), uintptr(y), uintptr(width), uintptr(height), flags)
	return swShowNormal
}

// remember keeps where the window is, for the next time.
func (w *window) remember() {
	if w.options.Hidden || w.options.Demo != nil {
		return
	}
	var placed windowPlacement
	placed.length = uint32(unsafe.Sizeof(placed))
	if w.api.user("GetWindowPlacement", w.handle, uintptr(unsafe.Pointer(&placed))) == 0 {
		return
	}
	// Best effort: a window whose place could not be kept opens where
	// Windows puts it.
	_ = savePlacement(w.options.DataDir, Placement{
		X: int(placed.normal.left), Y: int(placed.normal.top),
		Width: int(placed.normal.width()), Height: int(placed.normal.height()),
		Maximized: placed.showCmd == swShowMaximized, DPI: w.dpi,
	})
}

// release frees what the window made that Windows does not free with it.
func (w *window) release() {
	for _, font := range []uintptr{w.fontText, w.fontBold, w.fontHeading, w.fontMono} {
		if font != 0 {
			w.api.gdi("DeleteObject", font)
		}
	}
	for _, brush := range w.toneBrushes {
		w.api.gdi("DeleteObject", brush)
	}
	w.api.user("UnregisterClassW", uintptr(unsafe.Pointer(w.className)), w.api.kernel("GetModuleHandleW", 0))
}

// loop is the window's message loop. Tab, the arrows, Enter on the default
// button and Alt with a button's letter are a dialog's, which
// IsDialogMessageW gives any window.
func (w *window) loop() {
	var msg message
	for {
		got := int32(w.api.user("GetMessageW", uintptr(unsafe.Pointer(&msg)), 0, 0, 0))
		if got <= 0 {
			return
		}
		if msg.message == wmKeyDown && w.keyDown(msg.wParam) {
			continue
		}
		if w.api.user("IsDialogMessageW", w.handle, uintptr(unsafe.Pointer(&msg))) != 0 {
			continue
		}
		w.api.user("TranslateMessage", uintptr(unsafe.Pointer(&msg)))
		w.api.user("DispatchMessageW", uintptr(unsafe.Pointer(&msg)))
	}
}

// keyDown answers the keys the page gives a meaning of its own: Esc is
// the page's cancel button, and Enter in an input with a button beside it,
// or on a row of a list that can be opened, is that button or that row. It
// reports whether the key was taken.
func (w *window) keyDown(key uintptr) bool {
	switch key {
	case vkTab:
		// Ctrl+Tab and Ctrl+Shift+Tab turn the tabs, as in any dialog with
		// tabs; Tab alone is IsDialogMessageW's.
		if int16(w.api.user("GetKeyState", vkControl)) >= 0 {
			return false
		}
		return w.turnTab(int16(w.api.user("GetKeyState", vkShift)) < 0)
	case vkEscape:
		// Never passed on: a multi-line edit control answers Esc by closing
		// its parent.
		if w.cancelID != "" {
			w.act(w.cancelID)
		}
		return true
	case vkReturn:
		ref, known := w.byControl[w.api.user("GetFocus")]
		if !known || ref.role != roleMain {
			return false
		}
		switch block := ref.item.block; {
		case block.Kind == BlockInput && len(ref.item.buttons) > 0:
			if !ref.item.buttons[0].action.Disabled {
				w.act(ref.item.buttons[0].action.ID)
			}
			return true
		case block.Kind == BlockList && block.ID != "":
			if value := w.listSelection(ref.item.main, block.Options); value != "" {
				id := block.ID
				w.Post(func() { w.controller.Opened(id, value) })
				return true
			}
		}
	}
	return false
}

// turnTab shows the next tab of the page's tabs, or the one before, and
// reports whether the page has tabs.
func (w *window) turnTab(back bool) bool {
	for _, it := range w.items {
		count := len(it.tabs)
		if it.block.Kind != BlockTabs || count == 0 {
			continue
		}
		step := 1
		if back {
			step = count - 1
		}
		w.showTab(it, (it.block.Tab+step)%count)
		return true
	}
	return false
}

// showTab shows the tab index of a tabs block and tells the Controller.
func (w *window) showTab(it *item, index int) {
	it.block.Tab = index
	w.api.send(it.main, tcmSetCurSel, uintptr(index), 0)
	w.layout()
	w.api.user("SetFocus", it.main)
	id := it.block.ID
	w.Post(func() { w.controller.TabChanged(id, index) })
}

// wndProc is the window's procedure.
func (w *window) wndProc(handle uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmSize:
		if w.controller != nil {
			w.layout()
		}
		return 0
	case wmGetMinMaxInfo:
		info := (*minMaxInfo)(pointerOf(lParam))
		info.minTrackSize = point{int32(w.scaleOr(minimumWidth)), int32(w.scaleOr(minimumHeight))}
		return 0
	case wmCommand:
		w.command(int(lowWord(wParam)), int(highWord(wParam)), lParam)
		return 0
	case wmNotify:
		w.notify((*notifyHeader)(pointerOf(lParam)), lParam)
		return 0
	case dmGetDefID:
		if w.defaultID != 0 {
			return uintptr(w.defaultID) | dcHasDefID<<16
		}
		return 0
	case wmCtlColorStat:
		return w.colorStatic(wParam, lParam)
	case wmPaint:
		w.paint()
		return 0
	case wmTimer:
		w.api.user("KillTimer", w.handle, wParam)
		if run, pending := w.timed[wParam]; pending {
			delete(w.timed, wParam)
			for key, id := range w.timers {
				if id == wParam {
					delete(w.timers, key)
				}
			}
			run()
		}
		return 0
	case messageWake:
		w.runPosted()
		return 0
	case wmDpiChanged:
		w.dpiChanged(int(highWord(wParam)), (*rect)(pointerOf(lParam)))
		return 0
	case wmSysColorChg:
		w.readHighContrast()
		w.api.user("InvalidateRect", w.handle, 0, 1)
	case wmClose:
		if w.controller == nil {
			w.Close()
			return 0
		}
		// Posted, as every call to the Controller from a message is: it may
		// ask a question, whose loop runs what else was posted.
		w.Post(func() {
			if w.controller.CloseRequested() {
				w.Close()
			}
		})
		return 0
	case wmDestroy:
		w.api.user("PostQuitMessage", 0)
		return 0
	}
	if msg == w.showAgain && w.showAgain != 0 {
		w.showFromAnother()
		return 0
	}
	return w.api.user("DefWindowProcW", handle, uintptr(msg), wParam, lParam)
}

// scaleOr scales for the window's DPI, or 100% before it is known.
func (w *window) scaleOr(value int) int {
	if w.dpi == 0 {
		return value
	}
	return w.scale(value)
}

// showFromAnother shows the window because a second frostroot asked.
func (w *window) showFromAnother() {
	if w.options.Hidden {
		return
	}
	show := swShow
	if w.api.user("IsIconic", w.handle) != 0 {
		show = swRestore
	}
	w.api.user("ShowWindow", w.handle, uintptr(show))
	w.api.user("SetForegroundWindow", w.handle)
	w.controller.ShowAgain()
}

// dpiChanged lays the window out again for the monitor it was moved to,
// at the size Windows suggests for it there.
func (w *window) dpiChanged(dpi int, suggested *rect) {
	if w.options.Spec.DPI != 0 || dpi == 0 {
		return
	}
	if w.controller != nil {
		w.capture()
	}
	w.dpi = dpi
	w.makeFonts()
	w.api.user("SetWindowPos", w.handle, 0, uintptr(suggested.left), uintptr(suggested.top), uintptr(suggested.width()), uintptr(suggested.height()), swpNoZOrder|swpNoActivate)
	if w.controller != nil {
		w.Show(w.page)
	}
}

// readHighContrast asks whether Windows is in a high contrast theme, in
// which the window draws nothing in a color of its own.
func (w *window) readHighContrast() {
	contrast := highContrast{}
	contrast.size = uint32(unsafe.Sizeof(contrast))
	w.highContrast = w.api.user("SystemParametersInfoW", spiGetHighContrast, uintptr(contrast.size), uintptr(unsafe.Pointer(&contrast)), 0) != 0 && contrast.flags&hcfHighContrastOn != 0
}

// makeFonts makes the window's fonts for its DPI from the font Windows
// uses for messages, which is the person's choice.
func (w *window) makeFonts() {
	for _, font := range []uintptr{w.fontText, w.fontBold, w.fontHeading, w.fontMono} {
		if font != 0 {
			w.api.gdi("DeleteObject", font)
		}
	}
	metrics := nonClientMetrics{}
	metrics.size = uint32(unsafe.Sizeof(metrics))
	base := logFont{height: -int32(scaled(12, w.dpi)), weight: 400}
	copy(base.faceName[:], []uint16{'S', 'e', 'g', 'o', 'e', ' ', 'U', 'I'})
	switch {
	case w.api.user("SystemParametersInfoForDpi", spiGetNonClientMetrics, uintptr(metrics.size), uintptr(unsafe.Pointer(&metrics)), 0, uintptr(w.dpi)) != 0:
		base = metrics.messageFont
	case w.api.user("SystemParametersInfoW", spiGetNonClientMetrics, uintptr(metrics.size), uintptr(unsafe.Pointer(&metrics)), 0) != 0:
		// The system's DPI, which the font is for, is the DPI of the screen's
		// device context.
		base = metrics.messageFont
		if system := int(w.api.user("GetDpiForSystem")); system != 0 {
			base.height = base.height * int32(w.dpi) / int32(system)
		}
	}
	derive := func(change func(font *logFont)) uintptr {
		font := base
		change(&font)
		return w.api.gdi("CreateFontIndirectW", uintptr(unsafe.Pointer(&font)))
	}
	w.fontText = derive(func(*logFont) {})
	w.fontBold = derive(func(font *logFont) { font.weight = 700 })
	w.fontHeading = derive(func(font *logFont) { font.height = font.height * 3 / 2 })
	w.fontMono = derive(func(font *logFont) {
		font.faceName = [32]uint16{}
		copy(font.faceName[:], []uint16{'C', 'o', 'n', 's', 'o', 'l', 'a', 's'})
		font.pitchFamily = 1 // FIXED_PITCH: what Windows falls back on without Consolas
	})
	dc := w.api.user("GetDC", w.handle)
	previous := w.api.gdi("SelectObject", dc, w.fontText)
	var measured textMetrics
	w.api.gdi("GetTextMetricsW", dc, uintptr(unsafe.Pointer(&measured)))
	w.api.gdi("SelectObject", dc, previous)
	w.api.user("ReleaseDC", w.handle, dc)
	w.lineHeight = int(measured.height)
	if w.lineHeight == 0 {
		w.lineHeight = w.scale(16)
	}
}

// ---- Host ----

// Post implements Host: run is queued, and the window's thread woken when
// nothing was waiting.
func (w *window) Post(run func()) {
	w.mutex.Lock()
	w.queue = append(w.queue, run)
	wake := len(w.queue) == 1
	w.mutex.Unlock()
	if wake && w.handle != 0 {
		w.api.user("PostMessageW", w.handle, messageWake, 0, 0)
	}
}

// runPosted runs what was posted, in order.
func (w *window) runPosted() {
	for {
		w.mutex.Lock()
		queued := w.queue
		w.queue = nil
		w.mutex.Unlock()
		if len(queued) == 0 {
			return
		}
		for _, run := range queued {
			if w.destroying {
				return
			}
			run()
		}
	}
}

// After implements Host with a timer of the window's.
func (w *window) After(key string, delay time.Duration, run func()) {
	if w.options.NoDelay {
		w.Post(run)
		return
	}
	if pending, replaced := w.timers[key]; replaced {
		w.api.user("KillTimer", w.handle, pending)
		delete(w.timed, pending)
	}
	w.timer++
	w.timers[key], w.timed[w.timer] = w.timer, run
	w.api.user("SetTimer", w.handle, w.timer, uintptr(max(delay.Milliseconds(), 1)), 0)
}

// Ask implements Host with a message box.
func (w *window) Ask(question Question) Answer {
	style := uintptr(mbOK | mbIconInfo)
	if question.Warning {
		style = mbOK | mbIconWarning
	}
	if question.YesNoCancel {
		style = style&^mbOK | mbYesNoCancel
	}
	pressed := w.api.user("MessageBoxW", w.handle, uintptr(unsafe.Pointer(utf16(question.Text))), uintptr(unsafe.Pointer(utf16(question.Title))), style)
	switch pressed {
	case idYes:
		return AnswerYes
	case idNo:
		return AnswerNo
	case idCancel:
		return AnswerCancel
	}
	return AnswerOK
}

// Hide implements Host.
func (w *window) Hide() {
	w.api.user("ShowWindow", w.handle, swHide)
}

// Attention implements Host: a hidden window comes back without taking
// the focus, and one that is not in front flashes in the task bar.
func (w *window) Attention() {
	if w.options.Hidden {
		return
	}
	if w.api.user("IsWindowVisible", w.handle) == 0 {
		w.api.user("ShowWindow", w.handle, swShowNA)
	}
	if w.api.user("GetForegroundWindow") == w.handle {
		return
	}
	flash := flashInfo{window: w.handle, flags: flashwTray | flashwTimerNoFG}
	flash.size = uint32(unsafe.Sizeof(flash))
	w.api.user("FlashWindowEx", uintptr(unsafe.Pointer(&flash)))
}

// Close implements Host.
func (w *window) Close() {
	if w.destroying {
		return
	}
	w.remember()
	w.destroying = true
	w.api.user("DestroyWindow", w.handle)
}

// act presses the button id, once the message that pressed it is done
// with: a page may answer by replacing every control, the one that sent
// the message among them.
func (w *window) act(id string) {
	w.Post(func() { w.controller.Act(id) })
}

// setIcon gives the window an icon made here: frostroot's mark, drawn by
// iconPixels. frostroot.exe carries no resources, so there is none to load.
func (w *window) setIcon() {
	for which, size := range map[uintptr]int{0: w.scale(16), 1: w.scale(32)} {
		pixels := iconPixels(size)
		color := w.api.gdi("CreateBitmap", uintptr(size), uintptr(size), 1, 32, uintptr(unsafe.Pointer(&pixels[0])))
		mask := w.api.gdi("CreateBitmap", uintptr(size), uintptr(size), 1, 1, 0)
		info := iconInfo{isIcon: 1, mask: mask, color: color}
		icon := w.api.user("CreateIconIndirect", uintptr(unsafe.Pointer(&info)))
		w.api.gdi("DeleteObject", color)
		w.api.gdi("DeleteObject", mask)
		if icon != 0 {
			w.api.send(w.handle, wmSetIcon, which, icon)
		}
	}
}
