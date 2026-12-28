package service_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jvzantvoort/gogalaxy/internal/model"
)

func TestStatus(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	if st, err := s.Status(ctx); err != nil || len(st.Problems) != 0 || st.Backups != nil || !st.Mirrors.NextCheck.IsZero() {
		t.Fatalf("empty: %+v, %v", st, err)
	}
	publish(t, s, "1.0.0", "2.0.0")
	if _, err := s.SetBackupSchedule(ctx, "1d", 3); err != nil {
		t.Fatal(err)
	}
	s.RunDueBackup(ctx)

	now := time.Now().UTC()
	for name, m := range map[string]model.Mirror{
		"fine":    {LastCheck: now, LastSuccess: now},
		"broken":  {LastCheck: now, LastError: "no such host"},
		"running": {LastCheck: now, LastError: "check started but not finished"},
		"killed":  {LastCheck: now.Add(-2 * time.Hour), LastError: "check started but not finished"},
		"stopped": {LastError: "interrupted"},
	} {
		m.Kind, m.Namespace, m.Name = model.MirrorCollection, "a", name
		if err := s.Store.Mirrors().Save(ctx, &m); err != nil {
			t.Fatal(err)
		}
	}
	st, err := s.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c := st.Collections; c.Count != 1 || c.Versions != 2 || c.Bytes == 0 || st.Namespaces != 1 || st.Mirrors.Count != 5 || st.LastBackup.IsZero() {
		t.Errorf("counts: %+v", st)
	}
	got := strings.Join(st.Problems, "\n")
	if len(st.Problems) != 2 || !strings.Contains(got, "a.broken: no such host") || !strings.Contains(got, "a.killed") {
		t.Errorf("problems:\n%s", got)
	}
}
