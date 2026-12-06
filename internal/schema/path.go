package schema

import (
	"fmt"
	"sort"
	"strings"
)

// Segment is one step of a schema path: [prefix:]name[key=value]...
type Segment struct {
	Prefix string // module name or prefix, optional
	Name   string
	Keys   []KeyValue
}

// KeyValue is a list key predicate.
type KeyValue struct{ Name, Value string }

// ParsePath parses a prefix-free path such as
// /hardware/component[name=Board-LT2]/state. Prefixes (module name or
// module prefix) are allowed to disambiguate: /ietf-hardware:hardware.
// Key values may be quoted: [name='a/b'].
func ParsePath(p string) ([]Segment, error) {
	s := strings.TrimSpace(p)
	s = strings.TrimPrefix(s, "/")
	var segs []Segment
	for s != "" {
		var seg Segment
		i := strings.IndexAny(s, "/[")
		if i < 0 {
			i = len(s)
		}
		name := s[:i]
		s = s[i:]
		if pfx, n, ok := strings.Cut(name, ":"); ok {
			seg.Prefix, name = pfx, n
		}
		if name == "" {
			return nil, fmt.Errorf("path %q: empty node name", p)
		}
		seg.Name = name
		for strings.HasPrefix(s, "[") {
			kv, rest, err := parsePredicate(s[1:])
			if err != nil {
				return nil, fmt.Errorf("path %q: %w", p, err)
			}
			seg.Keys = append(seg.Keys, kv)
			s = rest
		}
		if s != "" && s[0] != '/' {
			return nil, fmt.Errorf("path %q: unexpected %q after %s", p, s[0], seg.Name)
		}
		segs = append(segs, seg)
		s = strings.TrimPrefix(s, "/") // a trailing slash is fine
	}
	return segs, nil
}

// parsePredicate parses `key=value]` (after the '[') and returns the rest.
func parsePredicate(s string) (KeyValue, string, error) {
	eq := strings.IndexByte(s, '=')
	end := strings.IndexByte(s, ']')
	if eq < 0 || (end >= 0 && end < eq) {
		return KeyValue{}, "", fmt.Errorf("predicate must be [key=value]")
	}
	kv := KeyValue{Name: strings.TrimSpace(s[:eq])}
	s = strings.TrimLeft(s[eq+1:], " ")
	if s != "" && (s[0] == '\'' || s[0] == '"') {
		q := s[0]
		j := strings.IndexByte(s[1:], q)
		if j < 0 {
			return KeyValue{}, "", fmt.Errorf("unterminated quote in predicate")
		}
		kv.Value = s[1 : 1+j]
		s = strings.TrimLeft(s[2+j:], " ")
		if !strings.HasPrefix(s, "]") {
			return KeyValue{}, "", fmt.Errorf("expected ] after quoted value")
		}
		return kv, s[1:], nil
	}
	end = strings.IndexByte(s, ']')
	if end < 0 {
		return KeyValue{}, "", fmt.Errorf("missing ]")
	}
	kv.Value = strings.TrimSpace(s[:end])
	return kv, s[end+1:], nil
}

// Resolve finds the node a path points to, returning the chain from the
// root to it. An empty path returns an empty chain.
func (ix *Index) Resolve(p string) ([]*Node, error) {
	chain, _, err := ix.ResolvePath(p)
	return chain, err
}

// ResolvePath is Resolve that also returns the parsed segments (with their
// predicate values), aligned with the chain. Predicates may name a list key
// or any leaf directly in the list (a content match).
func (ix *Index) ResolvePath(p string) ([]*Node, []Segment, error) {
	segs, err := ParsePath(p)
	if err != nil {
		return nil, nil, err
	}
	var chain []*Node
	children := ix.Roots
	for _, seg := range segs {
		var hits []*Node
		for _, c := range children {
			if c.Name == seg.Name && (seg.Prefix == "" || seg.Prefix == c.Prefix || seg.Prefix == c.Module) {
				hits = append(hits, c)
			}
		}
		where := FormatPath(chain, false)
		if where == "" {
			where = "/"
		}
		switch len(hits) {
		case 0:
			return nil, nil, fmt.Errorf("no node %q under %s%s", seg.Name, where, suggest(seg.Name, children))
		case 1:
		default:
			var opts []string
			for _, h := range hits {
				opts = append(opts, h.Module+":"+h.Name)
			}
			return nil, nil, fmt.Errorf("%q under %s is ambiguous, use one of: %s", seg.Name, where, strings.Join(opts, ", "))
		}
		n := hits[0]
		for _, kv := range seg.Keys {
			if n.Kind != List {
				return nil, nil, fmt.Errorf("%s is a %s, not a list: key predicates are not allowed", n.Name, n.Kind)
			}
			if !contains(n.Keys, kv.Name) && !hasLeaf(n, kv.Name) {
				return nil, nil, fmt.Errorf("%s has keys [%s] and no leaf %q to match on", n.Name, strings.Join(n.Keys, " "), kv.Name)
			}
		}
		chain = append(chain, n)
		children = n.Children
	}
	return chain, segs, nil
}

// suggest names children that look like name: substring either way, or
// at most two edits away (typos).
func suggest(name string, children []*Node) string {
	var s []string
	seen := map[string]bool{}
	ln := strings.ToLower(name)
	for _, c := range children {
		lc := strings.ToLower(c.Name)
		if seen[c.Name] {
			continue
		}
		if strings.Contains(lc, ln) || strings.Contains(ln, lc) || editDistance(ln, lc) <= 2 {
			seen[c.Name] = true
			s = append(s, c.Name)
		}
	}
	if len(s) == 0 || len(s) > 8 {
		return ""
	}
	sort.Strings(s)
	return "; did you mean " + strings.Join(s, ", ") + "?"
}

// editDistance is the Levenshtein distance between a and b.
func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// FormatPath renders a chain as a prefix-free path; withKeys adds list key
// hints, e.g. /hardware/component[name]/class.
func FormatPath(chain []*Node, withKeys bool) string {
	var b strings.Builder
	for _, n := range chain {
		b.WriteByte('/')
		b.WriteString(n.Name)
		if withKeys && n.Kind == List && len(n.Keys) > 0 {
			b.WriteString("[" + strings.Join(n.Keys, " ") + "]")
		}
	}
	return b.String()
}

// Walk visits every node depth-first with its chain from the root. Returning
// false from fn skips the node's children.
func (ix *Index) Walk(fn func(chain []*Node) bool) {
	var rec func(chain []*Node, ns []*Node)
	rec = func(chain []*Node, ns []*Node) {
		for _, n := range ns {
			c := append(chain[:len(chain):len(chain)], n)
			if fn(c) {
				rec(c, n.Children)
			}
		}
	}
	rec(nil, ix.Roots)
}

// HasRoot reports whether a top-level node has this name.
func (ix *Index) HasRoot(name string) bool {
	for _, r := range ix.Roots {
		if r.Name == name {
			return true
		}
	}
	return false
}

func hasLeaf(n *Node, name string) bool {
	for _, c := range n.Children {
		if c.Name == name && c.Kind == Leaf {
			return true
		}
	}
	return false
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}
