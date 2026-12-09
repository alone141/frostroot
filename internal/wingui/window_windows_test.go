//go:build windows

package wingui

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// The tests here open the real window, never shown: it is made, laid out
// and driven by the messages Windows would send it, and what its controls
// hold is read back from the controls.

// testWindow is a window opened hidden against the demo.
type testWindow struct {
	t          *testing.T
	handle     uintptr
	controller *Controller
	closed     chan error
	// running counts the work that runs off the window's thread now, under
	// idle's lock, and spawned how much was ever started. A WaitGroup will
	// not do: the window starts work while the test waits for none, and a
	// WaitGroup forbids an Add beside a Wait that found it at zero.
	idle    *sync.Cond
	running int
	spawned atomic.Int64
	user32  *syscall.LazyDLL
}

// openTestWindow opens a hidden window on the demo's screen, in a data
// directory of the test's own, and closes it when the test ends.
func openTestWindow(t *testing.T, spec DemoSpec) *testWindow {
	t.Helper()
	opened := &testWindow{t: t, closed: make(chan error, 1), user32: syscall.NewLazyDLL("user32.dll"), idle: sync.NewCond(&sync.Mutex{})}
	ready := make(chan struct{})
	options := RunOptions{
		DataDir: t.TempDir(), Demo: NewDemo(), Spec: spec, Hidden: true, NoDelay: true,
		Spawn: func(run func()) {
			opened.spawned.Add(1)
			opened.idle.L.Lock()
			opened.running++
			opened.idle.L.Unlock()
			go func() {
				defer func() {
					opened.idle.L.Lock()
					opened.running--
					opened.idle.L.Unlock()
					opened.idle.Broadcast()
				}()
				run()
			}()
		},
		Ready: func(handle uintptr, controller *Controller) {
			opened.handle, opened.controller = handle, controller
			close(ready)
		},
	}
	go func() {
		_, err := Run(options)
		opened.closed <- err
	}()
	select {
	case <-ready:
	case err := <-opened.closed:
		t.Fatalf("the window did not open: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("the window did not open in 30 seconds")
	}
	t.Cleanup(opened.close)
	return opened
}

// send sends the window, or one of its controls, a message from the
// test's thread; Windows runs it on the window's.
func (o *testWindow) send(handle uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	result, _, _ := o.user32.NewProc("SendMessageW").Call(handle, uintptr(msg), wParam, lParam)
	return result
}

// do runs a function on the window's thread and waits for it.
func (o *testWindow) do(run func()) {
	done := make(chan struct{})
	o.controller.host.Post(func() {
		run()
		close(done)
	})
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		o.t.Fatal("the window's thread did not run what was posted in 30 seconds")
	}
}

// settle waits until the window has nothing left to do: no work off its
// thread, and nothing posted to it that starts more.
func (o *testWindow) settle() {
	o.t.Helper()
	for {
		before := o.spawned.Load()
		o.idle.L.Lock()
		for o.running != 0 {
			o.idle.Wait()
		}
		o.idle.L.Unlock()
		o.send(o.handle, messageWake, 0, 0)
		o.do(func() {})
		if o.spawned.Load() == before {
			return
		}
	}
}

// window returns the Host itself, to be read on the window's thread.
func (o *testWindow) window() *window {
	host, isWindow := o.controller.host.(*window)
	if !isWindow {
		o.t.Fatal("the Controller's host is not the window")
	}
	return host
}

// close closes the window as its close button does, and waits for Run.
func (o *testWindow) close() {
	select {
	case err := <-o.closed:
		o.closed <- err
		return
	default:
	}
	// A job that runs would be asked about: it is stopped first.
	o.do(func() {
		if o.controller.jobRunning() {
			o.controller.Interrupted()
		}
	})
	_, _, _ = o.user32.NewProc("PostMessageW").Call(o.handle, wmClose, 0, 0)
	select {
	case err := <-o.closed:
		if err != nil {
			o.t.Errorf("Run returned %v", err)
		}
		o.closed <- err
	case <-time.After(60 * time.Second):
		o.t.Error("the window did not close in 60 seconds")
	}
}

// shown is a control that is on the page: its class, its text, and where
// it is.
type shown struct {
	handle uintptr
	class  string
	text   string
	area   rect
}

// controls returns the controls that are shown, in the order Tab moves
// through them.
func (o *testWindow) controls() []shown {
	var all []shown
	o.do(func() {
		w := o.window()
		for _, handle := range w.controls {
			if w.api.user("GetWindowLongPtrW", handle, ^uintptr(15))&wsVisible == 0 { // GWL_STYLE: shown when its parent is
				continue
			}
			class := make([]uint16, 64)
			w.api.user("GetClassNameW", handle, uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
			var area rect
			w.api.user("GetWindowRect", handle, uintptr(unsafe.Pointer(&area)))
			all = append(all, shown{handle: handle, class: syscall.UTF16ToString(class), text: w.api.windowText(handle), area: area})
		}
	})
	return all
}

// texts returns what the controls that are shown say.
func (o *testWindow) texts() []string {
	var said []string
	for _, control := range o.controls() {
		if control.text != "" {
			said = append(said, control.text)
		}
	}
	return said
}

// find returns the shown control of class that says text.
func (o *testWindow) find(class, text string) shown {
	o.t.Helper()
	for _, control := range o.controls() {
		if strings.EqualFold(control.class, class) && control.text == text {
			return control
		}
	}
	o.t.Fatalf("no %s says %q; the window says %q", class, text, o.texts())
	return shown{}
}

// press presses the button that says label, as a click does: with the
// message a button sends its window.
func (o *testWindow) press(label string) {
	o.t.Helper()
	button := o.find(classButton, label)
	id, _, _ := o.user32.NewProc("GetDlgCtrlID").Call(button.handle)
	o.send(o.handle, wmCommand, id|bnClicked<<16, button.handle)
	o.settle()
}

// typeInto replaces the text of the edit control under the label.
func (o *testWindow) typeInto(label, text string) {
	o.t.Helper()
	controls := o.controls()
	for index, control := range controls {
		if control.class == "Static" && control.text == label {
			for _, next := range controls[index+1:] {
				if strings.EqualFold(next.class, classEdit) {
					const wmSetText = 0x000C
					o.send(next.handle, wmSetText, 0, uintptr(unsafe.Pointer(utf16(text))))
					o.settle()
					return
				}
			}
		}
	}
	o.t.Fatalf("no edit control is under the label %q; the window says %q", label, o.texts())
}

func expectSaid(t *testing.T, said []string, wanted ...string) {
	t.Helper()
	for _, want := range wanted {
		if !slices.ContainsFunc(said, func(text string) bool { return strings.Contains(text, want) }) {
			t.Errorf("the window does not say %q; it says %q", want, said)
		}
	}
}

func TestWindowShowsHomeAndSavesANewImage(t *testing.T) {
	opened := openTestWindow(t, DemoSpec{Screen: "home"})
	opened.settle()
	var styled bool
	var title string
	var rows []string
	opened.do(func() {
		w := opened.window()
		styled, title = w.api.styled, w.api.windowText(w.handle)
		for _, row := range w.page.Side.Rows {
			rows = append(rows, row.Label)
		}
	})
	if !styled {
		t.Error("the common controls are not version 6: the window is drawn without visual styles")
	}
	if title != "frostroot" {
		t.Errorf("home's title is %q", title)
	}
	if !slices.Equal(rows, []string{"lab", "course", "router", "old"}) {
		t.Errorf("the list of images is %q", rows)
	}
	expectSaid(t, opened.texts(), "Your images", "Ubuntu 24.04, for WSL", "&New image…", "&Make it rebuildable offline")

	opened.press("&New image…")
	expectSaid(t, opened.texts(), "New image", "Image name", "Where it is kept", "&Create and build")
	opened.typeInto("Image name", "thesis")
	opened.press("Only &save it")
	// The save, the way back to home and the reading of the new image's
	// state each run off the window's thread, one after another, and
	// settle has returned between two of them: home is waited for, with
	// its state, not read once.
	onHome := func() bool {
		opened.settle()
		side := false
		opened.do(func() {
			w := opened.window()
			rows = nil
			if side = w.page.Side != nil; side {
				for _, row := range w.page.Side.Rows {
					rows = append(rows, row.Label)
				}
				title = w.page.Side.Selected
			}
		})
		return side && slices.Contains(opened.texts(), "Not built yet.")
	}
	for deadline := time.Now().Add(10 * time.Second); !onHome() && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if !slices.Contains(rows, "thesis") || !strings.HasSuffix(title, "thesis") {
		t.Errorf("after the save the images are %q and the chosen one %q, want thesis among them and chosen", rows, title)
	}
	expectSaid(t, opened.texts(), "thesis", "Not built yet.", "&Build")
}

func TestWindowSaysWhyNothingWasSaved(t *testing.T) {
	opened := openTestWindow(t, DemoSpec{Screen: "new"})
	opened.settle()
	opened.typeInto("Image name", "Not A Name")
	expectSaid(t, opened.texts(), "Before it can be saved:", "Image name:")
	opened.press("Only &save it")
	expectSaid(t, opened.texts(), "Nothing was saved.")
}

func TestWindowFollowsAJobFromItsOwnThread(t *testing.T) {
	opened := openTestWindow(t, DemoSpec{Screen: "build"})
	// The build never ends by itself: its events come from its own
	// goroutine, and the window has taken them in when its log holds the
	// last line it prints.
	deadline := time.Now().Add(60 * time.Second)
	for {
		opened.send(opened.handle, messageWake, 0, 0)
		if slices.ContainsFunc(opened.texts(), func(text string) bool { return strings.Contains(text, "I: extracting archives...") }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the log never showed the build's last line; the window says %q", opened.texts())
		}
		time.Sleep(20 * time.Millisecond)
	}
	expectSaid(t, opened.texts(), "Building lab", "Unpacking", "The whole log goes to /var/tmp/frostroot-work/lab/build.log.", "&Cancel the build")
	var position uintptr
	var steps []Option
	opened.do(func() {
		w := opened.window()
		const pbmGetPos = 0x0408
		position = w.api.send(w.byID["bar"].main, pbmGetPos, 0, 0)
		steps = w.byID["steps"].block.Options
	})
	if position < 300 || position > 400 {
		t.Errorf("two of six phases done shows the bar at %d of 1000", position)
	}
	if len(steps) != 11 || steps[4].Label != "building in the guest" || steps[4].Detail != "now" {
		t.Errorf("the checklist is %+v", steps)
	}
	button := opened.find(classButton, "&Cancel the build")
	id, _, _ := opened.user32.NewProc("GetDlgCtrlID").Call(button.handle)
	opened.send(opened.handle, wmCommand, id|bnClicked<<16, button.handle)
	opened.settle()
	expectSaid(t, opened.texts(), "Build stopped", "Nothing was written.", "&Build again")
}

func TestWindowLaysOutForItsDPI(t *testing.T) {
	sizes := map[int]shown{}
	fonts := map[int]int{}
	for _, dpi := range []int{96, 144} {
		opened := openTestWindow(t, DemoSpec{Screen: "home", DPI: dpi})
		opened.settle()
		sizes[dpi] = opened.find(classButton, "&New image…")
		opened.do(func() { fonts[dpi] = opened.window().lineHeight })
		for _, control := range opened.controls() {
			if control.area.width() <= 0 || control.area.height() <= 0 {
				t.Errorf("at %d DPI the control %q %q has no size: %+v", dpi, control.class, control.text, control.area)
			}
		}
		opened.close()
	}
	// What is written in 96-DPI units is one and a half times as large.
	if narrow, wide := int(sizes[96].area.width()), int(sizes[144].area.width()); wide != narrow*3/2 {
		t.Errorf("the side's buttons are %d wide at 96 DPI and %d at 144, want %d", narrow, wide, narrow*3/2)
	}
	// What follows the font is as much larger as the font is, which a font
	// drawn for its size is not exactly: Segoe UI's 9 points are 15 pixels
	// high at 96 DPI and 25 at 144.
	for name, pair := range map[string][2]int{
		"the font's height": {fonts[96], fonts[144]},
		"a button's height": {int(sizes[96].area.height()), int(sizes[144].area.height())},
	} {
		if low, high := pair[0]*14/10, pair[0]*175/100; pair[1] < low || pair[1] > high {
			t.Errorf("%s is %d at 96 DPI and %d at 144, want between %d and %d", name, pair[0], pair[1], low, high)
		}
	}
}

func TestWindowKeepsButtonsInsideTheWindow(t *testing.T) {
	for _, screen := range []string{"home", "new", "fail-package", "fail-certificate-store", "import", "guest", "done"} {
		t.Run(screen, func(t *testing.T) {
			opened := openTestWindow(t, DemoSpec{Screen: screen})
			opened.settle()
			var client rect
			opened.do(func() {
				w := opened.window()
				w.api.user("GetWindowRect", w.handle, uintptr(unsafe.Pointer(&client)))
			})
			for _, control := range opened.controls() {
				if control.area.left < client.left || control.area.right > client.right || control.area.top < client.top || control.area.bottom > client.bottom {
					t.Errorf("the control %q %q at %+v is outside the window, %+v", control.class, control.text, control.area, client)
				}
			}
		})
	}
}

func TestASecondWindowShowsTheFirst(t *testing.T) {
	opened := openTestWindow(t, DemoSpec{Screen: "home"})
	opened.settle()
	var dataDir string
	opened.do(func() { dataDir = opened.window().options.DataDir })
	second := make(chan bool, 1)
	go func() {
		already, err := Run(RunOptions{DataDir: dataDir, Demo: NewDemo(), Spec: DemoSpec{Screen: "home"}, Hidden: true})
		if err != nil {
			t.Errorf("the second Run returned %v", err)
		}
		second <- already
	}()
	select {
	case already := <-second:
		if !already {
			t.Error("a second window opened beside the first")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the second Run did not return: it opened a window of its own")
	}
	// A window of another data directory is another program's.
	other := openTestWindow(t, DemoSpec{Screen: "home"})
	other.settle()
	if other.handle == opened.handle {
		t.Error("two data directories share a window")
	}
}

func TestALogStaysWhereItWasScrolled(t *testing.T) {
	opened := openTestWindow(t, DemoSpec{Screen: "fail-build"})
	opened.settle()
	// The whole of what the job said: a hundred lines and more, in a box
	// that shows a few.
	opened.press("Show the &log")
	const scrollToTop, scrollToBottom, wmVScroll = 6, 7, 0x0115 // SB_TOP, SB_BOTTOM, WM_VSCROLL
	firstVisible := func() (first uintptr) {
		opened.do(func() {
			w := opened.window()
			first = w.api.send(w.byID["said"].main, emGetFirstVisible, 0, 0)
		})
		return first
	}
	add := func(scroll uintptr) {
		opened.do(func() {
			w := opened.window()
			w.api.send(w.byID["said"].main, wmVScroll, scroll, 0)
			w.AppendText("said", "one more line\r\nand another\r\nand a third\r\n")
		})
	}
	add(scrollToTop)
	if first := firstVisible(); first != 0 {
		t.Errorf("a log scrolled to its top shows line %d first after more lines came, want it left at 0", first)
	}
	add(scrollToBottom)
	followed := firstVisible()
	if followed == 0 {
		t.Fatal("a log at its end did not follow the lines that came: it still shows its first line")
	}
	add(scrollToBottom)
	if again := firstVisible(); again <= followed {
		t.Errorf("a log at its end showed line %d first, then %d after three more lines: it did not follow", followed, again)
	}
	var text string
	opened.do(func() { text = opened.window().api.windowText(opened.window().byID["said"].main) })
	if got := strings.Count(text, "one more line"); got != 3 {
		t.Errorf("the log holds what was added %d times, want 3", got)
	}
}

func TestCtrlTabTurnsTheFormsTabs(t *testing.T) {
	opened := openTestWindow(t, DemoSpec{Screen: "new"})
	opened.settle()
	expectSaid(t, opened.texts(), "Image name")
	opened.do(func() {
		if !opened.window().turnTab(false) {
			t.Error("the form has no tabs to turn")
		}
	})
	opened.settle()
	said := opened.texts()
	expectSaid(t, said, "User name", "Passwordless sudo")
	if slices.Contains(said, "Image name") {
		t.Errorf("the first tab's question is still shown beside the second's: %q", said)
	}
	opened.do(func() { opened.window().turnTab(true) })
	opened.settle()
	expectSaid(t, opened.texts(), "Image name")
	var tab string
	opened.do(func() { tab = opened.controller.form.tab })
	if tab != "Image" {
		t.Errorf("the Controller thinks the form is on the tab %q", tab)
	}
}

func TestEscPressesThePagesCancel(t *testing.T) {
	opened := openTestWindow(t, DemoSpec{Screen: "new"})
	opened.settle()
	opened.do(func() {
		w := opened.window()
		if !w.keyDown(vkEscape) {
			t.Error("Esc was passed on to the control with the keyboard")
		}
	})
	opened.settle()
	expectSaid(t, opened.texts(), "Your images")
}

// TestProceduresAreFoundFromAnyGoroutine: a job's goroutine posts to the
// window while the window's thread calls Windows, and both look a procedure
// up. The table they share had no lock, and a build could end the program
// with "concurrent map read and map write", as CI's Windows job once did.
func TestProceduresAreFoundFromAnyGoroutine(t *testing.T) {
	loaded, err := loadAPI()
	if err != nil {
		t.Fatal(err)
	}
	var finders sync.WaitGroup
	for finder := range 8 {
		finders.Add(1)
		go func() {
			defer finders.Done()
			for i := range 500 {
				// Names no Windows has, new ones each time, so that every
				// lookup writes the table, among lookups of one it has.
				if loaded.find("user32", "NoSuchProcedure"+string(rune('A'+finder))+string(rune('a'+i%26))+string(rune('a'+i/26%26))) != nil {
					t.Error("user32 has a procedure of a made-up name")
				}
				if loaded.find("user32", "PostMessageW") == nil {
					t.Error("user32 has no PostMessageW")
				}
			}
		}()
	}
	finders.Wait()
}
