package service

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/jvzantvoort/gogalaxy/internal/docs"
	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
)

// docsCacheSize is the number of collection versions of which the
// documentation is kept in memory; a large one takes some tens of MB.
const docsCacheSize = 8

type cachedDocs struct {
	sha256 string
	docs   *docs.Docs
	err    error
}

type docsCache struct {
	// loading admits one reader of archives at a time, so that visitors
	// cannot make the server read many of them at once.
	loading chan struct{}
	mu      sync.Mutex
	entries []cachedDocs // most recently used first
}

func (c *docsCache) get(sha256 string) (cachedDocs, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := slices.IndexFunc(c.entries, func(e cachedDocs) bool { return e.sha256 == sha256 })
	if i < 0 {
		return cachedDocs{}, false
	}
	e := c.entries[i]
	copy(c.entries[1:], c.entries[:i])
	c.entries[0] = e
	return e, true
}

func (c *docsCache) add(e cachedDocs) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = slices.Insert(c.entries, 0, e)
	if len(c.entries) > docsCacheSize {
		c.entries = slices.Delete(c.entries, docsCacheSize, len(c.entries))
	}
}

// CollectionDocs returns the documentation in a collection version. The
// result is shared and must not be changed.
func (s *Service) CollectionDocs(ctx context.Context, u *model.User, repo, namespace, name, version string) (*docs.Docs, error) {
	cv, err := s.GetVersion(ctx, u, repo, namespace, name, version)
	if err != nil {
		return nil, err
	}
	if e, ok := s.docs.get(cv.Artifact.SHA256); ok {
		return e.docs, e.err
	}
	select {
	case s.docs.loading <- struct{}{}:
		defer func() { <-s.docs.loading }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if e, ok := s.docs.get(cv.Artifact.SHA256); ok { // read while waiting
		return e.docs, e.err
	}
	blob, err := s.Store.Artifacts().Open(ctx, storage.KindCollection, cv.Artifact.Filename)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, newErr(KindNotFound, "Artifact %s is missing from storage.", cv.Artifact.Filename)
	}
	if err != nil {
		return nil, err
	}
	defer blob.Close()
	d, err := docs.Load(blob, cv.FQCN(), cv.Metadata.Readme)
	if err != nil {
		s.Log.Warn("reading documentation", "file", cv.Artifact.Filename, "error", err)
	}
	s.docs.add(cachedDocs{cv.Artifact.SHA256, d, err})
	return d, err
}
