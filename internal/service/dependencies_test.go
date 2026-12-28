package service_test

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/service"
	"github.com/jvzantvoort/gogalaxy/internal/testutil"
)

// add publishes "ns.name version" with dependencies.
func add(t *testing.T, s *service.Service, spec string, deps map[string]string) {
	t.Helper()
	fqcn, version, _ := strings.Cut(spec, " ")
	ns, name, _ := strings.Cut(fqcn, ".")
	task, err := s.PublishCollection(context.Background(), service.System, service.PublishRequest{
		Repository: "published", Filename: ns + "-" + name + "-" + version + ".tar.gz",
		Body: bytes.NewReader(testutil.Collection(t, ns, name, version, deps)),
	})
	if err != nil || task.State != model.TaskCompleted {
		t.Fatal(spec, err, task)
	}
}

func TestMirrorCollectionDependencies(t *testing.T) {
	ctx := context.Background()
	up, url, _ := newSource(t)
	// The older version needs a range that excludes the latest versions.
	add(t, up, "app.main 1.0.0", map[string]string{"lib.a": ">=1.0.0,<2.0.0"})
	add(t, up, "app.main 2.0.0", map[string]string{"lib.a": ">=2.0.0", "lib.b": "*"})
	for _, v := range []string{"1.0.0", "1.5.0", "2.0.0", "3.0.0", "4.0.0", "5.0.0"} {
		add(t, up, "lib.a "+v, nil)
	}
	add(t, up, "lib.b 1.0.0", map[string]string{"lib.c": "1.0.0", "app.main": "*"}) // indirect, and a circle
	add(t, up, "lib.c 1.0.0", nil)
	add(t, up, "lib.c 1.1.0", nil)

	s := newService(t)
	yes, no := true, false
	set := func(deps *bool) *model.Mirror {
		m, _, err := s.SetMirror(ctx, model.MirrorCollection, "app", "main", service.MirrorSettings{Source: url, Dependencies: deps})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	sync := func(m *model.Mirror, want ...string) {
		t.Helper()
		res, err := s.SyncMirror(ctx, m)
		slices.Sort(res.Dependencies)
		if err != nil || !slices.Equal(res.Dependencies, want) {
			t.Fatalf("dependencies %q, %v; want %q", res.Dependencies, err, want)
		}
	}
	sync(set(nil)) // off by default
	sync(set(&yes), "lib.a 1.5.0", "lib.a 5.0.0", "lib.b 1.0.0", "lib.c 1.0.0")
	sync(set(nil)) // nothing left to do, and the setting is kept
	add(t, up, "lib.a 1.6.0", nil)
	sync(set(nil), "lib.a 1.6.0")
	add(t, up, "lib.a 6.0.0", nil)
	sync(set(&no))
	if all, err := s.ListMirrors(ctx); err != nil || len(all) != 1 {
		t.Errorf("dependencies became mirrors: %v, %v", all, err)
	}
}

func TestMirrorMissingDependency(t *testing.T) {
	ctx := context.Background()
	up, url, _ := newSource(t)
	add(t, up, "app.main 1.0.0", map[string]string{"lib.gone": "*", "lib.own": ">=1.0.0", "lib.a": "*", "../x.y": "*", "lib.odd": "~1"})
	add(t, up, "lib.a 1.0.0", nil)
	add(t, up, "lib.odd 1.0.0", nil)
	s := newService(t)
	add(t, s, "lib.own 1.0.0", nil) // only here
	yes := true
	m, _, err := s.SetMirror(ctx, model.MirrorCollection, "app", "main", service.MirrorSettings{Source: url, Dependencies: &yes})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.SyncMirror(ctx, m)
	if !slices.Equal(res.Added, []string{"1.0.0"}) || !slices.Equal(res.Dependencies, []string{"lib.a 1.0.0"}) {
		t.Errorf("the rest was not imported: %+v", res)
	}
	// Not KindNotFound, or the CLI would drop the new mirror.
	if err == nil || service.KindOf(err) == service.KindNotFound || strings.Contains(err.Error(), "lib.own") ||
		!strings.Contains(err.Error(), "dependency lib.gone * of app.main 1.0.0") || !strings.Contains(err.Error(), "lib.odd ~1") {
		t.Errorf("error: %v", err)
	}
}

func TestMirrorRoleDependencies(t *testing.T) {
	ctx := context.Background()
	up, url, _ := newSource(t)
	role := func(name, version, deps string) {
		t.Helper()
		if _, err := up.ImportRole(ctx, service.System, service.RoleImport{Namespace: "geer", Name: name, Version: version,
			Body: bytes.NewReader(testutil.TarGz(t, map[string]string{
				name + "/meta/main.yml": "galaxy_info: {author: a, description: d}\ndependencies: " + deps + "\n"}))}); err != nil {
			t.Fatal(err)
		}
	}
	role("app", "1.0.0", `[geer.latest, {role: geer.pinned, version: v1.0.0}, {src: "geer.old,1.0.0"}, common, {src: "git+https://example.com/x.git"}]`)
	role("latest", "1.9.0", "[]")
	role("latest", "1.10.0", "[{role: geer.deep}]")
	role("pinned", "v1.0.0", "[]")
	role("pinned", "v2.0.0", "[]")
	role("old", "1.0.0", "[]")
	role("deep", "0.1.0", "[geer.app]")

	s := newService(t)
	yes := true
	m, _, err := s.SetMirror(ctx, model.MirrorRole, "geer", "app", service.MirrorSettings{Source: url, Dependencies: &yes})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.SyncMirror(ctx, m)
	want := []string{"geer.latest 1.10.0", "geer.pinned v1.0.0", "geer.old 1.0.0", "geer.deep 0.1.0"}
	if err != nil || !slices.Equal(res.Dependencies, want) {
		t.Errorf("dependencies %q, %v; want %q", res.Dependencies, err, want)
	}
	if !slices.Equal(res.Skipped, []string{"git+https://example.com/x.git (needed by geer.app)"}) {
		t.Errorf("skipped %q", res.Skipped)
	}
}
