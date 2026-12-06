// Package yanglib discovers the device's module set: ietf-yang-library
// (RFC 8525, then the legacy RFC 7895 modules-state), falling back to the
// hello capabilities.
package yanglib

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/rogersacchelli/yangctl/internal/nc"
)

// Source says where the module list came from.
const (
	SourceYangLibrary  = "yang-library"
	SourceModulesState = "modules-state"
	SourceHello        = "hello"
)

// Module is one module (or submodule) the device advertises.
type Module struct {
	Name        string      `json:"name"`
	Revision    string      `json:"revision,omitempty"`
	Namespace   string      `json:"namespace,omitempty"`
	Implemented bool        `json:"implemented"`
	Features    []string    `json:"features,omitempty"`
	Deviations  []string    `json:"deviations,omitempty"` // modules that deviate this one
	Submodules  []Submodule `json:"submodules,omitempty"`
	// Discovered is set for modules not listed by the device but pulled in
	// to satisfy an import/include.
	Discovered bool `json:"discovered,omitempty"`
	// Key is the module store key (name@revision or name@<sha256>), set after
	// the module is in the store.
	Key string `json:"key,omitempty"`
}

// Submodule of a Module.
type Submodule struct {
	Name     string `json:"name"`
	Revision string `json:"revision,omitempty"`
	Key      string `json:"key,omitempty"`
}

// Library is the device's module set.
type Library struct {
	Source    string   `json:"source"`
	ContentID string   `json:"content-id,omitempty"`
	Modules   []Module `json:"modules"`
}

// Getter fetches operational data with a subtree filter (inner XML of <data>).
type Getter interface {
	Get(ctx context.Context, subtree string) ([]byte, error)
	Capabilities() []string
}

const nsYangLib = "urn:ietf:params:xml:ns:yang:ietf-yang-library"

// Fetch reads the module list from the device. Errors from yang-library
// queries are not fatal: the next source is tried. The returned warnings
// explain any fallback.
func Fetch(ctx context.Context, g Getter) (*Library, []string, error) {
	var warns []string
	data, err := g.Get(ctx, `<yang-library xmlns="`+nsYangLib+`"/>`)
	if err == nil {
		lib, perr := ParseYangLibrary(data)
		if perr == nil && len(lib.Modules) > 0 {
			return lib, warns, nil
		}
		if perr != nil {
			warns = append(warns, "parsing yang-library: "+perr.Error())
		}
	} else {
		if errors.Is(err, nc.ErrSessionLost) {
			return nil, warns, fmt.Errorf("reading yang-library: %w", err)
		}
		warns = append(warns, "get yang-library: "+err.Error())
	}

	data, err = g.Get(ctx, `<modules-state xmlns="`+nsYangLib+`"/>`)
	if err == nil {
		lib, perr := ParseModulesState(data)
		if perr == nil && len(lib.Modules) > 0 {
			return lib, warns, nil
		}
		if perr != nil {
			warns = append(warns, "parsing modules-state: "+perr.Error())
		}
	} else {
		if errors.Is(err, nc.ErrSessionLost) {
			return nil, warns, fmt.Errorf("reading modules-state: %w", err)
		}
		warns = append(warns, "get modules-state: "+err.Error())
	}

	lib := ParseHello(g.Capabilities())
	if len(lib.Modules) == 0 {
		return nil, warns, fmt.Errorf("device advertises no modules (yang-library, modules-state and hello are all empty)")
	}
	warns = append(warns, "using hello capabilities: YANG 1.1 modules may be missing")
	return lib, warns, nil
}

// FetchContentID reads only the yang-library content-id, which changes
// whenever the module set does. It is "" if the device has none.
func FetchContentID(ctx context.Context, g Getter) (string, error) {
	data, err := g.Get(ctx, `<yang-library xmlns="`+nsYangLib+`"><content-id/></yang-library>`)
	if err != nil {
		return "", err
	}
	var root struct {
		YL struct {
			ContentID string `xml:"content-id"`
		} `xml:"yang-library"`
	}
	if err := xml.Unmarshal(wrap(data), &root); err != nil {
		return "", fmt.Errorf("parsing yang-library content-id: %w", err)
	}
	return strings.TrimSpace(root.YL.ContentID), nil
}

// ---- RFC 8525 ----

type xmlYLSubmodule struct {
	Name     string `xml:"name"`
	Revision string `xml:"revision"`
}

type xmlYLModule struct {
	Name       string           `xml:"name"`
	Revision   string           `xml:"revision"`
	Namespace  string           `xml:"namespace"`
	Features   []string         `xml:"feature"`
	Deviations []string         `xml:"deviation"`
	Submodules []xmlYLSubmodule `xml:"submodule"`
}

type xmlYangLibrary struct {
	ContentID  string `xml:"content-id"`
	ModuleSets []struct {
		Name       string        `xml:"name"`
		Modules    []xmlYLModule `xml:"module"`
		ImportOnly []xmlYLModule `xml:"import-only-module"`
	} `xml:"module-set"`
}

// ParseYangLibrary parses the inner XML of <data> holding <yang-library>.
// All module sets are merged.
func ParseYangLibrary(data []byte) (*Library, error) {
	var root struct {
		YL *xmlYangLibrary `xml:"yang-library"`
	}
	if err := xml.Unmarshal(wrap(data), &root); err != nil {
		return nil, err
	}
	lib := &Library{Source: SourceYangLibrary}
	if root.YL == nil {
		return lib, nil
	}
	lib.ContentID = root.YL.ContentID
	b := newBuilder()
	for _, ms := range root.YL.ModuleSets {
		for _, m := range ms.Modules {
			b.add(fromYL(m, true))
		}
		for _, m := range ms.ImportOnly {
			b.add(fromYL(m, false))
		}
	}
	lib.Modules = b.list()
	return lib, nil
}

func fromYL(m xmlYLModule, impl bool) Module {
	out := Module{
		Name:        strings.TrimSpace(m.Name),
		Revision:    strings.TrimSpace(m.Revision),
		Namespace:   strings.TrimSpace(m.Namespace),
		Implemented: impl,
		Features:    trimAll(m.Features),
		Deviations:  trimAll(m.Deviations),
	}
	for _, s := range m.Submodules {
		out.Submodules = append(out.Submodules, Submodule{Name: strings.TrimSpace(s.Name), Revision: strings.TrimSpace(s.Revision)})
	}
	return out
}

// ---- RFC 7895 ----

// ParseModulesState parses the inner XML of <data> holding <modules-state>.
func ParseModulesState(data []byte) (*Library, error) {
	var root struct {
		MS *struct {
			ModuleSetID string `xml:"module-set-id"`
			Modules     []struct {
				Name        string   `xml:"name"`
				Revision    string   `xml:"revision"`
				Namespace   string   `xml:"namespace"`
				Feature     []string `xml:"feature"`
				Conformance string   `xml:"conformance-type"`
				Deviations  []struct {
					Name string `xml:"name"`
				} `xml:"deviation"`
				Submodules []xmlYLSubmodule `xml:"submodule"`
			} `xml:"module"`
		} `xml:"modules-state"`
	}
	if err := xml.Unmarshal(wrap(data), &root); err != nil {
		return nil, err
	}
	lib := &Library{Source: SourceModulesState}
	if root.MS == nil {
		return lib, nil
	}
	lib.ContentID = root.MS.ModuleSetID
	b := newBuilder()
	for _, m := range root.MS.Modules {
		mod := Module{
			Name:        strings.TrimSpace(m.Name),
			Revision:    strings.TrimSpace(m.Revision),
			Namespace:   strings.TrimSpace(m.Namespace),
			Implemented: strings.TrimSpace(m.Conformance) != "import",
			Features:    trimAll(m.Feature),
		}
		for _, d := range m.Deviations {
			mod.Deviations = append(mod.Deviations, strings.TrimSpace(d.Name))
		}
		for _, s := range m.Submodules {
			mod.Submodules = append(mod.Submodules, Submodule{Name: strings.TrimSpace(s.Name), Revision: strings.TrimSpace(s.Revision)})
		}
		b.add(mod)
	}
	lib.Modules = b.list()
	return lib, nil
}

// ---- hello ----

// ParseHello extracts YANG 1.0 modules from capability URIs
// (…?module=x&revision=y&features=a,b&deviations=c).
func ParseHello(caps []string) *Library {
	b := newBuilder()
	for _, c := range caps {
		_, q, ok := strings.Cut(c, "?")
		if !ok {
			continue
		}
		vals, err := url.ParseQuery(strings.ReplaceAll(q, "&amp;", "&"))
		if err != nil || vals.Get("module") == "" {
			continue
		}
		ns, _, _ := strings.Cut(c, "?")
		m := Module{
			Name:        vals.Get("module"),
			Revision:    vals.Get("revision"),
			Namespace:   ns,
			Implemented: true,
		}
		if f := vals.Get("features"); f != "" {
			m.Features = strings.Split(f, ",")
		}
		if d := vals.Get("deviations"); d != "" {
			m.Deviations = strings.Split(d, ",")
		}
		b.add(m)
	}
	// A module that is only referenced as a deviation is implemented too, and
	// always has its own capability; nothing else to infer here.
	return &Library{Source: SourceHello, Modules: b.list()}
}

// ---- helpers ----

type builder struct{ m map[string]*Module }

func newBuilder() *builder { return &builder{m: map[string]*Module{}} }

func (b *builder) add(m Module) {
	if m.Name == "" {
		return
	}
	id := m.Name + "@" + m.Revision
	if old, ok := b.m[id]; ok {
		// Same module in several module sets: implemented wins, merge lists.
		old.Implemented = old.Implemented || m.Implemented
		old.Features = union(old.Features, m.Features)
		old.Deviations = union(old.Deviations, m.Deviations)
		return
	}
	sort.Strings(m.Features)
	sort.Strings(m.Deviations)
	sort.Slice(m.Submodules, func(i, j int) bool { return m.Submodules[i].Name < m.Submodules[j].Name })
	b.m[id] = &m
}

func (b *builder) list() []Module {
	out := make([]Module, 0, len(b.m))
	for _, m := range b.m {
		out = append(out, *m)
	}
	SortModules(out)
	return out
}

// SortModules sorts by name then revision.
func SortModules(ms []Module) {
	sort.Slice(ms, func(i, j int) bool {
		if ms[i].Name != ms[j].Name {
			return ms[i].Name < ms[j].Name
		}
		return ms[i].Revision < ms[j].Revision
	})
}

func union(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range append(append([]string{}, a...), b...) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func trimAll(ss []string) []string {
	var out []string
	for _, s := range ss {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// wrap makes a fragment (possibly several top-level elements) one document.
func wrap(data []byte) []byte {
	return append(append([]byte("<data>"), data...), []byte("</data>")...)
}

var (
	reIdent    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.\-]*$`)
	reRevision = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// ValidName reports whether s is a YANG identifier, safe as a file name.
func ValidName(s string) bool { return reIdent.MatchString(s) && len(s) <= 255 }

// ValidRevision reports whether s is a YANG revision date.
func ValidRevision(s string) bool { return reRevision.MatchString(s) }

// Key returns the store key for a module: name@revision, or name@<sha256 of
// content> when there is no revision.
func Key(name, revision, content string) string {
	if revision != "" {
		return name + "@" + revision
	}
	sum := sha256.Sum256([]byte(content))
	return name + "@" + hex.EncodeToString(sum[:])
}
