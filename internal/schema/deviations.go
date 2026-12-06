package schema

import (
	"fmt"
	"sort"
	"strings"

	"github.com/openconfig/goyang/pkg/yang"
)

// goyang's message when a deviate delete names a default the target doesn't
// have. It names only the module (at 1:1), and says "keyword" where it means
// the value; identical messages for one module are reported once.
const goyangDeleteDefault = "tried to deviate delete a default statement with a non-matching keyword"

// checkDeleteDefaults runs after the deviations are applied. For each
// "deviate delete { default X; }" whose X differs from the target's default
// (RFC 7950 §7.20.3.2 wants them equal, so goyang kept the default), it
// returns a warning naming the deviation, the target and both values. When
// both are the same identity written with and without a prefix, the default
// is deleted as the module intended. It also returns the files whose goyang
// message these warnings replace.
func checkDeleteDefaults(ms *yang.Modules) (warns []string, replaced map[string]bool) {
	replaced = map[string]bool{}
	seen := map[*yang.Module]bool{}
	var mods []*yang.Module
	for _, set := range []map[string]*yang.Module{ms.Modules, ms.SubModules} {
		for _, m := range set {
			if !seen[m] && len(m.Deviation) > 0 {
				seen[m] = true
				mods = append(mods, m)
			}
		}
	}
	sort.Slice(mods, func(i, j int) bool { return mods[i].Name < mods[j].Name })
	for _, m := range mods {
		root := yang.ToEntry(m)
		for _, d := range m.Deviation {
			for _, dv := range d.Deviate {
				if dv.Name != "delete" || dv.Default == nil {
					continue
				}
				target := root.Find(d.Name)
				if target == nil || target.IsLeafList() || len(target.Default) == 0 {
					continue // not found or already reported by goyang, or deleted
				}
				want, have := dv.Default.Name, target.Default[0]
				if want == have {
					continue
				}
				loc := location(d.Source)
				replaced[fileOf(loc)] = true
				if sameIdentity(target, dv, want, have) {
					target.Default = nil
					warns = append(warns, fmt.Sprintf("%s: deviate delete default %q is written differently from target default %q at %s (the same identity); default deleted, though RFC 7950 wants the same text",
						loc, want, have, entryPath(target)))
					continue
				}
				warns = append(warns, fmt.Sprintf("%s: deviate delete default %q does not match target default %q at %s; default kept",
					loc, want, have, entryPath(target)))
			}
		}
	}
	return warns, replaced
}

// sameIdentity reports whether want (written in the deviation) and have
// (the target's default) name the same identity of an identityref leaf.
func sameIdentity(target *yang.Entry, dv *yang.Deviate, want, have string) bool {
	if target.Type == nil || target.Type.Kind != yang.Yidentityref {
		return false
	}
	wm, wl := identity(dv, want)
	hm, hl := identity(target.Node, have)
	return wm != "" && wm == hm && wl == hl
}

// identity resolves a possibly prefixed identity name, as written at n, to
// its module and local name.
func identity(n yang.Node, name string) (module, local string) {
	prefix, local, ok := strings.Cut(name, ":")
	if !ok {
		prefix, local = "", name
	}
	if n == nil {
		return "", ""
	}
	m := yang.FindModuleByPrefix(n, prefix)
	if m == nil {
		return "", ""
	}
	if m.Kind() == "submodule" && m.BelongsTo != nil {
		return m.BelongsTo.Name, local
	}
	return m.Name, local
}

// entryPath is e's schema path without prefixes, choices or cases.
func entryPath(e *yang.Entry) string {
	var segs []string
	for ; e != nil && e.Parent != nil; e = e.Parent {
		if !e.IsChoice() && !e.IsCase() {
			segs = append(segs, e.Name)
		}
	}
	var b strings.Builder
	for i := len(segs) - 1; i >= 0; i-- {
		b.WriteString("/" + segs[i])
	}
	return b.String()
}

func location(s *yang.Statement) string {
	if s == nil {
		return "unknown"
	}
	return s.Location()
}

// fileOf strips ":line:col" from a location.
func fileOf(loc string) string {
	for range 2 {
		if i := strings.LastIndexByte(loc, ':'); i >= 0 {
			loc = loc[:i]
		}
	}
	return loc
}
