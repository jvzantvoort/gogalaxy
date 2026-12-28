package service_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestCollectionDocs(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	var versions []string
	for i := range 12 { // more than are kept in memory
		versions = append(versions, fmt.Sprintf("1.%d.0", i))
	}
	publish(t, s, versions...)
	cols, err := s.Store.Collections().ListCollections(ctx, "published")
	if err != nil || len(cols) != 1 {
		t.Fatal(cols, err)
	}
	ns, name := cols[0].Namespace, cols[0].Name
	var wg sync.WaitGroup
	for i := range 60 {
		wg.Go(func() {
			if d, err := s.CollectionDocs(ctx, nil, "published", ns, name, versions[i%len(versions)]); err != nil || d.Readme == "" {
				t.Error(d, err)
			}
		})
	}
	wg.Wait()

	// The last ones come from memory; a missing or damaged archive is an error.
	if _, err := s.CollectionDocs(ctx, nil, "published", ns, name, "1.11.0"); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(s.Cfg.Storage.Path, "artifacts", "collections", "*.tar.gz"))
	for _, f := range files {
		if err := os.WriteFile(f, []byte("damaged"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CollectionDocs(ctx, nil, "published", ns, name, "1.11.0"); err != nil {
		t.Error("not kept in memory:", err)
	}
	failed := 0
	for _, v := range versions {
		if _, err := s.CollectionDocs(ctx, nil, "published", ns, name, v); err != nil {
			failed++
		}
	}
	if failed == 0 {
		t.Error("no error for damaged archives")
	}
}
