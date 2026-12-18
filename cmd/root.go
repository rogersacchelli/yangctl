// Package cmd holds the yangctl CLI.
package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/spf13/cobra"

	"github.com/rogersacchelli/yangctl/internal/config"
	"github.com/rogersacchelli/yangctl/internal/nc"
	"github.com/rogersacchelli/yangctl/internal/store"
)

// Set by GoReleaser via -ldflags.
var (
	version = "dev"
	commit  = "none"
)

var (
	showRPC bool
	// device is the command's first positional argument:
	// yangctl <command> <device> ... (see wireDevices).
	device string
	// profile is device resolved before a device command runs.
	profile *config.Profile
)

var rootCmd = &cobra.Command{
	Use:   "yangctl <command> <device> [args]",
	Short: "Read-only, schema-driven NETCONF explorer",
	Long: `yangctl reads a NETCONF device's schema and data.

<device> follows the command. It is a profile from ~/.yangctl/config or an
entry in ~/.yangctl/credentials (add one with yangctl configure <device>);
otherwise it is the endpoint itself (host or host:port) and --username and
--password (or --key-file) are required.`,
	Example: `  yangctl configure olt1
  yangctl schema sync olt1
  yangctl get olt1 /hardware-state/component
  yangctl shell olt1
  yangctl schema sync 192.0.2.10:832 --username admin --password '…'`,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func init() {
	rootCmd.Version = versionString()
	rootCmd.PersistentPreRun = func(*cobra.Command, []string) { config.LoadDotEnv() }

	pf := rootCmd.PersistentFlags()
	pf.Int(config.KeyPort, 0, "NETCONF SSH port (default 830, or the device's profile)")
	pf.StringP(config.KeyUsername, "u", "", "SSH username (env YANGCTL_USERNAME)")
	pf.String(config.KeyPassword, "", "SSH password (env YANGCTL_PASSWORD; visible in shell history and ps)")
	pf.String(config.KeyKeyFile, "", "SSH private key file")
	pf.Duration(config.KeyTimeout, 0, "connect and per-RPC timeout (default 30s; 5m for RPCs in schema sync)")
	pf.String(config.KeyNetconfBase, "", `"1.0" forces NETCONF 1.0 framing, for devices that drop chunked (1.1) sessions`)
	pf.BoolVar(&showRPC, "show-rpc", false, "print NETCONF requests and replies to stderr")
}

// Execute runs the CLI.
func Execute() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	fixBashCompletion(rootCmd)
	wireDevices(rootCmd)
	err := rootCmd.ExecuteContext(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
	}
	return err
}

// connect resolves the device and opens a NETCONF session.
func connect(cmd *cobra.Command) (*config.Profile, *nc.Client, error) {
	p := profile
	if p == nil {
		return nil, nil, errors.New("missing device: yangctl <command> <device>")
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), p.TimeoutOr(config.DefaultTimeout))
	defer cancel()
	c, err := nc.Dial(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	c.OnBaseFallback = baseFallback(p)
	if showRPC {
		c.ShowRPC = os.Stderr
		fmt.Fprintf(os.Stderr, "<-- hello (session-id %d)\n", c.SessionID())
		for _, cap := range c.Capabilities() {
			fmt.Fprintln(os.Stderr, "    "+cap)
		}
	}
	return p, c, nil
}

// baseFallback is the client's OnBaseFallback for p: the device closed a
// chunked session and answered with NETCONF 1.0. p uses 1.0 from then on
// (shell reconnects), and the device's profile in the config file gets
// netconf-base: "1.0", unless netconf-base was given by flag or environment.
func baseFallback(p *config.Profile) func() {
	return func() {
		p.NetconfBase = "1.0"
		msg := fmt.Sprintf("%s closed the session on its first chunked (NETCONF 1.1) RPC; retried with NETCONF 1.0", p.Name)
		if p.NetconfBaseExplicit {
			fmt.Fprintf(os.Stderr, "%s (netconf-base was given by flag or environment, so nothing was saved)\n", msg)
			return
		}
		path, ok, err := config.SetNetconfBase(p.Name, "1.0")
		switch {
		case err != nil:
			fmt.Fprintf(os.Stderr, "%s; saving netconf-base failed: %v\n", msg, err)
		case !ok:
			fmt.Fprintf(os.Stderr, "%s; to skip the retry next time: yangctl configure %s --netconf-base 1.0\n", msg, p.Name)
		default:
			fmt.Fprintf(os.Stderr, "%s and saved netconf-base: \"1.0\" for %s in %s\n", msg, p.Name, path)
		}
	}
}

// withClient runs f with a NETCONF session: the shell's, if one is open,
// else a new one for this command.
func withClient(cmd *cobra.Command, f func(context.Context, *nc.Client) error) error {
	if activeShell != nil {
		return activeShell.do(cmd.Context(), f)
	}
	_, c, err := connect(cmd)
	if err != nil {
		return err
	}
	defer closeClient(c)
	return f(cmd.Context(), c)
}

func closeClient(c *nc.Client) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = c.Close(ctx)
}

func openStore() (*store.Store, error) {
	home, err := config.Home()
	if err != nil {
		return nil, err
	}
	return store.New(home)
}
