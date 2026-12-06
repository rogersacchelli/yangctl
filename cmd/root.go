// Package cmd holds the yangctl CLI.
package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/spf13/cobra"

	"yangctl/internal/config"
	"yangctl/internal/nc"
	"yangctl/internal/store"
)

// Set by GoReleaser via -ldflags.
var (
	version = "dev"
	commit  = "none"
)

var showRPC bool

var rootCmd = &cobra.Command{
	Use:           "yangctl",
	Short:         "Read-only, schema-driven NETCONF explorer",
	Version:       version + " (" + commit + ")",
	SilenceUsage:  true,
	SilenceErrors: true,
	PersistentPreRun: func(*cobra.Command, []string) {
		config.LoadDotEnv()
	},
}

func init() {
	pf := rootCmd.PersistentFlags()
	pf.StringP(config.KeyProfile, "p", "", "profile from ~/.yangctl/config (env YANGCTL_PROFILE)")
	pf.String(config.KeyHost, "", "device host, overrides the profile")
	pf.Int(config.KeyPort, 0, "NETCONF SSH port (default 830)")
	pf.StringP(config.KeyUsername, "u", "", "SSH username")
	pf.String(config.KeyKeyFile, "", "SSH private key file")
	pf.Duration(config.KeyTimeout, 0, "connect and RPC timeout (default 30s)")
	pf.BoolVar(&showRPC, "show-rpc", false, "print NETCONF requests and replies to stderr")
}

// Execute runs the CLI.
func Execute() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := rootCmd.ExecuteContext(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
	}
	return err
}

// connect resolves the profile and opens a NETCONF session.
func connect(cmd *cobra.Command) (*config.Profile, *nc.Client, error) {
	p, err := config.Resolve(cmd.Flags())
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), p.Timeout)
	defer cancel()
	c, err := nc.Dial(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	if showRPC {
		c.ShowRPC = os.Stderr
	}
	return p, c, nil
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
