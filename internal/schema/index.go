// Package schema builds and loads the per-profile schema tree index.
//
// The index is the device's data tree after augments and deviations, with
// choice/case flattened away, so paths are the prefix-free data paths users
// type, e.g. /hardware/component[name=Board-1]/class.
package schema

import (
	"encoding/gob"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/openconfig/goyang/pkg/yang"

	"github.com/rogersacchelli/yangctl/internal/store"
)

// IndexVersion changes whenever the Index layout or build rules change, so
// old caches are rebuilt.
const IndexVersion = 4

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
	Type        string   // leaf / leaf-list type name, e.g. "string", "vnd-hwi:board-class"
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

	// Implemented revisions first so they win when two revisions share a name.
	sort.SliceStable(srcs, func(i, j int) bool { return srcs[i].Implemented && !srcs[j].Implemented })
	var ps []prepared
	seen := map[string]bool{}
	for _, s := range srcs {
		if seen[s.Name] {
			ix.Warnings = append(ix.Warnings, fmt.Sprintf("%s: another revision of %s already loaded, skipped", s.Key, s.Name))
			continue
		}
		p, warns, err := prepare(s)
		if err != nil {
			ix.Warnings = append(ix.Warnings, fmt.Sprintf("%s: %v", s.Key, err))
			continue
		}
		ix.Warnings = append(ix.Warnings, warns...)
		seen[s.Name] = true
		ps = append(ps, p)
	}

	// goyang stops before applying augments and deviations if any import
	// cannot be resolved, which would silently lose every deviation on the
	// device. So drop modules whose imports are unresolvable (and their
	// dependents) and retry, until Process gets past import resolution.
	excluded := map[string]bool{}
	var ms *yang.Modules
	for attempt := 0; ; attempt++ {
		ms = yang.NewModules()
		ms.ParseOptions.StoreUses = true // for applyUsesAugments
		var warns []string
		for _, p := range ps {
			if excluded[p.Name] {
				continue
			}
			if err := ms.Parse(p.Content, p.Key+".yang"); err != nil {
				warns = append(warns, fmt.Sprintf("%s: %v", p.Key, err))
			}
		}
		var errs []error
		if err := safe("processing modules", func() { errs = ms.Process() }); err != nil {
			warns = append(warns, err.Error())
		}
		missing := map[string]bool{}
		for _, err := range errs {
			warns = append(warns, err.Error())
			msg := err.Error()
			for _, pfx := range []string{"no such module: ", "no such submodule: "} {
				if i := strings.Index(msg, pfx); i >= 0 {
					missing[strings.TrimSpace(msg[i+len(pfx):])] = true
				}
			}
		}
		newly := dependents(ps, missing, excluded)
		if len(newly) == 0 || attempt >= 10 {
			if len(errs) > 0 {
				if err := safe("applying augments and deviations", func() {
					for _, err := range finishProcess(ms) {
						warns = append(warns, err.Error())
					}
				}); err != nil {
					warns = append(warns, err.Error())
				}
			}
			if err := safe("applying augments inside uses", func() {
				warns = append(warns, applyUsesAugments(ms, ps, excluded)...)
			}); err != nil {
				warns = append(warns, err.Error())
			}
			if err := safe("checking deviations", func() {
				dw, replaced := checkDeleteDefaults(ms)
				kept := warns[:0]
				for _, w := range warns {
					if !strings.Contains(w, goyangDeleteDefault) || !replaced[fileOf(strings.TrimSuffix(strings.Fields(w)[0], ":"))] {
						kept = append(kept, w)
					}
				}
				warns = append(kept, dw...)
			}); err != nil {
				warns = append(warns, err.Error())
			}
			ix.Warnings = append(ix.Warnings, warns...)
			break
		}
		for _, n := range newly {
			excluded[n] = true
		}
	}
	if len(excluded) > 0 {
		var names []string
		for n := range excluded {
			names = append(names, n)
		}
		sort.Strings(names)
		ix.Warnings = append(ix.Warnings, fmt.Sprintf("left out %d modules whose imports could not be resolved: %s", len(names), strings.Join(names, ", ")))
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
		var roots []*Node
		if err := safe(s.Key, func() {
			for _, c := range dataChildren(yang.ToEntry(m)) {
				if n := convert(c, ms); n != nil {
					roots = append(roots, n)
				}
			}
		}); err != nil {
			ix.Warnings = append(ix.Warnings, err.Error())
			continue
		}
		for _, n := range roots {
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

// finishProcess runs the augment and deviation phases of yang.Modules.Process
// when Process returned early because some module had errors (one unknown
// type in one vendor module would otherwise drop every augment and deviation
// on the device). It detects the early return by finding augments that can
// still be applied: a completed Process leaves none.
func finishProcess(ms *yang.Modules) []error {
	seen := map[*yang.Module]bool{}
	var mods []*yang.Module
	for _, set := range []map[string]*yang.Module{ms.Modules, ms.SubModules} {
		for _, m := range set {
			if !seen[m] {
				seen[m] = true
				mods = append(mods, m)
			}
		}
	}
	sort.Slice(mods, func(i, j int) bool { return mods[i].Name < mods[j].Name })

	total := 0
	pending := mods
	for len(pending) > 0 {
		processed := 0
		var next []*yang.Module
		for _, m := range pending {
			p, skipped := yang.ToEntry(m).Augment(false)
			processed += p
			if skipped > 0 {
				next = append(next, m)
			}
		}
		total += processed
		pending = next
		if processed == 0 {
			break
		}
	}
	if total == 0 {
		return nil // Process had completed
	}
	for _, m := range mods {
		yang.ToEntry(m).FixChoice()
	}
	var errs []error
	done := map[string]bool{}
	for _, m := range mods {
		e := yang.ToEntry(m)
		if !done[e.Name] {
			done[e.Name] = true
			errs = append(errs, e.ApplyDeviate(ms.ParseOptions.DeviateOptions)...)
		}
	}
	return errs
}

// safe runs f, turning a goyang panic (it has a few on incomplete module
// sets, e.g. unresolved imports) into an error.
func safe(what string, f func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%s: goyang failed: %v (often caused by missing imports)", what, r)
		}
	}()
	f()
	return nil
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
