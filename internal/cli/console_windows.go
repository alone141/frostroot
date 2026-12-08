//go:build windows

package cli

import (
	"fmt"
	"path/filepath"
	"syscall"
	"unsafe"
)

// loadLibrarySearchSystem32 is LoadLibraryExW's LOAD_LIBRARY_SEARCH_SYSTEM32:
// the libraries the loaded one needs come from the system directory alone.
const loadLibrarySearchSystem32 = 0x00000800

// messageBoxIconError and messageBoxOK are MessageBoxW's MB_ICONERROR and
// MB_OK: one button, and the error icon.
const (
	messageBoxOK        = 0x00000000
	messageBoxIconError = 0x00000010
)

// consoleProcessListSize is how many process IDs GetConsoleProcessList is
// given room for; it returns the count whatever the room.
const consoleProcessListSize = 16

// windowsConsole is console answered by kernel32 and user32.
type windowsConsole struct{}

// ProcessCount implements console with GetConsoleProcessList: how many
// processes are attached to this process's console, 0 when it has none.
func (windowsConsole) ProcessCount() int {
	kernel32, err := syscall.LoadDLL("kernel32.dll")
	if err != nil {
		return 0
	}
	getConsoleProcessList, err := kernel32.FindProc("GetConsoleProcessList")
	if err != nil {
		return 0
	}
	ids := make([]uint32, consoleProcessListSize)
	count, _, _ := getConsoleProcessList.Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids))) // 0 is the failure, and says it
	return int(count)
}

// Free implements console with FreeConsole: the console window Explorer
// made for this process closes, once no other process holds it.
func (windowsConsole) Free() error {
	kernel32, err := syscall.LoadDLL("kernel32.dll")
	if err != nil {
		return err
	}
	freeConsole, err := kernel32.FindProc("FreeConsole")
	if err != nil {
		return err
	}
	if succeeded, _, callErr := freeConsole.Call(); succeeded == 0 {
		return fmt.Errorf("FreeConsole: %w", callErr)
	}
	return nil
}

// ShowMessage implements console with MessageBoxW, from user32.dll loaded
// by its full path in the system directory.
func (windowsConsole) ShowMessage(title, text string) error {
	user32, err := loadSystemLibrary("user32.dll")
	if err != nil {
		return err
	}
	messageBox, err := user32.FindProc("MessageBoxW")
	if err != nil {
		return err
	}
	titlePointer, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return err
	}
	textPointer, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return err
	}
	if pressed, _, callErr := messageBox.Call(0, uintptr(unsafe.Pointer(textPointer)), uintptr(unsafe.Pointer(titlePointer)), messageBoxOK|messageBoxIconError); pressed == 0 {
		return fmt.Errorf("MessageBoxW: %w", callErr)
	}
	return nil
}

// loadSystemLibrary loads name by its full path in the system directory,
// never by bare name, and the libraries it needs from there too: a library
// planted beside frostroot.exe, in a Downloads folder, must not be what
// runs.
func loadSystemLibrary(name string) (*syscall.DLL, error) {
	// kernel32.dll is one of Windows' known DLLs, which are loaded from the
	// system directory whatever the name says.
	kernel32, err := syscall.LoadDLL("kernel32.dll")
	if err != nil {
		return nil, fmt.Errorf("loading kernel32.dll: %w", err)
	}
	getSystemDirectory, err := kernel32.FindProc("GetSystemDirectoryW")
	if err != nil {
		return nil, fmt.Errorf("finding GetSystemDirectoryW: %w", err)
	}
	buffer := make([]uint16, syscall.MAX_PATH+1)
	length, _, callErr := getSystemDirectory.Call(uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	if length == 0 || length >= uintptr(len(buffer)) {
		return nil, fmt.Errorf("GetSystemDirectoryW: %w", callErr)
	}
	path := filepath.Join(syscall.UTF16ToString(buffer[:length]), name)
	loadLibraryEx, err := kernel32.FindProc("LoadLibraryExW")
	if err != nil {
		return nil, fmt.Errorf("finding LoadLibraryExW: %w", err)
	}
	pathPointer, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, _, callErr := loadLibraryEx.Call(uintptr(unsafe.Pointer(pathPointer)), 0, loadLibrarySearchSystem32)
	if handle == 0 {
		return nil, fmt.Errorf("loading %s: %w", path, callErr)
	}
	return &syscall.DLL{Name: path, Handle: syscall.Handle(handle)}, nil
}

// systemConsole returns this process's console.
func systemConsole() console { return windowsConsole{} }
