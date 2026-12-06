package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"yangctl/internal/nc"
	"yangctl/internal/query"
	"yangctl/internal/schema"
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
  /hardware-state/component[name=Board-LT2]      one entry (key)
  /hardware-state/component[class=nokia-hwi:lt]  content match on a leaf

Output (-o): a list target prints as a table, anything else as a tree.
-c picks table columns as relative paths (state/oper-state); --where
filters list entries on the client:

  --where class=lt              glob; matches identities by local name too
  --where 'state/oper-state!=disabled'

json is RFC 7951 style; xml is the reply data, re-indented.`

var getCmd = &cobra.Command{
	Use:   "get <path>",
	Short: "Read operational state and config",
	Long: `Reads config and state data at a schema path.

Uses <get-data> on the operational datastore when the device supports NMDA
(ietf-netconf-nmda), else <get>. Legacy *-state trees (e.g. /hardware-state)
always use <get>. --rpc forces one.

` + getLong,
	Example: `  yangctl fx get /hardware-state/component
  yangctl fx get /hardware-state/component -c name,class,model-name,state/oper-state
  yangctl fx get /interfaces-state/interface --where oper-status=up
  yangctl fx get /hardware-state/component[name=Board-LT2] -o json`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeSchemaPath,
	RunE:              func(cmd *cobra.Command, args []string) error { return runGet(cmd, args[0], false) },
}

var getConfigCmd = &cobra.Command{
	Use:   "get-config <path>",
	Short: "Read configuration from the running datastore",
	Long: `Reads configuration at a schema path with <get-config> on running.

` + getLong,
	Example: `  yangctl fx get-config /hardware/component
  yangctl fx get-config /interfaces/interface -c name,type,enabled`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeSchemaPath,
	RunE:              func(cmd *cobra.Command, args []string) error { return runGet(cmd, args[0], true) },
}

func init() {
	for _, c := range []*cobra.Command{getCmd, getConfigCmd} {
		f := c.Flags()
		f.StringVarP(&getOpts.output, "output", "o", "", "tree|table|json|xml (default: table for lists, else tree)")
		f.StringSliceVarP(&getOpts.columns, "columns", "c", nil, "table columns, relative paths (implies -o table)")
		f.StringArrayVarP(&getOpts.where, "where", "w", nil, "keep list entries where column=glob (or !=); repeatable")
		f.StringVar(&getOpts.withDefaults, "with-defaults", "", "report-all|trim|explicit|report-all-tagged")
		rootCmd.AddCommand(c)
	}
	getCmd.Flags().StringVar(&getOpts.rpc, "rpc", "auto", "auto|get|get-data")
}

func runGet(cmd *cobra.Command, path string, configOnly bool) error {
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
		return fmt.Errorf("give a path below /; use `yangctl %s schema tree -d 1` to see the top-level nodes", device)
	}
	target := chain[len(chain)-1]
	if configOnly && !target.Config {
		return fmt.Errorf("%s is state data (config false): use `yangctl %s get`", schema.FormatPath(chain, false), device)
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
	output := getOpts.output
	if len(getOpts.columns) > 0 && output == "" {
		output = "table"
	}
	if output == "" {
		output = "tree"
		if isList && len(segs[len(segs)-1].Keys) < len(target.Keys) {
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

	_, c, err := connect(cmd)
	if err != nil {
		return err
	}
	defer closeClient(c)
	q := nc.Query{Subtree: query.Filter(chain, segs), WithDefaults: getOpts.withDefaults}
	var data []byte
	switch rpc {
	case "get-config":
		data, err = c.GetConfig(cmd.Context(), q)
	case "get-data":
		data, err = c.GetData(cmd.Context(), "operational", q)
	default:
		data, err = c.GetQ(cmd.Context(), q)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", rpc, err)
	}

	elems, err := query.Parse(data, ix.Roots)
	if err != nil {
		return fmt.Errorf("parsing reply: %w", err)
	}
	entries, parents := query.Entries(elems, chain)
	elems, entries = query.Apply(elems, entries, parents, conds)

	if rpc == "get-data" && !query.HasState(elems) {
		if legacy := chain[0].Name + "-state"; ix.HasRoot(legacy) {
			fmt.Fprintf(cmd.ErrOrStderr(), "note: the device returned no state under /%s; it may only report it in the legacy tree: yangctl %s get /%s%s\n",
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
