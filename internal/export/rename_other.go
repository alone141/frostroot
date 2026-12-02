//go:build !windows

package export

// isCrossVolumeRename reports false: off Windows, a rename across
// filesystems fails with EXDEV, which crossesFilesystems checks itself.
func isCrossVolumeRename(error) bool {
	return false
}
