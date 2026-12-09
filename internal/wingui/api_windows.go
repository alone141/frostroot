//go:build windows

package wingui

import (
	"fmt"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

// Windows' own names for what the window uses of it. Each is the value
// the Windows SDK gives the name in the comment.
const (
	loadLibrarySearchSystem32 = 0x00000800 // LOAD_LIBRARY_SEARCH_SYSTEM32
	errorAlreadyExists        = 183        // ERROR_ALREADY_EXISTS

	wmCreate        = 0x0001
	wmDestroy       = 0x0002
	wmSize          = 0x0005
	wmSetFocus      = 0x0007
	wmSetRedraw     = 0x000B
	wmPaint         = 0x000F
	wmClose         = 0x0010
	wmGetMinMaxInfo = 0x0024
	wmSetFont       = 0x0030
	wmNotify        = 0x004E
	wmSetIcon       = 0x0080
	wmKeyDown       = 0x0100
	wmCommand       = 0x0111
	wmTimer         = 0x0113
	wmCtlColorEdit  = 0x0133
	wmCtlColorStat  = 0x0138
	wmDpiChanged    = 0x02E0
	wmSysColorChg   = 0x0015
	wmUser          = 0x0400
	wmApp           = 0x8000
	dmGetDefID      = wmUser + 0
	dcHasDefID      = 0x534B

	wsOverlappedWindow = 0x00CF0000
	wsChild            = 0x40000000
	wsVisible          = 0x10000000
	wsTabStop          = 0x00010000
	wsGroup            = 0x00020000
	wsVScroll          = 0x00200000
	wsBorder           = 0x00800000
	wsClipChildren     = 0x02000000
	wsExClientEdge     = 0x00000200
	wsExControlParent  = 0x00010000

	ssNoPrefix     = 0x0080
	bsDefPush      = 0x0001
	bsAutoCheckBox = 0x0003
	bsMultiline    = 0x2000
	bsTop          = 0x0400
	bmGetCheck     = 0x00F0
	bmSetCheck     = 0x00F1
	bmClick        = 0x00F5
	bmSetStyle     = 0x00F4
	bnClicked      = 0

	esAutoHScroll     = 0x0080
	esMultiline       = 0x0004
	esAutoVScroll     = 0x0040
	esReadOnly        = 0x0800
	esNoHideSel       = 0x0100
	enChange          = 0x0300
	emSetSel          = 0x00B1
	emGetSel          = 0x00B0
	emReplaceSel      = 0x00C2
	emScrollCaret     = 0x00B7
	emSetLimit        = 0x00C5
	emSetCue          = 0x1501
	emLineIndex       = 0x00BB
	emLineScroll      = 0x00B6
	emGetFirstVisible = 0x00CE
	emGetLineCnt      = 0x00BA

	cbsDropDownList = 0x0003
	cbAddString     = 0x0143
	cbGetCurSel     = 0x0147
	cbSetCurSel     = 0x014E
	cbnSelChange    = 1

	pbmSetRange32 = 0x0406
	pbmSetPos     = 0x0402

	lvsReport          = 0x0001
	lvsSingleSel       = 0x0004
	lvsShowSelAlways   = 0x0008
	lvsNoColumnHeader  = 0x4000
	lvsNoSortHeader    = 0x8000
	lvmFirst           = 0x1000
	lvmGetItemCount    = lvmFirst + 4
	lvmDeleteAllItems  = lvmFirst + 9
	lvmGetNextItem     = lvmFirst + 12
	lvmEnsureVisible   = lvmFirst + 19
	lvmSetColumnWidth  = lvmFirst + 30
	lvmSetItemState    = lvmFirst + 43
	lvmGetItemState    = lvmFirst + 44
	lvmSetExtStyle     = lvmFirst + 54
	lvmInsertItemW     = lvmFirst + 77
	lvmInsertColumnW   = lvmFirst + 97
	lvmSetItemTextW    = lvmFirst + 116
	lvmInsertGroup     = lvmFirst + 145
	lvmEnableGroupView = lvmFirst + 157
	lvifText           = 0x0001
	lvifGroupID        = 0x0100
	lvcfWidth          = 0x0002
	lvcfText           = 0x0004
	lvisFocused        = 0x0001
	lvisSelected       = 0x0002
	lvisStateImageMask = 0xF000
	lvniSelected       = 0x0002
	lvsExCheckBoxes    = 0x0004
	lvsExFullRowSelect = 0x0020
	lvsExLabelTip      = 0x4000
	lvsExDoubleBuffer  = 0x10000
	lvgfHeader         = 0x0001
	lvgfGroupID        = 0x0010
	lvnItemChanged     = -101
	lvifState          = 0x0008
	nmDblClk           = -3

	tcmFirst       = 0x1300
	tcmGetCurSel   = tcmFirst + 11
	tcmSetCurSel   = tcmFirst + 12
	tcmAdjustRect  = tcmFirst + 40
	tcmInsertItemW = tcmFirst + 62
	tcifText       = 0x0001
	tcnSelChange   = -551

	swHide           = 0
	swShowNormal     = 1
	swShowMaximized  = 3
	swShowNoActivate = 4
	swShow           = 5
	swShowNA         = 8
	swRestore        = 9

	colorWindow     = 5
	colorWindowText = 8
	colorGrayText   = 17
	colorHighlight  = 13
	color3DLight    = 22
	color3DShadow   = 16

	dtWordBreak   = 0x0010
	dtCalcRect    = 0x0400
	dtNoPrefix    = 0x0800
	dtEditControl = 0x2000

	mbOK          = 0x0000
	mbYesNoCancel = 0x0003
	mbIconWarning = 0x0030
	mbIconInfo    = 0x0040
	idCancel      = 2
	idYes         = 6
	idNo          = 7

	vkTab     = 0x09
	vkControl = 0x11
	vkShift   = 0x10
	vkReturn  = 0x0D
	vkEscape  = 0x1B

	spiGetNonClientMetrics = 0x0029
	spiGetHighContrast     = 0x0042
	hcfHighContrastOn      = 0x0001

	rdwInvalidate  = 0x0001
	rdwErase       = 0x0004
	rdwAllChildren = 0x0080
	rdwFrame       = 0x0400
	rdwUpdateNow   = 0x0100

	swpNoSize     = 0x0001
	swpNoMove     = 0x0002
	swpNoZOrder   = 0x0004
	swpNoActivate = 0x0010

	iccListViewClasses = 0x0001
	iccTabClasses      = 0x0008
	iccProgressClass   = 0x0020
	iccStandardClasses = 0x4000

	flashwTray      = 0x0002
	flashwTimerNoFG = 0x000C

	monitorDefaultToNull    = 0
	monitorDefaultToNearest = 2

	actCtxResourceNameValid = 0x0008

	idcArrow = 32512
)

// point, rect and the rest are Windows' structures, field for field.
type point struct{ x, y int32 }

type rect struct{ left, top, right, bottom int32 }

func (r rect) width() int32  { return r.right - r.left }
func (r rect) height() int32 { return r.bottom - r.top }

type message struct {
	window  uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
	private uint32
}

type windowClass struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   uintptr
	icon       uintptr
	cursor     uintptr
	background uintptr
	menuName   *uint16
	className  *uint16
	iconSmall  uintptr
}

type notifyHeader struct {
	from uintptr
	id   uintptr
	code int32
}

type listViewNotify struct {
	header   notifyHeader
	item     int32
	subItem  int32
	newState uint32
	oldState uint32
	changed  uint32
	action   point
	lParam   uintptr
}

type listViewItem struct {
	mask      uint32
	item      int32
	subItem   int32
	state     uint32
	stateMask uint32
	text      *uint16
	textMax   int32
	image     int32
	lParam    uintptr
	indent    int32
	groupID   int32
	columns   uint32
	puColumns uintptr
	piColFmt  uintptr
	group     int32
}

type listViewColumn struct {
	mask      uint32
	format    int32
	width     int32
	text      *uint16
	textMax   int32
	subItem   int32
	image     int32
	order     int32
	widthMin  int32
	widthDef  int32
	widthBest int32
}

// listViewGroup is LVGROUP as comctl32 version 5 declared it, which
// version 6 takes by its size.
type listViewGroup struct {
	size      uint32
	mask      uint32
	header    *uint16
	headerMax int32
	footer    *uint16
	footerMax int32
	groupID   int32
	stateMask uint32
	state     uint32
	align     uint32
}

type tabItem struct {
	mask      uint32
	state     uint32
	stateMask uint32
	text      *uint16
	textMax   int32
	image     int32
	lParam    uintptr
}

type logFont struct {
	height, width, escapement, orientation, weight                                           int32
	italic, underline, strikeOut, charSet, outPrecision, clipPrecision, quality, pitchFamily byte
	faceName                                                                                 [32]uint16
}

type nonClientMetrics struct {
	size                                                            uint32
	borderWidth, scrollWidth, scrollHeight, captionWidth, captionHt int32
	captionFont                                                     logFont
	smCaptionWidth, smCaptionHeight                                 int32
	smCaptionFont                                                   logFont
	menuWidth, menuHeight                                           int32
	menuFont, statusFont, messageFont                               logFont
	paddedBorderWidth                                               int32
}

type highContrast struct {
	size          uint32
	flags         uint32
	defaultScheme *uint16
}

type textMetrics struct {
	height, ascent, descent, internalLeading, externalLeading int32
	rest                                                      [48]byte
}

type paintStruct struct {
	dc      uintptr
	erase   int32
	paint   rect
	restore int32
	incUpd  int32
	rgb     [32]byte
}

type minMaxInfo struct {
	reserved, maxSize, maxPosition, minTrackSize, maxTrackSize point
}

type windowPlacement struct {
	length      uint32
	flags       uint32
	showCmd     uint32
	minPosition point
	maxPosition point
	normal      rect
}

type monitorInfo struct {
	size    uint32
	monitor rect
	work    rect
	flags   uint32
}

type flashInfo struct {
	size    uint32
	window  uintptr
	flags   uint32
	count   uint32
	timeout uint32
}

type commonControls struct {
	size uint32
	icc  uint32
}

type activationContext struct {
	size         uint32
	flags        uint32
	source       *uint16
	architecture uint16
	langID       uint16
	assemblyDir  *uint16
	resourceName uintptr
	application  *uint16
	module       uintptr
}

type iconInfo struct {
	isIcon   int32
	xHotspot uint32
	yHotspot uint32
	mask     uintptr
	color    uintptr
}

// pointerOf reads a pointer Windows passed as an integer: the lParam of a
// message that points at a structure. The structure is Windows' and stays
// where it is for the length of the message.
func pointerOf(value uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&value))
}

// utf16 returns text as Windows takes it. A NUL in text ends it there,
// since nothing after one could be shown.
func utf16(text string) *uint16 {
	for index := 0; index < len(text); index++ {
		if text[index] == 0 {
			text = text[:index]
			break
		}
	}
	pointer, err := syscall.UTF16PtrFromString(text)
	if err != nil { // unreachable: the NUL was cut off
		return new(uint16)
	}
	return pointer
}

// stringAt reads the NUL-terminated text Windows allocated at pointer.
func stringAt(pointer *uint16) string {
	if pointer == nil {
		return ""
	}
	length := 0
	for *(*uint16)(unsafe.Add(unsafe.Pointer(pointer), length*2)) != 0 {
		length++
	}
	return syscall.UTF16ToString(unsafe.Slice(pointer, length))
}

// api is the Windows libraries the window calls, each loaded by its full
// path in the system directory.
type api struct {
	libraries map[string]*syscall.DLL
	// procsMutex guards procs: a job's goroutine posts to the window
	// (Host.Post) while the window's thread calls too, and both look a
	// procedure up.
	procsMutex sync.Mutex
	procs      map[string]*syscall.Proc
	// styled is true when the common controls are version 6, which draws
	// with visual styles.
	styled bool
}

// loadAPI loads the libraries. kernel32.dll is one of Windows' known DLLs,
// which are loaded from the system directory whatever the name says, and
// is in the process already; every other is named by its full path there,
// and the libraries it needs come from there too: a library planted beside
// frostroot.exe, in a Downloads folder, must not be what runs.
func loadAPI() (*api, error) {
	loaded := &api{libraries: map[string]*syscall.DLL{}, procs: map[string]*syscall.Proc{}}
	kernel32, err := syscall.LoadDLL("kernel32.dll")
	if err != nil {
		return nil, fmt.Errorf("loading kernel32.dll: %w", err)
	}
	loaded.libraries["kernel32"] = kernel32
	getSystemDirectory, err := kernel32.FindProc("GetSystemDirectoryW")
	if err != nil {
		return nil, err
	}
	buffer := make([]uint16, syscall.MAX_PATH+1)
	length, _, callErr := getSystemDirectory.Call(uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	if length == 0 || length >= uintptr(len(buffer)) {
		return nil, fmt.Errorf("GetSystemDirectoryW: %w", callErr)
	}
	systemDir := syscall.UTF16ToString(buffer[:length])
	loadLibraryEx, err := kernel32.FindProc("LoadLibraryExW")
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"user32", "gdi32", "ole32", "shell32"} {
		path := filepath.Join(systemDir, name+".dll")
		handle, _, callErr := loadLibraryEx.Call(uintptr(unsafe.Pointer(utf16(path))), 0, loadLibrarySearchSystem32)
		if handle == 0 {
			return nil, fmt.Errorf("loading %s: %w", path, callErr)
		}
		loaded.libraries[name] = &syscall.DLL{Name: path, Handle: syscall.Handle(handle)}
	}
	if err := loaded.loadCommonControls(systemDir, loadLibraryEx); err != nil {
		return nil, err
	}
	return loaded, nil
}

// shellManifest is the resource of shell32.dll that holds a manifest
// naming version 6 of the common controls: the one Windows itself uses to
// give visual styles to a program that brought no manifest.
const shellManifest = 124

// loadCommonControls loads comctl32.dll: version 6, which draws controls
// with visual styles, when the calling thread can be given the activation
// context that names it, and the system directory's version 5 otherwise,
// whose controls work the same and look like Windows 95's.
//
// Version 6 is not in the system directory but in the side-by-side store,
// and is found by its name through the activation context; with that
// context active the loader resolves the name from the store before it
// looks anywhere else, so a comctl32.dll planted beside frostroot.exe is
// not what runs. Without the context the name is never used.
func (a *api) loadCommonControls(systemDir string, loadLibraryEx *syscall.Proc) error {
	context := activationContext{
		flags:        actCtxResourceNameValid,
		source:       utf16(filepath.Join(systemDir, "shell32.dll")),
		resourceName: shellManifest,
	}
	context.size = uint32(unsafe.Sizeof(context))
	handle := a.kernel("CreateActCtxW", uintptr(unsafe.Pointer(&context)))
	var cookie uintptr
	if handle != 0 && handle != minusOne && a.kernel("ActivateActCtx", handle, uintptr(unsafe.Pointer(&cookie))) != 0 {
		// The context stays active for the life of the thread, which is the
		// window's: every control it creates is version 6's.
		if styled, _, _ := loadLibraryEx.Call(uintptr(unsafe.Pointer(utf16("comctl32.dll"))), 0, 0); styled != 0 {
			a.libraries["comctl32"] = &syscall.DLL{Name: "comctl32.dll", Handle: syscall.Handle(styled)}
			a.styled = true
			return nil
		}
	}
	path := filepath.Join(systemDir, "comctl32.dll")
	plain, _, callErr := loadLibraryEx.Call(uintptr(unsafe.Pointer(utf16(path))), 0, loadLibrarySearchSystem32)
	if plain == 0 {
		return fmt.Errorf("loading %s: %w", path, callErr)
	}
	a.libraries["comctl32"] = &syscall.DLL{Name: path, Handle: syscall.Handle(plain)}
	return nil
}

// find returns the procedure name of library, or nil when this Windows
// lacks it. Any goroutine may call it.
func (a *api) find(library, name string) *syscall.Proc {
	key := library + "." + name
	a.procsMutex.Lock()
	defer a.procsMutex.Unlock()
	if proc, known := a.procs[key]; known {
		return proc
	}
	proc, err := a.libraries[library].FindProc(name)
	if err != nil {
		proc = nil
	}
	a.procs[key] = proc
	return proc
}

// The arguments of a call may be pointers converted to uintptr. Every
// function they pass through on the way to Proc.Call says so with
// go:uintptrescapes, which makes the compiler put what they point to on
// the heap and keep it alive for the call. Without it a pointer to a local
// was a number on a stack that could move, and one to a string a number the
// collector did not see: the window then ended, now and then, with an
// access violation in Windows, with no word from Go.

// call calls a procedure and returns its result; 0 for one this Windows
// lacks, which is what each of them returns when it fails.
//
//go:uintptrescapes
func (a *api) call(library, name string, args ...uintptr) uintptr {
	result, _ := a.callErr(library, name, args...)
	return result
}

// callErr is call, with what GetLastError said.
//
//go:uintptrescapes
func (a *api) callErr(library, name string, args ...uintptr) (uintptr, error) {
	proc := a.find(library, name)
	if proc == nil {
		return 0, fmt.Errorf("this Windows has no %s in %s.dll", name, library)
	}
	result, _, err := proc.Call(args...)
	return result, err
}

//go:uintptrescapes
func (a *api) user(name string, args ...uintptr) uintptr { return a.call("user32", name, args...) }

//go:uintptrescapes
func (a *api) gdi(name string, args ...uintptr) uintptr { return a.call("gdi32", name, args...) }

//go:uintptrescapes
func (a *api) kernel(name string, args ...uintptr) uintptr { return a.call("kernel32", name, args...) }

// send sends a message to a window and returns its answer.
//
//go:uintptrescapes
func (a *api) send(window uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	return a.user("SendMessageW", window, uintptr(msg), wParam, lParam)
}

// windowText returns the text of a window: an edit's, a button's.
func (a *api) windowText(window uintptr) string {
	length := a.user("GetWindowTextLengthW", window)
	if length == 0 {
		return ""
	}
	buffer := make([]uint16, length+1)
	a.user("GetWindowTextW", window, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	return syscall.UTF16ToString(buffer)
}

// setWindowText sets the text of a window.
func (a *api) setWindowText(window uintptr, text string) {
	a.user("SetWindowTextW", window, uintptr(unsafe.Pointer(utf16(text))))
}

// lowWord and highWord split a message's parameter.
func lowWord(value uintptr) uint16  { return uint16(value & 0xFFFF) }
func highWord(value uintptr) uint16 { return uint16((value >> 16) & 0xFFFF) }

// minusOne is -1 as Windows takes it in a parameter.
const minusOne = ^uintptr(0)
