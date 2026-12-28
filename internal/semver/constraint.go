package semver

import (
	"fmt"
	"strings"
)

// Highest returns the highest of versions that satisfies constraint, or ""
// when none does. Pre-releases only count when no other version satisfies it.
//
// Constraints are those of collection dependencies: "*" or a comma separated
// list of versions with an operator (==, =, !=, >=, >, <= or <); a version
// without one must be equal. As for ansible-galaxy, "1.2" means "1.2.0".
func Highest(versions []string, constraint string) (string, error) {
	match, err := parseConstraint(constraint)
	if err != nil {
		return "", err
	}
	best, bestPre := "", ""
	for _, s := range versions {
		v, err := Parse(s)
		if err != nil || !match(v) {
			continue
		}
		b := &best
		if v.IsPrerelease() {
			b = &bestPre
		}
		if *b == "" || Compare(s, *b) > 0 {
			*b = s
		}
	}
	if best == "" {
		return bestPre, nil
	}
	return best, nil
}

func parseConstraint(constraint string) (func(Version) bool, error) {
	var tests []func(Version) bool
	for _, part := range strings.Split(constraint, ",") {
		part = strings.TrimSpace(part)
		rest := strings.TrimLeft(part, "=!<>")
		op, rest := part[:len(part)-len(rest)], strings.TrimSpace(rest)
		if rest == "*" || part == "" {
			continue
		}
		core, suffix := rest, ""
		if i := strings.IndexAny(rest, "-+"); i >= 0 {
			core, suffix = rest[:i], rest[i:]
		}
		for strings.Count(core, ".") < 2 {
			core += ".0"
		}
		want, err := Parse(core + suffix)
		if err != nil {
			return nil, fmt.Errorf("invalid version range %q", constraint)
		}
		var ok func(cmp int) bool
		switch op {
		case "", "=", "==":
			ok = func(c int) bool { return c == 0 }
		case "!=":
			ok = func(c int) bool { return c != 0 }
		case ">=":
			ok = func(c int) bool { return c >= 0 }
		case ">":
			ok = func(c int) bool { return c > 0 }
		case "<=":
			ok = func(c int) bool { return c <= 0 }
		case "<":
			ok = func(c int) bool { return c < 0 }
		default:
			return nil, fmt.Errorf("invalid version range %q", constraint)
		}
		tests = append(tests, func(v Version) bool { return ok(v.Compare(want)) })
	}
	return func(v Version) bool {
		for _, t := range tests {
			if !t(v) {
				return false
			}
		}
		return true
	}, nil
}
