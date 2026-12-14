//go:build !windows

package cli

import "errors"

// recycleFolder is Windows' alone: there is no Recycle Bin to move a
// folder to anywhere else, and frostroot deletes no image outright.
func recycleFolder(string) error {
	return errors.New("only Windows has a Recycle Bin frostroot moves an image to")
}
