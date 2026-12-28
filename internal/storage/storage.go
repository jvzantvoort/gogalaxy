// Package storage defines the persistence interfaces used by gogalaxy and a
// registry of drivers implementing them.
//
// A driver registers itself from an init function:
//
//	func init() { storage.Register("file", New) }
//
// and is selected through the storage.driver configuration key.
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/jvzantvoort/gogalaxy/internal/config"
	"github.com/jvzantvoort/gogalaxy/internal/model"
)

var (
	// ErrNotFound is returned when a requested object does not exist.
	ErrNotFound = errors.New("not found")
	// ErrExists is returned when creating an object that already exists.
	ErrExists = errors.New("already exists")
	// ErrInUse is returned by Backuper.Restore when another process uses the data.
	ErrInUse = errors.New("the data is in use by another process")
)

// Store gives access to all persisted data.
type Store interface {
	Users() UserStore
	Tokens() TokenStore
	Namespaces() NamespaceStore
	Collections() CollectionStore
	Roles() RoleStore
	Tasks() TaskStore
	Mirrors() MirrorStore
	Artifacts() ArtifactStore
	// Lock keeps all other writers out, also those in other processes, until
	// unlock is called. Take it around reading, changing and saving an object.
	// Calls made with the returned context do not wait for the lock again;
	// that context must not be used after unlock or by another goroutine.
	Lock(ctx context.Context) (locked context.Context, unlock func(), err error)
	Close() error
}

// UserStore persists user accounts.
type UserStore interface {
	Get(ctx context.Context, username string) (*model.User, error)
	List(ctx context.Context) ([]*model.User, error)
	// Create stores a new user and assigns its ID.
	Create(ctx context.Context, u *model.User) error
	Update(ctx context.Context, u *model.User) error
	Delete(ctx context.Context, username string) error
}

// TokenStore persists API tokens. Implementations must only keep a hash of
// the token, never the token itself.
type TokenStore interface {
	// Lookup returns the username owning the token.
	Lookup(ctx context.Context, token string) (string, error)
	// Set stores a token. It replaces the token of the user with the same name.
	Set(ctx context.Context, username, name, token string) error
	// List returns the tokens of the user, sorted by name.
	List(ctx context.Context, username string) ([]model.Token, error)
	// Revoke removes the token of the user with the given name.
	Revoke(ctx context.Context, username, name string) error
	// RevokeAll removes all tokens of the user, if any.
	RevokeAll(ctx context.Context, username string) error
}

// NamespaceStore persists namespaces.
type NamespaceStore interface {
	Get(ctx context.Context, name string) (*model.Namespace, error)
	List(ctx context.Context) ([]*model.Namespace, error)
	// Create stores a new namespace and assigns its ID.
	Create(ctx context.Context, ns *model.Namespace) error
	Update(ctx context.Context, ns *model.Namespace) error
	Delete(ctx context.Context, name string) error
}

// CollectionStore persists collections per repository.
type CollectionStore interface {
	ListCollections(ctx context.Context, repo string) ([]*model.Collection, error)
	GetCollection(ctx context.Context, repo, namespace, name string) (*model.Collection, error)
	UpdateCollection(ctx context.Context, repo string, c *model.Collection) error
	ListVersions(ctx context.Context, repo, namespace, name string) ([]*model.CollectionVersion, error)
	GetVersion(ctx context.Context, repo, namespace, name, version string) (*model.CollectionVersion, error)
	// CreateVersion stores a new version, creating the collection when needed.
	CreateVersion(ctx context.Context, repo string, cv *model.CollectionVersion) error
	// DeleteVersion removes a version and the collection once it has no versions left.
	DeleteVersion(ctx context.Context, repo, namespace, name, version string) error
	// AddDownloads adds n to the download counter of the collection. It does
	// not count as a change for ChangeTracker.
	AddDownloads(ctx context.Context, repo, namespace, name string, n int64) error
}

// RoleStore persists legacy roles.
type RoleStore interface {
	List(ctx context.Context) ([]*model.Role, error)
	Get(ctx context.Context, namespace, name string) (*model.Role, error)
	GetByID(ctx context.Context, id int64) (*model.Role, error)
	// Save creates or updates a role, assigning IDs to the role and to new versions.
	Save(ctx context.Context, r *model.Role) error
	Delete(ctx context.Context, namespace, name string) error
	// AddDownloads adds n to the download counter of the role.
	AddDownloads(ctx context.Context, namespace, name string, n int64) error
}

// TaskStore persists import tasks.
type TaskStore interface {
	Get(ctx context.Context, id string) (*model.Task, error)
	Save(ctx context.Context, t *model.Task) error
	// DeleteBefore removes the tasks that were last saved before t.
	DeleteBefore(ctx context.Context, t time.Time) (deleted int, err error)
}

// MirrorStore persists mirrors, identified by kind, namespace and name.
type MirrorStore interface {
	List(ctx context.Context) ([]*model.Mirror, error)
	Get(ctx context.Context, kind, namespace, name string) (*model.Mirror, error)
	// Save creates or replaces a mirror.
	Save(ctx context.Context, m *model.Mirror) error
	Delete(ctx context.Context, kind, namespace, name string) error
}

// Artifact kinds.
const (
	KindCollection = "collections"
	KindRole       = "roles"
)

// Blob is an opened artifact.
type Blob struct {
	io.ReadSeekCloser
	Size    int64
	ModTime time.Time
}

// ArtifactStore persists archive files.
type ArtifactStore interface {
	Put(ctx context.Context, kind, filename string, r io.Reader) error
	Open(ctx context.Context, kind, filename string) (*Blob, error)
	Delete(ctx context.Context, kind, filename string) error
}

// ChangeTracker is optionally implemented by a Store that can cheaply report
// whether collection data changed, including changes made by other processes
// (e.g. CLI commands writing to the same storage). The token is opaque: any
// difference from a previously returned value means "changed".
type ChangeTracker interface {
	CollectionsGeneration(ctx context.Context) (string, error)
}

// Backuper is optionally implemented by a Store that can be backed up.
type Backuper interface {
	// Backup writes all data to w. The store can be in use.
	Backup(ctx context.Context, w io.Writer) error
	// Restore replaces all data with a backup. It fails with ErrInUse when
	// another process uses the store. before, if set, is called after the
	// backup was verified and before anything is changed.
	Restore(ctx context.Context, r io.Reader, before func() error) error
}

// AsBackuper returns the Backuper of s, looking through wrappers that have
// an Unwrap method.
func AsBackuper(s Store) (Backuper, bool) {
	return find[Backuper](s)
}

// IDChecker is optionally implemented by a Store that can check its numeric IDs.
type IDChecker interface {
	// CheckIDs describes the objects without a unique ID. With repair they
	// get a new one.
	CheckIDs(ctx context.Context, repair bool) (problems []string, err error)
}

// AsIDChecker returns the IDChecker of s, like AsBackuper.
func AsIDChecker(s Store) (IDChecker, bool) { return find[IDChecker](s) }

func find[T any](s Store) (T, bool) {
	for {
		if t, ok := s.(T); ok {
			return t, true
		}
		w, ok := s.(interface{ Unwrap() Store })
		if !ok {
			var none T
			return none, false
		}
		s = w.Unwrap()
	}
}

// SearchHit is a collection version matched by CollectionSearcher.Search.
type SearchHit struct {
	Collection *model.Collection
	Version    *model.CollectionVersion
	// Highest reports whether Version is the collection's highest version
	// (see model.HighestVersion).
	Highest bool
}

// CollectionSearcher is optionally implemented by a CollectionStore that can
// filter versions without materialising a whole repository. match receives
// shared values that must not be modified; returned hits are copies.
type CollectionSearcher interface {
	Search(ctx context.Context, repo string, match func(SearchHit) bool) ([]SearchHit, error)
}

// Factory creates a Store from configuration.
type Factory func(cfg config.StorageConfig) (Store, error)

var (
	mu      sync.RWMutex
	drivers = map[string]Factory{}
)

// Register makes a storage driver available by name.
func Register(name string, f Factory) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := drivers[name]; dup {
		panic("storage: driver registered twice: " + name)
	}
	drivers[name] = f
}

// Drivers lists the registered driver names.
func Drivers() []string {
	mu.RLock()
	defer mu.RUnlock()
	names := make([]string, 0, len(drivers))
	for n := range drivers {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Open creates the store selected by cfg.Driver.
func Open(cfg config.StorageConfig) (Store, error) {
	mu.RLock()
	f, ok := drivers[cfg.Driver]
	mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown storage driver %q (available: %v)", cfg.Driver, Drivers())
	}
	return f(cfg)
}
