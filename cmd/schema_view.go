package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"path"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/rogersacchelli/yangctl/internal/schema"
	"github.com/rogersacchelli/yangctl/internal/store"
)

var (
	viewOutput string // -o for the schema view commands: text|json

	listOpts struct{ implemented, deviated bool }
	treeOpts struct {
		depth             int
		configOnly, state bool
	}
	findOpts struct {
		limit             int
		configOnly, state bool
		descriptions      bool
	}
)

func newSchemaListCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "list [filter]",
		Short: "List the profile's modules (from the last sync)",
		Long: `Lists the modules and submodules the device advertised, from the last
schema sync. An optional filter keeps modules whose name contains it.

TYPE is implement, import (import-only) or discovered (not listed by the
device, fetched to satisfy an import). DEVIATED BY lists the modules that
deviate the module.`,
		Args: cobra.MaximumNArgs(1),
		RunE: runSchemaList,
	}
	viewOutputFlag(c)
	c.Flags().BoolVar(&listOpts.implemented, "implemented", false, "only implemented modules")
	c.Flags().BoolVar(&listOpts.deviated, "deviated", false, "only modules that have deviations")
	return c
}

func newSchemaTreeCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "tree [path]",
		Short: "Show the schema tree (offline)",
		Long: `Prints the schema tree from the profile's index, pyang style, with
augmentations and deviations applied:

  +--rw  configuration    +--ro  state (config false)
  name*  list or leaf-list, with [keys] for lists
  name!  presence container
  pfx:name  node added by another module (augment)

Paths are prefix-free, e.g. /hardware/component. Key predicates are
accepted and ignored: /hardware/component[name=Board-1]/state.
Use module:name to pick between same-named nodes from different modules.`,
		Example: `  yangctl schema tree olt1                       # everything
  yangctl schema tree olt1 -d 1                  # top-level nodes only
  yangctl schema tree olt1 /hardware-state/component --state`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeSchemaPath,
		RunE:              runSchemaTree,
	}
	viewOutputFlag(c)
	c.Flags().IntVarP(&treeOpts.depth, "depth", "d", 0, "levels to print below the path (0 = all)")
	c.Flags().BoolVar(&treeOpts.configOnly, "config", false, "only configuration (rw) nodes")
	c.Flags().BoolVar(&treeOpts.state, "state", false, "only subtrees that contain state (ro) nodes")
	c.MarkFlagsMutuallyExclusive("config", "state")
	return c
}

func newSchemaFindCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "find <pattern>",
		Short: "Search node names in the schema (offline)",
		Long: `Finds schema nodes by name and prints their paths, with list keys shown
as [key] hints.

The pattern is matched case-insensitively against node names: as a substring,
or as a glob if it contains * ? or [. A pattern containing / is matched
against the whole path instead (e.g. 'hardware*/serial-num').`,
		Example: `  yangctl schema find olt1 serial
  yangctl schema find olt1 'oper-stat*' --state
  yangctl schema find olt1 '/interfaces-state/*/oper-status'`,
		Args: cobra.ExactArgs(1),
		RunE: runSchemaFind,
	}
	viewOutputFlag(c)
	c.Flags().IntVarP(&findOpts.limit, "limit", "n", 0, "stop after this many matches (0 = all)")
	c.Flags().BoolVar(&findOpts.configOnly, "config", false, "only configuration (rw) nodes")
	c.Flags().BoolVar(&findOpts.state, "state", false, "only state (ro) nodes")
	c.Flags().BoolVar(&findOpts.descriptions, "description", false, "also match the first line of descriptions")
	c.MarkFlagsMutuallyExclusive("config", "state")
	return c
}

// The commands are built by functions so the shell can make fresh copies
// (binding a flag resets its variable to the default).
func init() {
	schemaCmd.AddCommand(newSchemaListCmd(), newSchemaTreeCmd(), newSchemaFindCmd())
}

func viewOutputFlag(c *cobra.Command) {
	c.Flags().StringVarP(&viewOutput, "output", "o", "text", "output format: text|json")
}

func checkOutput() error {
	if viewOutput != "text" && viewOutput != "json" {
		return fmt.Errorf("unknown output format %q (want text or json)", viewOutput)
	}
	return nil
}

// loadIndex opens the device's cached index without connecting to it.
func loadIndex(cmd *cobra.Command) (string, *schema.Index, error) {
	name := device
	if activeShell != nil {
		return name, activeShell.ix, nil
	}
	st, err := openStore()
	if err != nil {
		return "", nil, err
	}
	ix, err := schema.Load(st, name)
	if err != nil {
		return "", nil, err
	}
	if ix == nil {
		return "", nil, fmt.Errorf("no schema index for device %q: run `yangctl schema sync %s`", name, name)
	}
	return name, ix, nil
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// ---- list ----

func runSchemaList(cmd *cobra.Command, args []string) error {
	if err := checkOutput(); err != nil {
		return err
	}
	name := device
	st, err := openStore()
	if err != nil {
		return err
	}
	man, err := st.LoadManifest(name)
	if err != nil {
		return err
	}
	if man == nil || man.Library == nil {
		return fmt.Errorf("device %q was never synced: run `yangctl schema sync %s`", name, name)
	}

	filter := ""
	if len(args) == 1 {
		filter = strings.ToLower(args[0])
	}
	type row struct {
		Name       string   `json:"name"`
		Revision   string   `json:"revision,omitempty"`
		Type       string   `json:"type"`
		Namespace  string   `json:"namespace,omitempty"`
		Features   []string `json:"features,omitempty"`
		DeviatedBy []string `json:"deviated-by,omitempty"`
		Submodules []string `json:"submodules,omitempty"`
		Cached     bool     `json:"cached"`
	}
	var rows []row
	for _, m := range man.Library.Modules {
		if filter != "" && !strings.Contains(strings.ToLower(m.Name), filter) {
			continue
		}
		if listOpts.implemented && !m.Implemented {
			continue
		}
		if listOpts.deviated && len(m.Deviations) == 0 {
			continue
		}
		r := row{Name: m.Name, Revision: m.Revision, Type: "import", Namespace: m.Namespace,
			Features: m.Features, DeviatedBy: m.Deviations, Cached: m.Key != ""}
		switch {
		case m.Implemented:
			r.Type = "implement"
		case m.Discovered:
			r.Type = "discovered"
		}
		for _, s := range m.Submodules {
			r.Submodules = append(r.Submodules, s.Name)
		}
		rows = append(rows, r)
	}

	out := cmd.OutOrStdout()
	if viewOutput == "json" {
		return writeJSON(out, rows)
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "MODULE\tREVISION\tTYPE\tDEVIATED BY")
	for _, r := range rows {
		rev := r.Revision
		if rev == "" {
			rev = "-"
		}
		typ := r.Type
		if !r.Cached {
			typ += " (missing)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Name, rev, typ, strings.Join(r.DeviatedBy, ", "))
		for _, s := range r.Submodules {
			fmt.Fprintf(tw, "  └ %s\t\tsubmodule\t\n", s)
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	lib := man.Library
	fmt.Fprintf(out, "\n%d of %d modules · device %s · from %s", len(rows), len(lib.Modules), name, lib.Source)
	if lib.ContentID != "" {
		fmt.Fprintf(out, " (content-id %s)", lib.ContentID)
	}
	fmt.Fprintf(out, " · synced %s\n", man.Synced.Local().Format("2006-01-02 15:04"))
	return nil
}

// ---- tree ----

func runSchemaTree(cmd *cobra.Command, args []string) error {
	if err := checkOutput(); err != nil {
		return err
	}
	_, ix, err := loadIndex(cmd)
	if err != nil {
		return err
	}
	opt := schema.TreeOptions{Depth: treeOpts.depth, ConfigOnly: treeOpts.configOnly, StateOnly: treeOpts.state}
	out := cmd.OutOrStdout()

	var chain []*schema.Node
	if len(args) == 1 {
		if chain, err = ix.Resolve(args[0]); err != nil {
			return err
		}
	}

	if viewOutput == "json" {
		depth := 0
		if opt.Depth > 0 {
			depth = opt.Depth + 1
		}
		if len(chain) == 0 {
			var roots []*schema.JSONNode
			for _, r := range ix.Roots {
				roots = append(roots, schema.ToJSON(r, "/"+r.Name, max(depth-1, 0)))
			}
			return writeJSON(out, roots)
		}
		return writeJSON(out, schema.ToJSON(chain[len(chain)-1], schema.FormatPath(chain, true), depth))
	}

	if len(chain) == 0 {
		schema.WriteTree(out, ix.Roots, "", opt)
		return nil
	}
	n := chain[len(chain)-1]
	parentModule := ""
	if len(chain) > 1 {
		parentModule = chain[len(chain)-2].Module
	}
	fmt.Fprintf(out, "%s  (%s, %s)\n", schema.FormatPath(chain, true), n.Kind, n.Module)
	// Print the node itself as the single top entry, then its subtree.
	if opt.Depth > 0 {
		opt.Depth++
	}
	schema.WriteTree(out, []*schema.Node{n}, nonEmpty(parentModule, n.Module), opt)
	return nil
}

func nonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// ---- find ----

func runSchemaFind(cmd *cobra.Command, args []string) error {
	if err := checkOutput(); err != nil {
		return err
	}
	_, ix, err := loadIndex(cmd)
	if err != nil {
		return err
	}
	match, err := matcher(args[0])
	if err != nil {
		return err
	}

	type hit struct {
		chain []*schema.Node
		path  string
	}
	var hits []hit
	ix.Walk(func(chain []*schema.Node) bool {
		if findOpts.limit > 0 && len(hits) >= findOpts.limit {
			return false
		}
		n := chain[len(chain)-1]
		if findOpts.configOnly && !n.Config {
			return false // nothing under a ro node is rw
		}
		if findOpts.state && n.Config {
			return true // keep walking, report only ro nodes
		}
		if match(n, chain) {
			hits = append(hits, hit{chain, schema.FormatPath(chain, true)})
		}
		return true
	})

	out := cmd.OutOrStdout()
	if viewOutput == "json" {
		res := make([]*schema.JSONNode, 0, len(hits))
		for _, h := range hits {
			res = append(res, schema.ToJSON(h.chain[len(h.chain)-1], h.path, 1))
		}
		return writeJSON(out, res)
	}
	if len(hits) == 0 {
		return fmt.Errorf("no schema node matches %q", args[0])
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, h := range hits {
		n := h.chain[len(h.chain)-1]
		typ := n.Kind.String()
		if n.Type != "" {
			typ = n.Type
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", h.path, access(n), typ, n.Module)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if findOpts.limit > 0 && len(hits) >= findOpts.limit {
		fmt.Fprintf(cmd.ErrOrStderr(), "(stopped after %d matches; use --limit 0 for all)\n", findOpts.limit)
	}
	return nil
}

func access(n *schema.Node) string {
	if n.Config {
		return "rw"
	}
	return "ro"
}

// matcher builds the predicate for a find pattern.
func matcher(pattern string) (func(*schema.Node, []*schema.Node) bool, error) {
	p := strings.ToLower(pattern)
	glob := strings.ContainsAny(p, "*?[")
	if glob {
		if _, err := path.Match(p, ""); err != nil {
			return nil, fmt.Errorf("bad pattern %q: %w", pattern, err)
		}
	}
	text := func(n *schema.Node, chain []*schema.Node) []string {
		var ts []string
		if strings.Contains(p, "/") {
			ts = append(ts, strings.ToLower(schema.FormatPath(chain, false)))
		} else {
			ts = append(ts, strings.ToLower(n.Name))
		}
		if findOpts.descriptions && n.Description != "" {
			ts = append(ts, strings.ToLower(n.Description))
		}
		return ts
	}
	return func(n *schema.Node, chain []*schema.Node) bool {
		for _, t := range text(n, chain) {
			if glob {
				if ok, _ := path.Match(p, t); ok {
					return true
				}
				continue
			}
			if strings.Contains(t, p) {
				return true
			}
		}
		return false
	}, nil
}

// ---- completion ----

// completeSchemaPath completes schema paths from the cached index, one
// segment at a time, and list keys from values seen in earlier replies.
func completeSchemaPath(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	name, ix, err := loadIndex(cmd)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return pathCompletions(ix, seenValues(name), unshell(toComplete), readsConfig(cmd)), cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
}

// readsConfig reports whether cmd reads configuration, so completion
// leaves out state (config false) nodes.
func readsConfig(cmd *cobra.Command) bool {
	return cmd.Name() == "get-config"
}

// unshell undoes the shell quoting of a word being completed, which the
// shell passes as typed: an opening quote, or backslash escapes such as
// ip-filter\[filter-name=x\].
func unshell(s string) string {
	if s != "" && (s[0] == '\'' || s[0] == '"') {
		return strings.TrimSuffix(s[1:], s[:1])
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// seenValues loads the key values remembered for a device; completion
// works without them.
func seenValues(name string) store.Values {
	st, err := openStore()
	if err != nil {
		return nil
	}
	v, _ := st.LoadValues(name)
	return v
}

// pathCompletions completes the last segment of a schema path. Inside a
// key predicate it completes the key name, then the values seen for it.
// With configOnly, nodes without configuration in them are left out.
func pathCompletions(ix *schema.Index, values store.Values, toComplete string, configOnly bool) []string {
	if !strings.HasPrefix(toComplete, "/") {
		toComplete = "/" + toComplete
	}
	i := strings.LastIndexByte(toComplete, '/')
	parent, partial := toComplete[:i], toComplete[i+1:]
	// A '/' inside an open predicate is part of a key value.
	for strings.Count(parent, "[") > strings.Count(parent, "]") {
		j := strings.LastIndexByte(parent, '/')
		if j < 0 {
			return nil
		}
		parent, partial = toComplete[:j], toComplete[j+1:]
	}
	children := ix.Roots
	if parent != "" {
		chain, err := ix.Resolve(parent)
		if err != nil || len(chain) == 0 {
			return nil
		}
		children = chain[len(chain)-1].Children
	}
	if strings.Count(partial, "[") > strings.Count(partial, "]") {
		return predicateCompletions(ix, values, parent, children, partial)
	}
	seen := map[string]bool{}
	var out []string
	for _, c := range children {
		if !strings.HasPrefix(c.Name, partial) || seen[c.Name] || (configOnly && !hasConfig(c)) {
			continue
		}
		seen[c.Name] = true
		s := parent + "/" + c.Name
		if len(c.Children) > 0 && (!configOnly || slices.ContainsFunc(c.Children, hasConfig)) {
			s += "/"
		}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// hasConfig reports whether get-config can return n: it is config true
// and is a leaf, a presence container or holds configuration below it.
func hasConfig(n *schema.Node) bool {
	if !n.Config {
		return false
	}
	if len(n.Children) == 0 || n.Presence {
		return true
	}
	return slices.ContainsFunc(n.Children, hasConfig)
}

// predicateCompletions completes an open predicate in partial, which is
// a list name followed by predicates, the last one unfinished:
// component[ → component[name=, component[name=B → component[name=Board-1].
func predicateCompletions(ix *schema.Index, values store.Values, parent string, children []*schema.Node, partial string) []string {
	open := strings.LastIndexByte(partial, '[')
	done, inside := partial[:open], partial[open+1:]
	name, _, _ := strings.Cut(done, "[")
	if _, n, ok := strings.Cut(name, ":"); ok {
		name = n
	}
	var list *schema.Node
	for _, c := range children {
		if c.Name == name && c.Kind == schema.List {
			list = c
		}
	}
	if list == nil {
		return nil
	}
	prefix := parent + "/" + done + "["
	var out []string
	key, typed, hasEq := strings.Cut(inside, "=")
	if !hasEq {
		for _, k := range list.Keys {
			if strings.HasPrefix(k, strings.TrimSpace(inside)) && !strings.Contains(done, "["+k+"=") {
				out = append(out, prefix+k+"=")
			}
		}
		return out
	}
	base := "/" + list.Name
	if parent != "" {
		chain, err := ix.Resolve(parent)
		if err != nil {
			return nil
		}
		base = schema.FormatPath(chain, false) + base
	}
	typed = strings.TrimLeft(typed, " '\"")
	key = strings.TrimSpace(key)
	for _, v := range values[base+"/"+key] {
		if strings.HasPrefix(v, typed) {
			out = append(out, prefix+key+"="+quoteKey(v)+"]")
		}
	}
	sort.Strings(out)
	return out
}

// quoteKey quotes a key value when the path parser needs it to.
func quoteKey(v string) string {
	if !strings.ContainsAny(v, "]'\"") && strings.TrimSpace(v) == v {
		return v
	}
	if strings.Contains(v, "'") {
		return `"` + v + `"`
	}
	return "'" + v + "'"
}
