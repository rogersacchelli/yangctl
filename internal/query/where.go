package query

import (
	"fmt"
	"path"
	"strings"
)

// Cond is a --where condition: column=glob or column!=glob.
type Cond struct {
	Column string
	Glob   string
	Negate bool
}

// ParseWhere parses "state/oper-state=enabled" or "class!=*fan*".
func ParseWhere(s string) (Cond, error) {
	if col, g, ok := strings.Cut(s, "!="); ok {
		return checkCond(Cond{Column: strings.TrimSpace(col), Glob: strings.TrimSpace(g), Negate: true})
	}
	if col, g, ok := strings.Cut(s, "="); ok {
		return checkCond(Cond{Column: strings.TrimSpace(col), Glob: strings.TrimSpace(g)})
	}
	return Cond{}, fmt.Errorf("--where %q: want column=pattern or column!=pattern", s)
}

func checkCond(c Cond) (Cond, error) {
	if c.Column == "" {
		return c, fmt.Errorf("--where: empty column")
	}
	if _, err := path.Match(c.Glob, ""); err != nil {
		return c, fmt.Errorf("--where %s: %w", c.Glob, err)
	}
	return c, nil
}

// Matches reports whether an entry satisfies the condition. A glob without
// a prefix also matches identity values by their local name, so class=lt
// matches vnd-hwi:lt.
func (c Cond) Matches(e *Elem) bool {
	hit := false
	for _, v := range e.Lookup(c.Column) {
		if ok, _ := path.Match(c.Glob, v); ok {
			hit = true
		} else if _, local, found := strings.Cut(v, ":"); found && !strings.Contains(c.Glob, ":") {
			if ok, _ := path.Match(c.Glob, local); ok {
				hit = true
			}
		}
	}
	return hit != c.Negate
}

// Apply removes target entries that fail any condition, in place, and
// returns how many remain.
func Apply(roots []*Elem, entries, parents []*Elem, conds []Cond) ([]*Elem, []*Elem) {
	if len(conds) == 0 {
		return roots, entries
	}
	drop := map[*Elem]bool{}
	var kept []*Elem
	for _, e := range entries {
		ok := true
		for _, c := range conds {
			if !c.Matches(e) {
				ok = false
				break
			}
		}
		if ok {
			kept = append(kept, e)
		} else {
			drop[e] = true
		}
	}
	remove := func(list []*Elem) []*Elem {
		out := list[:0]
		for _, e := range list {
			if !drop[e] {
				out = append(out, e)
			}
		}
		return out
	}
	for _, p := range parents {
		if p != nil {
			p.Children = remove(p.Children)
		}
	}
	return remove(roots), kept
}

// Strip removes the elements at rel, a relative path such as
// state/admin-status, from each entry, and the containers on the way that
// are left empty. It takes out what was fetched only to evaluate --where.
func Strip(entries []*Elem, rel string) {
	parts := strings.Split(strings.Trim(rel, "/"), "/")
	for _, e := range entries {
		strip(e, parts)
	}
}

func strip(e *Elem, parts []string) {
	out := e.Children[:0]
	for _, c := range e.Children {
		if c.Name == parts[0] {
			if len(parts) == 1 {
				continue
			}
			strip(c, parts[1:])
			if len(c.Children) == 0 {
				continue
			}
		}
		out = append(out, c)
	}
	e.Children = out
}
