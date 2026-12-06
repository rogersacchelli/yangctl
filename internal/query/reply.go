package query

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"

	"github.com/rogersacchelli/yangctl/internal/schema"
)

// Elem is one element of a reply, annotated with its schema node when known.
type Elem struct {
	Name     string
	NS       string
	Text     string
	Children []*Elem
	Node     *schema.Node // nil if not in the index
}

// Parse reads the inner XML of <data> and matches elements to the schema.
func Parse(data []byte, roots []*schema.Node) ([]*Elem, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	top := &Elem{}
	stack := []*Elem{top}
	text := [][]byte{nil} // character data per open element
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			e := &Elem{Name: t.Name.Local, NS: t.Name.Space}
			parent := stack[len(stack)-1]
			parent.Children = append(parent.Children, e)
			stack = append(stack, e)
			text = append(text, nil)
		case xml.CharData:
			text[len(text)-1] = append(text[len(text)-1], t...)
		case xml.EndElement:
			e := stack[len(stack)-1]
			if len(e.Children) == 0 {
				e.Text = strings.TrimSpace(string(text[len(text)-1]))
			}
			stack = stack[:len(stack)-1]
			text = text[:len(text)-1]
		}
	}
	annotate(top.Children, roots)
	return top.Children, nil
}

func annotate(elems []*Elem, nodes []*schema.Node) {
	for _, e := range elems {
		e.Node = match(e, nodes)
		if e.Node != nil {
			annotate(e.Children, e.Node.Children)
		}
	}
}

func match(e *Elem, nodes []*schema.Node) *schema.Node {
	var byName *schema.Node
	for _, n := range nodes {
		if n.Name != e.Name {
			continue
		}
		if n.Namespace == e.NS {
			return n
		}
		byName = n
	}
	if e.NS == "" {
		return byName
	}
	return nil
}

// Child returns the first child with the given name.
func (e *Elem) Child(name string) *Elem {
	for _, c := range e.Children {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// Lookup follows a relative path such as "state/oper-state" and returns the
// leaf values found (several for leaf-lists).
func (e *Elem) Lookup(rel string) []string {
	cur := []*Elem{e}
	for _, p := range strings.Split(rel, "/") {
		var next []*Elem
		for _, c := range cur {
			for _, cc := range c.Children {
				if cc.Name == p {
					next = append(next, cc)
				}
			}
		}
		cur = next
	}
	var out []string
	for _, c := range cur {
		out = append(out, c.value())
	}
	return out
}

// value is a leaf's text; a leaf of type empty and a presence container
// stand for "yes" (they carry no text, but being there is the value); a list
// entry stands for its key values (so a column naming a list, such as a
// LAG's port, shows 1/1/c1/1,1/3/c1/1); other containers have no single value.
func (e *Elem) value() string {
	if e.Node != nil && (e.Node.BaseType == "empty" && e.Text == "" || e.Node.Kind == schema.Container && e.Node.Presence) {
		return "yes"
	}
	if len(e.Children) == 0 {
		return e.Text
	}
	if e.Node == nil || len(e.Node.Keys) == 0 {
		return ""
	}
	var keys []string
	for _, k := range e.Node.Keys {
		for _, c := range e.Children {
			if c.Name == k {
				keys = append(keys, c.Text)
			}
		}
	}
	return strings.Join(keys, " ")
}

// Entries returns the elements at the end of chain (e.g. every list entry
// of the target list), with their parents so they can be removed.
func Entries(elems []*Elem, chain []*schema.Node) (entries []*Elem, parents []*Elem) {
	if len(chain) == 0 {
		return elems, nil
	}
	type pair struct{ e, parent *Elem }
	cur := []pair{}
	for _, e := range elems {
		cur = append(cur, pair{e, nil})
	}
	for i, n := range chain {
		var keep []pair
		for _, p := range cur {
			if p.e.Name == n.Name {
				keep = append(keep, p)
			}
		}
		if i == len(chain)-1 {
			for _, p := range keep {
				entries = append(entries, p.e)
				parents = append(parents, p.parent)
			}
			return
		}
		cur = cur[:0]
		for _, p := range keep {
			for _, c := range p.e.Children {
				cur = append(cur, pair{c, p.e})
			}
		}
	}
	return
}

// HasState reports whether any element is a config false leaf with a value.
func HasState(elems []*Elem) bool {
	for _, e := range elems {
		if e.Node != nil && !e.Node.Config && e.Text != "" {
			return true
		}
		if HasState(e.Children) {
			return true
		}
	}
	return false
}

// KeyValues collects the key values of every list entry in the reply, by
// the key leaf's schema path without predicates, in reply order.
func KeyValues(elems []*Elem) map[string][]string {
	out := map[string][]string{}
	var walk func(es []*Elem, path string)
	walk = func(es []*Elem, path string) {
		for _, e := range es {
			if e.Node == nil {
				continue
			}
			p := path + "/" + e.Node.Name
			for _, k := range e.Node.Keys {
				if c := e.Child(k); c != nil && c.Text != "" {
					out[p+"/"+k] = append(out[p+"/"+k], c.Text)
				}
			}
			walk(e.Children, p)
		}
	}
	walk(elems, "")
	return out
}
