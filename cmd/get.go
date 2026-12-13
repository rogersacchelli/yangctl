package cmd

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/rogersacchelli/yangctl/internal/nc"
	"github.com/rogersacchelli/yangctl/internal/query"
	"github.com/rogersacchelli/yangctl/internal/schema"
)

var getOpts struct {
	output       string
	columns      []string
	where        []string
	withDefaults string
	rpc          string
}

const getLong = `Paths are prefix-free schema paths; yangctl adds the namespaces:

  /hardware-state/component                      every component
  /hardware-state/component[name=Board-1]      one entry (key)
  /hardware-state/component[class=vnd-hwi:lt]  content match on a leaf

Leaves after the path (relative paths such as class or state/oper-state)
ask the device for only those nodes, plus the list keys; on a list they are
also the table columns.

Output (-o): a list target prints as a table, anything else as a tree.
-c picks table columns as relative paths (state/oper-state); --where
filters list entries on the client:

  --where class=lt              glob; matches identities by local name too
  --where 'state/oper-state!=disabled'

json is RFC 7951 style; xml is the reply data, re-indented.`

func newGetCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "get <path> [leaf...]",
		Short: "Read operational state and config",
		Long: `Reads config and state data at a schema path.

Uses <get-data> on the operational datastore when the device supports NMDA
(ietf-netconf-nmda), else <get>. Legacy *-state trees (e.g. /hardware-state)
always use <get>. --rpc forces one.

` + getLong,
		Example: `  yangctl get olt1 /hardware-state/component
  yangctl get olt1 /hardware-state/component class parent state/oper-state
  yangctl get olt1 /hardware-state/component -c name,class,model-name,state/oper-state
  yangctl get olt1 /interfaces-state/interface --where oper-status=up
  yangctl get olt1 /hardware-state/component[name=Board-1] -o json`,
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: completeGetArgs,
		RunE:              func(cmd *cobra.Command, args []string) error { return runGet(cmd, args[0], args[1:], false) },
	}
	getFlags(c)
	c.Flags().StringVar(&getOpts.rpc, "rpc", "auto", "auto|get|get-data")
	return c
}

func newGetConfigCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "get-config <path> [leaf...]",
		Short: "Read configuration from the running datastore",
		Long: `Reads configuration at a schema path with <get-config> on running.

` + getLong,
		Example: `  yangctl get-config olt1 /hardware/component
  yangctl get-config olt1 /interfaces/interface -c name,type,enabled`,
		Args:              cobra.MinimumNArgs(1),
		ValidArgsFunction: completeGetArgs,
		RunE:              func(cmd *cobra.Command, args []string) error { return runGet(cmd, args[0], args[1:], true) },
	}
	getFlags(c)
	return c
}

// The commands are built by functions so the shell can make fresh copies.
func init() {
	rootCmd.AddCommand(newGetCmd(), newGetConfigCmd())
}

func getFlags(c *cobra.Command) {
	f := c.Flags()
	f.StringVarP(&getOpts.output, "output", "o", "", "tree|table|json|xml (default: table for lists, else tree)")
	f.StringSliceVarP(&getOpts.columns, "columns", "c", nil, "table columns, relative paths (implies -o table)")
	f.StringArrayVarP(&getOpts.where, "where", "w", nil, "keep list entries where column=glob (or !=); repeatable")
	f.StringVar(&getOpts.withDefaults, "with-defaults", "", "report-all|trim|explicit|report-all-tagged")
}

func runGet(cmd *cobra.Command, path string, leaves []string, configOnly bool) error {
	// Everything that can fail offline is checked before connecting.
	name, ix, err := loadIndex(cmd)
	if err != nil {
		return err
	}
	chain, segs, err := ix.ResolvePath(path)
	if err != nil {
		return err
	}
	if len(chain) == 0 {
		return fmt.Errorf("give a path below /; use `yangctl schema tree %s -d 1` to see the top-level nodes", device)
	}
	target := chain[len(chain)-1]
	if configOnly && !target.Config {
		return fmt.Errorf("%s is state data (config false): use `yangctl get %s`", schema.FormatPath(chain, false), device)
	}
	var selections [][]*schema.Node
	for _, leaf := range leaves {
		sel, err := resolveLeaf(ix, chain, leaf)
		if err != nil {
			return err
		}
		if configOnly && !sel[len(sel)-1].Config {
			return fmt.Errorf("%s is state data (config false): get-config cannot return it", leaf)
		}
		selections = append(selections, sel)
	}
	var conds []query.Cond
	for _, w := range getOpts.where {
		c, err := query.ParseWhere(w)
		if err != nil {
			return err
		}
		conds = append(conds, c)
	}
	isList := target.Kind == schema.List
	if len(conds) > 0 && !isList {
		return fmt.Errorf("--where filters list entries, but %s is a %s", target.Name, target.Kind)
	}
	// With leaves the device returns only those, so a --where column
	// outside them is fetched too, then stripped from the output.
	filterSel := selections
	var whereOnly []string
	if len(selections) > 0 {
		for _, c := range conds {
			sel, err := resolveLeaf(ix, chain, c.Column)
			if err != nil {
				return fmt.Errorf("--where: %w", err)
			}
			if selected(target, selections, sel) {
				continue
			}
			filterSel = append(filterSel[:len(filterSel):len(filterSel)], sel)
			whereOnly = append(whereOnly, c.Column)
		}
	}
	// A list read whole prints as a table; one entry (every key given) or a
	// non-list as a tree. -c asks for a table explicitly.
	keyed := 0
	for _, kv := range segs[len(segs)-1].Keys {
		for _, k := range target.Keys {
			if kv.Name == k {
				keyed++
			}
		}
	}
	output := getOpts.output
	if output == "" {
		output = "tree"
		if isList && (len(getOpts.columns) > 0 || keyed < len(target.Keys)) {
			output = "table"
		}
	}
	switch output {
	case "tree", "json", "xml":
	case "table":
		if !isList {
			return fmt.Errorf("-o table needs a list path, %s is a %s", target.Name, target.Kind)
		}
	default:
		return fmt.Errorf("unknown output %q (want tree, table, json or xml)", output)
	}
	switch getOpts.withDefaults {
	case "", "report-all", "trim", "explicit", "report-all-tagged":
	default:
		return fmt.Errorf("unknown --with-defaults %q", getOpts.withDefaults)
	}

	rpc := "get-config"
	if !configOnly {
		if rpc, err = chooseRPC(name, chain); err != nil {
			return err
		}
	}

	q := nc.Query{Subtree: query.Filter(chain, segs, filterSel...), WithDefaults: getOpts.withDefaults}
	var data []byte
	err = withClient(cmd, func(ctx context.Context, c *nc.Client) error {
		var err error
		switch rpc {
		case "get-config":
			data, err = c.GetConfig(ctx, q)
		case "get-data":
			data, err = c.GetData(ctx, "operational", q)
		default:
			data, err = c.GetQ(ctx, q)
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("%s: %w", rpc, err)
	}

	elems, err := query.Parse(data, ix.Roots)
	if err != nil {
		return fmt.Errorf("parsing reply: %w", err)
	}
	rememberKeys(name, elems)
	entries, parents := query.Entries(elems, chain)
	elems, entries = query.Apply(elems, entries, parents, conds)
	for _, col := range whereOnly {
		query.Strip(entries, col)
	}

	if rpc == "get-data" && !query.HasState(elems) {
		if legacy := chain[0].Name + "-state"; ix.HasRoot(legacy) {
			fmt.Fprintf(cmd.ErrOrStderr(), "note: the device returned no state under /%s; it may only report it in the legacy tree: yangctl get %s /%s%s\n",
				chain[0].Name, device, legacy, strings.TrimPrefix(schema.FormatPath(chain, false), "/"+chain[0].Name))
		}
	}

	out := cmd.OutOrStdout()
	if len(entries) == 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "no data at %s (%s)\n", schema.FormatPath(chain, false), rpc)
		if output == "json" {
			fmt.Fprintln(out, "{}")
		}
		return nil
	}
	switch output {
	case "table":
		cols := getOpts.columns
		if len(cols) == 0 && len(selections) > 0 {
			cols = selectionColumns(target.Keys, leaves, selections)
		}
		if len(cols) == 0 {
			cols = query.DefaultColumns(target, entries)
		}
		return query.WriteTable(out, entries, cols)
	case "json":
		return query.WriteJSON(out, elems)
	case "xml":
		query.WriteXML(out, elems)
	default:
		query.WriteTree(out, elems)
	}
	return nil
}

// chooseRPC picks get or get-data for `get`.
func chooseRPC(profile string, chain []*schema.Node) (string, error) {
	switch getOpts.rpc {
	case "get", "get-data":
		return getOpts.rpc, nil
	case "auto":
	default:
		return "", fmt.Errorf("unknown --rpc %q (want auto, get or get-data)", getOpts.rpc)
	}
	// Legacy (pre-NMDA) state trees are only served by <get>.
	if root := chain[0]; !root.Config && strings.HasSuffix(root.Name, "-state") {
		return "get", nil
	}
	st, err := openStore()
	if err != nil {
		return "", err
	}
	man, err := st.LoadManifest(profile)
	if err != nil || man == nil || man.Library == nil {
		return "get", nil
	}
	for _, m := range man.Library.Modules {
		if m.Name == "ietf-netconf-nmda" && m.Implemented {
			return "get-data", nil
		}
	}
	return "get", nil
}

// resolveLeaf resolves a leaf argument relative to the target path and
// returns the chain below the target.
func resolveLeaf(ix *schema.Index, chain []*schema.Node, leaf string) ([]*schema.Node, error) {
	rel := strings.Trim(leaf, "/")
	if rel == "" || strings.ContainsAny(rel, "[]") {
		return nil, fmt.Errorf("leaf %q: give a relative path such as state/oper-state, without predicates", leaf)
	}
	full, err := ix.Resolve(schema.FormatPath(chain, false) + "/" + rel)
	if err != nil {
		return nil, fmt.Errorf("leaf %q: %w", leaf, err)
	}
	return full[len(chain):], nil
}

// selected reports whether the reply already holds sel: it is a key of
// target or lies inside one of the selections.
func selected(target *schema.Node, selections [][]*schema.Node, sel []*schema.Node) bool {
	if len(sel) == 1 && slices.Contains(target.Keys, sel[0].Name) {
		return true
	}
	for _, s := range selections {
		if len(s) <= len(sel) && slices.Equal(s, sel[:len(s)]) {
			return true
		}
	}
	return false
}

// completeGetArgs completes the path, then leaves relative to it.
func completeGetArgs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) == 0 {
		return completeSchemaPath(cmd, args, toComplete)
	}
	_, ix, err := loadIndex(cmd)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	chain, err := ix.Resolve(unshell(args[0]))
	if err != nil || len(chain) == 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	base := schema.FormatPath(chain, false)
	var out []string
	for _, c := range pathCompletions(ix, nil, base+"/"+strings.TrimPrefix(unshell(toComplete), "/"), readsConfig(cmd)) {
		out = append(out, strings.TrimPrefix(c, base+"/"))
	}
	return out, cobra.ShellCompDirectiveNoFileComp | cobra.ShellCompDirectiveNoSpace
}

// selectionColumns is the table for `get <list> leaf...`: the keys, then
// each leaf's columns, each column once (a leaf may be a key, repeat
// another, or sit inside a container also asked for).
func selectionColumns(keys, leaves []string, selections [][]*schema.Node) []string {
	seen := map[string]bool{}
	var cols []string
	add := func(c string) {
		if !seen[c] {
			seen[c] = true
			cols = append(cols, c)
		}
	}
	for _, k := range keys {
		add(k)
	}
	for i, sel := range selections {
		for _, c := range leafColumns(strings.Trim(leaves[i], "/"), sel[len(sel)-1]) {
			add(c)
		}
	}
	return cols
}

// leafColumns turns a selected node into table columns: a leaf is one
// column; a container gives one column per leaf directly inside it.
func leafColumns(rel string, n *schema.Node) []string {
	if n.Kind == schema.Leaf || n.Kind == schema.LeafList {
		return []string{rel}
	}
	var cols []string
	for _, c := range n.Children {
		if c.Kind == schema.Leaf || c.Kind == schema.LeafList {
			cols = append(cols, rel+"/"+c.Name)
		}
	}
	return cols
}

// rememberKeys keeps the list keys of a reply for completion; a failure
// only costs completions, so it is not reported.
func rememberKeys(name string, elems []*query.Elem) {
	if st, err := openStore(); err == nil {
		_ = st.AddValues(name, query.KeyValues(elems))
	}
}
