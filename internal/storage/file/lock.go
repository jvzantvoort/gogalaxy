package file

import (
	"errors"
	"log/slog"
	"os"

	"github.com/jvzantvoort/gogalaxy/internal/storage"
)

// errLocked is returned by tryLock when another process holds the lock.
var errLocked = errors.New("locked")

// dirLock keeps a restore from replacing data that another process uses:
// every open store holds a shared lock, a restore needs the exclusive one.
type dirLock struct{ f *os.File }

func newDirLock(root string) (*dirLock, error) {
	f, err := openLock(root)
	if err == nil {
		err = tryLock(f, false)
	}
	if errors.Is(err, errLocked) {
		f.Close()
		return nil, errors.New("a restore is in progress")
	}
	if err != nil {
		// Some network file systems have no locks; only restore needs them.
		slog.Debug("file storage: cannot lock the data directory", "error", err)
	}
	return &dirLock{f: f}, nil
}

// exclusive upgrades the lock. The returned function reverts that.
func (l *dirLock) exclusive() (func(), error) {
	_ = unlock(l.f)
	err := tryLock(l.f, true)
	if err != nil {
		_ = tryLock(l.f, false)
	}
	if errors.Is(err, errLocked) {
		return nil, storage.ErrInUse
	}
	if err != nil {
		return nil, err
	}
	return func() {
		_ = unlock(l.f)
		_ = tryLock(l.f, false)
	}, nil
}

func (l *dirLock) close() error { return l.f.Close() }
