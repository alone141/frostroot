package wingui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScaled(t *testing.T) {
	cases := []struct{ value, dpi, want int }{
		{16, 96, 16}, {16, 144, 24}, {16, 120, 20}, {10, 144, 15}, {1, 144, 2}, {7, 120, 9}, {290, 192, 580},
	}
	for _, test := range cases {
		if got := scaled(test.value, test.dpi); got != test.want {
			t.Errorf("scaled(%d, %d) = %d, want %d", test.value, test.dpi, got, test.want)
		}
	}
}

func TestPlacementIsKeptAndReadBack(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "frostroot")
	want := Placement{X: -1200, Y: 40, Width: 1100, Height: 800, Maximized: true, DPI: 120}
	if err := savePlacement(dataDir, want); err != nil {
		t.Fatal(err)
	}
	got, ok := loadPlacement(dataDir)
	if !ok || got != want {
		t.Errorf("loadPlacement = %+v, %v; want %+v", got, ok, want)
	}
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != placementFile {
		t.Errorf("the data directory holds %v, want %s alone: no temporary file left", entries, placementFile)
	}
}

func TestPlacementThatNoWindowCanTakeIsNotUsed(t *testing.T) {
	cases := map[string]string{
		"not JSON":          "where the window was",
		"too small":         `{"x":0,"y":0,"width":200,"height":100,"dpi":96}`,
		"no DPI":            `{"x":0,"y":0,"width":1000,"height":700}`,
		"larger than any":   `{"x":0,"y":0,"width":90000,"height":700,"dpi":96}`,
		"small for its DPI": `{"x":0,"y":0,"width":800,"height":600,"dpi":192}`,
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			dataDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dataDir, placementFile), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			if got, ok := loadPlacement(dataDir); ok {
				t.Errorf("loadPlacement took %+v", got)
			}
		})
	}
	if _, ok := loadPlacement(t.TempDir()); ok {
		t.Error("loadPlacement found a placement in an empty directory")
	}
	if err := savePlacement(t.TempDir(), Placement{Width: 10, Height: 10, DPI: 96}); err != nil {
		t.Errorf("a placement no window can take is not kept, and that is no error: %v", err)
	}
}

func TestPlacementForAnotherDPI(t *testing.T) {
	placed := Placement{X: 10, Y: 20, Width: 1000, Height: 720, DPI: 96}
	if got, want := placed.forDPI(144), (Placement{X: 10, Y: 20, Width: 1500, Height: 1080, DPI: 144}); got != want {
		t.Errorf("forDPI(144) = %+v, want %+v", got, want)
	}
	if got := placed.forDPI(96); got != placed {
		t.Errorf("forDPI of its own DPI = %+v", got)
	}
}

func TestInstanceKeyIsTheDataDirectorysAsWindowsComparesPaths(t *testing.T) {
	one := instanceKey(filepath.Join("C:", "Users", "You", "AppData", "Local", "frostroot"))
	if same := instanceKey(filepath.Join("c:", "users", "you", "appdata", "local", "frostroot", ".")); same != one {
		t.Errorf("the same directory in another case has the key %s, want %s", same, one)
	}
	if other := instanceKey(filepath.Join("C:", "Users", "Other", "AppData", "Local", "frostroot")); other == one {
		t.Error("two data directories share a key")
	}
	if len(one) != 16 {
		t.Errorf("the key is %q, want 16 hex digits", one)
	}
}

func TestIconIsTheMark(t *testing.T) {
	const size = 32
	pixels := iconPixels(size)
	if len(pixels) != size*size*4 {
		t.Fatalf("the icon holds %d bytes, want %d", len(pixels), size*size*4)
	}
	at := func(x, y int) [4]byte {
		return [4]byte(pixels[(y*size+x)*4 : (y*size+x)*4+4])
	}
	if corner := at(0, 0); corner[3] != 0 {
		t.Errorf("the corner is %v, want it clear", corner)
	}
	if center := at(size/2, size/2); center != [4]byte{0x8F, 0x4F, 0x1B, 0xFF} {
		t.Errorf("the center is %v, want the slash's deep blue", center)
	}
	if beside := at(size/2+8, size/2); beside != [4]byte{0xFA, 0xE6, 0xBF, 0xFF} {
		t.Errorf("beside the slash the pixel is %v, want the hexagon's ice", beside)
	}
	// A rim of a darker blue keeps the pale hexagon seen on a white title
	// bar: just inside the top corner is all rim.
	if rim := at(size/2, 1); rim != [4]byte{0xC4, 0x8A, 0x3E, 0xFF} {
		t.Errorf("just inside the top corner the pixel is %v, want the rim's blue", rim)
	}
	// The hexagon stands on a corner, so the middle of the top row is
	// partly covered and the rows' ends are clear.
	if top := at(size/2, 0); top[3] == 0 {
		t.Errorf("the top corner is %v, want some of the hexagon", top)
	}
	if side := at(0, size/2); side[3] != 0 {
		t.Errorf("the left edge is %v, want it clear: the hexagon is narrower than it is high", side)
	}
}

func TestWindowTitle(t *testing.T) {
	if got := windowTitle(Page{}); got != "frostroot" {
		t.Errorf("home's title is %q", got)
	}
	if got := windowTitle(Page{Title: "New image"}); got != "New image – frostroot" {
		t.Errorf("a screen's title is %q", got)
	}
}
