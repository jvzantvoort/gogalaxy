package service

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/jvzantvoort/gogalaxy/internal/config"
	"github.com/jvzantvoort/gogalaxy/internal/galaxy"
	"github.com/jvzantvoort/gogalaxy/internal/model"
)

// parallelTests is the number of sources that are tested at the same time.
const parallelTests = 4

// SourceStatus is the result of testing a server that is mirrored from.
type SourceStatus struct {
	URL string
	// Mirrors is the number of mirrors that use it.
	Mirrors int
	// Tested is zero until the first test is done.
	Tested time.Time
	Works  bool
	// Since is when a test first had the current result.
	Since time.Time
	// Reason says why it does not work, in words that are fit for everybody.
	Reason string

	apis []string
}

// sourceTests keeps the results in memory: they are about this moment.
type sourceTests struct {
	mu      sync.Mutex
	results map[string]SourceStatus
}

// Sources returns the servers that are mirrored from, with the result of
// their last test.
func (s *Service) Sources(ctx context.Context) ([]SourceStatus, error) {
	mirrors, err := s.ListMirrors(ctx)
	if err != nil {
		return nil, err
	}
	s.sources.mu.Lock()
	defer s.sources.mu.Unlock()
	found := map[string]SourceStatus{}
	for _, m := range mirrors {
		source := s.EffectiveMirror(m).Source
		if u, err := galaxy.ParseSource(source); err == nil {
			source = u.String() // the same server can be written in several ways
		}
		st, ok := found[source]
		if !ok {
			st = s.sources.results[source]
			st.URL, st.Mirrors, st.apis = source, 0, nil
		}
		st.Mirrors++
		api := "v3"
		if m.Kind == model.MirrorRole {
			api = "v1"
		}
		if !slices.Contains(st.apis, api) {
			st.apis = append(st.apis, api)
		}
		found[source] = st
	}
	return slices.SortedFunc(maps.Values(found), func(a, b SourceStatus) int { return cmp.Compare(a.URL, b.URL) }), nil
}

// TestDueSources tests the sources without a recent result.
func (s *Service) TestDueSources(ctx context.Context) {
	sources, err := s.Sources(ctx)
	if err != nil {
		s.Log.Error("listing mirrors", "error", err)
		return
	}
	s.forgetSources(sources)
	interval, err := config.ParseInterval(s.Cfg.Mirror.TestInterval)
	if err != nil {
		interval = time.Hour // the configuration was checked before
	}
	slots := make(chan struct{}, parallelTests)
	var wg sync.WaitGroup
	for _, st := range sources {
		if time.Since(st.Tested) < interval {
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			s.testSource(ctx, st)
		})
	}
	wg.Wait()
}

func (s *Service) testSource(ctx context.Context, st SourceStatus) {
	err := galaxy.Check(ctx, st.URL, st.apis...)
	if ctx.Err() != nil {
		return // the server stops
	}
	first, worked := st.Tested.IsZero(), st.Works
	st.Tested, st.Works, st.Reason = time.Now().UTC(), err == nil, ""
	if err != nil {
		st.Reason = galaxy.Reason(err)
	}
	if first || worked != st.Works {
		st.Since = st.Tested
		switch {
		case err != nil:
			s.Log.Warn("mirror source does not work", "source", st.URL, "error", err)
		case !first:
			s.Log.Info("mirror source works again", "source", st.URL)
		}
	}
	s.sources.mu.Lock()
	defer s.sources.mu.Unlock()
	if s.sources.results == nil {
		s.sources.results = map[string]SourceStatus{}
	}
	s.sources.results[st.URL] = st
}

// forgetSources drops the results of sources without mirrors.
func (s *Service) forgetSources(current []SourceStatus) {
	s.sources.mu.Lock()
	defer s.sources.mu.Unlock()
	maps.DeleteFunc(s.sources.results, func(source string, _ SourceStatus) bool {
		return !slices.ContainsFunc(current, func(st SourceStatus) bool { return st.URL == source })
	})
}

// StartSourceTests looks now and every poll for sources that have to be
// tested, so that new mirrors do not wait for the interval.
func (s *Service) StartSourceTests(poll time.Duration) (stop func()) {
	return periodically(poll, s.TestDueSources)
}
