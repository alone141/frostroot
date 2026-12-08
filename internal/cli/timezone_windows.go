//go:build windows

package cli

import (
	"fmt"
	"syscall"
	"unsafe"
)

// Where Windows keeps the name of its timezone, readable without
// elevation.
const (
	timezoneKeyPath   = `SYSTEM\CurrentControlSet\Control\TimeZoneInformation`
	timezoneValueName = "TimeZoneKeyName"
)

// maxTimezoneNameBytes bounds the value read: a Windows zone's key name
// is at most 128 UTF-16 characters, as TIME_ZONE_INFORMATION's key name
// field is.
const maxTimezoneNameBytes = 2 * 128

// windowsTimezoneName returns the name of this Windows machine's timezone,
// such as "Turkey Standard Time", from the registry.
func windowsTimezoneName() (string, error) {
	return registryString(syscall.HKEY_LOCAL_MACHINE, "HKLM", timezoneKeyPath, timezoneValueName, maxTimezoneNameBytes)
}

// registryString reads the string valueName of the key at keyPath under
// root, which rootName names in errors, with at most maxBytes of UTF-16,
// with the standard library's syscall package: golang.org/x/sys is only an
// indirect dependency, and these few reads do not make it worth a direct
// one.
func registryString(root syscall.Handle, rootName, keyPath, valueName string, maxBytes int) (string, error) {
	keyPointer, err := syscall.UTF16PtrFromString(keyPath)
	if err != nil {
		return "", err
	}
	valuePointer, err := syscall.UTF16PtrFromString(valueName)
	if err != nil {
		return "", err
	}
	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(root, keyPointer, 0, syscall.KEY_QUERY_VALUE, &key); err != nil {
		return "", fmt.Errorf("opening %s\\%s: %w", rootName, keyPath, err)
	}
	defer func() { _ = syscall.RegCloseKey(key) }() // read-only: closing cannot lose data
	buffer := make([]uint16, maxBytes/2+1)
	size := uint32(maxBytes)
	var valueType uint32
	err = syscall.RegQueryValueEx(key, valuePointer, nil, &valueType, (*byte)(unsafe.Pointer(&buffer[0])), &size)
	if err != nil {
		return "", fmt.Errorf("reading %s of %s\\%s: %w", valueName, rootName, keyPath, err)
	}
	if valueType != syscall.REG_SZ {
		return "", fmt.Errorf("%s of %s\\%s is of registry type %d, not a string", valueName, rootName, keyPath, valueType)
	}
	return syscall.UTF16ToString(buffer[:size/2]), nil
}
