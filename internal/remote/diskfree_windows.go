//go:build windows

package remote

import (
	"syscall"
	"unsafe"
)

// getDiskFreeSpaceEx is kernel32.dll's GetDiskFreeSpaceExW, which the
// syscall package does not name. kernel32.dll is one of Windows' known
// DLLs, which are loaded from the system directory whatever the name says.
var getDiskFreeSpaceEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

// diskFreeBytes returns the bytes this user may still write on the volume
// that holds dir, quotas counted.
func diskFreeBytes(dir string) (int64, error) {
	dirPointer, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var freeToCaller uint64
	succeeded, _, callErr := getDiskFreeSpaceEx.Call(uintptr(unsafe.Pointer(dirPointer)), uintptr(unsafe.Pointer(&freeToCaller)), 0, 0)
	if succeeded == 0 {
		return 0, callErr
	}
	return int64(freeToCaller), nil
}
