package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jvzantvoort/gogalaxy/internal/galaxy"
	"github.com/jvzantvoort/gogalaxy/internal/importer"
	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/semver"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
)

// maxDependencies guards against a source with endless dependencies.
const maxDependencies = 1000

// dependency is something that parent needs.
type dependency struct {
	name    string // namespace.name
	version string // range of a collection, or version of a role; may be empty
	parent  string
}

// followDependencies handles the dependencies in queue, and theirs, once each.
// A dependency that fails does not keep the others from being imported.
func followDependencies(ctx context.Context, queue []dependency, handle func(d dependency) ([]dependency, error)) error {
	type key struct{ name, version string }
	seen := map[key]bool{}
	var errs []error
	for len(queue) > 0 {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		d := queue[0]
		queue = queue[1:]
		if k := (key{d.name, d.version}); seen[k] {
			continue
		} else if seen[k] = true; len(seen) > maxDependencies {
			return errors.Join(append(errs, errors.New("too many dependencies"))...)
		}
		next, err := handle(d)
		if err != nil {
			// %v: a missing dependency does not mean that the content is missing.
			errs = append(errs, fmt.Errorf("dependency %s of %s: %v", strings.TrimSpace(d.name+" "+d.version), d.parent, err)) //nolint:errorlint // see above
		}
		queue = append(queue, next...)
	}
	return errors.Join(errs...)
}

// syncCollectionDependencies imports what the given versions of m depend on:
// of every dependency the highest version in the required range, which is not
// necessarily one of its latest versions.
func (s *Service) syncCollectionDependencies(ctx context.Context, c *galaxy.Client, m *model.Mirror, versions []string, res *MirrorResult) error {
	of := func(namespace, name, version string) ([]dependency, error) {
		cv, err := s.Store.Collections().GetVersion(ctx, m.Repository, namespace, name, version)
		if err != nil {
			return nil, err
		}
		var out []dependency
		deps := cv.Metadata.Dependencies
		for _, dep := range slices.Sorted(maps.Keys(deps)) {
			out = append(out, dependency{name: dep, version: deps[dep], parent: cv.FQCN() + " " + version})
		}
		return out, nil
	}
	var queue []dependency
	for _, v := range versions {
		deps, err := of(m.Namespace, m.Name, v)
		if err != nil {
			return err
		}
		queue = append(queue, deps...)
	}

	available := map[string][]string{}
	return followDependencies(ctx, queue, func(d dependency) ([]dependency, error) {
		namespace, name, _ := strings.Cut(d.name, ".")
		if !importer.NameRe.MatchString(namespace) || !importer.NameRe.MatchString(name) {
			return nil, errors.New("invalid collection name")
		}
		all, ok := available[d.name]
		if !ok {
			var err error
			if all, err = c.CollectionVersions(ctx, namespace, name); err != nil && !errors.Is(err, galaxy.ErrNotFound) {
				return nil, err
			}
			available[d.name] = all
		}
		version, err := semver.Highest(all, d.version)
		if err != nil {
			return nil, err
		}
		if version == "" { // perhaps it was published here
			local, err := s.Store.Collections().ListVersions(ctx, m.Repository, namespace, name)
			if err != nil && !errors.Is(err, storage.ErrNotFound) {
				return nil, err
			}
			var have []string
			for _, cv := range local {
				have = append(have, cv.Version)
			}
			if version, err = semver.Highest(have, d.version); err != nil {
				return nil, err
			}
			if version == "" {
				return nil, fmt.Errorf("no such version on %s", m.Source)
			}
		}
		added, err := s.mirrorCollectionVersion(ctx, c, m.Repository, namespace, name, version)
		if err != nil {
			return nil, err
		}
		if added {
			res.Dependencies = append(res.Dependencies, d.name+" "+version)
		}
		return of(namespace, name, version)
	})
}

// syncRoleDependencies imports the roles that the newest version of m depends
// on: the version that is asked for, or else the latest.
func (s *Service) syncRoleDependencies(ctx context.Context, c *galaxy.Client, m *model.Mirror, res *MirrorResult) error {
	of := func(namespace, name string) ([]dependency, error) {
		role, err := s.Store.Roles().Get(ctx, namespace, name)
		if err != nil {
			return nil, err
		}
		var out []dependency
		for _, raw := range role.Dependencies {
			d, ok := parseRoleDependency(raw)
			if !ok {
				msg := fmt.Sprintf("%s (needed by %s.%s)", d.name, namespace, name)
				if !slices.Contains(res.Skipped, msg) {
					res.Skipped = append(res.Skipped, msg)
				}
				continue
			}
			if d.name != "" {
				d.parent = namespace + "." + name
				out = append(out, d)
			}
		}
		return out, nil
	}
	queue, err := of(m.Namespace, m.Name)
	if err != nil {
		return err
	}
	return followDependencies(ctx, queue, func(d dependency) ([]dependency, error) {
		namespace, name, _ := strings.Cut(d.name, ".")
		remote, err := c.Role(ctx, namespace, name)
		if err != nil {
			local, lerr := s.Store.Roles().Get(ctx, namespace, name)
			if errors.Is(err, galaxy.ErrNotFound) && lerr == nil && (d.version == "" || local.Version(d.version) != nil) {
				return of(namespace, name) // published here
			}
			return nil, err
		}
		urls, names := roleVersions(remote)
		version := d.version
		if version == "" {
			latest := latestVersions(names, 1)
			if len(latest) == 0 {
				return nil, errors.New("the role has no versions")
			}
			version = latest[0]
		} else if urls[version] == "" {
			return nil, fmt.Errorf("no such version on %s", m.Source)
		}
		added, err := s.mirrorRoleVersion(ctx, c, namespace, name, version, remote, urls[version])
		if err != nil {
			return nil, err
		}
		if added {
			res.Dependencies = append(res.Dependencies, d.name+" "+version)
		}
		return of(namespace, name)
	})
}

// parseRoleDependency reads an item of "dependencies" in meta/main.yml. The
// name is empty for a role that is not from a Galaxy server, but e.g. next to
// the role itself. ok is false for a role at a URL, which cannot be mirrored.
func parseRoleDependency(raw any) (d dependency, ok bool) {
	var src string
	switch v := raw.(type) {
	case string:
		src = v
	case map[string]any:
		for _, key := range []string{"src", "role", "name"} {
			if src, _ = v[key].(string); src != "" {
				break
			}
		}
		if version, set := v["version"]; set && version != nil {
			d.version = fmt.Sprint(version)
		}
	}
	// The old notation is "src,version,name".
	if parts := strings.Split(src, ","); len(parts) > 1 {
		src = parts[0]
		if d.version == "" {
			d.version = strings.TrimSpace(parts[1])
		}
	}
	src = strings.TrimSpace(src)
	if strings.ContainsAny(src, ":/@") {
		return dependency{name: src}, false
	}
	namespace, name, _ := strings.Cut(src, ".")
	if !importer.RoleNameRe.MatchString(namespace) || !importer.RoleNameRe.MatchString(name) {
		return dependency{}, true
	}
	d.name = src
	return d, true
}
