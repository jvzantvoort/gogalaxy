package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/service"
)

func TestSources(t *testing.T) {
	ctx := context.Background()
	_, url, online := newSource(t)
	s := newService(t)
	get := func(want int) []service.SourceStatus {
		t.Helper()
		all, err := s.Sources(ctx)
		if err != nil || len(all) != want {
			t.Fatalf("sources: %+v, %v", all, err)
		}
		return all
	}
	s.TestDueSources(ctx)
	get(0)

	for name, source := range map[string]string{"a": url, "b": url + "/"} { // the same server
		if _, _, err := s.SetMirror(ctx, model.MirrorCollection, "ns", name, service.MirrorSettings{Source: source}); err != nil {
			t.Fatal(err)
		}
	}
	if st := get(1)[0]; st.Mirrors != 2 || !st.Tested.IsZero() {
		t.Errorf("before the test: %+v", st)
	}
	s.TestDueSources(ctx)
	first := get(1)[0]
	if !first.Works || first.Tested.IsZero() || first.Since != first.Tested {
		t.Errorf("first test: %+v", first)
	}

	*online = false
	s.TestDueSources(ctx) // too early
	if st := get(1)[0]; st.Tested != first.Tested {
		t.Errorf("tested again too early: %+v", st)
	}
	s.Cfg.Mirror.TestInterval = "1m"
	service.AgeSources(s, 2*time.Minute)
	s.TestDueSources(ctx)
	down := get(1)[0]
	if down.Works || down.Reason != "answers with status 403" || down.Since != down.Tested {
		t.Errorf("down: %+v", down)
	}
	service.AgeSources(s, 2*time.Minute)
	s.TestDueSources(ctx)
	if st := get(1)[0]; st.Since != down.Since || !st.Tested.After(down.Tested) {
		t.Errorf("still down: %+v, before %+v", st, down)
	}

	for _, name := range []string{"a", "b"} {
		if err := s.DeleteMirror(ctx, model.MirrorCollection, "ns", name); err != nil {
			t.Fatal(err)
		}
	}
	s.TestDueSources(ctx)
	get(0)
}
