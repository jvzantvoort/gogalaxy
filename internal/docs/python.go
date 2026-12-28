package docs

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// assignment matches the start of NAME = "...", also with a type annotation.
var assignment = regexp.MustCompile(`(?m)^([ \t]*)([A-Z][A-Z0-9_]*)[ \t]*(?::[ \t]*[\w.]+[ \t]*)?=[ \t]*(\([ \t\r\n]*)?([rRuU]?)("""|'''|"|')`)

// pythonStrings returns the string constants that are assigned to upper case
// names, at the top level or, for doc fragments, in a class. Like ansible-doc
// it ignores values that are calculated.
func pythonStrings(src string, inClass bool) map[string]string {
	out := map[string]string{}
	for pos := 0; pos < len(src); {
		m := assignment.FindStringSubmatchIndex(src[pos:])
		if m == nil {
			break
		}
		group := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return src[pos+m[2*i] : pos+m[2*i+1]]
		}
		quote, start := group(5), pos+m[1]
		raw := strings.EqualFold(group(4), "r")
		end := closing(src, start, quote)
		if end < 0 {
			pos = start
			continue
		}
		next := end + len(quote)
		rest := strings.TrimLeft(src[next:], " \t")
		if group(3) != "" {
			rest = strings.TrimLeft(rest, " \t\r\n")
		}
		constant := rest == "" || strings.ContainsRune("\r\n#;)", rune(rest[0]))
		if constant && (group(1) != "") == inClass {
			text := src[start:end]
			if !raw {
				text = unescape(text)
			}
			out[group(2)] = strings.ReplaceAll(text, "\r\n", "\n")
		}
		pos = next
	}
	return out
}

// closing returns the position of the closing quote, or -1.
func closing(src string, start int, quote string) int {
	for i := start; i < len(src); i++ {
		switch {
		case src[i] == '\\':
			i++
		case strings.HasPrefix(src[i:], quote):
			return i
		case src[i] == '\n' && len(quote) == 1:
			return -1
		}
	}
	return -1
}

// unescape handles the escape sequences of a Python string.
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	simple := map[byte]string{
		'\n': "", '\\': `\`, '\'': "'", '"': `"`, 'n': "\n", 't': "\t", 'r': "\r", 'a': "\a", 'b': "\b", 'f': "\f", 'v': "\v",
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		if r, ok := simple[s[i]]; ok {
			b.WriteString(r)
			continue
		}
		if digits := map[byte]int{'x': 2, 'u': 4, 'U': 8}[s[i]]; digits > 0 && i+digits < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+1+digits], 16, 32); err == nil && n <= utf8.MaxRune {
				b.WriteRune(rune(n)) //nolint:gosec // checked above
				i += digits
				continue
			}
		}
		b.WriteByte('\\') // Python keeps unknown sequences
		b.WriteByte(s[i])
	}
	return b.String()
}
