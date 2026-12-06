// Package schemasync implements `yangctl schema sync`:
// yang-library → get-schema (or --models dir) → module store → manifest → index.
package schemasync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/openconfig/goyang/pkg/yang"

	"github.com/rogersacchelli/yangctl/internal/nc"
	"github.com/rogersacchelli/yangctl/internal/schema"
	"github.com/rogersacchelli/yangctl/internal/store"
	"github.com/rogersacchelli/yangctl/internal/yanglib"
)

// Fetcher downloads one module or submodule's YANG text.
type Fetcher interface {
	GetSchema(ctx context.Context, identifier, version string) (string, error)
}

// Options for Run.
type Options struct {
	Profile   string
	Force     bool   // re-download everything and rebuild the index
	ModelsDir string // fallback/alternative source of .yang files
	// Fetcher is nil when the device has no get-schema; ModelsDir is then
	// the only source.
	Fetcher  Fetcher
	Workers  int
	Progress func(done, total int) // optional
}

// Result summarizes a sync.
type Result struct {
	Source       string
	Modules      int // modules + submodules in the manifest
	Implemented  int
	Downloaded   int
	FromModels   int
	Cached       int
	Discovered   []string
	Missing      []string
	IndexRebuilt bool
	Nodes        int
	Roots        int
	Warnings     []string
}

type job struct {
	name, rev string
	setKey    func(string)
	key       string // result
	from      string // "cache", "device", "models"
	err       error
}

// Run syncs lib into the store and (re)builds the profile's index.
func Run(ctx context.Context, st *store.Store, lib *yanglib.Library, opt Options) (*Result, error) {
	if opt.Fetcher == nil && opt.ModelsDir == "" {
		return nil, fmt.Errorf("device does not support get-schema (ietf-netconf-monitoring); use --models <dir>")
	}
	if opt.Workers <= 0 {
		opt.Workers = 1
	}
	res := &Result{Source: lib.Source}

	prev, err := st.LoadManifest(opt.Profile)
	if err != nil {
		res.Warnings = append(res.Warnings, err.Error())
	}
	prevKeys := map[string]string{}
	if prev != nil && prev.Library != nil {
		for _, m := range prev.Library.Modules {
			prevKeys[m.Name+"@"+m.Revision] = m.Key
			for _, s := range m.Submodules {
				prevKeys[s.Name+"@"+s.Revision] = s.Key
			}
		}
	}

	var models *modelsDir
	if opt.ModelsDir != "" {
		if models, err = scanModels(opt.ModelsDir); err != nil {
			return nil, err
		}
	}

	r := &resolver{ctx: ctx, st: st, opt: opt, prevKeys: prevKeys, models: models}

	// Round 1: everything the device listed.
	var jobs []*job
	for i := range lib.Modules {
		m := &lib.Modules[i]
		jobs = append(jobs, &job{name: m.Name, rev: m.Revision, setKey: func(k string) { m.Key = k }})
		for j := range m.Submodules {
			s := &m.Submodules[j]
			jobs = append(jobs, &job{name: s.Name, rev: s.Revision, setKey: func(k string) { s.Key = k }})
		}
	}
	r.run(jobs, res)
	if err := r.lostErr(res); err != nil {
		return nil, err
	}

	// Following rounds: imports/includes the device did not list.
	for round := 0; round < 10; round++ {
		missing := missingDeps(st, lib)
		if len(missing) == 0 {
			break
		}
		jobs = jobs[:0]
		for _, d := range missing {
			lib.Modules = append(lib.Modules, yanglib.Module{Name: d.name, Revision: d.rev, Discovered: true})
		}
		yanglib.SortModules(lib.Modules)
		for i := range lib.Modules {
			m := &lib.Modules[i]
			if m.Discovered && m.Key == "" && !r.tried[m.Name+"@"+m.Revision] {
				jobs = append(jobs, &job{name: m.Name, rev: m.Revision, setKey: func(k string) { m.Key = k }})
				res.Discovered = append(res.Discovered, m.Name+revSuffix(m.Revision))
			}
		}
		if len(jobs) == 0 {
			break
		}
		r.run(jobs, res)
		if err := r.lostErr(res); err != nil {
			return nil, err
		}
	}

	for _, m := range lib.Modules {
		res.Modules += 1 + len(m.Submodules)
		if m.Implemented {
			res.Implemented++
		}
	}
	sort.Strings(res.Missing)

	fp := Fingerprint(lib)
	man := &store.Manifest{Profile: opt.Profile, Synced: time.Now().UTC(), Fingerprint: fp, Library: lib, Missing: res.Missing}
	if err := st.SaveManifest(man); err != nil {
		return nil, fmt.Errorf("saving manifest: %w", err)
	}

	old, _ := schema.Load(st, opt.Profile)
	if !opt.Force && old != nil && old.Fingerprint == fp {
		res.Nodes, res.Roots = old.Count(), len(old.Roots)
		return res, nil
	}
	srcs, err := sources(st, lib)
	if err != nil {
		return nil, err
	}
	ix := schema.Build(srcs, fp)
	if err := schema.Save(st, opt.Profile, ix); err != nil {
		return nil, fmt.Errorf("saving index: %w", err)
	}
	res.IndexRebuilt = true
	res.Nodes, res.Roots = ix.Count(), len(ix.Roots)
	res.Warnings = append(res.Warnings, ix.Warnings...)
	return res, nil
}

// Fingerprint identifies a module set; the index is rebuilt when it changes.
func Fingerprint(lib *yanglib.Library) string {
	h := sha256.New()
	fmt.Fprintf(h, "index-v%d\n", schema.IndexVersion)
	for _, m := range lib.Modules {
		fmt.Fprintf(h, "%s impl=%t feat=%s dev=%s\n", m.Key, m.Implemented,
			strings.Join(m.Features, ","), strings.Join(m.Deviations, ","))
		for _, s := range m.Submodules {
			fmt.Fprintf(h, "  %s\n", s.Key)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

type resolver struct {
	ctx      context.Context
	st       *store.Store
	opt      Options
	prevKeys map[string]string
	models   *modelsDir
	tried    map[string]bool
	done     int
	total    int

	mu       sync.Mutex
	attempts int   // get-schema requests sent
	lost     error // the session died: no more get-schema
	lostAt   int   // the attempt that found it dead
}

// lostErr reports a lost session after a round. Nothing is saved: modules
// already downloaded stay in the store, so the next sync resumes there.
func (r *resolver) lostErr(res *Result) error {
	if r.lost == nil {
		return nil
	}
	return fmt.Errorf("session lost at module %d of %d (%d downloaded and kept in the cache; run schema sync again to resume): %w",
		r.lostAt, r.total, res.Downloaded, r.lost)
}

func (r *resolver) run(jobs []*job, res *Result) {
	if r.tried == nil {
		r.tried = map[string]bool{}
	}
	r.done, r.total = 0, len(jobs)

	ch := make(chan *job)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for w := 0; w < r.opt.Workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				r.resolve(j)
				mu.Lock()
				r.done++
				if r.opt.Progress != nil {
					r.opt.Progress(r.done, r.total)
				}
				mu.Unlock()
			}
		}()
	}
	for _, j := range jobs {
		r.tried[j.name+"@"+j.rev] = true
		ch <- j
	}
	close(ch)
	wg.Wait()

	for _, j := range jobs {
		if j.err != nil {
			res.Missing = append(res.Missing, j.name+revSuffix(j.rev))
			res.Warnings = append(res.Warnings, j.err.Error())
			continue
		}
		j.setKey(j.key)
		switch j.from {
		case "cache":
			res.Cached++
		case "device":
			res.Downloaded++
		case "models":
			res.FromModels++
		}
	}
}

func (r *resolver) resolve(j *job) {
	id := j.name + revSuffix(j.rev)
	if !yanglib.ValidName(j.name) || (j.rev != "" && !yanglib.ValidRevision(j.rev)) {
		j.err = fmt.Errorf("%s: invalid module name or revision", id)
		return
	}
	if !r.opt.Force {
		key := ""
		if j.rev != "" {
			key = j.name + "@" + j.rev
		} else {
			key = r.prevKeys[j.name+"@"]
		}
		if key != "" && r.st.HasModule(key) {
			j.key, j.from = key, "cache"
			return
		}
	}

	var content string
	var errs []string
	r.mu.Lock()
	lost := r.lost
	r.mu.Unlock()
	if r.opt.Fetcher != nil && lost != nil {
		errs = append(errs, "get-schema: not tried, session lost")
	}
	if r.opt.Fetcher != nil && lost == nil {
		r.mu.Lock()
		r.attempts++
		attempt := r.attempts
		r.mu.Unlock()
		c, err := r.opt.Fetcher.GetSchema(r.ctx, j.name, j.rev)
		if errors.Is(err, nc.ErrSessionLost) {
			r.mu.Lock()
			if r.lost == nil {
				r.lost, r.lostAt = fmt.Errorf("%s: %w", id, err), attempt
			}
			r.mu.Unlock()
		}
		if err == nil {
			err = validate(c, j.name, j.rev)
		}
		if err == nil {
			content, j.from = c, "device"
		} else {
			errs = append(errs, "get-schema: "+err.Error())
		}
	}
	if content == "" && r.models != nil {
		c, err := r.models.read(j.name, j.rev)
		if err == nil {
			err = validate(c, j.name, j.rev)
		}
		if err == nil {
			content, j.from = c, "models"
		} else {
			errs = append(errs, "models: "+err.Error())
		}
	}
	if content == "" {
		j.err = fmt.Errorf("%s: %s", id, strings.Join(errs, "; "))
		return
	}
	j.key = yanglib.Key(j.name, j.rev, content)
	if err := r.st.WriteModule(j.key, content); err != nil {
		j.err = fmt.Errorf("%s: %w", id, err)
	}
}

// validate checks the text parses and is the module we asked for.
func validate(content, name, rev string) error {
	ss, err := yang.Parse(content, name+".yang")
	if err != nil {
		return err
	}
	if len(ss) != 1 || (ss[0].Keyword != "module" && ss[0].Keyword != "submodule") {
		return fmt.Errorf("not a single YANG module")
	}
	if ss[0].Argument != name {
		return fmt.Errorf("got %s %q, wanted %q", ss[0].Keyword, ss[0].Argument, name)
	}
	if rev != "" {
		found := false
		for _, s := range ss[0].SubStatements() {
			if s.Keyword == "revision" && s.Argument == rev {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("revision %s not in module text", rev)
		}
	}
	return nil
}

type dep struct{ name, rev string }

// missingDeps lists imports/includes of stored modules that are not in lib.
func missingDeps(st *store.Store, lib *yanglib.Library) []dep {
	have := map[string]bool{}
	var keys []string
	for _, m := range lib.Modules {
		have[m.Name] = true
		if m.Key != "" {
			keys = append(keys, m.Key)
		}
		for _, s := range m.Submodules {
			have[s.Name] = true
			if s.Key != "" {
				keys = append(keys, s.Key)
			}
		}
	}
	seen := map[string]bool{}
	var out []dep
	for _, k := range keys {
		text, err := st.ReadModule(k)
		if err != nil {
			continue
		}
		ss, err := yang.Parse(text, k+".yang")
		if err != nil || len(ss) == 0 {
			continue
		}
		for _, s := range ss[0].SubStatements() {
			if s.Keyword != "import" && s.Keyword != "include" {
				continue
			}
			if have[s.Argument] || seen[s.Argument] {
				continue
			}
			d := dep{name: s.Argument}
			for _, sub := range s.SubStatements() {
				if sub.Keyword == "revision-date" {
					d.rev = sub.Argument
				}
			}
			seen[s.Argument] = true
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

func sources(st *store.Store, lib *yanglib.Library) ([]schema.Source, error) {
	var out []schema.Source
	add := func(key, name string, impl bool) error {
		if key == "" {
			return nil
		}
		text, err := st.ReadModule(key)
		if err != nil {
			return err
		}
		out = append(out, schema.Source{Key: key, Name: name, Implemented: impl, Content: text})
		return nil
	}
	for _, m := range lib.Modules {
		if err := add(m.Key, m.Name, m.Implemented); err != nil {
			return nil, err
		}
		for _, s := range m.Submodules {
			if err := add(s.Key, s.Name, false); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func revSuffix(rev string) string {
	if rev == "" {
		return ""
	}
	return "@" + rev
}

// ---- --models directory ----

type modelsDir struct {
	dir   string
	files map[string][]string // module name -> file names
}

func scanModels(dir string) (*modelsDir, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("--models: %w", err)
	}
	md := &modelsDir{dir: dir, files: map[string][]string{}}
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".yang") {
			continue
		}
		base := strings.TrimSuffix(n, ".yang")
		name, _, _ := strings.Cut(base, "@")
		md.files[name] = append(md.files[name], n)
	}
	return md, nil
}

// read finds name@rev.yang, else name.yang, else any name@*.yang whose text
// carries the wanted revision.
func (md *modelsDir) read(name, rev string) (string, error) {
	cands := md.files[name]
	if len(cands) == 0 {
		return "", fmt.Errorf("no %s.yang in %s", name, md.dir)
	}
	sort.Slice(cands, func(i, j int) bool {
		pri := func(f string) int {
			switch f {
			case name + revSuffix(rev) + ".yang":
				return 0
			case name + ".yang":
				return 1
			}
			return 2
		}
		pi, pj := pri(cands[i]), pri(cands[j])
		if pi != pj {
			return pi < pj
		}
		return cands[i] > cands[j] // newest revision first
	})
	var lastErr error
	for _, f := range cands {
		b, err := os.ReadFile(filepath.Join(md.dir, f))
		if err != nil {
			lastErr = err
			continue
		}
		if err := validate(string(b), name, rev); err != nil {
			lastErr = fmt.Errorf("%s: %w", f, err)
			continue
		}
		return string(b), nil
	}
	return "", lastErr
}

// ProgressBar returns a Progress func that redraws one line on w.
func ProgressBar(w io.Writer, label string) func(int, int) {
	return func(done, total int) {
		fmt.Fprintf(w, "\r%s %d/%d", label, done, total)
		if done == total {
			fmt.Fprint(w, "\r\033[K")
		}
	}
}
