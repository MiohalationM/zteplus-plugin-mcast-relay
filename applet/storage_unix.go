//go:build linux || darwin

package applet

import (
	"errors"
	"os"
	"syscall"
)

func checkSpace(dir string, size int) error {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return err
	}
	reserve := uint64(2621440)
	if os.Getenv("RPKG_STORAGE_TIER") == "usb" {
		reserve = 64 << 20
	}
	// Keep room for the entire new file alongside its predecessor and for
	// metadata, including on filesystems with large allocation units.
	block := uint64(s.Bsize)
	if block == 0 || uint64(s.Bavail)*block < reserve+uint64(size)+2*block {
		return errors.New("存储空间不足")
	}
	return nil
}
