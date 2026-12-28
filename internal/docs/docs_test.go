package docs

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/jvzantvoort/gogalaxy/internal/testutil"
)

func load(t *testing.T, files map[string]string) *Docs {
	t.Helper()
	d, err := Load(bytes.NewReader(testutil.TarGz(t, files)), "ns.col", "")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func find(t *testing.T, d *Docs, typ, name string) *Entry {
	t.Helper()
	e := d.Find(typ, name)
	if e == nil {
		t.Fatalf("no %s %s", typ, name)
	}
	return e
}

const module = `#!/usr/bin/python
"""Not documentation."""
DOCUMENTATION = r'''
---
module: thing
short_description: Manage C(things)
version_added: 1.10
description: One text
options:
  state:
    description: [First., Second.]
    default: yes
    choices: [yes, no, '']
  name:
    description: The name
    required: true
    aliases: [title]
    type: str
  parts:
    type: list
    elements: dict
    suboptions:
      size: {type: int, default: 010}
  timeout:
    description: Mine
extends_documentation_fragment:
  - ns.col.shared
  - ns.col.sub.dir.extra
  - ansible.builtin.files
  - ansible.builtin.action_common_attributes
attributes:
  check_mode: {support: full}
seealso:
  - module: ns.col.other
  - name: The C(x) manual (new)
    link: https://example.com/x
    description: Read it
deprecated: {removed_in: 9.0.0, why: Old, alternative: Use M(ns.col.other)}
'''

EXAMPLES = """
- ns.col.thing:
    name: "a\tb"
"""
RETURN: str = ('''
path:
  description: Where
  returned: always
  sample: {a: 1}
  contains:
    size: {type: int}
''')
CALCULATED = '''x''' % 3
`

func TestModule(t *testing.T) {
	d := load(t, map[string]string{
		"README.md":                   "# Hi",
		"plugins/modules/thing.py":    module,
		"plugins/modules/__init__.py": "",
		"plugins/modules/bare.py":     "x = 1",
		"plugins/modules/broken.py":   "DOCUMENTATION = '''\na: [\n'''",
		"plugins/modules/win.ps1":     "#!powershell",
		"plugins/modules/win.py":      "DOCUMENTATION = 'short_description: On\\x20Windows'",
		"plugins/doc_fragments/shared.py": "class ModuleDocFragment(object):\n    DOCUMENTATION = r'''\noptions:\n  timeout:\n    description: Shared\n    type: int\n" +
			"  url: {description: Address}\nnotes: [Shared note]\n'''\n",
		"plugins/doc_fragments/sub/dir.py": "class ModuleDocFragment:\n  EXTRA = '''\noptions:\n  extra: {type: bool}\nnotes: [Extra note]\n'''\n",
		"plugins/module_utils/x.py":        module,
	})
	if d.Readme != "# Hi" || len(d.Entries) != 4 {
		t.Fatalf("readme %q, %d entries", d.Readme, len(d.Entries))
	}
	e := find(t, d, "module", "thing")
	var names []string
	options := map[string]Option{}
	for _, o := range e.Options {
		names = append(names, o.Name)
		options[o.Name] = o
	}
	if got := strings.Join(names, " "); got != "name extra parts state timeout url" {
		t.Errorf("options: %s", got)
	}
	// Texts stay as they were written.
	if e.VersionAdded != "1.10" || options["state"].Default != "yes" || options["parts"].Options[0].Default != "010" {
		t.Errorf("changed texts: %+v", e)
	}
	if want := []Field{{Name: "yes"}, {Name: "no"}, {Name: `""`}}; !reflect.DeepEqual(options["state"].Choices, want) {
		t.Errorf("choices: %+v", options["state"].Choices)
	}
	if o := options["timeout"]; o.Type != "int" || o.Description[0] != "Mine" {
		t.Errorf("merged option: %+v", o)
	}
	if !reflect.DeepEqual(e.Missing, []string{"ansible.builtin.files"}) || !reflect.DeepEqual(e.Notes, []string{"Shared note", "Extra note"}) {
		t.Errorf("missing %v, notes %v", e.Missing, e.Notes)
	}
	if !reflect.DeepEqual(e.SeeAlso, []string{"M(ns.col.other)", "L(The x manual [new],https://example.com/x): Read it"}) {
		t.Errorf("see also: %q", e.SeeAlso)
	}
	if !strings.Contains(e.Examples, "\"a\tb\"") || len(e.Return) != 1 || e.Return[0].Sample != "{a: 1}" || len(e.Return[0].Options) != 1 {
		t.Errorf("examples %q, return %+v", e.Examples, e.Return)
	}
	if len(e.Deprecated) != 3 || len(e.Attributes) != 1 || e.Attributes[0].Support != "full" {
		t.Errorf("deprecated %v, attributes %v", e.Deprecated, e.Attributes)
	}
	if find(t, d, "module", "win").Short != "On Windows" || find(t, d, "module", "bare").Problem == "" || find(t, d, "module", "broken").Problem == "" {
		t.Error("other modules")
	}
}

func TestPluginsAndRoles(t *testing.T) {
	d := load(t, map[string]string{
		"plugins/filter/shout.yml":          "DOCUMENTATION:\n  name: shout\n  short_description: Shout\nEXAMPLES: |\n  x\nRETURN:\n  _value: {type: str}\n",
		"plugins/filter/helpers.py":         "def x(): pass",
		"plugins/lookup/sub/deep.py":        "DOCUMENTATION = '''\nshort_description: Deep\n'''",
		"plugins/action/thing.py":           module,
		"roles/web/meta/main.yml":           "galaxy_info: {description: A web server}",
		"roles/web/meta/argument_specs.yml": "argument_specs:\n  main:\n    options:\n      port: {type: int, required: true}\n  reload:\n    short_description: Reload it\n",
		"roles/plain/meta/main.yml":         "galaxy_info: {description: Plain}",
		"roles/plain/tasks/main.yml":        "[]",
	})
	var got []string
	for _, e := range d.Entries {
		got = append(got, e.Type+"/"+e.Name+"="+e.Short)
	}
	want := "filter/shout=Shout lookup/sub.deep=Deep role/plain=Plain role/web=A web server role/web:reload=Reload it"
	if strings.Join(got, " ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, " "), want)
	}
	if e := find(t, d, "role", "web"); len(e.Options) != 1 || !e.Options[0].Required {
		t.Errorf("role options: %+v", e.Options)
	}
}

// YAML aliases can describe far more than what is in the file.
func TestAliases(t *testing.T) {
	bomb := "short_description: x\noptions:\n  a0: &a0 {suboptions: {x: {type: int}}}\n"
	for i := 1; i < 30; i++ {
		prev := "*a" + string(rune('0'+(i-1)/10)) + string(rune('0'+(i-1)%10))
		if i == 1 {
			prev = "*a0"
		}
		bomb += "  a" + string(rune('0'+i/10)) + string(rune('0'+i%10)) + ": &a" + string(rune('0'+i/10)) + string(rune('0'+i%10)) +
			" {suboptions: {p: " + prev + ", q: " + prev + ", r: " + prev + "}}\n"
	}
	d := load(t, map[string]string{
		"plugins/modules/bomb.py": "DOCUMENTATION = '''\n" + bomb + "'''",
		"plugins/modules/self.py": "DOCUMENTATION = '''\noptions: &o\n  x: {suboptions: *o, default: *o}\n'''",
	})
	var count func([]Option) int
	count = func(options []Option) int {
		n := len(options)
		for _, o := range options {
			n += count(o.Options)
		}
		return n
	}
	for _, e := range d.Entries {
		if n := count(e.Options); n > maxOptions {
			t.Errorf("%s has %d options", e.Name, n)
		}
	}
}

func TestHTML(t *testing.T) {
	link := func(typ, name string) string {
		if name == "ns.col.x" {
			return "/x?t=" + typ
		}
		return ""
	}
	for in, want := range map[string]string{
		"a <b> C(x<y) I(i) B(b)":               "a &lt;b&gt; <code>x&lt;y</code> <em>i</em> <strong>b</strong>",
		`V(a\)b) E(HOME) O(ns.c.m#module:s=x)`: "<code>a)b</code> <code>HOME</code> <code>s=x</code>",
		"O(ignore:a=b:c) RV(r.x)":              "<code>a=b:c</code> <code>r.x</code>",
		"M(ns.col.x) M(other.col.y)":           `<a href="/x?t=module">ns.col.x</a> <code>other.col.y</code>`,
		"P(ns.col.x#lookup)":                   `<a href="/x?t=lookup">ns.col.x</a>`,
		"U(https://a.b/?c&d)":                  `<a href="https://a.b/?c&amp;d" rel="nofollow noreferrer">https://a.b/?c&amp;d</a>`,
		"L(go, https://a.b)":                   `<a href="https://a.b" rel="nofollow noreferrer">go</a>`,
		"L(go,javascript:alert(1))":            "go)",
		`U("><script>)`:                        "&#34;&gt;&lt;script&gt;",
		"R(Guide,ref_x) HORIZONTALLINE":        "Guide <hr>",
		"FUNC(x) C(open":                       "FUNC(x) C(open",
	} {
		if got := string(HTML(in, link)); got != want {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
	}
}

func TestMarkdown(t *testing.T) {
	out, err := Markdown("# T\n[![badge](https://ci/x.svg)](https://ci) ![logo](logo.png)\n\n<script>alert(1)</script>\n\n" +
		"[file](docs/x.md) [bad](javascript:alert(1)) [ok](https://a.b)\n\n| a |\n|---|\n| b |\n")
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, bad := range []string{"<img", "<script", "javascript:", "docs/x.md"} {
		if strings.Contains(got, bad) {
			t.Errorf("has %q:\n%s", bad, got)
		}
	}
	for _, good := range []string{`<a href="https://ci" rel="nofollow noreferrer">badge</a>`, "logo", "file", `<a href="https://a.b"`, "<table>"} {
		if !strings.Contains(got, good) {
			t.Errorf("no %q:\n%s", good, got)
		}
	}
}

func TestLoadBadArchive(t *testing.T) {
	for name, data := range map[string][]byte{"no gzip": []byte("x"), "cut off": testutil.TarGz(t, map[string]string{"plugins/modules/a.py": module})[:200]} {
		if _, err := Load(bytes.NewReader(data), "ns.col", ""); err == nil {
			t.Error(name)
		}
	}
}

func FuzzPlugin(f *testing.F) {
	f.Add(module)
	f.Add(`A = "\x4"`)
	f.Add("DOCUMENTATION = '''\noptions: &o\n  x: {suboptions: *o}\nseealso: [*o]\n'''")
	f.Fuzz(func(_ *testing.T, src string) {
		l := &loader{collection: "ns.col", files: map[string][]byte{"plugins/doc_fragments/shared.py": []byte(src)}, fragments: map[string]map[string]string{}}
		pythonStrings(src, true)
		if e := l.plugin("module", "x", source{python: []byte(src)}); e != nil {
			for _, d := range append(e.Description, e.SeeAlso...) {
				HTML(d, func(string, string) string { return "" })
			}
		}
		l.plugin("module", "x", source{yaml: []byte(src)})
		l.role("x", "argument_specs.yml", []byte(src))
	})
}
