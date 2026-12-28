package file

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
)

type users struct{ s *Store }

func (u users) Get(_ context.Context, username string) (*model.User, error) {
	p, err := u.s.path("users", username+".json")
	if err != nil {
		return nil, storage.ErrNotFound
	}
	var out model.User
	if err := readJSON(p, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (u users) List(_ context.Context) ([]*model.User, error) {
	out, err := listJSON[model.User](filepath.Join(u.s.root, "users"))
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, err
}

func (u users) Create(ctx context.Context, user *model.User) error {
	_, unlock, err := u.s.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	p, err := u.s.path("users", user.Username+".json")
	if err != nil {
		return err
	}
	if exists(p) {
		return storage.ErrExists
	}
	if user.ID, err = u.s.nextID("user"); err != nil {
		return err
	}
	return writeJSON(p, user)
}

func (u users) Update(ctx context.Context, user *model.User) error {
	_, unlock, err := u.s.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	p, err := u.s.path("users", user.Username+".json")
	if err != nil {
		return err
	}
	if !exists(p) {
		return storage.ErrNotFound
	}
	return writeJSON(p, user)
}

func (u users) Delete(ctx context.Context, username string) error {
	ctx, unlock, err := u.s.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	p, err := u.s.path("users", username+".json")
	if err != nil {
		return storage.ErrNotFound
	}
	if err := os.Remove(p); err != nil {
		if os.IsNotExist(err) {
			return storage.ErrNotFound
		}
		return err
	}
	return u.s.Tokens().RevokeAll(ctx, username)
}

type tokens struct{ s *Store }

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (t tokens) file(token string) string { return hashToken(token) + ".json" }

func (t tokens) Lookup(_ context.Context, token string) (string, error) {
	var rec model.Token
	if err := readJSON(filepath.Join(t.s.root, "tokens", t.file(token)), &rec); err != nil {
		return "", err
	}
	return rec.Username, nil
}

func (t tokens) Set(ctx context.Context, username, name, token string) error {
	ctx, unlock, err := t.s.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	// The old token goes last, so that a failure does not leave the user
	// without any.
	if err := writeJSON(filepath.Join(t.s.root, "tokens", t.file(token)),
		model.Token{Username: username, Name: name, Created: time.Now().UTC()}); err != nil {
		return err
	}
	_, err = t.remove(ctx, func(file string, rec model.Token) bool {
		return rec.Username == username && rec.Name == name && file != t.file(token)
	})
	return err
}

func (t tokens) List(_ context.Context, username string) ([]model.Token, error) {
	var out []model.Token
	err := t.each(func(_ string, rec model.Token) error {
		if rec.Username == username {
			out = append(out, rec)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, err
}

func (t tokens) Revoke(ctx context.Context, username, name string) error {
	n, err := t.remove(ctx, func(_ string, rec model.Token) bool { return rec.Username == username && rec.Name == name })
	if err == nil && n == 0 {
		return storage.ErrNotFound
	}
	return err
}

func (t tokens) RevokeAll(ctx context.Context, username string) error {
	_, err := t.remove(ctx, func(_ string, rec model.Token) bool { return rec.Username == username })
	return err
}

// remove deletes the tokens that match and returns their number.
func (t tokens) remove(ctx context.Context, match func(file string, rec model.Token) bool) (int, error) {
	_, unlock, err := t.s.Lock(ctx)
	if err != nil {
		return 0, err
	}
	defer unlock()
	n := 0
	err = t.each(func(file string, rec model.Token) error {
		if !match(file, rec) {
			return nil
		}
		n++
		if err := os.Remove(filepath.Join(t.s.root, "tokens", file)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	})
	return n, err
}

// each calls fn for every token. Unreadable files are skipped: they cannot be
// used to log in either.
func (t tokens) each(fn func(file string, rec model.Token) error) error {
	entries, err := os.ReadDir(filepath.Join(t.s.root, "tokens"))
	if err != nil {
		return err
	}
	for _, e := range entries {
		var rec model.Token
		if err := readJSON(filepath.Join(t.s.root, "tokens", e.Name()), &rec); err != nil {
			continue
		}
		if rec.Name == "" { // stored by version 0.4 or older
			rec.Name = model.DefaultToken
		}
		if err := fn(e.Name(), rec); err != nil {
			return err
		}
	}
	return nil
}

type namespaces struct{ s *Store }

func (n namespaces) Get(_ context.Context, name string) (*model.Namespace, error) {
	p, err := n.s.path("namespaces", name+".json")
	if err != nil {
		return nil, storage.ErrNotFound
	}
	var out model.Namespace
	if err := readJSON(p, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (n namespaces) List(_ context.Context) ([]*model.Namespace, error) {
	out, err := listJSON[model.Namespace](filepath.Join(n.s.root, "namespaces"))
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, err
}

func (n namespaces) Create(ctx context.Context, ns *model.Namespace) error {
	_, unlock, err := n.s.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	p, err := n.s.path("namespaces", ns.Name+".json")
	if err != nil {
		return err
	}
	if exists(p) {
		return storage.ErrExists
	}
	if ns.ID, err = n.s.nextID("namespace"); err != nil {
		return err
	}
	return writeJSON(p, ns)
}

func (n namespaces) Update(ctx context.Context, ns *model.Namespace) error {
	_, unlock, err := n.s.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	p, err := n.s.path("namespaces", ns.Name+".json")
	if err != nil {
		return err
	}
	if !exists(p) {
		return storage.ErrNotFound
	}
	return writeJSON(p, ns)
}

func (n namespaces) Delete(ctx context.Context, name string) error {
	_, unlock, err := n.s.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	p, err := n.s.path("namespaces", name+".json")
	if err != nil {
		return storage.ErrNotFound
	}
	if err := os.Remove(p); err != nil {
		if os.IsNotExist(err) {
			return storage.ErrNotFound
		}
		return err
	}
	return nil
}
