package service_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/service"
	"github.com/jvzantvoort/gogalaxy/internal/testutil"
)

func TestParseRequirements(t *testing.T) {
	reqs, skipped, err := service.ParseRequirements([]byte(`
collections:
  - a.plain
  - a.pinned:1.2.3
  - {name: a.range, version: ">=1.0.0,<2.0.0", source: "https://galaxy.example.com"}
  - {name: a.any, version: "*", type: galaxy}
  - {name: "https://github.com/x/y.git", type: git, version: main}
  - git+https://github.com/x/z.git
  - {name: ./local.tar.gz, type: file}
roles:
  - geer.docker
  - {name: nginx, src: geer.nginx, version: 3.1.0}
  - {src: "https://github.com/x/role.git", scm: git, name: r}
  - include: more.yml
`))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range reqs {
		got = append(got, fmt.Sprintf("%s %s.%s %s %s", r.Kind, r.Namespace, r.Name, r.Version, r.Source))
	}
	want := "collection a.plain  |collection a.pinned 1.2.3 |collection a.range >=1.0.0,<2.0.0 https://galaxy.example.com|collection a.any  |role geer.docker  |role geer.nginx 3.1.0 "
	if s := strings.Join(got, "|"); s != want {
		t.Errorf("got  %s\nwant %s", s, want)
	}
	if len(skipped) != 5 || !strings.Contains(skipped[0], "x/y.git") {
		t.Errorf("skipped %q", skipped)
	}

	if reqs, _, err := service.ParseRequirements([]byte("- geer.docker\n- src: geer.nginx\n")); err != nil || len(reqs) != 2 || reqs[1].Kind != model.MirrorRole {
		t.Errorf("old format: %+v, %v", reqs, err)
	}
	for _, bad := range []string{"", "a: [", "collections: a.b", "collections: [{version: 1.0.0}]", "roles: [docker]", "other: []",
		"collections: [{name: a.b, source: my_server}]"} {
		if _, _, err := service.ParseRequirements([]byte(bad)); service.KindOf(err) != service.KindInvalid {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestMirrorRanges(t *testing.T) {
	ctx := context.Background()
	up, url, _ := newSource(t)
	publish(t, up, "1.0.0", "1.5.0", "2.0.0", "3.0.0", "4.0.0", "5.0.0")
	s := newService(t)
	sync := func(in service.MirrorSettings) error {
		t.Helper()
		in.Source = url
		m, _, err := s.SetMirror(ctx, model.MirrorCollection, "netbox", "netbox", in)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.SyncMirror(ctx, m)
		return err
	}
	expect := func(want string) {
		t.Helper()
		if got := versionsOf(t, s); got != want {
			t.Errorf("mirrored %q, want %q", got, want)
		}
	}
	if err := sync(service.MirrorSettings{Range: ">=1.0.0,<2.0.0"}); err != nil {
		t.Fatal(err)
	}
	expect("1.5.0")
	publish(t, up, "1.6.0", "6.0.0")
	if err := sync(service.MirrorSettings{Range: "2.0.0"}); err != nil {
		t.Fatal(err)
	}
	expect("2.0.0 1.6.0 1.5.0")
	if err := sync(service.MirrorSettings{Versions: 1}); err != nil { // "mirror collection" adds the latest
		t.Fatal(err)
	}
	expect("6.0.0 2.0.0 1.6.0 1.5.0")
	publish(t, up, "7.0.0")
	if err := sync(service.MirrorSettings{Range: "9.9.9"}); err == nil || !strings.Contains(err.Error(), "9.9.9") {
		t.Errorf("missing version: %v", err)
	}
	expect("7.0.0 6.0.0 2.0.0 1.6.0 1.5.0") // a range does not reduce it, nor does the missing version
	if _, _, err := s.SetMirror(ctx, model.MirrorCollection, "netbox", "netbox", service.MirrorSettings{Range: "~1"}); err == nil {
		t.Error("invalid range accepted")
	}

	for _, v := range []string{"v1.0.0", "v2.0.0"} {
		if _, err := up.ImportRole(ctx, service.System, service.RoleImport{Namespace: "geer", Name: "r", Version: v,
			Body: bytes.NewReader(testutil.Role(t, "r"))}); err != nil {
			t.Fatal(err)
		}
	}
	m, _, err := s.SetMirror(ctx, model.MirrorRole, "geer", "r", service.MirrorSettings{Source: url, Range: "v1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := s.SyncMirror(ctx, m); err != nil || len(res.Added) != 1 || res.Added[0] != "v1.0.0" {
		t.Errorf("role: %+v, %v", res, err)
	}
}
