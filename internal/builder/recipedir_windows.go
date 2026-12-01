//go:build windows

package builder

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// recipeDirLocking says that HoldRecipeDir holds anything here: vendor
// runs on Windows, and two of it in one recipe directory would interleave
// their reads of the lock as on Linux.
const recipeDirLocking = true

// holdRootFallsBackToWorkRoot says that a hold root that cannot be
// prepared is an error here: the work root is a Linux build's, and
// nothing under it is ever made on Windows.
const holdRootFallsBackToWorkRoot = false

// defaultHoldRoot returns %LOCALAPPDATA%\frostroot, which is the user's own
// and on the machine's own disk, as getenv reads it. An unset or relative
// LOCALAPPDATA is an error the user can fix, not a hold somewhere else.
func defaultHoldRoot(getenv func(string) string, _ int) (string, error) {
	localAppData := getenv("LOCALAPPDATA")
	if !filepath.IsAbs(localAppData) {
		return "", fmt.Errorf("%w: LOCALAPPDATA is %q, not an absolute path; frostroot holds the recipe directory under it", ErrBadWorkRoot, localAppData)
	}
	return filepath.Join(localAppData, "frostroot"), nil
}

// lockFileEx is kernel32.dll's LockFileEx, which the syscall package does
// not name. kernel32.dll is one of Windows' known DLLs, which are loaded
// from the system directory whatever the name says.
var lockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

// LockFileEx's flags, and the error it returns for a range another handle
// has locked.
const (
	lockfileFailImmediately = 0x00000001
	lockfileExclusiveLock   = 0x00000002
	errorLockViolation      = syscall.Errno(33)
)

// holdLockOffset is where the one byte LockFileEx locks lies. A lock on
// Windows keeps every other handle from reading the range it covers, and
// the next run reads the holder line at the start of the file to name the
// run it waits for; so the lock covers a byte far past any line, which a
// file need not reach to be locked there.
const holdLockOffset = 1 << 62

// lockExclusive opens the file at path, creating it, and takes an exclusive
// lock on one byte of it without waiting. held is false, with no error,
// when another open handle holds it already. The lock goes when the file is
// closed or the process ends, however it ends.
func lockExclusive(path string) (file *os.File, held bool, err error) {
	file, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, false, err
	}
	connection, err := file.SyscallConn()
	if err != nil {
		_ = file.Close() // failing already; that error is the one returned
		return nil, false, err
	}
	var lockErr error
	if err := connection.Control(func(handle uintptr) {
		overlapped := syscall.Overlapped{Offset: uint32(holdLockOffset & 0xffffffff), OffsetHigh: uint32(holdLockOffset >> 32)}
		succeeded, _, callErr := lockFileEx.Call(handle, lockfileExclusiveLock|lockfileFailImmediately, 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
		if succeeded == 0 {
			lockErr = callErr
		}
	}); err != nil {
		lockErr = err
	}
	if lockErr != nil {
		_ = file.Close() // not ours to write; nothing written
		if errors.Is(lockErr, errorLockViolation) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("LockFileEx: %w", lockErr)
	}
	return file, true, nil
}

// directoryIdentity returns the volume serial number and file index of the
// directory at path, Windows' device and inode numbers, which no two
// directories share at one time: C:\Proj and c:\proj are one directory and
// get one identity. It returns false when the directory cannot be opened.
func directoryIdentity(path string) (string, bool) {
	pathPointer, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return "", false
	}
	// No access asked: only the directory's metadata is read, and
	// FILE_FLAG_BACKUP_SEMANTICS is what lets CreateFile open a directory.
	handle, err := syscall.CreateFile(pathPointer, 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", false
	}
	defer func() { _ = syscall.CloseHandle(handle) }() // opened to read metadata only
	var information syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(handle, &information); err != nil {
		return "", false
	}
	if information.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return "", false
	}
	fileIndex := uint64(information.FileIndexHigh)<<32 | uint64(information.FileIndexLow)
	return fmt.Sprintf("volume %d index %d", information.VolumeSerialNumber, fileIndex), true
}
