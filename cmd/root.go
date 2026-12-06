// Package cmd holds the yangctl CLI.
package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"yangctl/internal/config"
	"yangctl/internal/nc"
	"yangctl/internal/store"
)

// Set by GoReleaser via -ldflags.
var (
	version = "dev"
	commit  = "none"
)

var (
	showRPC bool
	// device is the first positional argument: yangctl <device> <command>.
	// Execute takes it out of the arguments before cobra sees them.
	device string
	// profile is device resolved by the root's PersistentPreRunE.
	profile *config.Profile
)

var rootCmd = &cobra.Command{
	Use:   "yangctl <device> <command>",
	Short: "Read-only, schema-driven NETCONF explorer",
	Long: `yangctl reads a NETCONF device's schema and data.

<device> comes first. It is a profile from ~/.yangctl/config or an entry in
~/.yangctl/credentials; otherwise it is the endpoint itself (host or
host:port) and --username and --password (or --key-file) are required.`,
	Example: `  yangctl fx schema sync
  yangctl fx get /hardware-state/component
  yangctl 10.18.76.145:832 --username admin --password '…' schema sync`,
	Version:       version + " (" + commit + ")",
	SilenceUsage:  true,
	SilenceErrors: true,
}

func init() {
	rootCmd.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		config.LoadDotEnv()
		if !needsDevice(cmd) {
			return nil
		}
		if device == "" {
			return errors.New("missing device: yangctl <device> " + strings.TrimPrefix(cmd.CommandPath(), "yangctl "))
		}
		// Every device command checks the device and its credentials first,
		// even the offline ones, so a typo or a missing password is reported
		// the same way everywhere.
		p, err := config.Resolve(device, cmd.Flags())
		if err != nil {
			return err
		}
		profile = p
		return nil
	}

	pf := rootCmd.PersistentFlags()
	pf.Int(config.KeyPort, 0, "NETCONF SSH port (default 830, or the device's profile)")
	pf.StringP(config.KeyUsername, "u", "", "SSH username (env YANGCTL_USERNAME)")
	pf.String(config.KeyPassword, "", "SSH password (env YANGCTL_PASSWORD; visible in shell history and ps)")
	pf.String(config.KeyKeyFile, "", "SSH private key file")
	pf.Duration(config.KeyTimeout, 0, "connect and RPC timeout (default 30s)")
	pf.BoolVar(&showRPC, "show-rpc", false, "print NETCONF requests and replies to stderr")

	// Usage lines show the device: "yangctl <device> get <path>".
	cobra.AddTemplateFunc("deviceUseLine", func(c *cobra.Command) string {
		line := c.UseLine()
		if needsDevice(c) {
			line = strings.Replace(line, "yangctl ", "yangctl <device> ", 1)
		}
		return line
	})
	cobra.AddTemplateFunc("deviceCommandPath", func(c *cobra.Command) string {
		if c == rootCmd {
			return "yangctl <device>"
		}
		return strings.Replace(c.CommandPath(), "yangctl ", "yangctl <device> ", 1)
	})
	t := rootCmd.UsageTemplate()
	t = strings.ReplaceAll(t, "{{.UseLine}}", "{{deviceUseLine .}}")
	t = strings.ReplaceAll(t, "{{.CommandPath}} [command]{{end}}", "{{deviceCommandPath .}} [command]{{end}}")
	rootCmd.SetUsageTemplate(t)
}

// needsDevice is false for the root itself and the help/completion commands.
func needsDevice(c *cobra.Command) bool {
	if c == rootCmd {
		return false
	}
	for p := c; p != nil && p != rootCmd; p = p.Parent() {
		if p.Name() == "help" || p.Name() == "completion" {
			return false
		}
	}
	return true
}

// Execute runs the CLI.
func Execute() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	args := os.Args[1:]
	if len(args) > 0 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd) {
		dev, rest, completingDevice := splitDevice(args[1:])
		if completingDevice {
			completeDevices(rest)
			return nil
		}
		device = dev
		args = append([]string{args[0]}, rest...)
	} else {
		device, args, _ = splitDevice(args)
	}
	rootCmd.SetArgs(args)

	err := rootCmd.ExecuteContext(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
	}
	return err
}

// splitDevice finds the first positional argument. If it is not a command
// name, it is the device and is removed from args. completing is true when
// that position is the last argument of a completion request.
func splitDevice(args []string) (dev string, rest []string, completing bool) {
	pf := rootCmd.PersistentFlags()
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			if !strings.Contains(a, "=") && flagTakesValue(pf, a) {
				i++ // skip the flag's value
			}
			continue
		}
		if i == len(args)-1 && completingRequest() {
			return "", args, true
		}
		if isCommand(a) {
			return "", args, false
		}
		rest = append(append([]string{}, args[:i]...), args[i+1:]...)
		return a, rest, false
	}
	return "", args, false
}

func completingRequest() bool {
	return len(os.Args) > 1 && (os.Args[1] == cobra.ShellCompRequestCmd || os.Args[1] == cobra.ShellCompNoDescRequestCmd)
}

func flagTakesValue(fs *pflag.FlagSet, a string) bool {
	var f *pflag.Flag
	if strings.HasPrefix(a, "--") {
		f = fs.Lookup(strings.TrimPrefix(a, "--"))
	} else if len(a) == 2 {
		f = fs.ShorthandLookup(a[1:])
	}
	return f != nil && f.NoOptDefVal == ""
}

func isCommand(name string) bool {
	if name == "help" || name == "completion" {
		return true
	}
	for _, c := range rootCmd.Commands() {
		if c.Name() == name || c.HasAlias(name) {
			return true
		}
	}
	return false
}

// completeDevices answers a shell completion request for the device
// position with the devices from the config and credentials files.
func completeDevices(args []string) {
	partial := ""
	if len(args) > 0 {
		partial = args[len(args)-1]
	}
	for _, d := range config.Devices() {
		if strings.HasPrefix(d, partial) {
			fmt.Println(d)
		}
	}
	fmt.Printf(":%d\n", cobra.ShellCompDirectiveNoFileComp)
}

// connect resolves the device and opens a NETCONF session.
func connect(cmd *cobra.Command) (*config.Profile, *nc.Client, error) {
	p := profile
	if p == nil {
		return nil, nil, errors.New("missing device: yangctl <device> <command>")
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
