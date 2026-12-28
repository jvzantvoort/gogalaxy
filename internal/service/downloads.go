package service

import (
	"context"
	"errors"
	"time"

	"github.com/jvzantvoort/gogalaxy/internal/storage"
)

// downloadKey identifies a collection, or a role when repo is empty.
type downloadKey struct{ repo, namespace, name string }

// CountRoleDownload records an install of the role. While the download
// counter is started the count is buffered in memory and written in batches,
// otherwise it is stored right away.
func (s *Service) CountRoleDownload(ctx context.Context, namespace, name string) {
	s.countDownload(ctx, downloadKey{"", namespace, name})
}

// CountCollectionDownload is CountRoleDownload for a collection.
func (s *Service) CountCollectionDownload(ctx context.Context, repo, namespace, name string) {
	s.countDownload(ctx, downloadKey{repo, namespace, name})
}

func (s *Service) countDownload(ctx context.Context, key downloadKey) {
	s.downloads.mu.Lock()
	if s.downloads.buffered {
		if s.downloads.pending == nil {
			s.downloads.pending = map[downloadKey]int64{}
		}
		s.downloads.pending[key]++
		s.downloads.mu.Unlock()
		return
	}
	s.downloads.mu.Unlock()
	s.addDownloads(ctx, key, 1)
}

func (s *Service) addDownloads(ctx context.Context, key downloadKey, n int64) {
	var err error
	if key.repo == "" {
		err = s.Store.Roles().AddDownloads(ctx, key.namespace, key.name, n)
	} else {
		err = s.Store.Collections().AddDownloads(ctx, key.repo, key.namespace, key.name, n)
	}
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		s.Log.Warn("counting downloads", "repository", key.repo, "name", key.namespace+"."+key.name, "error", err)
	}
}

// FlushDownloads writes buffered download counts to storage.
func (s *Service) FlushDownloads(ctx context.Context) {
	s.downloads.mu.Lock()
	pending := s.downloads.pending
	s.downloads.pending = nil
	s.downloads.mu.Unlock()
	for key, n := range pending {
		s.addDownloads(ctx, key, n)
	}
}

// StartDownloadCounter buffers download counts and flushes them every
// interval; counting per request would otherwise cost a synchronous disk
// write on every install. Buffering is active when it returns. The
// returned stop function ends buffering and flushes what is pending.
func (s *Service) StartDownloadCounter(interval time.Duration) (stop func()) {
	s.downloads.mu.Lock()
	s.downloads.buffered = true
	s.downloads.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				s.FlushDownloads(ctx)
			case <-ctx.Done():
				return
			}
		}
	}()
	return func() {
		cancel()
		<-done
		s.downloads.mu.Lock()
		s.downloads.buffered = false
		s.downloads.mu.Unlock()
		s.FlushDownloads(context.Background())
	}
}
