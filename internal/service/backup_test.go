package service_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/service"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
	"github.com/jvzantvoort/gogalaxy/internal/storage/cache"
	"github.com/jvzantvoort/gogalaxy/internal/testutil"
)

// filled returns a service with one of everything.
func filled(t *testing.T) *service.Service {
	t.Helper()
	ctx := context.Background()
	s := newService(t)
	if _, err := s.CreateUser(ctx, service.NewUser{Username: "alice", Password: "pw"}); err != nil {
		t.Fatal(err)
	}
	publish(t, s, "1.0.0")
	if _, err := s.ImportRole(ctx, service.System, service.RoleImport{Namespace: "ns", Name: "r", Version: "1.0.0",
		Body: bytes.NewReader(testutil.Role(t, "r"))}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SetMirror(ctx, model.MirrorCollection, "a", "b", service.MirrorSettings{}); err != nil {
		t.Fatal(err)
	}
	return s
}

func artifact(t *testing.T, s *service.Service, v string) []byte {
	t.Helper()
	b, err := s.OpenCollectionArtifact(context.Background(), service.System, "published", "netbox-netbox-"+v+".tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	data, err := io.ReadAll(b)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestBackupRestore(t *testing.T) {
	ctx := context.Background()
	s := filled(t)
	// As in the server: the index must not hide the driver, nor go stale.
	s.Store, _ = cache.Wrap(s.Store)
	want := artifact(t, s, "1.0.0")
	path, err := s.CreateBackup(ctx, service.BackupManual)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want it private", st.Mode())
	}

	// Changes after the backup are undone by the restore ...
	publish(t, s, "2.0.0")
	if err := s.DeleteCollectionVersion(ctx, service.System, "published", "netbox", "netbox", "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(ctx, service.NewUser{Username: "bob"}); err != nil {
		t.Fatal(err)
	}
	saved, err := s.Restore(ctx, path, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := versionsOf(t, s); got != "1.0.0" || !bytes.Equal(artifact(t, s, "1.0.0"), want) {
		t.Errorf("after the restore: %q", got)
	}
	if u, _ := s.ListUsers(ctx); len(u) != 1 {
		t.Errorf("%d users, want 1", len(u))
	}
	if m, _ := s.ListMirrors(ctx); len(m) != 1 {
		t.Errorf("%d mirrors, want 1", len(m))
	}
	if r, err := s.Store.Roles().Get(ctx, "ns", "r"); err != nil || r.ID == 0 {
		t.Errorf("role: %+v, %v", r, err)
	}
	// ... IDs continue where the backup left off ...
	if bob, err := s.CreateUser(ctx, service.NewUser{Username: "bob"}); err != nil || bob.ID != 2 {
		t.Errorf("new user: %+v, %v", bob, err)
	}
	// ... and the previous data can be restored in turn.
	if _, err := s.Restore(ctx, saved, false); err != nil {
		t.Fatal(err)
	}
	if got := versionsOf(t, s); got != "2.0.0" {
		t.Errorf("after undoing the restore: %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(s.Cfg.Storage.Path, ".restore-*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	// Into an empty installation, from a file elsewhere.
	other := newService(t)
	if _, err := other.Restore(ctx, path, true); err != nil || versionsOf(t, other) != "1.0.0" {
		t.Errorf("restore elsewhere: %v", err)
	}
}

func TestRestoreRefusesBadBackups(t *testing.T) {
	ctx := context.Background()
	s := filled(t)
	path, err := s.CreateBackup(ctx, service.BackupManual)
	if err != nil {
		t.Fatal(err)
	}
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const manifest = `{"format":1,"driver":"file"}`
	archive := func(manifest, name string) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		for _, f := range [][2]string{{"gogalaxy-backup.json", manifest}, {name, "{}"}} {
			_ = tw.WriteHeader(&tar.Header{Name: f[0], Size: int64(len(f[1])), Mode: 0o600, Typeflag: tar.TypeReg})
			_, _ = tw.Write([]byte(f[1]))
		}
		tw.Close()
		gz.Close()
		return buf.Bytes()
	}
	corrupt := bytes.Clone(good)
	corrupt[len(corrupt)-6] ^= 0xff // the gzip checksum
	for name, data := range map[string][]byte{
		"truncated": good[:len(good)/2], "checksum": corrupt, "text": []byte("hello"),
		"other archive": testutil.Role(t, "r"), "traversal": archive(manifest, "users/../../evil"),
		"absolute": archive(manifest, "/users/x"), "unknown file": archive(manifest, "backups/x"),
		"newer format": archive(`{"format":2,"driver":"file"}`, "users/x.json"),
		"other driver": archive(`{"format":1,"driver":"sql"}`, "users/x.json"),
	} {
		p := filepath.Join(t.TempDir(), "b.tar.gz")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if saved, err := s.Restore(ctx, p, true); err == nil || saved != "" {
			t.Errorf("%s: saved %q, err %v", name, saved, err)
		}
	}
	if got := versionsOf(t, s); got != "1.0.0" {
		t.Errorf("a refused restore changed the data: %q", got)
	}
}

func TestRestoreNeedsExclusiveUse(t *testing.T) {
	ctx := context.Background()
	s := filled(t)
	path, err := s.CreateBackup(ctx, service.BackupManual)
	if err != nil {
		t.Fatal(err)
	}
	server, err := storage.Open(s.Cfg.Storage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(ctx, path, true); !errors.Is(err, storage.ErrInUse) {
		t.Errorf("while in use: %v", err)
	}
	server.Close()
	if _, err := s.Restore(ctx, path, true); err != nil {
		t.Errorf("after closing: %v", err)
	}
}

func TestScheduledBackups(t *testing.T) {
	ctx := context.Background()
	s := filled(t)
	s.RunDueBackup(ctx) // nothing scheduled
	manual, err := s.CreateBackup(ctx, service.BackupManual)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetBackupSchedule(ctx, "1d", 2); err != nil {
		t.Fatal(err)
	}
	count := func() (scheduled int) {
		all, err := s.ListBackups()
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range all {
			if b.Kind == service.BackupScheduled {
				scheduled++
			}
		}
		return scheduled
	}
	dir := s.BackupDir()
	// Older backups: beyond --keep 2 the oldest go first.
	oldest, older := filepath.Join(dir, "gogalaxy-20200101T000000Z-scheduled.tar.gz"), filepath.Join(dir, "gogalaxy-20210101T000000Z-scheduled.tar.gz")
	for _, p := range []string{oldest, older} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s.RunDueBackup(ctx)
	if _, err := os.Stat(oldest); count() != 2 || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%d scheduled backups, oldest: %v", count(), err)
	}
	if _, err := os.Stat(manual); err != nil {
		t.Error("the manual backup was removed")
	}
	b, err := s.GetBackupSchedule()
	if err != nil || b.LastError != "" || time.Until(b.Due()).Round(time.Hour) != 24*time.Hour {
		t.Fatalf("schedule %+v, %v", b, err)
	}
	s.RunDueBackup(ctx) // not due
	if _, err := os.Stat(older); err != nil {
		t.Error("a backup was made before it was due")
	}
	// A restore leaves the schedule alone.
	if _, err := s.Restore(ctx, manual, false); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.GetBackupSchedule(); b == nil || b.Keep != 2 {
		t.Errorf("schedule after a restore: %+v", b)
	}
	if err := s.DeleteBackupSchedule(ctx); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.GetBackupSchedule(); b != nil || count() != 2 {
		t.Error("disabling must remove the schedule only")
	}
	if _, err := s.SetBackupSchedule(ctx, "5s", 0); err == nil {
		t.Error("too short interval was accepted")
	}
}

// Publishing while backups are made must never give a backup with metadata
// that has no artifact.
func TestBackupDuringWrites(t *testing.T) {
	ctx := context.Background()
	s := filled(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 40 {
			v := "3.0." + string(rune('0'+i/10)) // 4 versions, the repeats are refused
			_, _ = s.PublishCollection(ctx, service.System, service.PublishRequest{Repository: "published",
				Filename: "netbox-netbox-" + v + ".tar.gz", Body: bytes.NewReader(testutil.Collection(t, "netbox", "netbox", v, nil))})
		}
	}()
	var paths []string
	for range 5 {
		p, err := s.CreateBackup(ctx, service.BackupManual)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	<-done
	for _, p := range paths {
		other := newService(t)
		if _, err := other.Restore(ctx, p, false); err != nil {
			t.Fatal(err)
		}
		list, _ := other.Store.Collections().ListVersions(ctx, "published", "netbox", "netbox")
		for _, v := range list {
			artifact(t, other, v.Version)
		}
	}
}
