package service

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/jvzantvoort/gogalaxy/internal/importer"
	"github.com/jvzantvoort/gogalaxy/internal/model"
)

// Requirement is an entry of a requirements.yml that can be mirrored.
type Requirement struct {
	Kind      string // model.MirrorCollection or model.MirrorRole
	Namespace string
	Name      string
	Version   string // range of a collection, or version of a role; empty for any
	Source    string // URL of a Galaxy server; empty for the default
}

// ParseRequirements reads a requirements.yml of ansible-galaxy. Entries that
// are not on a Galaxy server, such as Git repositories, are listed in skipped.
func ParseRequirements(data []byte) (reqs []Requirement, skipped []string, err error) {
	var doc any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, nil, newErr(KindInvalid, "invalid requirements file: %s", err)
	}
	var collections, roles any
	switch d := doc.(type) {
	case []any: // the old format, with roles only
		roles = d
	case map[string]any:
		collections, roles = d["collections"], d["roles"]
	}
	for _, part := range []struct {
		kind    string
		entries any
		parse   func(any) (Requirement, string, error)
	}{{model.MirrorCollection, collections, collectionRequirement}, {model.MirrorRole, roles, roleRequirement}} {
		if part.entries == nil {
			continue
		}
		list, ok := part.entries.([]any)
		if !ok {
			return nil, nil, newErr(KindInvalid, "invalid requirements file: %ss must be a list", part.kind)
		}
		for _, raw := range list {
			r, skip, err := part.parse(raw)
			switch {
			case err != nil:
				return nil, nil, newErr(KindInvalid, "invalid requirements file: %s: %s", part.kind, err)
			case skip != "":
				skipped = append(skipped, part.kind+" "+skip)
			default:
				r.Kind = part.kind
				reqs = append(reqs, r)
			}
		}
	}
	if len(reqs)+len(skipped) == 0 {
		return nil, nil, newErr(KindInvalid, "the requirements file lists no collections or roles")
	}
	return reqs, skipped, nil
}

func collectionRequirement(raw any) (r Requirement, skip string, err error) {
	var name string
	switch v := raw.(type) {
	case string:
		name = v
		if !strings.Contains(v, "/") { // not a URL or path
			name, r.Version, _ = strings.Cut(v, ":")
		}
	case map[string]any:
		name, _ = v["name"].(string)
		if name == "" {
			name, _ = v["source"].(string) // e.g. only the URL of a Git repository
		}
		if t, _ := v["type"].(string); t != "" && t != "galaxy" {
			return r, name, nil
		}
		if version := v["version"]; version != nil {
			r.Version = fmt.Sprint(version)
		}
		if r.Source, err = requirementSource(name, v["source"]); err != nil {
			return r, "", err
		}
	}
	if name == "" {
		return r, "", fmt.Errorf("entry %v has no name", raw)
	}
	r.Namespace, r.Name, _ = strings.Cut(name, ".")
	if !importer.NameRe.MatchString(r.Namespace) || !importer.NameRe.MatchString(r.Name) {
		return r, name, nil // a Git repository, URL or file
	}
	if r.Version = strings.TrimSpace(r.Version); r.Version == "*" {
		r.Version = ""
	}
	return r, "", nil
}

func roleRequirement(raw any) (r Requirement, skip string, err error) {
	if m, ok := raw.(map[string]any); ok && m["include"] != nil {
		return r, fmt.Sprintf("file %v (include)", m["include"]), nil
	}
	d, ok := parseRoleDependency(raw)
	if !ok {
		return r, d.name, nil
	}
	if d.name == "" {
		return r, "", fmt.Errorf("entry %v is not <namespace>.<name>", raw)
	}
	r.Version = d.version
	r.Namespace, r.Name, _ = strings.Cut(d.name, ".")
	return r, "", nil
}

// requirementSource returns the URL in the source of an entry.
func requirementSource(name string, raw any) (string, error) {
	src, _ := raw.(string)
	if src != "" && !strings.Contains(src, "://") {
		return "", fmt.Errorf("the source %q of %s is a name from ansible.cfg; use the URL of that server", src, name)
	}
	return src, nil
}
