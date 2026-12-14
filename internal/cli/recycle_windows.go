//go:build windows

package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// SHFileOperationW's operation and flags: delete, to the Recycle Bin
// (FOF_ALLOWUNDO), without asking first, since the window already asked,
// with no progress window and no error dialog, which come back as the
// result instead.
const (
	foDelete          = 0x0003
	fofSilent         = 0x0004
	fofNoConfirmation = 0x0010
	fofAllowUndo      = 0x0040
	fofNoErrorUI      = 0x0400
	// fofWantNukeWarning asks before a file is deleted outright because
	// the Recycle Bin cannot take it, which FOF_NOCONFIRMATION would
	// otherwise let happen without a word.
	fofWantNukeWarning = 0x4000
)

// shFileOpStruct is SHFILEOPSTRUCTW as 64-bit Windows lays it out, with
// natural alignment.
type shFileOpStruct struct {
	window               uintptr
	function             uint32
	from                 *uint16
	to                   *uint16
	flags                uint16
	anyOperationsAborted int32
	nameMappings         uintptr
	progressTitle        *uint16
}

// recycleFolder moves dir, an absolute path, and everything in it to the
// Recycle Bin with shell32's SHFileOperationW, as Explorer's Delete does.
// Should the Recycle Bin not take it, Windows asks before deleting it
// outright.
func recycleFolder(dir string) error {
	return recycleFolderWith(dir, fofWantNukeWarning)
}

// recycleFolderWith is recycleFolder with extra flags; a test passes none,
// so that nothing it does can open a dialog.
func recycleFolderWith(dir string, extraFlags uint16) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return fmt.Errorf("%s is not a clean absolute path", dir)
	}
	shell32, err := loadSystemLibrary("shell32.dll")
	if err != nil {
		return err
	}
	defer func() { _ = shell32.Release() }() // nothing is left to lose
	operation, err := shell32.FindProc("SHFileOperationW")
	if err != nil {
		return fmt.Errorf("finding SHFileOperationW: %w", err)
	}
	// pFrom is a list of names, each ended by a NUL, and the list by
	// another: UTF16FromString ends the one name, and refuses one that
	// holds a NUL.
	from, err := syscall.UTF16FromString(dir)
	if err != nil {
		return err
	}
	from = append(from, 0)
	request := shFileOpStruct{
		function: foDelete,
		from:     &from[0],
		flags:    fofAllowUndo | fofNoConfirmation | fofSilent | fofNoErrorUI | extraFlags,
	}
	result, _, _ := operation.Call(uintptr(unsafe.Pointer(&request)))
	if result != 0 {
		return fmt.Errorf("the shell answered %#x", result)
	}
	if request.anyOperationsAborted != 0 {
		return errors.New("it was stopped before it was done")
	}
	if _, err := os.Stat(dir); err == nil {
		return errors.New("the folder is still there")
	}
	return nil
}
