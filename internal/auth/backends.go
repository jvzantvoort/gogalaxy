package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
)

func init() {
	Register("token", func(d Deps) (Authenticator, error) { return &TokenAuth{store: d.Store}, nil })
	Register("basic", func(d Deps) (Authenticator, error) { return NewBasicAuth(d.Store), nil })
}

// TokenAuth accepts API tokens, sent by ansible-galaxy as
// "Authorization: Token <key>" (or "Bearer <key>").
type TokenAuth struct{ store storage.Store }

func (*TokenAuth) Name() string   { return "token" }
func (*TokenAuth) Scheme() string { return "Token" }

func (t *TokenAuth) Authenticate(r *http.Request) (*model.User, error) {
	scheme, key, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || (!strings.EqualFold(scheme, "Token") && !strings.EqualFold(scheme, "Bearer")) {
		return nil, nil
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, ErrInvalidCredentials
	}
	username, err := t.store.Tokens().Lookup(r.Context(), key)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	return activeUser(r.Context(), t.store, username)
}

// BasicAuth accepts HTTP basic authentication with a local password.
//
// bcrypt is deliberately slow (tens of milliseconds per check), and clients
// configured with a username and password send them on every request, so
// successful verifications are cached briefly. The cache key is derived from
// the stored hash as well, so password changes take effect immediately; the
// user record itself (e.g. is_active) is still read on every request.
//
// Repeated failures are throttled, also for passwords in the cache.
type BasicAuth struct {
	store    storage.Store
	throttle *throttle

	mu    sync.Mutex
	valid map[[32]byte]time.Time
}

const (
	basicCacheTTL  = 5 * time.Minute
	basicCacheSize = 10000
)

// NewBasicAuth creates the basic authentication backend.
func NewBasicAuth(store storage.Store) *BasicAuth {
	noUserHash() // not during the first login, which would take longer
	return &BasicAuth{store: store, throttle: newThrottle(), valid: map[[32]byte]time.Time{}}
}

func (*BasicAuth) Name() string   { return "basic" }
func (*BasicAuth) Scheme() string { return "Basic" }

func (b *BasicAuth) Authenticate(r *http.Request) (*model.User, error) {
	username, password, ok := r.BasicAuth()
	if !ok {
		return nil, nil
	}
	addr := clientAddr(r)
	defer b.throttle.lock(addr)()
	if err := b.throttle.check(addr, username); err != nil {
		return nil, err
	}
	u, err := b.verify(r.Context(), username, password)
	switch {
	case err == nil:
		b.throttle.succeeded(addr, username)
	case errors.Is(err, ErrInvalidCredentials):
		b.throttle.failed(addr, username)
	}
	return u, err
}

// noUserHash is compared with when there is no password to check, so that the
// response time does not tell which users exist.
var noUserHash = sync.OnceValue(func() string {
	h, _ := HashPassword("no such user")
	return h
})

func (b *BasicAuth) verify(ctx context.Context, username, password string) (*model.User, error) {
	u, err := activeUser(ctx, b.store, username)
	if err != nil && !errors.Is(err, ErrInvalidCredentials) {
		return nil, err
	}
	if err != nil || u.PasswordHash == "" {
		CheckPassword(noUserHash(), password)
		return nil, ErrInvalidCredentials
	}
	key := sha256.Sum256([]byte(u.PasswordHash + "\x00" + password))
	now := time.Now()

	b.mu.Lock()
	exp, cached := b.valid[key]
	b.mu.Unlock()
	if cached && now.Before(exp) {
		return u, nil
	}
	if !CheckPassword(u.PasswordHash, password) {
		return nil, ErrInvalidCredentials
	}

	b.mu.Lock()
	if len(b.valid) >= basicCacheSize {
		for k, e := range b.valid {
			if now.After(e) {
				delete(b.valid, k)
			}
		}
		if len(b.valid) >= basicCacheSize {
			clear(b.valid)
		}
	}
	b.valid[key] = now.Add(basicCacheTTL)
	b.mu.Unlock()
	return u, nil
}
