package service_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/service"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
	"github.com/jvzantvoort/gogalaxy/internal/testutil"
)

// writers returns services with a store of their own on the same directory.
// Like separate processes they share no mutex, only the lock on the files.
func writers(t *testing.T, n int) []*service.Service {
	t.Helper()
	first := newService(t)
	out := []*service.Service{first}
	for len(out) < n {
		store, err := storage.Open(first.Cfg.Storage)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, service.New(first.Cfg, store, nil, first.Log))
	}
	return out
}

func TestConcurrentWriters(t *testing.T) {
	ctx := context.Background()
	const each = 10
	all := writers(t, 4)
	s := all[0]
	if _, err := s.CreateNamespace(ctx, service.System, "ns", nil); err != nil {
		t.Fatal(err)
	}
	archive := testutil.Role(t, "r")
	var wg sync.WaitGroup
	for w, svc := range all {
		wg.Go(func() {
			for i := range each {
				user := fmt.Sprintf("u%d-%d", w, i)
				if _, err := svc.CreateUser(ctx, service.NewUser{Username: user}); err != nil {
					t.Error(err)
				}
				if _, err := svc.AddNamespaceOwners(ctx, "ns", user); err != nil {
					t.Error(err)
				}
				// Versions of the same role, and roles of their own.
				for _, in := range []service.RoleImport{
					{Name: "shared", Version: fmt.Sprintf("%d.%d.0", w, i)},
					{Name: fmt.Sprintf("r%d_%d", w, i), Version: "1.0.0"},
				} {
					in.Namespace, in.Body = "ns", bytes.NewReader(archive)
					if _, err := svc.ImportRole(ctx, service.System, in); err != nil {
						t.Error(err)
					}
				}
			}
		})
	}
	wg.Wait()

	if ns, err := s.GetNamespace(ctx, "ns"); err != nil || len(ns.Owners) != 4*each {
		t.Errorf("%d of %d owners kept, %v", len(ns.Owners), 4*each, err)
	}
	if r, err := s.Store.Roles().Get(ctx, "ns", "shared"); err != nil || len(r.Versions) != 4*each {
		t.Errorf("%d of %d role versions kept, %v", len(r.Versions), 4*each, err)
	}
	if problems, err := s.CheckIDs(ctx, false); err != nil || len(problems) != 0 {
		t.Errorf("%v, %v", problems, err)
	}
}

// Of two different uploads of one version only the accepted one may be stored.
func TestConcurrentPublishKeepsChecksum(t *testing.T) {
	ctx := context.Background()
	all := writers(t, 4)
	for round := range 5 {
		v := fmt.Sprintf("1.0.%d", round)
		var wg sync.WaitGroup
		for w, svc := range all {
			data := testutil.Collection(t, "netbox", "netbox", v, map[string]string{fmt.Sprintf("a.b%d", w): "*"})
			wg.Go(func() {
				_, _ = svc.PublishCollection(ctx, service.System, service.PublishRequest{Repository: "published",
					Filename: "netbox-netbox-" + v + ".tar.gz", Body: bytes.NewReader(data)})
			})
		}
		wg.Wait()
		cv, err := all[0].GetVersion(ctx, service.System, "published", "netbox", "netbox", v)
		if err != nil {
			t.Fatal(err)
		}
		if sum := sha256.Sum256(artifact(t, all[0], v)); hex.EncodeToString(sum[:]) != cv.Artifact.SHA256 {
			t.Errorf("%s: the stored file does not match its checksum", v)
		}
	}
}

func TestLock(t *testing.T) {
	ctx := context.Background()
	all := writers(t, 2)
	locked, unlock, err := all[0].Store.Lock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Calls with the locked context do not wait for themselves.
	if _, err := all[0].CreateUser(locked, service.NewUser{Username: "a"}); err != nil {
		t.Fatal(err)
	}
	// Another process waits, for as long as its context allows.
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := all[1].CreateUser(short, service.NewUser{Username: "b"}); err == nil {
		t.Error("wrote while another process held the lock")
	}
	// Reading does not need the lock.
	if _, err := all[1].GetUser(ctx, "a"); err != nil {
		t.Error(err)
	}
	unlock()
	if _, err := all[1].CreateUser(ctx, service.NewUser{Username: "b"}); err != nil {
		t.Error(err)
	}
}

func TestRepairIDs(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	import1 := func(name string) *model.Role {
		r, err := s.ImportRole(ctx, service.System, service.RoleImport{Namespace: "ns", Name: name, Version: "1.0.0",
			Body: bytes.NewReader(testutil.Role(t, name))})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first, second := import1("first"), import1("second")
	second.ID, second.Versions[0].ID = first.ID, first.Versions[0].ID
	if err := s.Store.Roles().Save(ctx, second); err != nil { // also takes over the index entry
		t.Fatal(err)
	}
	// Restored or damaged data: an ID beyond the recorded sequence.
	third := import1("third")
	third.ID = 40
	if err := s.Store.Roles().Save(ctx, third); err != nil {
		t.Fatal(err)
	}

	found, err := s.CheckIDs(ctx, false)
	if err != nil || len(found) != 3 || !strings.Contains(strings.Join(found, "\n"), "role ns.second has the same ID (1) as role ns.first") {
		t.Fatalf("%q, %v", found, err)
	}
	if again, _ := s.CheckIDs(ctx, false); len(again) != len(found) {
		t.Error("checking without repair changed something")
	}
	if _, err := s.CheckIDs(ctx, true); err != nil {
		t.Fatal(err)
	}
	if left, err := s.CheckIDs(ctx, false); err != nil || len(left) != 0 {
		t.Errorf("after the repair: %q, %v", left, err)
	}
	for name, want := range map[string]int64{"first": 1, "second": 41, "third": 40} {
		r, err := s.Store.Roles().GetByID(ctx, want)
		if err != nil || r.Name != name {
			t.Errorf("ID %d is %+v, %v; want %s", want, r, err, name)
		}
	}
	if next := import1("fourth"); next.ID != 42 {
		t.Errorf("next ID %d, want 42", next.ID)
	}
}
