package service

import (
	"context"
	"time"
)

// taskRetention is how long the records of imports are kept. Clients only
// read them right after an upload.
const taskRetention = 30 * 24 * time.Hour

// StartTaskCleanup removes old import records now and every interval, until
// stop is called.
func (s *Service) StartTaskCleanup(interval time.Duration) (stop func()) {
	return periodically(interval, s.CleanTasks)
}

// CleanTasks removes old import records.
func (s *Service) CleanTasks(ctx context.Context) {
	n, err := s.Store.Tasks().DeleteBefore(ctx, time.Now().Add(-taskRetention))
	if err != nil && ctx.Err() == nil {
		s.Log.Warn("removing old import records", "error", err)
	}
	if n > 0 {
		s.Log.Info("removed old import records", "count", n)
	}
}
