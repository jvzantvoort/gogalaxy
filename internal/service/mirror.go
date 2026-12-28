package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jvzantvoort/gogalaxy/internal/config"
	"github.com/jvzantvoort/gogalaxy/internal/galaxy"
	"github.com/jvzantvoort/gogalaxy/internal/importer"
	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/semver"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
)

// mirrorRetry is the wait after a failed check, unless the interval is shorter.
const mirrorRetry = time.Hour

// mirrorInterrupted is the status while a check runs. It remains when the
// process is killed, so that the check is retried.
const mirrorInterrupted = "check started but not finished"

// jobStopped is the status of a check or backup that was cancelled.
const jobStopped = "interrupted"

// MirrorSettings are the settings of a mirror; empty fields are left as they
// are, or at the configured default for a new mirror.
type MirrorSettings struct {
	Source     string
	Interval   string
	Versions   int
	Repository string
	// Range adds a version range (of a role: a version). A new mirror then
	// follows only that; without a range a mirror follows the latest versions.
	Range string
	// Dependencies also mirrors the dependencies, from the same source.
	Dependencies *bool
}

// MirrorResult lists what a check did.
type MirrorResult struct {
	Added   []string // versions imported now
	Present []string // selected versions that were there already

	Dependencies []string // dependencies imported now, as "namespace.name version"
	Skipped      []string // dependencies that are not on a Galaxy server
}

// SetMirror creates a mirror or changes its settings. created reports which.
func (s *Service) SetMirror(ctx context.Context, kind, namespace, name string, in MirrorSettings) (m *model.Mirror, created bool, err error) {
	switch kind {
	case model.MirrorCollection:
		if !importer.NameRe.MatchString(namespace) || !importer.NameRe.MatchString(name) {
			return nil, false, newErr(KindInvalid, "invalid collection name %s.%s", namespace, name)
		}
	case model.MirrorRole:
		if err := s.checkRoles(System); err != nil {
			return nil, false, err
		}
		if !importer.RoleNameRe.MatchString(namespace) || !importer.RoleNameRe.MatchString(name) {
			return nil, false, newErr(KindInvalid, "invalid role name %s.%s", namespace, name)
		}
	default:
		return nil, false, newErr(KindInvalid, "invalid mirror kind %q", kind)
	}

	ctx, unlock, err := s.Store.Lock(ctx)
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	m, err = s.Store.Mirrors().Get(ctx, kind, namespace, name)
	if errors.Is(err, storage.ErrNotFound) {
		m, created = &model.Mirror{Kind: kind, Namespace: namespace, Name: name, Created: time.Now().UTC()}, true
	} else if err != nil {
		return nil, false, err
	}
	if in.Source != "" {
		u, err := galaxy.ParseSource(in.Source)
		if err != nil {
			return nil, false, newErr(KindInvalid, "%s", err)
		}
		m.Source = u.String()
	}
	if in.Interval != "" {
		if _, err := config.ParseInterval(in.Interval); err != nil {
			return nil, false, newErr(KindInvalid, "%s", err)
		}
		m.Interval = in.Interval
	}
	if in.Versions < 0 {
		return nil, false, newErr(KindInvalid, "the number of versions must be at least 1")
	}
	if in.Versions > 0 {
		m.Versions = in.Versions
	}
	if in.Repository != "" {
		if err := s.checkRepo(in.Repository); err != nil {
			return nil, false, err
		}
		m.Repository = in.Repository
	}
	if in.Range == "" {
		m.RangesOnly = false
	} else {
		if kind == model.MirrorCollection {
			if _, err := semver.Highest(nil, in.Range); err != nil {
				return nil, false, newErr(KindInvalid, "%s", err)
			}
		} else if !roleVersionRe.MatchString(in.Range) {
			return nil, false, newErr(KindInvalid, "invalid role version %q", in.Range)
		}
		if created {
			m.RangesOnly = true
		}
		if !slices.Contains(m.Ranges, in.Range) {
			m.Ranges = append(m.Ranges, in.Range)
		}
	}
	if in.Dependencies != nil {
		m.Dependencies = *in.Dependencies
	}
	return m, created, s.Store.Mirrors().Save(ctx, m)
}

// EffectiveMirror returns a copy of m with the configured defaults filled in.
func (s *Service) EffectiveMirror(m *model.Mirror) *model.Mirror {
	e := *m
	if e.Source == "" {
		e.Source = s.Cfg.Mirror.Source
	}
	if e.Interval == "" {
		e.Interval = s.Cfg.Mirror.Interval
	}
	if e.Versions == 0 {
		e.Versions = s.Cfg.Mirror.Versions
	}
	if e.Repository == "" && e.Kind == model.MirrorCollection {
		e.Repository = s.Cfg.Content.UploadRepository
	}
	return &e
}

// GetMirror returns a mirror.
func (s *Service) GetMirror(ctx context.Context, kind, namespace, name string) (*model.Mirror, error) {
	m, err := s.Store.Mirrors().Get(ctx, kind, namespace, name)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, newErr(KindNotFound, "There is no mirror of %s %s.%s.", kind, namespace, name)
	}
	return m, err
}

// ListMirrors returns all mirrors.
func (s *Service) ListMirrors(ctx context.Context) ([]*model.Mirror, error) {
	return s.Store.Mirrors().List(ctx)
}

// DeleteMirror stops mirroring; content that was mirrored is kept.
func (s *Service) DeleteMirror(ctx context.Context, kind, namespace, name string) error {
	if _, err := s.GetMirror(ctx, kind, namespace, name); err != nil {
		return err
	}
	return s.Store.Mirrors().Delete(ctx, kind, namespace, name)
}

// MirrorDue returns when m must be checked next.
func (s *Service) MirrorDue(m *model.Mirror) time.Time {
	if m.LastCheck.IsZero() {
		return m.Created
	}
	wait, err := config.ParseInterval(s.EffectiveMirror(m).Interval)
	if err != nil || (m.LastError != "" && wait > mirrorRetry) {
		wait = mirrorRetry
	}
	return m.LastCheck.Add(wait)
}

// SyncMirror checks the source of a mirror and imports missing versions. The
// outcome is recorded on the mirror.
func (s *Service) SyncMirror(ctx context.Context, m *model.Mirror) (*MirrorResult, error) {
	// Recorded first, so that a running server does not start the same check
	// when a CLI command is busy with it.
	res := &MirrorResult{}
	if err := s.setMirrorStatus(ctx, m, time.Now().UTC(), mirrorInterrupted); err != nil {
		return res, err
	}
	err := s.syncMirror(ctx, s.EffectiveMirror(m), res)

	checked, msg := time.Now().UTC(), ""
	switch {
	case err != nil && ctx.Err() != nil:
		checked, msg = time.Time{}, jobStopped // due immediately
	case err != nil:
		msg = err.Error()
	}
	return res, errors.Join(err, s.setMirrorStatus(context.WithoutCancel(ctx), m, checked, msg))
}

// setMirrorStatus updates only the status of the stored mirror: its settings
// may have been changed, or the mirror removed, while a check was running.
func (s *Service) setMirrorStatus(ctx context.Context, m *model.Mirror, checked time.Time, msg string) error {
	ctx, unlock, err := s.Store.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	cur, err := s.Store.Mirrors().Get(ctx, m.Kind, m.Namespace, m.Name)
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	cur.LastCheck, cur.LastError = checked, msg
	if msg == "" {
		cur.LastSuccess = checked
	}
	return s.Store.Mirrors().Save(ctx, cur)
}

func (s *Service) syncMirror(ctx context.Context, m *model.Mirror, res *MirrorResult) error {
	c, err := galaxy.New(m.Source)
	if err != nil {
		return err
	}
	if m.Kind == model.MirrorRole {
		err = s.syncRole(ctx, c, m, res)
	} else {
		err = s.syncCollection(ctx, c, m, res)
	}
	if errors.Is(err, galaxy.ErrNotFound) {
		return newErr(KindNotFound, "%s %s.%s does not exist on %s", m.Kind, m.Namespace, m.Name, m.Source)
	}
	return err
}

func (s *Service) syncCollection(ctx context.Context, c *galaxy.Client, m *model.Mirror, res *MirrorResult) error {
	if err := s.checkRepo(m.Repository); err != nil {
		return err
	}
	all, err := c.CollectionVersions(ctx, m.Namespace, m.Name)
	if err != nil {
		return err
	}
	versions, missing := selectVersions(m, all)
	err = errors.Join(missing, importVersions(ctx, versions, res, func(v string) (bool, error) {
		return s.mirrorCollectionVersion(ctx, c, m.Repository, m.Namespace, m.Name, v)
	}))
	if m.Dependencies && ctx.Err() == nil {
		err = errors.Join(err, s.syncCollectionDependencies(ctx, c, m, slices.Concat(res.Added, res.Present), res))
	}
	return err
}

// mirrorCollectionVersion imports a version unless it is there already.
func (s *Service) mirrorCollectionVersion(ctx context.Context, c *galaxy.Client, repo, namespace, name, v string) (added bool, err error) {
	_, err = s.Store.Collections().GetVersion(ctx, repo, namespace, name, v)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, storage.ErrNotFound) {
		return false, err
	}
	art, err := c.CollectionVersion(ctx, namespace, name, v)
	if err != nil {
		return false, err
	}
	body, err := c.Download(ctx, art.URL)
	if err != nil {
		return false, err
	}
	defer body.Close()
	task, err := s.PublishCollection(ctx, System, PublishRequest{
		Repository: repo, Filename: fmt.Sprintf("%s-%s-%s.tar.gz", namespace, name, v),
		SHA256: art.SHA256, Body: body,
	})
	if err != nil {
		return false, err
	}
	if task.State != model.TaskCompleted {
		return false, errors.New(task.Error.Description)
	}
	return true, nil
}

func (s *Service) syncRole(ctx context.Context, c *galaxy.Client, m *model.Mirror, res *MirrorResult) error {
	remote, err := c.Role(ctx, m.Namespace, m.Name)
	if err != nil {
		return err
	}
	if len(remote.Versions) == 0 {
		return newErr(KindInvalid, "role %s.%s has no versions on %s", m.Namespace, m.Name, m.Source)
	}
	urls, names := roleVersions(remote)
	versions, missing := selectVersions(m, names)
	err = errors.Join(missing, importVersions(ctx, versions, res, func(v string) (bool, error) {
		return s.mirrorRoleVersion(ctx, c, m.Namespace, m.Name, v, remote, urls[v])
	}))
	if m.Dependencies && ctx.Err() == nil && len(res.Added)+len(res.Present) > 0 {
		err = errors.Join(err, s.syncRoleDependencies(ctx, c, m, res))
	}
	return err
}

// roleVersions returns the download URL of every version, and their names.
func roleVersions(r *galaxy.Role) (urls map[string]string, names []string) {
	urls = make(map[string]string, len(r.Versions))
	for _, v := range r.Versions {
		urls[v.Name] = v.URL
		names = append(names, v.Name)
	}
	return urls, names
}

// mirrorRoleVersion imports a version unless it is there already.
func (s *Service) mirrorRoleVersion(ctx context.Context, c *galaxy.Client, namespace, name, v string, remote *galaxy.Role, url string) (added bool, err error) {
	local, err := s.Store.Roles().Get(ctx, namespace, name)
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return false, err
	}
	if local != nil && local.Version(v) != nil {
		return false, nil
	}
	body, err := c.Download(ctx, url)
	if err != nil {
		return false, err
	}
	defer body.Close()
	_, err = s.ImportRole(ctx, System, RoleImport{
		Namespace: namespace, Name: name, Version: v,
		GithubUser: remote.GithubUser, GithubRepo: remote.GithubRepo, Body: body,
	})
	return err == nil, err
}

// importVersions runs imp for every version. A version that fails does not
// keep the others from being imported.
func importVersions(ctx context.Context, versions []string, res *MirrorResult, imp func(string) (bool, error)) error {
	var errs []error
	for _, v := range versions {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		added, err := imp(v)
		switch {
		case err != nil:
			// %v: a missing version does not mean that the content is missing.
			errs = append(errs, fmt.Errorf("version %s: %v", v, err)) //nolint:errorlint // see above
		case added:
			res.Added = append(res.Added, v)
		default:
			res.Present = append(res.Present, v)
		}
	}
	return errors.Join(errs...)
}

// selectVersions returns the versions that m asks for, lowest first, and an
// error for the ranges without any.
func selectVersions(m *model.Mirror, all []string) ([]string, error) {
	var out []string
	if !m.RangesOnly {
		out = latestVersions(all, m.Versions)
	}
	var errs []error
	for _, r := range m.Ranges {
		var v string
		var err error
		if m.Kind == model.MirrorCollection {
			v, err = semver.Highest(all, r)
		} else if slices.Contains(all, r) {
			v = r
		}
		if err == nil && v == "" {
			err = newErr(KindInvalid, "there is no version %s of %s.%s on %s", r, m.Namespace, m.Name, m.Source)
		}
		if err != nil {
			errs = append(errs, err)
		} else {
			out = append(out, v)
		}
	}
	semver.Sort(out)
	return slices.Compact(out), errors.Join(errs...)
}

// latestVersions returns the n highest versions, lowest first. Pre-releases
// only count when there are no other versions.
func latestVersions(all []string, n int) []string {
	stable := slices.DeleteFunc(slices.Clone(all), func(v string) bool {
		p, err := semver.Parse(strings.TrimPrefix(v, "v"))
		return err == nil && p.IsPrerelease()
	})
	if len(stable) == 0 {
		stable = slices.Clone(all)
	}
	semver.Sort(stable)
	stable = slices.Compact(stable)
	return stable[max(0, len(stable)-n):]
}

// SyncDueMirrors checks the mirrors that are due, one after the other.
func (s *Service) SyncDueMirrors(ctx context.Context) {
	all, err := s.ListMirrors(ctx)
	if err != nil {
		s.Log.Error("listing mirrors", "error", err)
		return
	}
	for _, m := range all {
		if ctx.Err() != nil {
			return
		}
		// Read again: earlier checks may have taken a while.
		m, err := s.Store.Mirrors().Get(ctx, m.Kind, m.Namespace, m.Name)
		if err != nil || time.Now().Before(s.MirrorDue(m)) {
			continue
		}
		log := s.Log.With("kind", m.Kind, "name", m.Namespace+"."+m.Name, "source", s.EffectiveMirror(m).Source)
		res, err := s.SyncMirror(ctx, m)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			log.Error("mirror check failed", "added", res.Added, "dependencies", res.Dependencies, "error", err)
		default:
			log.Info("mirror checked", "added", res.Added, "dependencies", res.Dependencies)
		}
	}
}

// StartMirroring looks for mirrors that are due now and every poll. The
// returned stop function aborts a running check and waits for it.
func (s *Service) StartMirroring(poll time.Duration) (stop func()) {
	return periodically(poll, s.SyncDueMirrors)
}
