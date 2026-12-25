//go:build windows

package services

import (
	"syscall"
	"unsafe"
)

// drive_network_windows.go — real drive-type detection for the library watcher.
//
// Guessing from the drive letter is wrong: G: is a local disk on this machine
// while Z: is a mapped share. Windows knows the difference, so ask it.

// DRIVE_REMOTE from winbase.h — the drive is a network drive.
const driveRemote = 2

var procGetDriveType = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDriveTypeW")

// isNetworkDrive reports whether a drive letter (e.g. "G:") is a network drive.
//
// Unknown or unqueryable drives are treated as network so the watcher falls back
// to the sweep rather than claiming to watch a path it cannot actually see.
func isNetworkDrive(letter string) bool {
	if len(letter) < 2 {
		return true
	}
	root, err := syscall.UTF16PtrFromString(letter + `\`)
	if err != nil {
		return true
	}
	ret, _, _ := procGetDriveType.Call(uintptr(unsafe.Pointer(root)))
	switch ret {
	case driveRemote:
		return true
	case 0, 1: // DRIVE_UNKNOWN, DRIVE_NO_ROOT_DIR — not a usable local drive
		return true
	default:
		return false
	}
}
