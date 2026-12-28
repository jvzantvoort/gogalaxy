package docs

import (
	"cmp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Limits against documentation that refers to itself through YAML aliases.
const (
	maxOptions     = 20000
	maxOptionDepth = 12
)

type loader struct {
	collection string
	files      map[string][]byte
	fragments  map[string]map[string]string // strings per doc fragment file
}

// plugin returns nil for files that are not a plugin, such as helpers.
func (l *loader) plugin(typ, name string, s source) *Entry {
	e := &Entry{Type: typ, Name: name}
	var doc, ret *yaml.Node
	var err error
	if raw := pythonStrings(string(s.python), false); raw["DOCUMENTATION"] != "" {
		e.Examples = trimExamples(raw["EXAMPLES"])
		if doc, err = parseYAML(raw["DOCUMENTATION"]); err == nil {
			ret, _ = parseYAML(raw["RETURN"])
		}
	} else if s.yaml != nil {
		var all *yaml.Node
		if all, err = parseYAML(string(s.yaml)); err == nil {
			doc, ret = get(all, "DOCUMENTATION"), get(all, "RETURN")
			e.Examples = trimExamples(text(get(all, "EXAMPLES")))
		}
	}
	switch {
	case err != nil:
		e.Problem = "The documentation is not valid YAML."
		return e
	case !isMapping(doc):
		if typ != "module" {
			return nil
		}
		e.Problem = "This module has no documentation."
		return e
	}
	e.Missing = l.addFragments(doc)
	e.fill(doc)
	e.Return = newOptions(ret, "contains")
	return e
}

// role returns the entry points in the argument specification of a role. One
// without a specification has an entry with only a description.
func (l *loader) role(name, file string, data []byte) []*Entry {
	base, _, _ := strings.Cut(file, ".")
	meta := func(base string) *yaml.Node {
		for _, ext := range []string{".yml", ".yaml"} {
			if data := l.files["roles/"+name+"/meta/"+base+ext]; data != nil {
				n, _ := parseYAML(string(data))
				return n
			}
		}
		return nil
	}
	if base == "main" {
		if get(meta("argument_specs"), "argument_specs") != nil {
			return nil // has its own call
		}
		n, _ := parseYAML(string(data))
		short := text(get(get(n, "galaxy_info"), "description"))
		if specs := get(n, "argument_specs"); specs != nil {
			return roleEntries(name, short, specs)
		}
		return []*Entry{{Type: "role", Name: name, Short: short, Problem: "This role has no argument specification."}}
	}
	n, err := parseYAML(string(data))
	short := text(get(get(meta("main"), "galaxy_info"), "description"))
	if err != nil {
		return []*Entry{{Type: "role", Name: name, Short: short, Problem: "The argument specification is not valid YAML."}}
	}
	return roleEntries(name, short, get(n, "argument_specs"))
}

func roleEntries(name, short string, specs *yaml.Node) []*Entry {
	var out []*Entry
	pairs(specs, func(entryPoint string, spec *yaml.Node) {
		e := &Entry{Type: "role", Name: name}
		if entryPoint != "main" {
			e.Name += ":" + entryPoint
		}
		e.fill(spec)
		e.Short = cmp.Or(e.Short, short)
		out = append(out, e)
	})
	return out
}

func (e *Entry) fill(doc *yaml.Node) {
	e.Short = text(get(doc, "short_description"))
	e.Description = texts(get(doc, "description"))
	e.VersionAdded = text(get(doc, "version_added"))
	e.Requirements = texts(get(doc, "requirements"))
	e.Notes = texts(get(doc, "notes"))
	e.Options = newOptions(get(doc, "options"), "suboptions", "options")
	pairs(get(doc, "deprecated"), func(k string, v *yaml.Node) {
		if name := map[string]string{
			"removed_in": "Removed in", "removed_at_date": "Removed on", "why": "Why", "alternative": "Alternative", "alternatives": "Alternative",
		}[k]; name != "" && text(v) != "" {
			e.Deprecated = append(e.Deprecated, Field{name, strings.Join(texts(v), " ")})
		}
	})
	pairs(get(doc, "attributes"), func(name string, v *yaml.Node) {
		e.Attributes = append(e.Attributes, Attribute{
			Name: name, Support: cmp.Or(text(get(v, "support")), strings.Join(texts(get(v, "platforms")), ", ")),
			Details: strings.Join(texts(get(v, "details")), " "), Description: texts(get(v, "description")),
		})
	})
	slices.SortStableFunc(e.Attributes, func(a, b Attribute) int { return strings.Compare(a.Name, b.Name) })
	if also := get(doc, "seealso"); also != nil && also.Kind == yaml.SequenceNode {
		for _, item := range also.Content {
			e.SeeAlso = append(e.SeeAlso, seeAlso(deref(item))...)
		}
	}
}

// seeAlso returns markup for a reference.
func seeAlso(n *yaml.Node) []string {
	if !isMapping(n) {
		return texts(n)
	}
	var out string
	switch module, plugin := text(get(n, "module")), text(get(n, "plugin")); {
	case module != "":
		out = "M(" + module + ")"
	case plugin != "":
		out = "P(" + plugin + "#" + text(get(n, "plugin_type")) + ")"
	case get(n, "link") != nil:
		// The name can have markup itself, which cannot be nested.
		name := markup.ReplaceAllString(text(get(n, "name")), "$2$4")
		name = strings.NewReplacer("(", "[", ")", "]").Replace(name)
		out = "L(" + name + "," + strings.ReplaceAll(text(get(n, "link")), ")", "%29") + ")"
	default:
		out = cmp.Or(text(get(n, "name")), text(get(n, "ref")))
	}
	if d := strings.Join(texts(get(n, "description")), " "); d != "" {
		out += ": " + d
	}
	return []string{out}
}

// newOptions reads options or returned values; nested ones are below one of
// the given keys.
func newOptions(n *yaml.Node, nested ...string) []Option {
	budget := maxOptions
	return readOptions(n, nested, &budget, 0)
}

func readOptions(n *yaml.Node, nested []string, budget *int, depth int) []Option {
	if depth > maxOptionDepth {
		return nil
	}
	var out []Option
	pairs(n, func(name string, v *yaml.Node) {
		if *budget--; *budget < 0 {
			return
		}
		o := Option{Name: name}
		if !isMapping(v) {
			o.Description = texts(v)
			out = append(out, o)
			return
		}
		o.Type, o.Elements = text(get(v, "type")), text(get(v, "elements"))
		o.Default, o.VersionAdded = literal(get(v, "default")), text(get(v, "version_added"))
		o.Required = truth(get(v, "required"))
		o.Description, o.Aliases = texts(get(v, "description")), texts(get(v, "aliases"))
		o.Returned, o.Sample = text(get(v, "returned")), text(cmp.Or(get(v, "sample"), get(v, "example")))
		if choices := get(v, "choices"); isMapping(choices) {
			pairs(choices, func(k string, d *yaml.Node) {
				o.Choices = append(o.Choices, Field{k, strings.Join(texts(d), " ")})
			})
		} else {
			for _, c := range items(choices) {
				o.Choices = append(o.Choices, Field{Name: literal(c)})
			}
		}
		for _, key := range nested {
			if sub := get(v, key); isMapping(sub) {
				o.Options = readOptions(sub, nested, budget, depth+1)
				break
			}
		}
		out = append(out, o)
	})
	slices.SortStableFunc(out, func(a, b Option) int {
		if a.Required != b.Required {
			if a.Required {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// addFragments merges the shared documentation that doc refers to, and
// returns the names of what is not in this collection.
func (l *loader) addFragments(doc *yaml.Node) (missing []string) {
	var refs []string
	for _, item := range texts(get(doc, "extends_documentation_fragment")) {
		for ref := range strings.SplitSeq(item, ",") {
			if ref = strings.TrimSpace(ref); ref != "" {
				refs = append(refs, ref)
			}
		}
	}
	for _, ref := range refs {
		content, ok := l.fragment(ref)
		if !ok {
			// These only explain the attributes that the plugin lists itself.
			if !strings.Contains(ref, "action_common_attributes") {
				missing = append(missing, ref)
			}
			continue
		}
		pairs(content, func(key string, value *yaml.Node) {
			own := get(doc, key)
			switch {
			case own == nil:
				set(doc, key, clone(value))
			case key == "options" || key == "attributes":
				mergeOptions(own, value)
			case own.Kind == yaml.SequenceNode && value.Kind == yaml.SequenceNode:
				merged := clone(own)
				merged.Content = append(merged.Content, value.Content...)
				set(doc, key, merged)
			}
		})
	}
	return missing
}

// mergeOptions adds the fields that own does not have yet.
func mergeOptions(own, shared *yaml.Node) {
	pairs(shared, func(name string, option *yaml.Node) {
		mine := get(own, name)
		if mine == nil {
			set(own, name, clone(option))
			return
		}
		if !isMapping(mine) {
			return
		}
		pairs(option, func(field string, v *yaml.Node) {
			if get(mine, field) == nil {
				set(mine, field, v)
			}
		})
	})
}

// clone copies a node, but not what is below it, so that its own list of
// children can be changed.
func clone(n *yaml.Node) *yaml.Node {
	c := *n
	c.Content = slices.Clone(n.Content)
	return &c
}

// fragment returns the content of namespace.name.file or
// namespace.name.file.part.
func (l *loader) fragment(ref string) (*yaml.Node, bool) {
	rest, ok := strings.CutPrefix(ref, l.collection+".")
	if !ok {
		return nil, false
	}
	file, part := rest, "DOCUMENTATION"
	stringsOf := func(file string) map[string]string {
		if s, ok := l.fragments[file]; ok {
			return s
		}
		var s map[string]string
		if data, ok := l.files["plugins/doc_fragments/"+strings.ReplaceAll(file, ".", "/")+".py"]; ok {
			s = pythonStrings(string(data), true)
		}
		l.fragments[file] = s
		return s
	}
	found := stringsOf(file)
	if found == nil {
		i := strings.LastIndex(rest, ".")
		if i < 0 {
			return nil, false
		}
		file, part = rest[:i], strings.ToUpper(rest[i+1:])
		found = stringsOf(file)
	}
	raw, ok := found[part]
	if !ok {
		return nil, false
	}
	n, err := parseYAML(raw) // a new copy for every use, as merging changes it
	return n, err == nil
}

func trimExamples(s string) string { return strings.Trim(s, "\r\n \t") }
