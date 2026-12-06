package schema

import (
	"fmt"
	"io"
	"sort"
	"strings"
)

// TreeOptions control WriteTree.
type TreeOptions struct {
	Depth      int  // levels below the start to print; 0 = all
	ConfigOnly bool // skip config false nodes
	StateOnly  bool // skip subtrees with no config false nodes
}

// WriteTree prints nodes in pyang tree style:
//
//	+--rw component* [name]
//	|  +--rw name            string
//	|  +--ro hwext:temp      int32   (augmented: module prefix shown)
//
// parentModule is the module of the nodes' parent ("" at the top, where
// roots are grouped under a "module:" header).
func WriteTree(w io.Writer, nodes []*Node, parentModule string, opt TreeOptions) {
	if parentModule == "" {
		// Group top-level nodes by module, like pyang.
		var order []string
		groups := map[string][]*Node{}
		for _, n := range nodes {
			if !opt.keep(n) {
				continue
			}
			if _, ok := groups[n.Module]; !ok {
				order = append(order, n.Module)
			}
			groups[n.Module] = append(groups[n.Module], n)
		}
		sort.Strings(order)
		for i, m := range order {
			if i > 0 {
				fmt.Fprintln(w)
			}
			fmt.Fprintf(w, "module: %s\n", m)
			writeLevel(w, groups[m], m, "  ", 1, opt)
		}
		return
	}
	writeLevel(w, nodes, parentModule, "", 1, opt)
}

func (opt TreeOptions) keep(n *Node) bool {
	if opt.ConfigOnly && !n.Config {
		return false
	}
	if opt.StateOnly {
		return hasState(n)
	}
	return true
}

// hasState reports whether n or anything below it is config false.
func hasState(n *Node) bool {
	if !n.Config {
		return true
	}
	for _, c := range n.Children {
		if hasState(c) {
			return true
		}
	}
	return false
}

func writeLevel(w io.Writer, nodes []*Node, parentModule, indent string, level int, opt TreeOptions) {
	var shown []*Node
	for _, n := range nodes {
		if opt.keep(n) {
			shown = append(shown, n)
		}
	}
	// Align the type column within one sibling group, over nodes that have one.
	width := 0
	labels := make([]string, len(shown))
	for i, n := range shown {
		labels[i] = label(n, parentModule)
		if typeCol(n) != "" && len(labels[i]) > width {
			width = len(labels[i])
		}
	}
	for i, n := range shown {
		last := i == len(shown)-1
		line := indent + "+--" + access(n) + " " + labels[i]
		more := level == opt.Depth && len(n.Children) > 0
		if t := typeCol(n); t != "" {
			line += strings.Repeat(" ", width-len(labels[i])+3) + t
		}
		if more {
			line += " ..."
		}
		fmt.Fprintln(w, line)
		if len(n.Children) > 0 && !more {
			child := indent + "|  "
			if last {
				child = indent + "   "
			}
			writeLevel(w, keysFirst(n), n.Module, child, level+1, opt)
		}
	}
}

// keysFirst returns a list's children with its keys first, in key order
// (as pyang prints them); other nodes' children unchanged.
func keysFirst(n *Node) []*Node {
	if n.Kind != List || len(n.Keys) == 0 {
		return n.Children
	}
	out := make([]*Node, 0, len(n.Children))
	for _, k := range n.Keys {
		for _, c := range n.Children {
			if c.Name == k {
				out = append(out, c)
			}
		}
	}
	for _, c := range n.Children {
		if !contains(n.Keys, c.Name) {
			out = append(out, c)
		}
	}
	return out
}

func access(n *Node) string {
	if n.Config {
		return "rw"
	}
	return "ro"
}

func label(n *Node, parentModule string) string {
	name := n.Name
	if n.Module != parentModule && n.Prefix != "" {
		name = n.Prefix + ":" + name
	}
	switch n.Kind {
	case List:
		return name + "* [" + strings.Join(n.Keys, " ") + "]"
	case LeafList:
		return name + "*"
	case Container:
		if n.Presence {
			return name + "!"
		}
	case AnyData:
		return name + " <anydata>"
	}
	return name
}

func typeCol(n *Node) string {
	if n.Kind != Leaf && n.Kind != LeafList {
		return ""
	}
	t := n.Type
	if n.Units != "" {
		t += " (" + n.Units + ")"
	}
	return t
}

// JSONNode is the JSON view of a node (Kind as a string).
type JSONNode struct {
	Name        string      `json:"name"`
	Path        string      `json:"path,omitempty"`
	Module      string      `json:"module"`
	Kind        string      `json:"kind"`
	Config      bool        `json:"config"`
	Keys        []string    `json:"keys,omitempty"`
	Type        string      `json:"type,omitempty"`
	BaseType    string      `json:"base-type,omitempty"`
	Units       string      `json:"units,omitempty"`
	Default     []string    `json:"default,omitempty"`
	Presence    bool        `json:"presence,omitempty"`
	Description string      `json:"description,omitempty"`
	Children    []*JSONNode `json:"children,omitempty"`
}

// ToJSON converts a node and its subtree. depth counts levels including n:
// 0 = everything, 1 = n without children, 2 = n and its children, ...
func ToJSON(n *Node, path string, depth int) *JSONNode {
	j := &JSONNode{
		Name: n.Name, Path: path, Module: n.Module, Kind: n.Kind.String(), Config: n.Config,
		Keys: n.Keys, Type: n.Type, BaseType: n.BaseType, Units: n.Units, Default: n.Default,
		Presence: n.Presence, Description: n.Description,
	}
	if depth != 1 {
		next := depth - 1
		if depth == 0 {
			next = 0
		}
		for _, c := range n.Children {
			j.Children = append(j.Children, ToJSON(c, "", next))
		}
	}
	return j
}
