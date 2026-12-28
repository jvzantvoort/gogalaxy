//go:build unix

package file

import (
	"errors"
	"os"
	"syscall"
)

// openLock opens the directory itself: that works for every user who can
// read it, and leaves no lock file behind.
func openLock(root string) (*os.File, error) { return os.Open(root) }

func tryLock(f *os.File, exclusive bool) error {
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB) //nolint:gosec // a file descriptor fits
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return errLocked
	}
	return err
}

func unlock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:gosec // see above
}
