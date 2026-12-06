package schema

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/openconfig/goyang/pkg/yang"
)

// prepared is a Source checked and adjusted for goyang.
type prepared struct {
	Source
	deps []string      // imported and included module names
	augs []usesAugment // augments inside uses, applied after goyang
}

// usesAugment is an augment written inside a uses statement. goyang ignores
// those (and fails on two under one uses), so prepare blanks them out of the
// module and moves each body into a grouping of its own; applyUsesAugments
// adds that grouping's nodes wherever the uses is expanded.
type usesAugment struct {
	uses     string // location of the uses statement, "key.yang:line:col"
	group    string // the uses argument, for warnings
	path     string // descendant path from the uses, e.g. "a:b/a:c"
	grouping string // the grouping holding the body
	module   string // module or submodule declaring that grouping
}

// usesAugmentGrouping prefixes the groupings prepare adds.
const usesAugmentGrouping = "yangctl-uses-augment-"

// prepare parses a source once to find its dependencies and to work around
// goyang limitations:
//
//   - goyang ignores augment statements inside uses, and fails to load a
//     module with two under one uses (RFC 7950 allows any number;
//     ietf-ipv4-unicast-routing has two). Their text is blanked (so line
//     numbers in other warnings still match the file) and each body is
//     appended to the module as a grouping, applied by applyUsesAugments.
func prepare(s Source) (prepared, []string, error) {
	ss, err := yang.Parse(s.Content, s.Key+".yang")
	if err != nil {
		return prepared{}, nil, err
	}
	if len(ss) != 1 {
		return prepared{}, nil, fmt.Errorf("expected one module, found %d statements", len(ss))
	}
	top := ss[0]
	p := prepared{Source: s}
	for _, c := range top.SubStatements() {
		if c.Keyword == "import" || c.Keyword == "include" {
			p.deps = append(p.deps, c.Argument)
		}
	}

	src := newSource(s.Content)
	out := []byte(s.Content)  // the module, uses-augments blanked
	body := []byte(s.Content) // the bodies, with what a grouping can't hold blanked
	var warns []string
	var groupings strings.Builder
	var nested []string
	var walk func(st *yang.Statement)
	walk = func(st *yang.Statement) {
		if st.Keyword == "uses" {
			for _, a := range st.SubStatements() {
				if a.Keyword != "augment" {
					continue
				}
				from, to, ok := src.span(a)
				open := src.openBrace(from, to)
				if !ok || open < 0 {
					warns = append(warns, fmt.Sprintf("%s: cannot read augment %q in uses %s; its nodes are missing", a.Location(), a.Argument, st.Argument))
					continue
				}
				blank(out, from, to)
				for _, c := range a.SubStatements() {
					switch c.Keyword {
					case "when", "if-feature", "status":
						if f, t, ok := src.span(c); ok {
							blank(body, f, t)
						}
					case "case": // grouping can't hold a case: keep its contents
						if f, t, ok := src.span(c); ok {
							if o := src.openBrace(f, t); o >= 0 {
								blank(body, f, o+1)
								blank(body, t-1, t)
								for _, cc := range c.SubStatements() {
									if cc.Keyword == "when" || cc.Keyword == "if-feature" || cc.Keyword == "status" {
										if f, t, ok := src.span(cc); ok {
											blank(body, f, t)
										}
									}
								}
							} else {
								blank(body, f, t)
							}
						}
					}
				}
				// An augment inside uses inside this body is not supported.
				var inner func(*yang.Statement)
				inner = func(x *yang.Statement) {
					for _, c := range x.SubStatements() {
						if x.Keyword == "uses" && c.Keyword == "augment" {
							if f, t, ok := src.span(c); ok {
								blank(body, f, t)
							}
							nested = append(nested, fmt.Sprintf("%q in uses %s", c.Argument, x.Argument))
							continue
						}
						inner(c)
					}
				}
				inner(a)
				name := fmt.Sprintf("%s%s-%d", usesAugmentGrouping, s.Name, len(p.augs)+1)
				fmt.Fprintf(&groupings, "grouping %s {\n%s\n}\n", name, body[open+1:to-1])
				p.augs = append(p.augs, usesAugment{
					uses: st.Location(), group: st.Argument, path: a.Argument,
					grouping: name, module: s.Name,
				})
			}
		}
		for _, c := range st.SubStatements() {
			if st.Keyword == "uses" && c.Keyword == "augment" {
				continue // handled above
			}
			walk(c)
		}
	}
	walk(top)
	if len(nested) > 0 {
		warns = append(warns, fmt.Sprintf("%s: augment inside uses inside such an augment is not supported; nodes from %d augment(s) are missing: %s",
			s.Key, len(nested), strings.Join(nested, ", ")))
	}
	if len(p.augs) > 0 {
		_, end, ok := src.span(top)
		if !ok {
			return prepared{}, nil, fmt.Errorf("cannot find the end of module %s", s.Name)
		}
		p.Content = string(out[:end-1]) + groupings.String() + string(out[end-1:])
	}
	return p, warns, nil
}

// source maps goyang statement locations (1-based line, column in runes)
// to byte offsets.
type source struct {
	text  string
	lines []int // byte offset of each line
}

func newSource(text string) *source {
	s := &source{text: text, lines: []int{0}}
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			s.lines = append(s.lines, i+1)
		}
	}
	return s
}

// offset returns the byte offset of a statement's first character.
func (s *source) offset(st *yang.Statement) (int, bool) {
	// Location is "file:line:col"; the file name may contain ':'.
	loc := st.Location()
	i := strings.LastIndexByte(loc, ':')
	j := strings.LastIndexByte(loc[:max(i, 0)], ':')
	if i < 0 || j < 0 {
		return 0, false
	}
	line, err1 := strconv.Atoi(loc[j+1 : i])
	col, err2 := strconv.Atoi(loc[i+1:])
	if err1 != nil || err2 != nil || line < 1 || line > len(s.lines) || col < 1 {
		return 0, false
	}
	off := s.lines[line-1]
	for n := 1; n < col; n++ {
		if off >= len(s.text) {
			return 0, false
		}
		_, w := utf8.DecodeRuneInString(s.text[off:])
		off += w
	}
	return off, true
}

// span returns the byte range of a statement: from its keyword to its ';'
// or closing '}'.
func (s *source) span(st *yang.Statement) (from, to int, ok bool) {
	from, ok = s.offset(st)
	if !ok || !strings.HasPrefix(s.text[from:], st.Keyword) {
		return 0, 0, false
	}
	depth := 0
	for i := from; i < len(s.text); i++ {
		if i = s.skip(i); i < 0 {
			return 0, 0, false
		}
		switch s.text[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return from, i + 1, true
			} else if depth < 0 {
				return 0, 0, false
			}
		case ';':
			if depth == 0 {
				return from, i + 1, true
			}
		}
	}
	return 0, 0, false
}

// openBrace returns the offset of the '{' opening the block of the
// statement spanning [from, to), or -1 if it has none. The block's '}' is
// at to-1.
func (s *source) openBrace(from, to int) int {
	if to < 1 || s.text[to-1] != '}' {
		return -1
	}
	for i := from; i < to; i++ {
		if i = s.skip(i); i < 0 {
			return -1
		}
		if s.text[i] == '{' {
			return i
		}
	}
	return -1
}

// skip returns i, or if a quoted string or comment starts at i, the offset
// of its last character; -1 if it is not closed.
func (s *source) skip(i int) int {
	t := s.text
	switch {
	case t[i] == '"':
		for i++; i < len(t); i++ {
			switch t[i] {
			case '\\':
				i++
			case '"':
				return i
			}
		}
	case t[i] == '\'':
		if j := strings.IndexByte(t[i+1:], '\''); j >= 0 {
			return i + 1 + j
		}
	case strings.HasPrefix(t[i:], "//"):
		if j := strings.IndexByte(t[i:], '\n'); j >= 0 {
			return i + j
		}
		return len(t) - 1
	case strings.HasPrefix(t[i:], "/*"):
		if j := strings.Index(t[i+2:], "*/"); j >= 0 {
			return i + 2 + j + 1
		}
	default:
		return i
	}
	return -1
}

// blank replaces b[from:to] with spaces, keeping newlines.
func blank(b []byte, from, to int) {
	for i := from; i < to; i++ {
		if b[i] != '\n' {
			b[i] = ' '
		}
	}
}

// dependents returns names not yet excluded that are in bad or (transitively)
// depend on something in bad or already excluded.
func dependents(ps []prepared, bad, excluded map[string]bool) []string {
	out := map[string]bool{}
	gone := func(n string) bool { return bad[n] || excluded[n] || out[n] }
	for changed := true; changed; {
		changed = false
		for _, p := range ps {
			if excluded[p.Name] || out[p.Name] {
				continue
			}
			hit := bad[p.Name]
			for _, d := range p.deps {
				if gone(d) {
					hit = true
				}
			}
			if hit {
				out[p.Name] = true
				changed = true
			}
		}
	}
	var names []string
	for n := range out {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
