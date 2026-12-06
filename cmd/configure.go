package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/rogersacchelli/yangctl/internal/config"
	"github.com/rogersacchelli/yangctl/internal/store"
)

var configureOpts struct{ host, models string }

var configureCmd = &cobra.Command{
	Use:   "configure",
	Short: "Create or edit a device profile",
	Long: `Creates or edits the profile for <device>: host, port, username and the
optional key file and models directory go to ~/.yangctl/config, the password
to ~/.yangctl/credentials (mode 0600). Other devices and comments in both
files are kept.

On a terminal it asks for each value, showing the current one; Enter keeps
it, "-" clears an optional one, and the password is not echoed. Values given
as flags are not asked for, so it also works in scripts:

  yangctl configure lab --host 192.0.2.10 --username admin --password '…'
  yangctl configure olt1-hub --netconf-base 1.0   # device that drops chunked sessions`,
	Example: `  yangctl configure olt1
  yangctl configure list`,
	Args:        cobra.NoArgs,
	Annotations: map[string]string{deviceAnnotation: deviceUnchecked},
	RunE:        runConfigure,
}

var configureListCmd = &cobra.Command{
	Use:   "list",
	Short: "Show devices and their resolved settings, secrets masked",
	Long: `Lists every device in ~/.yangctl/config and ~/.yangctl/credentials (or only
<device>) with its settings as yangctl would use them, including YANGCTL_*
environment variables and flags. Passwords are shown as set or not set.`,
	Args:        cobra.NoArgs,
	Annotations: map[string]string{deviceAnnotation: deviceOptional},
	RunE:        runConfigureList,
}

func init() {
	configureCmd.Flags().StringVar(&configureOpts.host, "host", "", "device host name or address (default: the device name)")
	configureCmd.Flags().StringVar(&configureOpts.models, config.KeyModels, "", "directory of .yang files for devices without get-schema")
	configureCmd.AddCommand(configureListCmd)
	rootCmd.AddCommand(configureCmd)
}

func runConfigure(cmd *cobra.Command, _ []string) error {
	if _, err := store.DeviceDirName(device); err != nil {
		return err
	}
	cur, hasPassword, src, err := config.Stored(device)
	if err != nil {
		return err
	}
	if cur.Host == "" {
		cur.Host = device
	}
	if cur.Port == 0 {
		cur.Port = 830
	}

	fs := cmd.Flags()
	interactive := term.IsTerminal(int(os.Stdin.Fd()))
	in := bufio.NewReader(os.Stdin)
	out := cmd.ErrOrStderr()
	if interactive {
		verb := "New"
		if src.InConfig || src.InCreds {
			verb = "Editing"
		}
		fmt.Fprintf(out, "%s device %q. Enter keeps the value in brackets.\n", verb, device)
	}

	ask := func(flag, label, current string, optional bool) (string, error) {
		if f := fs.Lookup(flag); f != nil && f.Changed {
			return f.Value.String(), nil
		}
		if !interactive {
			return current, nil
		}
		hint := current
		if optional {
			hint += ", - to clear"
			hint = strings.TrimPrefix(hint, ", ")
		}
		fmt.Fprintf(out, "%s [%s]: ", label, hint)
		line, err := in.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		switch line = strings.TrimSpace(line); {
		case line == "":
			return current, nil
		case line == "-" && optional:
			return "", nil
		}
		return line, nil
	}

	s := config.Settings{Timeout: cur.Timeout}
	if s.Host, err = ask("host", "Host", cur.Host, false); err != nil {
		return err
	}
	port, err := ask(config.KeyPort, "Port", strconv.Itoa(cur.Port), false)
	if err != nil {
		return err
	}
	if s.Port, err = strconv.Atoi(port); err != nil || s.Port <= 0 || s.Port > 65535 {
		return fmt.Errorf("bad port %q", port)
	}
	if s.Port == 830 {
		s.Port = 0 // the default; keep the file short
	}
	if s.Username, err = ask(config.KeyUsername, "Username", cur.Username, false); err != nil {
		return err
	}

	// Password: flag, else a hidden prompt; Enter keeps the stored one.
	if f := fs.Lookup(config.KeyPassword); f != nil && f.Changed {
		pw := f.Value.String()
		s.Password = &pw
	} else if interactive {
		hint := "not set"
		if hasPassword {
			hint = "set, Enter keeps it"
		}
		fmt.Fprintf(out, "Password [%s]: ", hint)
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(out)
		if err != nil {
			return err
		}
		if len(b) > 0 {
			pw := string(b)
			s.Password = &pw
		}
	}
	if s.KeyFile, err = ask(config.KeyKeyFile, "SSH key file (optional)", cur.KeyFile, true); err != nil {
		return err
	}
	if s.Models, err = ask(config.KeyModels, "Models directory (optional)", cur.Models, true); err != nil {
		return err
	}
	if s.NetconfBase, err = ask(config.KeyNetconfBase, "NETCONF base, 1.0 for devices that drop chunked sessions (optional)", cur.NetconfBase, true); err != nil {
		return err
	}
	switch s.NetconfBase {
	case "1.1":
		s.NetconfBase = "" // what negotiation gives anyway
	case "", "1.0":
	default:
		return fmt.Errorf("netconf-base %q: use 1.0, or leave it empty to negotiate", s.NetconfBase)
	}

	if s.Host == "" || s.Username == "" {
		return errors.New("host and username are required (--host, --username)")
	}
	if s.Password == nil && !hasPassword && s.KeyFile == "" {
		return errors.New("a password or key file is required (--password or --key-file)")
	}
	if s.Host == device {
		s.Host = "" // the device name is the host already
	}

	cfgPath, credsPath, err := config.Save(device, s)
	if err != nil {
		return err
	}
	host := s.Host
	if host == "" {
		host = device
	}
	port = "830"
	if s.Port != 0 {
		port = strconv.Itoa(s.Port)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Saved %s (%s@%s:%s) in %s", device, s.Username, host, port, cfgPath)
	if s.Password != nil {
		fmt.Fprintf(cmd.OutOrStdout(), "; password in %s", credsPath)
	}
	fmt.Fprintf(cmd.OutOrStdout(), ".\nNext: yangctl schema sync %s\n", device)
	return nil
}

func runConfigureList(cmd *cobra.Command, _ []string) error {
	devices := config.Devices()
	if device != "" {
		devices = []string{device}
	}
	cfgPath, credsPath, err := config.Paths()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if len(devices) == 0 {
		fmt.Fprintf(out, "No devices in %s or %s. Add one: yangctl configure <device>\n", cfgPath, credsPath)
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "DEVICE\tHOST\tPORT\tUSERNAME\tPASSWORD\tKEY-FILE\tMODELS\tNETCONF")
	for _, d := range devices {
		p, src, err := config.Describe(d, cmd.Flags())
		if err != nil {
			fmt.Fprintf(tw, "%s\t(%v)\n", d, err)
			continue
		}
		pw := "not set"
		if p.Password != "" {
			pw = "set"
		}
		name := d
		if !src.InConfig && !src.InCreds {
			name += " (not configured)"
		}
		base := "auto"
		if p.NetconfBase != "" {
			base = p.NetconfBase
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\n", name, p.Host, p.Port, dash(p.Username), pw, dash(p.KeyFile), dash(p.Models), base)
	}
	return tw.Flush()
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
