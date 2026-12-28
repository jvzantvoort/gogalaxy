// Package docs reads the documentation of modules, other plugins and roles
// from a collection archive. Plugins are never executed: the documentation is
// taken from their source text.
package docs

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
)

const (
	maxFileSize = 4 << 20
	// maxArchiveSize bounds the uncompressed size, against gzip bombs.
	maxArchiveSize = 1 << 30
	// maxTextSize bounds what is kept of all files together.
	maxTextSize = 128 << 20
)

// Docs is the documentation in one version of a collection.
type Docs struct {
	// Readme is the text of the readme; Markdown unless ReadmeName says
	// otherwise.
	Readme, ReadmeName string
	// Entries are sorted by type and name, modules first.
	Entries []*Entry
}

// Entry documents a module, another plugin or a role.
type Entry struct {
	Type, Name string
	// Problem is set when there is no (readable) documentation.
	Problem string

	Short        string
	Description  []string
	VersionAdded string
	Deprecated   []Field
	Requirements []string
	Options      []Option
	Attributes   []Attribute
	Notes        []string
	SeeAlso      []string
	Examples     string
	Return       []Option
	// Missing names shared documentation outside of the collection that
	// describes more options.
	Missing []string
}

// Field is a named text.
type Field struct{ Name, Text string }

// Attribute describes for example the support of check mode.
type Attribute struct {
	Name, Support, Details string
	Description            []string
}

// Option is an option of a plugin, or a value that it returns.
type Option struct {
	Name, Type, Elements, Default, VersionAdded string
	Required                                    bool
	Description, Aliases                        []string
	Choices                                     []Field
	// Returned and Sample are only set for returned values.
	Returned, Sample string
	Options          []Option
}

// Find returns the entry with the given type and name, or nil.
func (d *Docs) Find(typ, name string) *Entry {
	for _, e := range d.Entries {
		if e.Type == typ && e.Name == name {
			return e
		}
	}
	return nil
}

// pluginTypes maps directories below plugins/ to the names that ansible-doc
// uses. Action plugins are documented by the module of the same name.
var pluginTypes = map[string]string{
	"modules": "module", "become": "become", "cache": "cache", "callback": "callback", "cliconf": "cliconf",
	"connection": "connection", "filter": "filter", "httpapi": "httpapi", "inventory": "inventory", "lookup": "lookup",
	"netconf": "netconf", "shell": "shell", "strategy": "strategy", "test": "test", "vars": "vars",
}

// Load reads the archive of the collection namespace.name. readme is the name
// of the readme from the manifest.
func Load(r io.Reader, collection, readme string) (*Docs, error) {
	if readme == "" {
		readme = "README.md"
	}
	files, err := readFiles(r, readme)
	if err != nil {
		return nil, err
	}
	d := &Docs{ReadmeName: readme, Readme: string(files[readme])}
	c := &loader{collection: collection, files: files, fragments: map[string]map[string]string{}}
	sources := map[[2]string]source{}
	for name, data := range files {
		parts := strings.Split(name, "/")
		if parts[0] == "roles" {
			if len(parts) == 4 && parts[2] == "meta" {
				d.Entries = append(d.Entries, c.role(parts[1], parts[3], data)...)
			}
			continue
		}
		if len(parts) < 3 || parts[0] != "plugins" {
			continue
		}
		typ := pluginTypes[parts[1]]
		ext := path.Ext(name)
		plugin := strings.TrimSuffix(strings.Join(parts[2:], "."), ext)
		if typ == "" || plugin == "__init__" || strings.HasSuffix(plugin, ".__init__") {
			continue
		}
		key := [2]string{typ, plugin}
		s := sources[key]
		switch ext {
		case ".py":
			s.python = data
		case ".yml", ".yaml":
			s.yaml = data
		}
		sources[key] = s
	}
	for key, s := range sources {
		if e := c.plugin(key[0], key[1], s); e != nil {
			d.Entries = append(d.Entries, e)
		}
	}
	slices.SortFunc(d.Entries, func(a, b *Entry) int {
		if (a.Type == "module") != (b.Type == "module") {
			if a.Type == "module" {
				return -1
			}
			return 1
		}
		if c := strings.Compare(a.Type, b.Type); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return d, nil
}

// source holds the files of one plugin. PowerShell modules only have a name
// here; their documentation is in a Python or YAML file next to them.
type source struct{ python, yaml []byte }

// readFiles returns the files that can have documentation.
func readFiles(r io.Reader, readme string) (map[string][]byte, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	limited := &io.LimitedReader{R: gz, N: maxArchiveSize}
	tr := tar.NewReader(limited)
	files := map[string][]byte{}
	total := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) && limited.N > 0 {
			return files, nil
		}
		if limited.N <= 0 {
			return nil, errors.New("the archive is too large")
		}
		if err != nil {
			return nil, fmt.Errorf("reading archive: %w", err)
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if hdr.Typeflag != tar.TypeReg || !wanted(name, readme) {
			continue
		}
		if strings.HasSuffix(name, ".ps1") || hdr.Size > maxFileSize {
			files[name] = nil // only the name counts
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, fmt.Errorf("reading archive: %w", err)
		}
		if total += len(data); total > maxTextSize {
			return nil, errors.New("the documentation is too large")
		}
		files[name] = data
	}
}

func wanted(name, readme string) bool {
	if name == readme {
		return true
	}
	base := path.Base(name)
	switch path.Ext(name) {
	case ".ps1":
		return strings.HasPrefix(name, "plugins/modules/")
	case ".py":
		return strings.HasPrefix(name, "plugins/") && !strings.HasPrefix(name, "plugins/module_utils/")
	case ".yml", ".yaml":
		base = strings.TrimSuffix(strings.TrimSuffix(base, ".yml"), ".yaml")
		return strings.HasPrefix(name, "plugins/") ||
			strings.HasPrefix(name, "roles/") && (base == "main" || base == "argument_specs")
	}
	return false
}
