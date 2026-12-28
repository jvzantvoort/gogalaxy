package file

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sync"
	"time"
)

// writeLockTimeout bounds the wait for a writer in another process. The lock
// is held briefly, at most while an artifact is stored, and is released by
// the operating system when a process dies.
const writeLockTimeout = 2 * time.Minute

type writeLockKey struct{ s *Store }

// noLockWarning reports a file system without locks only once.
var noLockWarning sync.Once

// Lock implements storage.Store. Every write method takes the lock itself;
// with the returned context they join the lock that is held already.
func (s *Store) Lock(ctx context.Context) (context.Context, func(), error) {
	if ctx.Value(writeLockKey{s}) != nil {
		return ctx, func() {}, nil
	}
	s.mu.Lock() // for this process
	unlockFile, err := s.lockFile(ctx)
	if err != nil {
		s.mu.Unlock()
		return nil, nil, fmt.Errorf("file storage: %w", err)
	}
	return context.WithValue(ctx, writeLockKey{s}, true), func() {
		unlockFile()
		s.mu.Unlock()
	}, nil
}

// lockFile excludes writers in other processes. It locks something else than
// the data directory itself, which dirLock uses.
func (s *Store) lockFile(ctx context.Context) (func(), error) {
	f, err := openLock(filepath.Join(s.root, "users"))
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(writeLockTimeout)
	for wait := time.Millisecond; ; wait = min(2*wait, 50*time.Millisecond) {
		err := tryLock(f, true)
		if err == nil {
			return func() {
				_ = unlock(f)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, errLocked) {
			// Better than refusing all writes, as before there was a lock.
			noLockWarning.Do(func() {
				slog.Warn("the storage directory does not support locks; do not run commands while the server is running", "error", err)
			})
			return func() { _ = f.Close() }, nil
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, errors.New("timed out waiting for another process that is writing")
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}
