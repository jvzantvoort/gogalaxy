package file

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/jvzantvoort/gogalaxy/internal/model"
	"github.com/jvzantvoort/gogalaxy/internal/storage"
)

// idRef points at the ID of a stored object.
type idRef struct {
	name    string
	created time.Time
	id      *int64
	changed *bool // set when the object has to be saved
}

// CheckIDs implements storage.IDChecker. Versions up to 0.4.0 could assign
// an ID twice when several processes wrote at the same time.
func (s *Store) CheckIDs(ctx context.Context, repair bool) ([]string, error) {
	ctx, unlock, err := s.Lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()

	userList, err := s.Users().List(ctx)
	if err != nil {
		return nil, err
	}
	nsList, err := s.Namespaces().List(ctx)
	if err != nil {
		return nil, err
	}
	roleList, err := s.Roles().List(ctx)
	if err != nil {
		return nil, err
	}
	seqPath := filepath.Join(s.root, "sequences.json")
	seq := map[string]int64{}
	if err := readJSON(seqPath, &seq); err != nil && !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}

	var problems []string
	saveUser, saveNS, saveRole := make([]bool, len(userList)), make([]bool, len(nsList)), make([]bool, len(roleList))
	var refs []idRef
	for i, u := range userList {
		refs = append(refs, idRef{"user " + u.Username, u.Created, &u.ID, &saveUser[i]})
	}
	problems = append(problems, fixIDs(refs, seq, "user", repair)...)
	refs = nil
	for i, n := range nsList {
		refs = append(refs, idRef{"namespace " + n.Name, n.Created, &n.ID, &saveNS[i]})
	}
	problems = append(problems, fixIDs(refs, seq, "namespace", repair)...)
	refs = nil
	var versions []idRef
	for i, r := range roleList {
		name := "role " + r.Namespace + "." + r.Name
		refs = append(refs, idRef{name, r.Created, &r.ID, &saveRole[i]})
		for j := range r.Versions {
			v := &r.Versions[j]
			versions = append(versions, idRef{name + " version " + v.Name, v.Created, &v.ID, &saveRole[i]})
		}
	}
	problems = append(problems, fixIDs(refs, seq, "role", repair)...)
	problems = append(problems, fixIDs(versions, seq, "role_version", repair)...)
	if len(problems) == 0 || !repair {
		return problems, nil
	}

	// First, so that an interrupted repair cannot hand out an ID again.
	if err := writeJSON(seqPath, seq); err != nil {
		return problems, err
	}
	if err := saveChanged(userList, saveUser, func(u *model.User) error { return s.Users().Update(ctx, u) }); err != nil {
		return problems, err
	}
	if err := saveChanged(nsList, saveNS, func(n *model.Namespace) error { return s.Namespaces().Update(ctx, n) }); err != nil {
		return problems, err
	}
	if err := saveChanged(roleList, saveRole, func(r *model.Role) error { return s.Roles().Save(ctx, r) }); err != nil {
		return problems, err
	}
	// The index entry of a duplicate ID may point to the role that lost it.
	for _, r := range roleList {
		if err := (roles{s}).writeIndex(r); err != nil {
			return problems, err
		}
	}
	return problems, nil
}

func saveChanged[T any](items []*T, changed []bool, save func(*T) error) error {
	for i, item := range items {
		if changed[i] {
			if err := save(item); err != nil {
				return err
			}
		}
	}
	return nil
}

// fixIDs finds duplicate IDs in refs, and a sequence that is behind them.
// The oldest object keeps its ID; with repair the others get a new one.
func fixIDs(refs []idRef, seq map[string]int64, sequence string, repair bool) []string {
	slices.SortStableFunc(refs, func(a, b idRef) int {
		return cmp.Or(a.created.Compare(b.created), cmp.Compare(a.name, b.name))
	})
	var problems []string
	owner := map[int64]string{}
	var highest int64
	for _, r := range refs {
		highest = max(highest, *r.id)
	}
	if seq[sequence] < highest {
		problems = append(problems, fmt.Sprintf("the last %s ID is recorded as %d but %d is in use", sequence, seq[sequence], highest))
		seq[sequence] = highest
	}
	for _, r := range refs {
		first, dup := owner[*r.id]
		if !dup && *r.id != 0 {
			owner[*r.id] = r.name
			continue
		}
		msg := fmt.Sprintf("%s has no ID", r.name)
		if dup {
			msg = fmt.Sprintf("%s has the same ID (%d) as %s", r.name, *r.id, first)
		}
		if repair {
			seq[sequence]++
			*r.id, *r.changed = seq[sequence], true
			msg += fmt.Sprintf(", changed to %d", *r.id)
		}
		problems = append(problems, msg)
	}
	return problems
}
