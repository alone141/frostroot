//go:build windows

package wingui

import (
	"strings"
	"syscall"
	"unsafe"
)

// guid is a GUID as Windows lays it out.
type guid struct {
	data1 uint32
	data2 uint16
	data3 uint16
	data4 [8]byte
}

// The COM classes and interfaces of Windows' own file dialogs.
var (
	classFileOpenDialog = guid{0xDC1C5A9C, 0xE88A, 0x4DDE, [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	classFileSaveDialog = guid{0xC0B4E2F3, 0xBA21, 0x4773, [8]byte{0x8D, 0xBA, 0x33, 0x5E, 0xC9, 0x46, 0xEB, 0x8B}}
	idFileOpenDialog    = guid{0xD57C7288, 0xD4AD, 0x4768, [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
	idFileSaveDialog    = guid{0x84BCCD23, 0x5FDE, 0x4CDB, [8]byte{0xAE, 0xA4, 0xAF, 0x64, 0xB8, 0x3D, 0x78, 0xAB}}
)

// The methods of IFileDialog and IShellItem the window calls, by their
// place in the interface, and the options and names it passes them.
const (
	methodRelease        = 2
	methodShow           = 3
	methodSetFileTypes   = 4
	methodSetOptions     = 9
	methodGetOptions     = 10
	methodSetFileName    = 15
	methodSetTitle       = 17
	methodGetResult      = 20
	methodGetDisplayName = 5

	dialogOverwritePrompt = 0x00000002 // FOS_OVERWRITEPROMPT
	dialogPickFolders     = 0x00000020 // FOS_PICKFOLDERS
	dialogFileSystem      = 0x00000040 // FOS_FORCEFILESYSTEM
	dialogPathMustExist   = 0x00000800 // FOS_PATHMUSTEXIST
	dialogFileMustExist   = 0x00001000 // FOS_FILEMUSTEXIST

	nameFileSystemPath = 0x80058000 // SIGDN_FILESYSPATH
	inProcessServer    = 0x1        // CLSCTX_INPROC_SERVER
)

// comObject is a COM object: a pointer to the table of its methods.
type comObject struct {
	methods *[32]uintptr
}

// filterSpec is COMDLG_FILTERSPEC: a kind of file and the names it has.
type filterSpec struct {
	name    *uint16
	pattern *uint16
}

// invoke calls a method of a COM object and reports whether it succeeded.
// Its arguments may be pointers, as api.call's may.
//
//go:uintptrescapes
func invoke(object *comObject, method int, args ...uintptr) bool {
	all := append([]uintptr{uintptr(unsafe.Pointer(object))}, args...)
	result, _, _ := syscall.SyscallN(object.methods[method], all...)
	return int32(result) >= 0
}

// fileDialog shows one of Windows' file dialogs over the window and
// returns the path chosen; ok is false when the person backed out, or the
// dialog could not be shown.
func (w *window) fileDialog(class, id *guid, title string, options uintptr, types []FileType, name string) (path string, ok bool) {
	var dialog *comObject
	created := w.api.call("ole32", "CoCreateInstance", uintptr(unsafe.Pointer(class)), 0, inProcessServer, uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(&dialog)))
	if int32(created) < 0 || dialog == nil {
		return "", false
	}
	defer invoke(dialog, methodRelease)
	var current uint32
	invoke(dialog, methodGetOptions, uintptr(unsafe.Pointer(&current)))
	invoke(dialog, methodSetOptions, uintptr(current)|options|dialogFileSystem)
	invoke(dialog, methodSetTitle, uintptr(unsafe.Pointer(utf16(title))))
	if len(types) > 0 {
		specs := make([]filterSpec, 0, len(types))
		for _, kind := range types {
			specs = append(specs, filterSpec{name: utf16(kind.Name + " (" + strings.Join(kind.Patterns, ", ") + ")"), pattern: utf16(strings.Join(kind.Patterns, ";"))})
		}
		invoke(dialog, methodSetFileTypes, uintptr(len(specs)), uintptr(unsafe.Pointer(&specs[0])))
	}
	if name != "" {
		invoke(dialog, methodSetFileName, uintptr(unsafe.Pointer(utf16(name))))
	}
	if !invoke(dialog, methodShow, w.handle) {
		return "", false // backed out
	}
	var chosen *comObject
	if !invoke(dialog, methodGetResult, uintptr(unsafe.Pointer(&chosen))) || chosen == nil {
		return "", false
	}
	defer invoke(chosen, methodRelease)
	var text *uint16
	if !invoke(chosen, methodGetDisplayName, nameFileSystemPath, uintptr(unsafe.Pointer(&text))) || text == nil {
		return "", false
	}
	defer w.api.call("ole32", "CoTaskMemFree", uintptr(unsafe.Pointer(text)))
	return stringAt(text), true
}

// PickFolder implements Host with Windows' folder dialog.
func (w *window) PickFolder(title string) (string, bool) {
	return w.fileDialog(&classFileOpenDialog, &idFileOpenDialog, title, dialogPickFolders|dialogPathMustExist, nil, "")
}

// PickFile implements Host with Windows' open dialog.
func (w *window) PickFile(title string, types []FileType) (string, bool) {
	return w.fileDialog(&classFileOpenDialog, &idFileOpenDialog, title, dialogFileMustExist|dialogPathMustExist, types, "")
}

// SaveFile implements Host with Windows' save dialog, which asks before a
// file is written over.
func (w *window) SaveFile(title, name string) (string, bool) {
	return w.fileDialog(&classFileSaveDialog, &idFileSaveDialog, title, dialogOverwritePrompt|dialogPathMustExist,
		[]FileType{{Name: "Logs", Patterns: []string{"*.log"}}, {Name: "All files", Patterns: []string{"*.*"}}}, name)
}
