package file

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jvzantvoort/gogalaxy/internal/version"
)

// Everything the store consists of, in backup order. The order keeps a
// backup usable when another process writes at the same time:
//   - artifacts come last, because they are stored before and deleted after the
//     metadata that refers to them;
//   - sequences.json comes after everything that has IDs, so that it is never
//     behind them.
var (
	metadataDirs = []string{"users", "tokens", "namespaces", "mirrors", "repositories", "roles", "tasks"}
	backupOrder  = append(slices.Clone(metadataDirs), "sequences.json", "artifacts")
)

const (
	manifestName  = "gogalaxy-backup.json"
	backupFormat  = 1
	stagingPrefix = ".restore-"
)

type backupManifest struct {
	Format  int       `json:"format"`
	Driver  string    `json:"driver"`
	Version string    `json:"version"`
	Created time.Time `json:"created"`
}

// Backup implements storage.Backuper: it writes a gzipped tar archive.
func (s *Store) Backup(ctx context.Context, w io.Writer) error {
	// Most of the data is compressed already.
	gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gz)
	now := time.Now().UTC()
	b, err := json.Marshal(backupManifest{Format: backupFormat, Driver: DriverName, Version: version.Version, Created: now})
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: manifestName, Mode: 0o600, Size: int64(len(b)), ModTime: now, Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	if _, err := tw.Write(b); err != nil {
		return err
	}
	if err := s.backupMetadata(ctx, tw); err != nil {
		return err
	}
	if err := s.backupTree(ctx, tw, "artifacts"); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// backupMetadata holds off writers in this process, so that the metadata is
// a snapshot. Artifacts, which take much longer, do not need that.
func (s *Store) backupMetadata(ctx context.Context, tw *tar.Writer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, name := range backupOrder {
		if name == "artifacts" {
			continue
		}
		if err := s.backupTree(ctx, tw, name); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) backupTree(ctx context.Context, tw *tar.Writer, name string) error {
	return filepath.WalkDir(filepath.Join(s.root, name), func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil // deleted by another process, or never created
		}
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".tmp-") {
			return nil
		}
		rel, err := filepath.Rel(s.root, p)
		if err != nil {
			return err
		}
		return backupFile(tw, p, filepath.ToSlash(rel))
	})
}

func backupFile(tw *tar.Writer, path, name string) error {
	// Files are replaced, never modified, so an open file does not change.
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: st.Size(), ModTime: st.ModTime(), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

// Restore implements storage.Backuper. The archive is unpacked and verified
// next to the current data, which is only replaced after that.
func (s *Store) Restore(ctx context.Context, r io.Reader, before func() error) error {
	unlock, err := s.lock.exclusive()
	if err != nil {
		return err
	}
	defer unlock()
	s.mu.Lock()
	locked := true
	defer func() {
		if locked {
			s.mu.Unlock()
		}
	}()

	// Left behind when an earlier restore was killed.
	stale, _ := filepath.Glob(filepath.Join(s.root, stagingPrefix+"*"))
	for _, d := range stale {
		if err := os.RemoveAll(d); err != nil {
			return err
		}
	}
	staging, err := os.MkdirTemp(s.root, stagingPrefix)
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	fresh, old := filepath.Join(staging, "new"), filepath.Join(staging, "old")
	for _, d := range []string{fresh, old} {
		if err := os.Mkdir(d, 0o750); err != nil {
			return err
		}
	}
	if err := unpack(ctx, r, fresh); err != nil {
		return fmt.Errorf("invalid backup: %w", err)
	}
	// A new token makes sure that no index of the old data is used.
	if err := os.MkdirAll(filepath.Join(fresh, "repositories"), 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(fresh, "repositories", ".generation"), []byte(rand.Text()), 0o600); err != nil {
		return err
	}
	if before != nil {
		s.mu.Unlock() // before may call Backup; other processes are locked out
		locked = false
		if err := before(); err != nil {
			return err
		}
		s.mu.Lock()
		locked = true
	}
	if err := s.swap(fresh, old); err != nil {
		return err
	}
	return s.createDirs()
}

// swap moves the current data to old and fresh into its place. After an
// error the current data is put back.
func (s *Store) swap(fresh, old string) (err error) {
	type move struct{ from, to string }
	var done []move
	defer func() {
		if err == nil {
			return
		}
		for _, m := range slices.Backward(done) {
			err = errors.Join(err, os.Rename(m.to, m.from))
		}
	}()
	for _, step := range [][2]string{{s.root, old}, {fresh, s.root}} {
		for _, name := range backupOrder {
			m := move{filepath.Join(step[0], name), filepath.Join(step[1], name)}
			if !exists(m.from) {
				continue
			}
			if err := os.Rename(m.from, m.to); err != nil {
				return err
			}
			done = append(done, m)
		}
	}
	return nil
}

// unpack extracts and verifies a backup.
func unpack(ctx context.Context, r io.Reader, dir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	hdr, err := tr.Next()
	if err != nil {
		return err
	}
	var m backupManifest
	if hdr.Name != manifestName {
		return errors.New("this is not a gogalaxy backup")
	}
	if err := json.NewDecoder(io.LimitReader(tr, 1<<20)).Decode(&m); err != nil {
		return err
	}
	if m.Driver != DriverName {
		return fmt.Errorf("made with storage driver %q", m.Driver)
	}
	if m.Format != backupFormat {
		return fmt.Errorf("unsupported format %d, a newer gogalaxy is required", m.Format)
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			// Read up to the gzip checksum.
			_, err = io.Copy(io.Discard, gz) //nolint:gosec // nothing is stored
			return err
		}
		if err != nil {
			return err
		}
		top, _, _ := strings.Cut(hdr.Name, "/")
		if hdr.Typeflag != tar.TypeReg || !filepath.IsLocal(filepath.FromSlash(hdr.Name)) || !slices.Contains(backupOrder, top) {
			return fmt.Errorf("unexpected entry %q", hdr.Name)
		}
		if err := unpackFile(tr, filepath.Join(dir, filepath.FromSlash(hdr.Name)), hdr.ModTime); err != nil {
			return err
		}
	}
}

func unpackFile(r io.Reader, path string, mtime time.Time) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Chtimes(path, mtime, mtime)
}
