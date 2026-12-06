package cmd

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/rogersacchelli/yangctl/internal/config"
	"github.com/rogersacchelli/yangctl/internal/nc"
	"github.com/rogersacchelli/yangctl/internal/schemasync"
	"github.com/rogersacchelli/yangctl/internal/yanglib"
)

var schemaCmd = &cobra.Command{
	Use:   "schema",
	Short: "Learn and inspect the device's YANG schema",
}

var syncOpts struct {
	force   bool
	workers int
	verbose bool
}

var schemaSyncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Download the device's modules and build the schema index",
	Long: `Reads the module list from ietf-yang-library (falling back to the legacy
modules-state, then the hello), downloads each module and submodule with
<get-schema> into the shared module store, and builds the profile's schema
index with augmentations and deviations applied.

Modules already in the store (by name@revision) are not downloaded again;
the index is rebuilt only when the module set changes. Use --force to
re-download everything and rebuild.

For devices without <get-schema>, point --models at a directory of .yang
files (name.yang or name@revision.yang). With --models, files are also used
for any module <get-schema> fails on.`,
	Args: cobra.NoArgs,
	RunE: runSchemaSync,
}

func init() {
	f := schemaSyncCmd.Flags()
	f.BoolVar(&syncOpts.force, "force", false, "re-download all modules and rebuild the index")
	f.String(config.KeyModels, "", "directory of .yang files for devices without get-schema")
	f.IntVar(&syncOpts.workers, "workers", 1, "concurrent get-schema requests (some devices drop the session above 1)")
	f.BoolVarP(&syncOpts.verbose, "verbose", "v", false, "list every warning")
	schemaCmd.AddCommand(schemaSyncCmd)
	rootCmd.AddCommand(schemaCmd)
}

// syncRPCTimeout is the per-RPC timeout in schema sync when none is set.
const syncRPCTimeout = 5 * time.Minute

func runSchemaSync(cmd *cobra.Command, _ []string) error {
	st, err := openStore()
	if err != nil {
		return err
	}
	p, c, err := connect(cmd)
	if err != nil {
		return err
	}
	defer closeClient(c)
	// Modules can be large (some vendor modules are megabytes and take over 30s),
	// so RPCs in a sync get a longer default than other commands.
	c.Timeout = p.TimeoutOr(syncRPCTimeout)
	ctx := cmd.Context()
	start := time.Now()

	lib, warns, err := yanglib.Fetch(ctx, c)
	if err != nil {
		return err
	}
	for _, w := range warns {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}

	opts := schemasync.Options{
		Profile:   p.Name,
		Force:     syncOpts.force,
		ModelsDir: p.Models,
		Workers:   syncOpts.workers,
	}
	if c.HasCapability(nc.NSMonitoring) {
		opts.Fetcher = c
	} else {
		fmt.Fprintln(os.Stderr, "warning: device does not advertise ietf-netconf-monitoring; get-schema unavailable")
	}
	if term.IsTerminal(int(os.Stderr.Fd())) && !showRPC {
		opts.Progress = schemasync.ProgressBar(os.Stderr, "fetching modules")
	}

	res, err := schemasync.Run(ctx, st, lib, opts)
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "device %s (%s): %d modules from %s", p.Name, p.Addr(), res.Modules, res.Source)
	if lib.ContentID != "" {
		fmt.Fprintf(out, ", content-id %s", lib.ContentID)
	}
	fmt.Fprintln(out)
	fmt.Fprintf(out, "  implemented %d · downloaded %d · from --models %d · cached %d\n",
		res.Implemented, res.Downloaded, res.FromModels, res.Cached)
	if len(res.Discovered) > 0 {
		fmt.Fprintf(out, "  not in library, fetched for imports: %s\n", strings.Join(res.Discovered, ", "))
	}
	if len(res.Missing) > 0 {
		fmt.Fprintf(out, "  missing %d: %s\n", len(res.Missing), strings.Join(res.Missing, ", "))
	}
	state := "unchanged"
	if res.IndexRebuilt {
		state = "rebuilt"
	}
	fmt.Fprintf(out, "  index %s: %d top-level nodes, %d nodes total (%s)\n",
		state, res.Roots, res.Nodes, time.Since(start).Round(time.Millisecond))
	if n := len(res.Warnings); n > 0 {
		if syncOpts.verbose {
			for _, w := range res.Warnings {
				fmt.Fprintln(os.Stderr, "warning:", w)
			}
		} else {
			fmt.Fprintf(out, "  %d warnings (use -v to list)\n", n)
		}
	}
	return nil
}
