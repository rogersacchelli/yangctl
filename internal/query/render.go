package query

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/rogersacchelli/yangctl/internal/schema"
)

// ---- tree ----

// WriteTree prints elements indented, list entries as name[key=value],
// with leaf values aligned per sibling group.
func WriteTree(w io.Writer, elems []*Elem) {
	writeTree(w, elems, "")
}

func writeTree(w io.Writer, elems []*Elem, indent string) {
	width := 0
	for _, e := range elems {
		if len(e.Children) == 0 && len(e.Name) > width {
			width = len(e.Name)
		}
	}
	for _, e := range elems {
		if len(e.Children) == 0 {
			if e.Text == "" {
				fmt.Fprintf(w, "%s%s\n", indent, e.Name)
			} else {
				fmt.Fprintf(w, "%s%-*s  %s\n", indent, width, e.Name, e.Text)
			}
			continue
		}
		fmt.Fprintf(w, "%s%s\n", indent, entryLabel(e))
		writeTree(w, e.Children, indent+"  ")
	}
}

// entryLabel is name[k=v ...] for list entries, else name.
func entryLabel(e *Elem) string {
	if e.Node == nil || e.Node.Kind != schema.List || len(e.Node.Keys) == 0 {
		return e.Name
	}
	var kv []string
	for _, k := range e.Node.Keys {
		if c := e.Child(k); c != nil {
			kv = append(kv, k+"="+c.Text)
		}
	}
	if len(kv) == 0 {
		return e.Name
	}
	return e.Name + "[" + strings.Join(kv, " ") + "]"
}

// ---- table ----

// DefaultColumns are the list's keys, then its direct leaves (and
// leaf-lists) that have a value in at least one entry, in schema order. An
// empty-type leaf that is set counts as a value ("yes").
func DefaultColumns(list *schema.Node, entries []*Elem) []string {
	present := map[string]bool{}
	for _, e := range entries {
		for _, c := range e.Children {
			if len(c.Children) == 0 && c.value() != "" {
				present[c.Name] = true
			}
		}
	}
	var cols []string
	seen := map[string]bool{}
	for _, k := range list.Keys {
		cols = append(cols, k)
		seen[k] = true
	}
	for _, c := range list.Children {
		if (c.Kind == schema.Leaf || c.Kind == schema.LeafList) && present[c.Name] && !seen[c.Name] {
			cols = append(cols, c.Name)
			seen[c.Name] = true
		}
	}
	return cols
}

// WriteTable prints one row per entry. Columns are relative paths.
func WriteTable(w io.Writer, entries []*Elem, cols []string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	head := make([]string, len(cols))
	for i, c := range cols {
		head[i] = strings.ToUpper(c)
	}
	fmt.Fprintln(tw, strings.Join(head, "\t"))
	for _, e := range entries {
		row := make([]string, len(cols))
		for i, c := range cols {
			v := strings.Join(e.Lookup(c), ",")
			if v == "" {
				v = "-"
			}
			row[i] = v
		}
		fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	return tw.Flush()
}

// ---- XML ----

// WriteXML pretty-prints the elements, declaring xmlns where it changes.
func WriteXML(w io.Writer, elems []*Elem) {
	writeXML(w, elems, "", "")
}

func writeXML(w io.Writer, elems []*Elem, parentNS, indent string) {
	for _, e := range elems {
		open := e.Name
		if e.NS != parentNS && e.NS != "" {
			var b strings.Builder
			_ = xml.EscapeText(&b, []byte(e.NS))
			open += ` xmlns="` + b.String() + `"`
		}
		switch {
		case len(e.Children) > 0:
			fmt.Fprintf(w, "%s<%s>\n", indent, open)
			writeXML(w, e.Children, e.NS, indent+"  ")
			fmt.Fprintf(w, "%s</%s>\n", indent, e.Name)
		case e.Text == "":
			fmt.Fprintf(w, "%s<%s/>\n", indent, open)
		default:
			var b strings.Builder
			_ = xml.EscapeText(&b, []byte(e.Text))
			fmt.Fprintf(w, "%s<%s>%s</%s>\n", indent, open, b.String(), e.Name)
		}
	}
}

// ---- JSON (RFC 7951 style) ----

// WriteJSON prints the elements as RFC 7951-style JSON: member names are
// module-qualified where the module changes, lists and leaf-lists are
// arrays, and numbers/booleans are typed from the schema.
func WriteJSON(w io.Writer, elems []*Elem) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(toObject(elems, ""))
}

type object struct {
	keys []string
	vals map[string]any
}

func (o *object) MarshalJSON() ([]byte, error) {
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		vb, err := json.Marshal(o.vals[k])
		if err != nil {
			return nil, err
		}
		b.Write(kb)
		b.WriteByte(':')
		b.Write(vb)
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}

func toObject(elems []*Elem, parentModule string) *object {
	o := &object{vals: map[string]any{}}
	for _, e := range elems {
		module := parentModule
		if e.Node != nil {
			module = e.Node.Module
		}
		key := e.Name
		if module != parentModule && module != "" {
			key = module + ":" + e.Name
		}
		var v any
		if len(e.Children) > 0 {
			v = toObject(e.Children, module)
		} else {
			v = leafValue(e)
		}
		isArray := e.Node != nil && (e.Node.Kind == schema.List || e.Node.Kind == schema.LeafList)
		if old, ok := o.vals[key]; ok {
			if arr, ok := old.([]any); ok {
				o.vals[key] = append(arr, v)
			} else {
				o.vals[key] = []any{old, v} // repeated without schema info
			}
			continue
		}
		o.keys = append(o.keys, key)
		if isArray {
			o.vals[key] = []any{v}
		} else {
			o.vals[key] = v
		}
	}
	return o
}

func leafValue(e *Elem) any {
	if e.Node == nil {
		return e.Text
	}
	switch e.Node.BaseType {
	case "int8", "int16", "int32", "uint8", "uint16", "uint32":
		if n, err := strconv.ParseInt(e.Text, 10, 64); err == nil {
			return n
		}
	case "boolean":
		if b, err := strconv.ParseBool(e.Text); err == nil {
			return b
		}
	case "empty":
		return []any{nil}
	}
	return e.Text
}
