package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/rogersacchelli/yangctl/internal/config"
)

// How a command takes <device>, its first positional argument
// (yangctl get <device> <path>). Set with the deviceAnnotation annotation;
// runnable commands without it default to deviceRequired.
const (
	deviceAnnotation = "yangctl/device"
	deviceRequired   = "required"  // must be given and resolve with credentials
	deviceUnchecked  = "unchecked" // must be given, need not exist yet (configure)
	deviceOptional   = "optional"  // may be given (configure list)
	deviceNone       = "none"      // help, completion
)

func deviceMode(c *cobra.Command) string {
	if c == rootCmd || !c.Runnable() {
		return deviceNone
	}
	for p := c; p != nil && p != rootCmd; p = p.Parent() {
		if p.Name() == "help" || p.Name() == "completion" || strings.HasPrefix(p.Name(), "__") {
			return deviceNone
		}
	}
	if m, ok := c.Annotations[deviceAnnotation]; ok {
		return m
	}
	return deviceRequired
}

// wireDevices makes <device> the first positional argument of every device
// command below c: it is added to the usage line, taken off the arguments
// before the command's own validation, completion and run, and resolved
// into profile before the command runs.
func wireDevices(c *cobra.Command) {
	for _, sub := range c.Commands() {
		wireDevices(sub)
	}
	mode := deviceMode(c)
	if mode == deviceNone || c.Annotations["yangctl/wired"] != "" {
		return
	}
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations["yangctl/wired"] = "1"

	name, rest, _ := strings.Cut(c.Use, " ")
	placeholder := "<device>"
	if mode == deviceOptional {
		placeholder = "[<device>]"
	}
	c.Use = strings.TrimSpace(name + " " + placeholder + " " + rest)

	origArgs, origRun, origComplete := c.Args, c.RunE, c.ValidArgsFunction
	optional := mode == deviceOptional
	split := func(args []string) (string, []string) {
		if len(args) == 0 {
			return "", nil
		}
		return args[0], args[1:]
	}

	c.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 && !optional {
			return errors.New("missing device: " + cmd.UseLine())
		}
		_, rest := split(args)
		if optional && len(args) > 1 {
			return errors.New("too many arguments: " + cmd.UseLine())
		}
		if origArgs != nil {
			if err := origArgs(cmd, rest); err != nil {
				return fmt.Errorf("%w (usage: %s)", err, cmd.UseLine())
			}
		}
		return nil
	}
	c.PreRunE = func(cmd *cobra.Command, args []string) error {
		device, _ = split(args)
		if mode != deviceRequired {
			return nil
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
	c.RunE = func(cmd *cobra.Command, args []string) error {
		_, rest := split(args)
		return origRun(cmd, rest)
	}
	c.ValidArgsFunction = func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) == 0 {
			var out []string
			for _, d := range config.Devices() {
				if strings.HasPrefix(d, toComplete) {
					out = append(out, d)
				}
			}
			return out, cobra.ShellCompDirectiveNoFileComp
		}
		if optional || origComplete == nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		device = args[0]
		return origComplete(cmd, args[1:], toComplete)
	}
}
