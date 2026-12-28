package service

import (
	"context"
	"fmt"
	"time"
)

// ContentStatus counts stored content.
type ContentStatus struct {
	Count    int   `json:"count"`
	Versions int   `json:"versions"`
	Bytes    int64 `json:"bytes"`
}

// MirrorStatus summarises the mirrors.
type MirrorStatus struct {
	Count       int       `json:"count"`
	LastSuccess time.Time `json:"last_success,omitzero"`
	NextCheck   time.Time `json:"next_check,omitzero"`
}

// Status describes the stored data and the periodic jobs.
type Status struct {
	Collections ContentStatus `json:"collections"`
	Roles       ContentStatus `json:"roles"`
	Namespaces  int           `json:"namespaces"`
	Users       int           `json:"users"`
	Mirrors     MirrorStatus  `json:"mirrors"`
	// Backups is nil without a schedule.
	Backups *BackupSchedule `json:"backup_schedule"`
	// LastBackup is the newest backup of any kind.
	LastBackup time.Time `json:"last_backup,omitzero"`
	// Problems need attention, such as failed jobs.
	Problems []string `json:"problems"`
}

// Status collects the status of the data; it does not change anything.
func (s *Service) Status(ctx context.Context) (*Status, error) {
	st := &Status{Problems: []string{}}
	files := map[string]bool{} // repositories can share artifacts
	for _, repo := range s.Cfg.Content.Repositories {
		all, err := s.Store.Collections().ListCollections(ctx, repo)
		if err != nil {
			return nil, err
		}
		st.Collections.Count += len(all)
		for _, c := range all {
			versions, err := s.Store.Collections().ListVersions(ctx, repo, c.Namespace, c.Name)
			if err != nil {
				return nil, err
			}
			st.Collections.Versions += len(versions)
			for _, v := range versions {
				if !files[v.Artifact.Filename] {
					files[v.Artifact.Filename] = true
					st.Collections.Bytes += v.Artifact.Size
				}
			}
		}
	}
	roles, err := s.Store.Roles().List(ctx)
	if err != nil {
		return nil, err
	}
	st.Roles.Count = len(roles)
	for _, r := range roles {
		st.Roles.Versions += len(r.Versions)
		for _, v := range r.Versions {
			st.Roles.Bytes += v.Artifact.Size
		}
	}
	namespaces, err := s.Store.Namespaces().List(ctx)
	if err != nil {
		return nil, err
	}
	users, err := s.Store.Users().List(ctx)
	if err != nil {
		return nil, err
	}
	st.Namespaces, st.Users = len(namespaces), len(users)

	mirrors, err := s.ListMirrors(ctx)
	if err != nil {
		return nil, err
	}
	st.Mirrors.Count = len(mirrors)
	for _, m := range mirrors {
		if m.LastSuccess.After(st.Mirrors.LastSuccess) {
			st.Mirrors.LastSuccess = m.LastSuccess
		}
		if due := s.MirrorDue(m); st.Mirrors.NextCheck.IsZero() || due.Before(st.Mirrors.NextCheck) {
			st.Mirrors.NextCheck = due
		}
		if jobFailed(m.LastError, mirrorInterrupted, m.LastCheck) {
			st.Problems = append(st.Problems, fmt.Sprintf("mirror of %s %s.%s: %s", m.Kind, m.Namespace, m.Name, m.LastError))
		}
	}

	if st.Backups, err = s.GetBackupSchedule(); err != nil {
		return nil, err
	}
	if b := st.Backups; b != nil && jobFailed(b.LastError, backupStopped, b.LastRun) {
		st.Problems = append(st.Problems, "scheduled backup: "+b.LastError)
	}
	backups, err := s.ListBackups()
	if err != nil {
		return nil, err
	}
	if len(backups) > 0 {
		st.LastBackup = backups[0].Created
	}
	return st, nil
}

// jobFailed reports whether the last run of a mirror or backup failed, as
// opposed to one that is running or was stopped together with the server.
// running is the status during a run, which began at started.
func jobFailed(status, running string, started time.Time) bool {
	switch status {
	case "", jobStopped:
		return false
	case running:
		return time.Since(started) > time.Hour // the process was killed
	}
	return true
}
