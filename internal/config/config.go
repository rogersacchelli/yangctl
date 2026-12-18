// Package config resolves the device named on the command line
// (yangctl <command> <device>) into a connection profile.
//
// <device> is looked up as a profile in ~/.yangctl/config and as an entry in
// ~/.yangctl/credentials. If it is in neither, it is taken as the endpoint
// itself (host or host:port) and credentials must be given as flags or env.
//
// Precedence, highest first: command-line flags > environment (YANGCTL_*) >
// .env in the working directory > ~/.yangctl/config and ~/.yangctl/credentials.
package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"go.yaml.in/yaml/v3"
)

// Profile is a fully resolved connection target.
type Profile struct {
	Name     string // the <device> argument; also names the schema cache
	Host     string
	Port     int
	Username string
	Password string
	KeyFile  string
	Models   string // fallback directory of .yang files
	// Timeout bounds connecting and each RPC; 0 = not set, see TimeoutOr.
	Timeout time.Duration
	// NetconfBase is "1.0" to advertise only NETCONF base:1.0 (end-of-message
	// framing); "" negotiates 1.1 (chunked) when the device offers it.
	NetconfBase string
	// NetconfBaseExplicit is set when netconf-base came from a flag or the
	// environment (not the files): yangctl then never rewrites it.
	NetconfBaseExplicit bool
}

// DefaultTimeout applies when no timeout is set.
const DefaultTimeout = 30 * time.Second

// TimeoutOr returns the configured timeout, or def when none is set.
func (p *Profile) TimeoutOr(def time.Duration) time.Duration {
	if p.Timeout > 0 {
		return p.Timeout
	}
	return def
}

// Addr returns host:port.
func (p *Profile) Addr() string { return net.JoinHostPort(p.Host, strconv.Itoa(p.Port)) }

// Keys that may come from a profile, env (YANGCTL_<KEY>) or flags (--<key>).
const (
	KeyPort     = "port"
	KeyUsername = "username"
	KeyPassword = "password"
	KeyKeyFile  = "key-file"
	KeyModels   = "models"
	KeyTimeout  = "timeout"
	// KeyNetconfBase is "1.0" to force NETCONF base:1.0 framing.
	KeyNetconfBase = "netconf-base"
)

var layeredKeys = []string{KeyPort, KeyUsername, KeyPassword, KeyKeyFile, KeyModels, KeyTimeout, KeyNetconfBase}

// fileProfile is one entry under profiles: in ~/.yangctl/config.
type fileProfile struct {
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Username string `yaml:"username"`
	KeyFile  string `yaml:"key-file"`
	Models   string `yaml:"models"`
	Timeout  string `yaml:"timeout"`
	// NetconfBase is a string so "1.0" is not read as a float.
	NetconfBase string `yaml:"netconf-base"`
}

// fileCredential is one entry in ~/.yangctl/credentials.
type fileCredential struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	KeyFile  string `yaml:"key-file"`
}

type files struct {
	configPath, credsPath string
	profiles              map[string]fileProfile
	creds                 map[string]fileCredential
}

// Home returns the yangctl home directory (YANGCTL_HOME or ~/.yangctl).
func Home() (string, error) {
	if h := os.Getenv("YANGCTL_HOME"); h != "" {
		return h, nil
	}
	u, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(u, ".yangctl"), nil
}

// LoadDotEnv loads ./.env without overriding variables already set.
func LoadDotEnv() {
	if _, err := os.Stat(".env"); err == nil {
		_ = godotenv.Load(".env")
	}
}

// The files are read with a plain YAML parser, not viper: viper splits keys
// on ".", which breaks devices named by IP address.
func readFiles() (*files, error) {
	home, err := Home()
	if err != nil {
		return nil, err
	}
	f := &files{
		configPath: filepath.Join(home, "config"),
		credsPath:  filepath.Join(home, "credentials"),
	}
	var cfg struct {
		Profiles map[string]fileProfile `yaml:"profiles"`
	}
	if err := readYAML(f.configPath, false, &cfg); err != nil {
		return nil, err
	}
	f.profiles = cfg.Profiles
	if err := readYAML(f.credsPath, true, &f.creds); err != nil {
		return nil, err
	}
	return f, nil
}

func readYAML(path string, secret bool, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if secret {
		if st, err := os.Stat(path); err == nil && st.Mode().Perm()&0o077 != 0 {
			fmt.Fprintf(os.Stderr, "warning: %s is accessible by others (mode %o); run: chmod 600 %s\n", path, st.Mode().Perm(), path)
		}
	}
	if err := yaml.Unmarshal(b, v); err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	return nil
}

// Devices lists the device names known from the config and credentials files.
func Devices() []string {
	f, err := readFiles()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for n := range f.profiles {
		seen[n] = true
		out = append(out, n)
	}
	for n := range f.creds {
		if !seen[n] {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// Resolve builds the profile for device from files, env and flags in fs.
// It fails if the device cannot be reached with the information given:
// an unknown device needs credentials on the command line (or env).
func Resolve(device string, fs *pflag.FlagSet) (*Profile, error) {
	if device == "" {
		return nil, errors.New("missing device: yangctl <command> <device>")
	}
	f, err := readFiles()
	if err != nil {
		return nil, err
	}
	p, src, err := f.lookup(device, fs)
	if err != nil {
		return nil, err
	}
	known := src.InConfig || src.InCreds
	noSecret := p.Password == "" && p.KeyFile == ""
	switch {
	case !known && (p.Username == "" || noSecret):
		return nil, fmt.Errorf("device %q is not in %s or %s: add it there (yangctl configure %s), or pass --username and --password (or --key-file)",
			device, f.configPath, f.credsPath, device)
	case p.Username == "":
		return nil, fmt.Errorf("no username for device %q: set username in %s, or pass --username", device, f.configPath)
	case noSecret:
		return nil, fmt.Errorf("no password for device %q: set password in %s, or pass --password (or --key-file)", device, f.credsPath)
	}
	return p, nil
}

// Source says where a device's settings were found.
type Source struct {
	InConfig, InCreds bool
}

// Describe resolves a device like Resolve but without checking that it is
// usable, for configure and configure list.
func Describe(device string, fs *pflag.FlagSet) (*Profile, Source, error) {
	f, err := readFiles()
	if err != nil {
		return nil, Source{}, err
	}
	return f.lookup(device, fs)
}

func (f *files) lookup(device string, fs *pflag.FlagSet) (*Profile, Source, error) {
	prof, inConfig := f.profiles[device]
	cred, inCreds := f.creds[device]
	src := Source{InConfig: inConfig, InCreds: inCreds}

	v := viper.New()
	v.SetEnvPrefix("YANGCTL")
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	for _, k := range layeredKeys {
		if err := v.BindEnv(k); err != nil {
			return nil, src, err
		}
		if fl := fs.Lookup(k); fl != nil {
			if err := v.BindPFlag(k, fl); err != nil {
				return nil, src, err
			}
		}
	}
	// File values are the lowest layer: viper defaults, so env and flags win.
	v.SetDefault(KeyPort, 830)
	setDefault := func(k, val string) {
		if val != "" {
			v.SetDefault(k, val)
		}
	}
	if prof.Port != 0 {
		v.SetDefault(KeyPort, prof.Port)
	}
	setDefault(KeyUsername, prof.Username)
	setDefault(KeyKeyFile, prof.KeyFile)
	setDefault(KeyModels, prof.Models)
	setDefault(KeyTimeout, prof.Timeout)
	setDefault(KeyNetconfBase, prof.NetconfBase)
	setDefault(KeyUsername, cred.Username) // credentials override config
	setDefault(KeyPassword, cred.Password)
	setDefault(KeyKeyFile, cred.KeyFile)

	p := &Profile{
		Name:     device,
		Host:     prof.Host,
		Port:     v.GetInt(KeyPort),
		Username: v.GetString(KeyUsername),
		Password: v.GetString(KeyPassword),
		KeyFile:  expandHome(v.GetString(KeyKeyFile)),
		Models:   expandHome(v.GetString(KeyModels)),
		Timeout:  v.GetDuration(KeyTimeout),

		NetconfBase: v.GetString(KeyNetconfBase),
	}
	if fl := fs.Lookup(KeyNetconfBase); fl != nil && fl.Changed {
		p.NetconfBaseExplicit = true
	}
	if _, ok := os.LookupEnv("YANGCTL_NETCONF_BASE"); ok {
		p.NetconfBaseExplicit = true
	}
	switch p.NetconfBase {
	case "", "1.1":
		p.NetconfBase = ""
	case "1.0":
	default:
		return nil, src, fmt.Errorf("device %q: netconf-base %q: use 1.0, or leave it unset to negotiate 1.1", device, p.NetconfBase)
	}
	if p.Host == "" {
		// Not a profile with a host: the device argument is the endpoint.
		p.Host = device
		if h, port, err := net.SplitHostPort(device); err == nil {
			n, err := strconv.Atoi(port)
			if err != nil || n <= 0 || n > 65535 {
				return nil, src, fmt.Errorf("device %q: bad port %q", device, port)
			}
			p.Host = h
			if fl := fs.Lookup(KeyPort); fl == nil || !fl.Changed {
				p.Port = n
			}
		}
	}
	if p.Timeout < 0 {
		p.Timeout = 0
	}

	return p, src, nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[1:])
		}
	}
	return p
}
