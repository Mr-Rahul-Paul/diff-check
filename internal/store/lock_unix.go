//go:build unix

package store

import (
	"os"
	"path/filepath"
	"syscall"
)

// lockFile keeps other Diffdeck windows from saving at the same time. Without a lock, saving
// still works: the file itself is always replaced as a whole.
func lockFile(path string) (unlock func()) {
	if !filepath.IsAbs(path) || os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return func() {}
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX) != nil {
		_ = f.Close()
		return func() {}
	}
	return func() { _ = f.Close() } // closing releases the lock
}
