package wingui

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// baseDPI is the DPI every size in this package is written for: Windows'
// 100%.
const baseDPI = 96

// The window's size when it has none remembered, and the smallest it
// takes, at 100%.
const (
	defaultWidth  = 1000
	defaultHeight = 720
	minimumWidth  = 780
	minimumHeight = 560
)

// placementFile is the file under the data directory that keeps the
// window's size and position.
const placementFile = "window.json"

// Placement is where the window was when it was last closed, in the
// pixels of the monitor it was on.
type Placement struct {
	X         int  `json:"x"`
	Y         int  `json:"y"`
	Width     int  `json:"width"`
	Height    int  `json:"height"`
	Maximized bool `json:"maximized"`
	// DPI is the DPI of that monitor, so that the size is scaled when the
	// window opens on another.
	DPI int `json:"dpi"`
}

// scaled returns a size written for 100% as it is at dpi, rounded.
func scaled(value, dpi int) int {
	return (value*dpi + baseDPI/2) / baseDPI
}

// usable reports whether the placement is one a window can take: a size no
// smaller than the smallest the window takes at its DPI, and no larger
// than any desktop is.
func (p Placement) usable() bool {
	if p.DPI < baseDPI || p.DPI > 960 {
		return false
	}
	return p.Width >= scaled(minimumWidth, p.DPI) && p.Height >= scaled(minimumHeight, p.DPI) && p.Width <= 32767 && p.Height <= 32767
}

// forDPI returns the placement with its size as it is at dpi.
func (p Placement) forDPI(dpi int) Placement {
	if p.DPI == dpi || p.DPI == 0 {
		return p
	}
	p.Width, p.Height, p.DPI = p.Width*dpi/p.DPI, p.Height*dpi/p.DPI, dpi
	return p
}

// loadPlacement reads the placement kept in dataDir; ok is false when
// there is none, or it is not one a window can take.
func loadPlacement(dataDir string) (placement Placement, ok bool) {
	if dataDir == "" {
		return Placement{}, false
	}
	content, err := os.ReadFile(filepath.Join(dataDir, placementFile))
	if err != nil {
		return Placement{}, false
	}
	if json.Unmarshal(content, &placement) != nil || !placement.usable() {
		return Placement{}, false // a file that is not a placement is no placement
	}
	return placement, true
}

// savePlacement keeps the placement in dataDir: written to a temporary
// file beside it, then renamed, and never chmodded.
func savePlacement(dataDir string, placement Placement) (err error) {
	if dataDir == "" || !placement.usable() {
		return nil
	}
	content, err := json.MarshalIndent(placement, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(dataDir, "."+placementFile+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			// Best effort: writing has already failed, and that error is the
			// one returned.
			_ = temporary.Close()
			_ = os.Remove(temporary.Name())
		}
	}()
	if _, err = temporary.Write(append(content, '\n')); err != nil {
		return err
	}
	if err = temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), filepath.Join(dataDir, placementFile))
}

// instanceKey names what one window at a time is kept for: the data
// directory, as Windows compares paths. Two frostroots that keep their
// images in the same place are one program; a test's, in a directory of
// its own, is another.
func instanceKey(dataDir string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(dataDir))))
	return hex.EncodeToString(sum[:8])
}

// windowTitle is what the title bar says: the screen, and the program.
func windowTitle(page Page) string {
	if page.Title == "" {
		return "frostroot"
	}
	return page.Title + " – frostroot"
}

// buttonText is a button's label as Windows draws it: an ampersand before
// the letter Alt presses it with, as the label has it.
func plainLabel(label string) string {
	return strings.ReplaceAll(label, "&", "")
}
