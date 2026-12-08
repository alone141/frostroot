//go:build windows

package cli

import "syscall"

// Where Windows keeps the user's choice of a browser for http addresses,
// readable without elevation.
const (
	urlChoiceKeyPath   = `Software\Microsoft\Windows\Shell\Associations\UrlAssociations\http\UserChoice`
	urlChoiceValueName = "ProgId"
)

// maxProgIDBytes bounds the ProgId read: Windows allows a ProgId of 39
// characters, and a browser's suffix stays well inside 128.
const maxProgIDBytes = 2 * 128

// defaultBrowserProgID returns the ProgId of the user's default browser
// for http addresses, such as MSEdgeHTM or ChromeHTML, or "" when the
// registry does not say.
func defaultBrowserProgID() string {
	progID, err := registryString(syscall.HKEY_CURRENT_USER, "HKCU", urlChoiceKeyPath, urlChoiceValueName, maxProgIDBytes)
	if err != nil {
		return "" // no choice recorded: the first browser found is used
	}
	return progID
}
