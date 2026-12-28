package service

import "time"

// AgeSources makes the results of source tests older.
func AgeSources(s *Service, d time.Duration) {
	s.sources.mu.Lock()
	defer s.sources.mu.Unlock()
	for k, st := range s.sources.results {
		st.Tested = st.Tested.Add(-d)
		s.sources.results[k] = st
	}
}
