//go:build !windows

package engine

// DiskFree is only implemented on Windows for now.
func DiskFree(path string) (drive string, free, total uint64) { return "", 0, 0 }
