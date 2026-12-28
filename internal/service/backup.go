package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jvzantvoort/gogalaxy/internal/config"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
)

// Backup kinds, part of the file name. Only scheduled backups are removed
// automatically.
const (
	BackupManual     = "manual"
	BackupScheduled  = "scheduled"
	BackupPreRestore = "pre-restore"
)

const (
	backupTime    = "20060102T150405Z"
	scheduleFile  = "schedule.json"
	backupTmp     = ".tmp-backup-"
	backupRetry   = time.Hour
	backupStopped = "backup started but not finished"
)

var backupRe = regexp.MustCompile(`^gogalaxy-(\d{8}T\d{6}Z)-(?:\d+-)?(manual|scheduled|pre-restore)\.tar\.gz$`)

// Backup is a backup in the backup directory.
type Backup struct {
	Name    string
	Kind    string
	Size    int64
	Created time.Time
}

// BackupSchedule is stored in the backup directory, so that it is not
// affected by a restore.
type BackupSchedule struct {
	Interval    string    `json:"interval"`
	Keep        int       `json:"keep"`
	LastRun     time.Time `json:"last_run,omitzero"`
	LastSuccess time.Time `json:"last_success,omitzero"`
	LastError   string    `json:"last_error,omitempty"`
}

// Due returns when the next backup has to be made; zero means now.
func (b *BackupSchedule) Due() time.Time {
	if b.LastRun.IsZero() {
		return time.Time{}
	}
	wait, err := config.ParseInterval(b.Interval)
	if err != nil || (b.LastError != "" && wait > backupRetry) {
		wait = backupRetry
	}
	return b.LastRun.Add(wait)
}

// BackupDir returns the directory that holds the backups and the schedule.
func (s *Service) BackupDir() string {
	if s.Cfg.Backup.Path != "" {
		return s.Cfg.Backup.Path
	}
	return filepath.Join(s.Cfg.Storage.Path, "backups")
}

func (s *Service) backuper() (storage.Backuper, error) {
	b, ok := storage.AsBackuper(s.Store)
	if !ok {
		return nil, newErr(KindInvalid, "storage driver %q does not support backups", s.Cfg.Storage.Driver)
	}
	return b, nil
}

// CreateBackup makes a backup in the backup directory and returns its path.
func (s *Service) CreateBackup(ctx context.Context, kind string) (string, error) {
	stamp := time.Now().UTC().Format(backupTime)
	for i := 1; ; i++ {
		name := fmt.Sprintf("gogalaxy-%s-%s.tar.gz", stamp, kind)
		if i > 1 {
			name = fmt.Sprintf("gogalaxy-%s-%d-%s.tar.gz", stamp, i, kind)
		}
		path := filepath.Join(s.BackupDir(), name)
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			return path, s.WriteBackup(ctx, path)
		} else if err != nil {
			return "", err
		}
	}
}

// WriteBackup makes a backup at path, which must not exist. The file only
// appears there once it is complete. It holds password and token hashes and
// is therefore only readable by its owner.
func (s *Service) WriteBackup(ctx context.Context, path string) error {
	b, err := s.backuper()
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); err == nil {
		return newErr(KindConflict, "%s already exists", path)
	}
	return replaceFile(path, func(f *os.File) error { return b.Backup(ctx, f) })
}

// replaceFile writes a file through a temporary file in the same directory.
func replaceFile(path string, fill func(*os.File) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, backupTmp)
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	err = fill(tmp)
	if err == nil {
		err = tmp.Sync()
	}
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ListBackups returns the backups in the backup directory, newest first.
func (s *Service) ListBackups() ([]Backup, error) {
	entries, err := os.ReadDir(s.BackupDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var out []Backup
	for _, e := range entries {
		m := backupRe.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		created, err := time.Parse(backupTime, m[1])
		if err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, Backup{Name: e.Name(), Kind: m[2], Size: info.Size(), Created: created})
	}
	slices.SortStableFunc(out, func(a, b Backup) int { return b.Created.Compare(a.Created) })
	return out, nil
}

// FindBackup returns the path of a backup, given its path or its name in the
// backup directory.
func (s *Service) FindBackup(arg string) (string, error) {
	candidates := []string{arg}
	if filepath.Base(arg) == arg {
		candidates = []string{filepath.Join(s.BackupDir(), arg), arg}
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, nil
		}
	}
	return "", newErr(KindNotFound, "backup %s not found", arg)
}

// Restore replaces all data with the backup at path. With keepCurrent the
// current data is backed up first; saved is the path of that backup.
func (s *Service) Restore(ctx context.Context, path string, keepCurrent bool) (saved string, err error) {
	b, err := s.backuper()
	if err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	var before func() error
	if keepCurrent {
		before = func() error {
			p, err := s.CreateBackup(ctx, BackupPreRestore)
			if err != nil {
				return fmt.Errorf("backing up the current data: %w", err)
			}
			saved = p
			return nil
		}
	}
	err = b.Restore(ctx, f, before)
	return saved, err
}

// GetBackupSchedule returns the schedule, or nil when there is none.
func (s *Service) GetBackupSchedule() (*BackupSchedule, error) {
	b, err := os.ReadFile(filepath.Join(s.BackupDir(), scheduleFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out BackupSchedule
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", scheduleFile, err)
	}
	return &out, nil
}

func (s *Service) saveBackupSchedule(b *BackupSchedule) error {
	return replaceFile(filepath.Join(s.BackupDir(), scheduleFile), func(f *os.File) error {
		enc := json.NewEncoder(f)
		enc.SetIndent("", "  ")
		return enc.Encode(b)
	})
}

// SetBackupSchedule creates or changes the schedule. An empty interval or a
// zero keep leaves the current value, or the default (daily, 7 backups).
func (s *Service) SetBackupSchedule(ctx context.Context, interval string, keep int) (*BackupSchedule, error) {
	if _, err := s.backuper(); err != nil {
		return nil, err
	}
	_, unlock, err := s.Store.Lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	b, err := s.GetBackupSchedule()
	if err != nil {
		return nil, err
	}
	if b == nil {
		b = &BackupSchedule{Interval: "1d", Keep: 7}
	}
	if interval != "" {
		if _, err := config.ParseInterval(interval); err != nil {
			return nil, newErr(KindInvalid, "%s", err)
		}
		b.Interval = interval
	}
	if keep < 0 {
		return nil, newErr(KindInvalid, "the number of backups to keep must be at least 1")
	}
	if keep > 0 {
		b.Keep = keep
	}
	return b, s.saveBackupSchedule(b)
}

// DeleteBackupSchedule stops scheduled backups; existing backups are kept.
func (s *Service) DeleteBackupSchedule(ctx context.Context) error {
	_, unlock, err := s.Store.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	err = os.Remove(filepath.Join(s.BackupDir(), scheduleFile))
	if errors.Is(err, fs.ErrNotExist) {
		return newErr(KindNotFound, "no backups are scheduled")
	}
	return err
}

// StartBackups looks every poll whether a scheduled backup is due. The
// returned stop function aborts a running backup and waits for it.
func (s *Service) StartBackups(poll time.Duration) (stop func()) {
	return periodically(poll, s.RunDueBackup)
}

// RunDueBackup makes the scheduled backup when it is due and removes
// scheduled backups beyond the number to keep.
func (s *Service) RunDueBackup(ctx context.Context) {
	b, err := s.GetBackupSchedule()
	if err != nil {
		s.Log.Error("reading the backup schedule", "error", err)
		return
	}
	if b == nil || time.Now().Before(b.Due()) {
		return
	}
	s.setBackupStatus(ctx, time.Now().UTC(), backupStopped)
	s.removeStaleTemp()
	path, err := s.CreateBackup(ctx, BackupScheduled)
	switch {
	case ctx.Err() != nil:
		s.setBackupStatus(ctx, time.Time{}, "interrupted") // due immediately
	case err != nil:
		s.Log.Error("scheduled backup failed", "error", err)
		s.setBackupStatus(ctx, time.Now().UTC(), err.Error())
	default:
		s.Log.Info("scheduled backup made", "file", path)
		s.setBackupStatus(ctx, time.Now().UTC(), "")
		s.pruneBackups()
	}
}

// setBackupStatus updates only the status: the settings may have been changed,
// or the schedule removed, during the backup.
func (s *Service) setBackupStatus(ctx context.Context, run time.Time, msg string) {
	_, unlock, err := s.Store.Lock(context.WithoutCancel(ctx))
	if err != nil {
		s.Log.Error("updating the backup schedule", "error", err)
		return
	}
	defer unlock()
	b, err := s.GetBackupSchedule()
	if err == nil && b == nil {
		return
	}
	if err == nil {
		b.LastRun, b.LastError = run, msg
		if msg == "" {
			b.LastSuccess = run
		}
		err = s.saveBackupSchedule(b)
	}
	if err != nil {
		s.Log.Error("updating the backup schedule", "error", err)
	}
}

func (s *Service) pruneBackups() {
	b, err := s.GetBackupSchedule()
	if err != nil || b == nil || b.Keep < 1 {
		return
	}
	all, err := s.ListBackups()
	if err != nil {
		s.Log.Error("listing backups", "error", err)
		return
	}
	all = slices.DeleteFunc(all, func(b Backup) bool { return b.Kind != BackupScheduled })
	for _, old := range all[min(b.Keep, len(all)):] {
		if err := os.Remove(filepath.Join(s.BackupDir(), old.Name)); err != nil {
			s.Log.Error("removing old backup", "file", old.Name, "error", err)
			continue
		}
		s.Log.Info("removed old backup", "file", old.Name)
	}
}

// removeStaleTemp removes what killed processes left behind.
func (s *Service) removeStaleTemp() {
	entries, _ := os.ReadDir(s.BackupDir())
	for _, e := range entries {
		info, err := e.Info()
		if err == nil && strings.HasPrefix(e.Name(), backupTmp) && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.Remove(filepath.Join(s.BackupDir(), e.Name()))
		}
	}
}

// CheckIDs describes the users, namespaces and roles that do not have a
// unique ID, and gives them one with repair.
func (s *Service) CheckIDs(ctx context.Context, repair bool) ([]string, error) {
	c, ok := storage.AsIDChecker(s.Store)
	if !ok {
		return nil, nil
	}
	return c.CheckIDs(ctx, repair)
}
