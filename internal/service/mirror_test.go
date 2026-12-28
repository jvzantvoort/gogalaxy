package service_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"

	"github.com/jvzantvoort/gogalaxy/internal/api"
	"github.com/jvzantvoort/gogalaxy/internal/auth"
	"github.com/jvzantvoort/gogalaxy/internal/config"
	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/service"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
	"github.com/jvzantvoort/gogalaxy/internal/testutil"
)

func newService(t *testing.T) *service.Service {
	t.Helper()
	v := viper.New()
	config.SetDefaults(v)
	v.Set("storage.path", t.TempDir())
	cfg, err := config.Load(v)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(cfg.Storage)
	if err != nil {
		t.Fatal(err)
	}
	return service.New(cfg, store, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// newSource serves an upstream gogalaxy; its content is added through up.
func newSource(t *testing.T) (up *service.Service, url string, online *bool) {
	t.Helper()
	up = newService(t)
	chain, err := auth.Build(up.Cfg.Auth.Backends, up.Store, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := api.NewHandler(api.Options{Service: up, Auth: chain, Signer: auth.NewSigner(""), Log: up.Log})
	online = new(bool)
	*online = true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !*online {
			http.Error(w, "no", http.StatusForbidden) // not retried, unlike a 503
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return up, srv.URL, online
}

func publish(t *testing.T, s *service.Service, versions ...string) {
	t.Helper()
	for _, v := range versions {
		task, err := s.PublishCollection(context.Background(), service.System, service.PublishRequest{
			Repository: "published", Filename: "netbox-netbox-" + v + ".tar.gz",
			Body: bytes.NewReader(testutil.Collection(t, "netbox", "netbox", v, nil)),
		})
		if err != nil || task.State != model.TaskCompleted {
			t.Fatal(err, task)
		}
	}
}

func versionsOf(t *testing.T, s *service.Service) string {
	t.Helper()
	list, err := s.Store.Collections().ListVersions(context.Background(), "published", "netbox", "netbox")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, v := range list {
		out = append(out, v.Version)
	}
	return strings.Join(out, " ")
}

func TestMirrorCollection(t *testing.T) {
	ctx := context.Background()
	up, url, online := newSource(t)
	publish(t, up, "1.0.0", "1.9.0", "1.10.0", "2.0.0", "3.0.0-rc1")

	s := newService(t)
	m, created, err := s.SetMirror(ctx, model.MirrorCollection, "netbox", "netbox", service.MirrorSettings{Source: url})
	if err != nil || !created {
		t.Fatal(created, err)
	}
	if _, err := s.SyncMirror(ctx, m); err != nil {
		t.Fatal(err)
	}
	if got := versionsOf(t, s); got != "2.0.0 1.10.0 1.9.0" {
		t.Fatalf("mirrored %q, want the last 3 stable versions", got)
	}

	stored := func() *model.Mirror {
		m, err := s.GetMirror(ctx, model.MirrorCollection, "netbox", "netbox")
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	due := func() time.Duration { return time.Until(s.MirrorDue(stored())).Round(time.Hour) }
	if got := due(); got != 7*24*time.Hour {
		t.Errorf("next check in %v, want a week", got)
	}

	// Not due: a new version is not picked up yet.
	publish(t, up, "2.1.0")
	s.SyncDueMirrors(ctx)
	if got := versionsOf(t, s); strings.Contains(got, "2.1.0") {
		t.Errorf("checked before it was due: %q", got)
	}
	rewind := func() {
		m := stored()
		m.LastCheck = m.LastCheck.Add(-8 * 24 * time.Hour)
		if err := s.Store.Mirrors().Save(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	rewind()
	s.SyncDueMirrors(ctx)
	if got := versionsOf(t, s); got != "2.1.0 2.0.0 1.10.0 1.9.0" {
		t.Errorf("after an update: %q, want the new version and all old ones", got)
	}

	// A failure is recorded and retried sooner; the settings are kept.
	*online = false
	rewind()
	s.SyncDueMirrors(ctx)
	if m := stored(); m.LastError == "" || m.LastSuccess.IsZero() || due() != time.Hour {
		t.Errorf("after a failure: %+v, due in %v", m, due())
	}
	*online = true

	if _, created, err = s.SetMirror(ctx, model.MirrorCollection, "netbox", "netbox",
		service.MirrorSettings{Interval: "2d", Versions: 5}); err != nil || created {
		t.Fatal(created, err)
	}
	if m := stored(); m.Interval != "2d" || m.Versions != 5 || !strings.HasPrefix(m.Source, url) {
		t.Errorf("after an update of the settings: %+v", m)
	}
	if err := s.DeleteMirror(ctx, model.MirrorCollection, "netbox", "netbox"); err != nil {
		t.Fatal(err)
	}
	if all, _ := s.ListMirrors(ctx); len(all) != 0 || versionsOf(t, s) == "" {
		t.Error("removing the mirror must remove the mirror only")
	}
}

func TestMirrorRole(t *testing.T) {
	ctx := context.Background()
	up, url, _ := newSource(t)
	for _, v := range []string{"v1.2.0", "v1.10.0", "v1.9.0"} {
		if _, err := up.ImportRole(ctx, service.System, service.RoleImport{Namespace: "geerling-guy", Name: "docker",
			Version: v, Body: bytes.NewReader(testutil.Role(t, "docker"))}); err != nil {
			t.Fatal(err)
		}
	}
	s := newService(t)
	m, _, err := s.SetMirror(ctx, model.MirrorRole, "geerling-guy", "docker", service.MirrorSettings{Source: url, Versions: 2})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]string{{"v1.9.0", "v1.10.0"}, nil} {
		res, err := s.SyncMirror(ctx, m)
		if err != nil || !slices.Equal(res.Added, want) {
			t.Fatalf("run %d: added %v, %v; want %v", i+1, res.Added, err, want)
		}
	}
	if r, err := s.Store.Roles().Get(ctx, "geerling-guy", "docker"); err != nil || len(r.Versions) != 2 {
		t.Errorf("got %+v, %v", r, err)
	}
}

func TestMirrorMissingAndInvalid(t *testing.T) {
	ctx := context.Background()
	_, url, _ := newSource(t)
	s := newService(t)
	m, _, err := s.SetMirror(ctx, model.MirrorCollection, "no", "such", service.MirrorSettings{Source: url})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SyncMirror(ctx, m); service.KindOf(err) != service.KindNotFound {
		t.Errorf("missing collection: %v", err)
	}
	for _, in := range []service.MirrorSettings{{Interval: "5s"}, {Interval: "x"}, {Versions: -1}, {Source: "ftp://x"}, {Repository: "nope"}} {
		if _, _, err := s.SetMirror(ctx, model.MirrorCollection, "a", "b", in); err == nil {
			t.Errorf("%+v was accepted", in)
		}
	}
	if _, _, err := s.SetMirror(ctx, model.MirrorCollection, "../a", "b", service.MirrorSettings{}); err == nil {
		t.Error("unsafe name was accepted")
	}
}

func TestStartMirroring(t *testing.T) {
	ctx := context.Background()
	up, url, _ := newSource(t)
	publish(t, up, "1.0.0")
	s := newService(t)
	stop := s.StartMirroring(10 * time.Millisecond)
	defer stop()
	// Added while running, like a CLI command does.
	if _, _, err := s.SetMirror(ctx, model.MirrorCollection, "netbox", "netbox", service.MirrorSettings{Source: url}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); versionsOf(t, s) != "1.0.0"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not mirrored in time")
		}
	}
}
