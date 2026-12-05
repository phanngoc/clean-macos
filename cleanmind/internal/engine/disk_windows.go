package engine

import (
	"path/filepath"
	"syscall"
	"unsafe"
)

var getDiskFreeSpaceEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

// DiskFree returns the drive of path with the bytes available to the user and its size.
func DiskFree(path string) (drive string, free, total uint64) {
	drive = filepath.VolumeName(path)
	if drive == "" {
		return "", 0, 0
	}
	root, err := syscall.UTF16PtrFromString(drive + `\`)
	if err != nil {
		return drive, 0, 0
	}
	var available, size, totalFree uint64
	ok, _, _ := getDiskFreeSpaceEx.Call(
		uintptr(unsafe.Pointer(root)),
		uintptr(unsafe.Pointer(&available)),
		uintptr(unsafe.Pointer(&size)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if ok == 0 {
		return drive, 0, 0
	}
	return drive, available, size
}
