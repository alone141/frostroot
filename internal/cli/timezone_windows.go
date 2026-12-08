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
// such as "Turkey Standard Time", from the registry, with the standard
// library's syscall package: golang.org/x/sys is only an indirect
// dependency, and this one read does not make it worth a direct one.
func windowsTimezoneName() (string, error) {
	keyPath, err := syscall.UTF16PtrFromString(timezoneKeyPath)
	if err != nil {
		return "", err
	}
	valueName, err := syscall.UTF16PtrFromString(timezoneValueName)
	if err != nil {
		return "", err
	}
	var key syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_LOCAL_MACHINE, keyPath, 0, syscall.KEY_QUERY_VALUE, &key); err != nil {
		return "", fmt.Errorf("opening HKLM\\%s: %w", timezoneKeyPath, err)
	}
	defer func() { _ = syscall.RegCloseKey(key) }() // read-only: closing cannot lose data
	buffer := make([]uint16, maxTimezoneNameBytes/2+1)
	size := uint32(maxTimezoneNameBytes)
	var valueType uint32
	err = syscall.RegQueryValueEx(key, valueName, nil, &valueType, (*byte)(unsafe.Pointer(&buffer[0])), &size)
	if err != nil {
		return "", fmt.Errorf("reading %s of HKLM\\%s: %w", timezoneValueName, timezoneKeyPath, err)
	}
	if valueType != syscall.REG_SZ {
		return "", fmt.Errorf("%s of HKLM\\%s is of registry type %d, not a string", timezoneValueName, timezoneKeyPath, valueType)
	}
	return syscall.UTF16ToString(buffer[:size/2]), nil
}
