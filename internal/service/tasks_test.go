package service_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCleanTasks(t *testing.T) {
	s := newService(t)
	s.CleanTasks(context.Background()) // nothing there yet
	publish(t, s, "1.0.0", "2.0.0")
	files, _ := filepath.Glob(filepath.Join(s.Cfg.Storage.Path, "tasks", "*.json"))
	if len(files) != 2 {
		t.Fatalf("tasks: %v", files)
	}
	old := time.Now().Add(-31 * 24 * time.Hour)
	if err := os.Chtimes(files[0], old, old); err != nil {
		t.Fatal(err)
	}
	s.StartTaskCleanup(time.Hour)()
	s.CleanTasks(context.Background())
	left, _ := filepath.Glob(filepath.Join(s.Cfg.Storage.Path, "tasks", "*.json"))
	if len(left) != 1 || left[0] != files[1] {
		t.Errorf("left: %v, want %s", left, files[1])
	}
}
