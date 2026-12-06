package schema

import (
	"fmt"
	"sort"
	"strings"

	"github.com/openconfig/goyang/pkg/yang"
)

// applyUsesAugments adds the nodes of each augment written inside a uses
// (moved into a grouping by prepare) under the augment's target, at every
// place in the data tree where that uses is expanded. It needs
// ParseOptions.StoreUses, which records the uses statements behind each
// entry.
func applyUsesAugments(ms *yang.Modules, ps []prepared, excluded map[string]bool) []string {
	byUses := map[string][]*usesAugment{}
	var all []*usesAugment
	for i := range ps {
		if excluded[ps[i].Name] {
			continue
		}
		for j := range ps[i].augs {
			a := &ps[i].augs[j]
			byUses[a.uses] = append(byUses[a.uses], a)
			all = append(all, a)
		}
	}
	if len(all) == 0 {
		return nil
	}

	bodies := map[*usesAugment]*yang.Entry{}
	body := func(a *usesAugment) *yang.Entry {
		if e, ok := bodies[a]; ok {
			return e
		}
		var e *yang.Entry
		for _, set := range []map[string]*yang.Module{ms.Modules, ms.SubModules} {
			if m := set[a.module]; m != nil && e == nil {
				for _, g := range m.Grouping {
					if g.Name == a.grouping {
						e = yang.ToEntry(g)
					}
				}
			}
		}
		bodies[a] = e
		return e
	}

	applied := map[*usesAugment]int{}
	missed := map[*usesAugment]int{}
	seen := map[*yang.Entry]bool{}
	var walk func(e *yang.Entry)
	walk = func(e *yang.Entry) {
		if seen[e] {
			return
		}
		seen[e] = true
		for _, u := range e.Uses {
			if u.Uses == nil || u.Uses.Source == nil {
				continue
			}
			for _, a := range byUses[u.Uses.Source.Location()] {
				target := descend(e, a.path)
				if target == nil && descend(yang.ToEntry(u.Uses), a.path) != nil {
					continue // the grouping has it, so a deviation removed it here
				}
				b := body(a)
				if target == nil || b == nil || target.Dir == nil && len(b.Dir) > 0 {
					missed[a]++
					continue
				}
				applied[a]++
				for _, name := range sortedNames(b.Dir) {
					if _, dup := target.Dir[name]; !dup {
						target.Dir[name] = copyEntry(b.Dir[name], target)
					}
				}
			}
		}
		for _, name := range sortedNames(e.Dir) {
			walk(e.Dir[name])
		}
	}
	mods := map[*yang.Module]bool{}
	for _, m := range ms.Modules {
		mods[m] = true
	}
	var names []string
	byName := map[string]*yang.Module{}
	for m := range mods {
		names = append(names, m.Name)
		byName[m.Name] = m
	}
	sort.Strings(names)
	for _, n := range names {
		walk(yang.ToEntry(byName[n]))
	}

	var warns []string
	for _, a := range all {
		if missed[a] > 0 {
			warns = append(warns, fmt.Sprintf("%s: augment %q in uses %s: target not found in %d of %d places it is used; nodes missing there",
				a.uses, a.path, a.group, missed[a], missed[a]+applied[a]))
		}
	}
	return warns
}

// descend follows a descendant schema path ("p:a/p:b") from e, ignoring
// prefixes.
func descend(e *yang.Entry, path string) *yang.Entry {
	for _, seg := range strings.Split(strings.Trim(path, "/"), "/") {
		if _, local, ok := strings.Cut(seg, ":"); ok {
			seg = local
		}
		if e = e.Dir[strings.TrimSpace(seg)]; e == nil {
			return nil
		}
	}
	return e
}

// copyEntry deep-copies e under parent, as goyang's (unexported) dup does
// when it expands a grouping. The copies carry no namespace of their own,
// so they take the one of the place they are added to.
func copyEntry(e, parent *yang.Entry) *yang.Entry {
	c := *e
	c.Parent = parent
	if e.Dir != nil {
		c.Dir = make(map[string]*yang.Entry, len(e.Dir))
		for k, v := range e.Dir {
			c.Dir[k] = copyEntry(v, &c)
		}
	}
	return &c
}

func sortedNames(m map[string]*yang.Entry) []string {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}
