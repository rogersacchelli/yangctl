package schema

import (
	"fmt"
	"sort"
	"strings"

	"github.com/openconfig/goyang/pkg/yang"
)

// prepared is a Source checked and adjusted for goyang.
type prepared struct {
	Source
	deps []string // imported and included module names
}

// prepare parses a source once to find its dependencies and to work around
// goyang limitations:
//
//   - goyang ignores augment statements inside uses, and fails to load a
//     module with two under one uses (RFC 7950 allows any number;
//     ietf-ipv4-unicast-routing has two). They are dropped with a warning.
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

	// goyang ignores augments inside uses, and refuses to load a module
	// with more than one under the same uses. Drop them all so the module
	// loads (rewriting it only when needed), and say what is lost.
	var warns []string
	skip := map[*yang.Statement]bool{}
	rewrite := false
	var ignored []string
	var walk func(*yang.Statement)
	walk = func(st *yang.Statement) {
		if st.Keyword == "uses" {
			n := 0
			for _, c := range st.SubStatements() {
				if c.Keyword == "augment" {
					n++
					skip[c] = true
					ignored = append(ignored, fmt.Sprintf("%q in uses %s", c.Argument, st.Argument))
				}
			}
			rewrite = rewrite || n > 1
		}
		for _, c := range st.SubStatements() {
			walk(c)
		}
	}
	walk(top)
	if len(ignored) > 0 {
		warns = append(warns, fmt.Sprintf("%s: augment inside uses is not supported (goyang); nodes from %d augment(s) are missing: %s",
			s.Key, len(ignored), strings.Join(ignored, ", ")))
	}
	if rewrite {
		var b strings.Builder
		writeStatement(&b, top, skip, "")
		p.Content = b.String()
	}
	return p, warns, nil
}

// writeStatement serializes a statement tree as YANG, leaving out skip.
// Unlike yang.Statement.Write it quotes with YANG escapes only.
func writeStatement(b *strings.Builder, s *yang.Statement, skip map[*yang.Statement]bool, indent string) {
	b.WriteString(indent)
	b.WriteString(s.Keyword)
	if s.HasArgument {
		b.WriteByte(' ')
		b.WriteString(quoteYANG(s.Argument))
	}
	subs := s.SubStatements()
	if len(subs) == 0 {
		b.WriteString(";\n")
		return
	}
	b.WriteString(" {\n")
	for _, c := range subs {
		if !skip[c] {
			writeStatement(b, c, skip, indent+"  ")
		}
	}
	b.WriteString(indent)
	b.WriteString("}\n")
}

var yangEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`)

func quoteYANG(s string) string { return `"` + yangEscaper.Replace(s) + `"` }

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
