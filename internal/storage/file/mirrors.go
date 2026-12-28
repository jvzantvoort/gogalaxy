package file

import (
	"context"
	"os"
	"path/filepath"
	"sort"

	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
)

type mirrors struct{ s *Store }

func (m mirrors) path(kind, namespace, name string) (string, error) {
	return m.s.path("mirrors", kind, namespace+"."+name+".json")
}

func (m mirrors) Get(_ context.Context, kind, namespace, name string) (*model.Mirror, error) {
	p, err := m.path(kind, namespace, name)
	if err != nil {
		return nil, storage.ErrNotFound
	}
	var out model.Mirror
	if err := readJSON(p, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (m mirrors) List(_ context.Context) ([]*model.Mirror, error) {
	var out []*model.Mirror
	for _, kind := range []string{model.MirrorCollection, model.MirrorRole} {
		items, err := listJSON[model.Mirror](filepath.Join(m.s.root, "mirrors", kind))
		if err != nil {
			return nil, err
		}
		sort.Slice(items, func(i, j int) bool {
			return items[i].Namespace+"."+items[i].Name < items[j].Namespace+"."+items[j].Name
		})
		out = append(out, items...)
	}
	return out, nil
}

func (m mirrors) Save(ctx context.Context, mirror *model.Mirror) error {
	_, unlock, err := m.s.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	p, err := m.path(mirror.Kind, mirror.Namespace, mirror.Name)
	if err != nil {
		return err
	}
	return writeJSON(p, mirror)
}

func (m mirrors) Delete(ctx context.Context, kind, namespace, name string) error {
	_, unlock, err := m.s.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	p, err := m.path(kind, namespace, name)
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
