package docs

import (
	"bytes"
	"html"
	"html/template"
	"net/url"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	gmtext "github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// markup matches the Ansible markup, such as C(code) and O(option=value). In
// the second group of names a backslash escapes a character.
var markup = regexp.MustCompile(`\bHORIZONTALLINE\b|\b(?:([IBCMULR])\(([^)]*)\)|(E|O|V|RV|P)\(((?:[^\\)]|\\.)*)\))`)

var escaped = regexp.MustCompile(`\\(.)`)

// HTML renders a text with Ansible markup. link returns the address of the
// page for a plugin, or "" when there is none.
func HTML(s string, link func(typ, name string) string) template.HTML {
	var b strings.Builder
	pos := 0
	plugin := func(typ, name string) string {
		if to := link(typ, name); to != "" {
			return `<a href="` + html.EscapeString(to) + `">` + html.EscapeString(name) + `</a>`
		}
		return "<code>" + html.EscapeString(name) + "</code>"
	}
	for _, m := range markup.FindAllStringSubmatchIndex(s, -1) {
		b.WriteString(html.EscapeString(s[pos:m[0]]))
		pos = m[1]
		if m[2] < 0 && m[6] < 0 {
			b.WriteString("<hr>")
			continue
		}
		if m[2] >= 0 {
			arg := s[m[4]:m[5]]
			switch s[m[2]:m[3]] {
			case "I":
				b.WriteString("<em>" + html.EscapeString(arg) + "</em>")
			case "B":
				b.WriteString("<strong>" + html.EscapeString(arg) + "</strong>")
			case "C":
				b.WriteString("<code>" + html.EscapeString(arg) + "</code>")
			case "M":
				b.WriteString(plugin("module", strings.TrimSpace(arg)))
			case "U":
				b.WriteString(external(arg, arg))
			case "L":
				i := strings.LastIndex(arg, ",")
				if i < 0 {
					b.WriteString(html.EscapeString(arg))
				} else {
					b.WriteString(external(arg[:i], strings.TrimSpace(arg[i+1:])))
				}
			case "R": // refers to a page of docs.ansible.com
				label, _, _ := strings.Cut(arg, ",")
				b.WriteString(html.EscapeString(label))
			}
			continue
		}
		arg := escaped.ReplaceAllString(s[m[8]:m[9]], "$1")
		switch s[m[6]:m[7]] {
		case "P":
			name, typ, _ := strings.Cut(arg, "#")
			b.WriteString(plugin(typ, strings.TrimSpace(name)))
		case "O", "RV":
			b.WriteString("<code>" + html.EscapeString(optionName(arg)) + "</code>")
		default:
			b.WriteString("<code>" + html.EscapeString(arg) + "</code>")
		}
	}
	b.WriteString(html.EscapeString(s[pos:]))
	return template.HTML(b.String()) //nolint:gosec // every part is escaped above
}

// optionName removes the plugin from "ns.col.name#type:option=value", and
// the "ignore:" of options of something else.
func optionName(s string) string {
	name, value, hasValue := strings.Cut(s, "=")
	if i := strings.LastIndex(name, ":"); i >= 0 {
		name = name[i+1:]
	}
	if hasValue {
		return name + "=" + value
	}
	return name
}

func isWeb(to string) bool {
	u, err := url.Parse(to)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func external(label, to string) string {
	if !isWeb(to) {
		return html.EscapeString(label)
	}
	return `<a href="` + html.EscapeString(to) + `" rel="nofollow noreferrer">` + html.EscapeString(label) + `</a>`
}

// markdown leaves HTML out, which is the default of goldmark.
var markdown = goldmark.New(
	goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(readmeLinks{}, 100))),
)

// Markdown renders a readme.
func Markdown(source string) (template.HTML, error) {
	var b bytes.Buffer
	if err := markdown.Convert([]byte(source), &b); err != nil {
		return "", err
	}
	return template.HTML(b.String()), nil //nolint:gosec // goldmark escapes the text and omits HTML
}

// readmeLinks replaces images by their description, as the pages do not load
// anything from other servers, and removes links to files, which do not exist
// on the pages.
type readmeLinks struct{}

func (readmeLinks) Transform(doc *ast.Document, _ gmtext.Reader, _ parser.Context) {
	var unwrap []ast.Node
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Image:
			unwrap = append(unwrap, n)
		case *ast.Link:
			if isWeb(string(n.Destination)) {
				n.SetAttributeString("rel", []byte("nofollow noreferrer"))
			} else {
				unwrap = append(unwrap, n)
			}
		}
		return ast.WalkContinue, nil
	})
	for _, n := range unwrap { // children come before their parents
		parent := n.Parent()
		for c := n.FirstChild(); c != nil; {
			next := c.NextSibling()
			parent.InsertBefore(parent, n, c)
			c = next
		}
		parent.RemoveChild(parent, n)
	}
}
