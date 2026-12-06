// Package schema builds and loads the per-profile schema tree index.
//
// The index is the device's data tree after augments and deviations, with
// choice/case flattened away, so paths are the prefix-free data paths users
// type, e.g. /hardware/component[name=Board-LT2]/class.
package schema

import (
	"encoding/gob"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/openconfig/goyang/pkg/yang"

	"yangctl/internal/store"
)

// IndexVersion changes whenever the Index layout or build rules change, so
// old caches are rebuilt.
const IndexVersion = 1

// Kind of a data node.
type Kind uint8

const (
	Container Kind = iota
	List
	Leaf
	LeafList
	AnyData
)

func (k Kind) String() string {
	return [...]string{"container", "list", "leaf", "leaf-list", "anydata"}[k]
}

// Node is one data node.
type Node struct {
	Name        string
	Module      string // defining module (differs from parent's for augments)
	Namespace   string
	Prefix      string
	Kind        Kind
	Config      bool
	Keys        []string // lists only
	Type        string   // leaf / leaf-list type name, e.g. "string", "nokia-hwi:board-class"
	BaseType    string   // resolved built-in type, e.g. "identityref"
	Units       string
	Default     []string
	Presence    bool
	Description string
	Children    []*Node
}

// Index is the prebuilt schema tree of one profile.
type Index struct {
	Version     int
	Fingerprint string
	Built       time.Time
	Roots       []*Node
	// Modules maps namespace -> module name, for every loaded module.
	Modules map[string]string
	// Warnings collected while building (goyang errors, skipped modules).
	Warnings []string
}

// Count returns the number of nodes in the index.
func (ix *Index) Count() int {
	n := 0
	var walk func([]*Node)
	walk = func(ns []*Node) {
		for _, c := range ns {
			n++
			walk(c.Children)
		}
	}
	walk(ix.Roots)
	return n
}

// Source is one YANG file handed to Build.
type Source struct {
	Key         string // store key, used as the file name in errors
	Name        string // module or submodule name
	Implemented bool
	Content     string
}

// Build parses the sources and produces the index. Problems in individual
// modules are recorded as warnings rather than failing the whole build.
func Build(srcs []Source, fingerprint string) *Index {
	ix := &Index{Version: IndexVersion, Fingerprint: fingerprint, Built: time.Now().UTC(), Modules: map[string]string{}}

	ms := yang.NewModules()
	seen := map[string]bool{}
	// Implemented revisions first so they win when two revisions share a name.
	sort.SliceStable(srcs, func(i, j int) bool { return srcs[i].Implemented && !srcs[j].Implemented })
	for _, s := range srcs {
		if seen[s.Name] {
			ix.Warnings = append(ix.Warnings, fmt.Sprintf("%s: another revision of %s already loaded, skipped", s.Key, s.Name))
			continue
		}
		if err := ms.Parse(s.Content, s.Key+".yang"); err != nil {
			ix.Warnings = append(ix.Warnings, fmt.Sprintf("%s: %v", s.Key, err))
			continue
		}
		seen[s.Name] = true
	}

	for _, err := range ms.Process() {
		ix.Warnings = append(ix.Warnings, err.Error())
	}

	for _, m := range ms.Modules {
		ix.Modules[m.Namespace.Name] = m.Name
	}

	byName := map[string]*Node{}
	for _, s := range srcs {
		if !s.Implemented {
			continue
		}
		m, ok := ms.Modules[s.Name]
		if !ok || m.Kind() != "module" {
			continue
		}
		e := yang.ToEntry(m)
		for _, c := range dataChildren(e) {
			n := convert(c, ms)
			if n == nil {
				continue
			}
			k := n.Namespace + " " + n.Name
			if byName[k] != nil {
				continue
			}
			byName[k] = n
			ix.Roots = append(ix.Roots, n)
		}
	}
	sortNodes(ix.Roots)
	return ix
}

// dataChildren returns e's data children with choice/case flattened.
func dataChildren(e *yang.Entry) []*yang.Entry {
	var out []*yang.Entry
	for _, c := range e.Dir {
		switch {
		case c.RPC != nil, c.Kind == yang.NotificationEntry,
			c.Kind == yang.InputEntry, c.Kind == yang.OutputEntry:
			continue
		case c.IsChoice(), c.IsCase():
			out = append(out, dataChildren(c)...)
		default:
			out = append(out, c)
		}
	}
	return out
}

func convert(e *yang.Entry, ms *yang.Modules) *Node {
	n := &Node{
		Name:        e.Name,
		Config:      !e.ReadOnly(),
		Description: firstLine(e.Description),
		Units:       e.Units,
		Default:     e.Default,
	}
	if ns := e.Namespace(); ns != nil {
		n.Namespace = ns.Name
		if m, err := ms.FindModuleByNamespace(ns.Name); err == nil && m != nil {
			n.Module = m.Name
			if m.Prefix != nil {
				n.Prefix = m.Prefix.Name
			}
		}
	}
	switch {
	case e.IsLeafList():
		n.Kind = LeafList
	case e.IsLeaf():
		n.Kind = Leaf
	case e.IsList():
		n.Kind = List
		n.Keys = strings.Fields(e.Key)
	case e.IsContainer():
		n.Kind = Container
		if c, ok := e.Node.(*yang.Container); ok && c.Presence != nil {
			n.Presence = true
		}
	case e.Kind == yang.AnyDataEntry || e.Kind == yang.AnyXMLEntry:
		n.Kind = AnyData
	default:
		return nil
	}
	if n.Units == "" {
		switch l := e.Node.(type) {
		case *yang.Leaf:
			if l.Units != nil {
				n.Units = l.Units.Name
			}
		case *yang.LeafList:
			if l.Units != nil {
				n.Units = l.Units.Name
			}
		}
	}
	if e.Type != nil {
		n.Type = e.Type.Name
		n.BaseType = e.Type.Kind.String()
	}
	if e.IsDir() {
		for _, c := range dataChildren(e) {
			if cn := convert(c, ms); cn != nil {
				n.Children = append(n.Children, cn)
			}
		}
		sortNodes(n.Children)
	}
	return n
}

func sortNodes(ns []*Node) {
	sort.Slice(ns, func(i, j int) bool {
		if ns[i].Name != ns[j].Name {
			return ns[i].Name < ns[j].Name
		}
		return ns[i].Module < ns[j].Module
	})
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\n"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	return s
}

// Save writes the index for a profile.
func Save(st *store.Store, profile string, ix *Index) error {
	p, err := st.IndexPath(profile)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(strings.TrimSuffix(p, "index.gob"), ".index-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := gob.NewEncoder(f).Encode(ix); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), p)
}

// Load reads a profile's index. It returns nil, nil if there is none or it
// was written by an incompatible version.
func Load(st *store.Store, profile string) (*Index, error) {
	p, err := st.IndexPath(profile)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var ix Index
	if err := gob.NewDecoder(f).Decode(&ix); err != nil || ix.Version != IndexVersion {
		return nil, nil
	}
	return &ix, nil
}
