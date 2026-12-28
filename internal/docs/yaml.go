package docs

import (
	"errors"
	"strings"

	"gopkg.in/yaml.v3"
)

// The documentation is read as YAML nodes instead of Go values: that keeps
// texts such as the version 1.10 and the default "yes" as they were written,
// and accepts duplicate keys, like Ansible does.

func parseYAML(text string) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	n := deref(doc.Content[0])
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return nil, nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, errors.New("not a mapping")
	}
	return n, nil
}

func deref(n *yaml.Node) *yaml.Node {
	for i := 0; n != nil && n.Kind == yaml.AliasNode && i < 10; i++ {
		n = n.Alias
	}
	return n
}

// pairs calls fn for every key of a mapping.
func pairs(n *yaml.Node, fn func(key string, value *yaml.Node)) {
	n = deref(n)
	if n == nil || n.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		fn(deref(n.Content[i]).Value, deref(n.Content[i+1]))
	}
}

func get(n *yaml.Node, key string) *yaml.Node {
	var out *yaml.Node
	pairs(n, func(k string, v *yaml.Node) {
		if k == key {
			out = v
		}
	})
	return out
}

func set(n *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if deref(n.Content[i]).Value == key {
			n.Content[i+1] = value
			return
		}
	}
	n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, value)
}

func isMapping(n *yaml.Node) bool { return n != nil && n.Kind == yaml.MappingNode }

// text returns a scalar as written, and other values as YAML.
func text(n *yaml.Node) string {
	n = deref(n)
	switch {
	case n == nil || n.Tag == "!!null":
		return ""
	case n.Kind == yaml.ScalarNode:
		return strings.TrimSpace(n.Value)
	case n.Kind == yaml.SequenceNode && len(n.Content) == 0:
		return "[]"
	case n.Kind == yaml.MappingNode && len(n.Content) == 0:
		return "{}"
	}
	out, err := yaml.Marshal(n)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// literal is text for a value that can be meant to be empty.
func literal(n *yaml.Node) string {
	if n = deref(n); n != nil && n.Kind == yaml.ScalarNode && n.Value == "" && n.Tag == "!!str" {
		return `""`
	}
	return text(n)
}

// items returns the nodes of a list; a single value is a list of one.
func items(n *yaml.Node) []*yaml.Node {
	if n = deref(n); n == nil {
		return nil
	}
	if n.Kind == yaml.SequenceNode {
		return n.Content
	}
	return []*yaml.Node{n}
}

// texts returns the items of a list; a single value is a list of one.
func texts(n *yaml.Node) []string {
	var out []string
	for _, item := range items(n) {
		if t := text(item); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func truth(n *yaml.Node) bool {
	switch strings.ToLower(text(n)) {
	case "true", "yes", "on", "1":
		return true
	}
	return false
}
