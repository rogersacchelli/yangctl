// Package config resolves a connection profile.
//
// Precedence, highest first: command-line flags > environment (YANGCTL_*) >
// .env in the working directory > ~/.yangctl/config and ~/.yangctl/credentials.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

// Profile is a fully resolved connection target.
type Profile struct {
	Name     string
	Host     string
	Port     int
	Username string
	Password string
	KeyFile  string
	Models   string // fallback directory of .yang files
	Timeout  time.Duration
}

// Addr returns host:port.
func (p *Profile) Addr() string { return fmt.Sprintf("%s:%d", p.Host, p.Port) }

// Keys that may come from a profile, env or flags.
const (
	KeyProfile  = "profile"
	KeyHost     = "host"
	KeyPort     = "port"
	KeyUsername = "username"
	KeyPassword = "password"
	KeyKeyFile  = "key-file"
	KeyModels   = "models"
	KeyTimeout  = "timeout"
)

var profileKeys = []string{KeyHost, KeyPort, KeyUsername, KeyKeyFile, KeyModels, KeyTimeout}
var credentialKeys = []string{KeyPassword, KeyKeyFile}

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

// ProfileName returns the selected profile name without needing a complete
// profile: --profile > YANGCTL_PROFILE > default-profile in the config > "default".
// Offline commands (schema list/tree/find, completion) use it.
func ProfileName(fs *pflag.FlagSet) (string, error) {
	if f := fs.Lookup(KeyProfile); f != nil && f.Changed {
		return f.Value.String(), nil
	}
	if p := os.Getenv("YANGCTL_PROFILE"); p != "" {
		return p, nil
	}
	home, err := Home()
	if err != nil {
		return "", err
	}
	cfg, err := readYAML(filepath.Join(home, "config"), false)
	if err != nil {
		return "", err
	}
	if p := cfg.GetString("default-profile"); p != "" {
		return p, nil
	}
	return "default", nil
}

// Resolve builds the profile from files, env and the given flags.
// Flags named like the Key* constants are bound when present in fs.
func Resolve(fs *pflag.FlagSet) (*Profile, error) {
	home, err := Home()
	if err != nil {
		return nil, err
	}

	cfg, err := readYAML(filepath.Join(home, "config"), false)
	if err != nil {
		return nil, err
	}
	creds, err := readYAML(filepath.Join(home, "credentials"), true)
	if err != nil {
		return nil, err
	}

	v := viper.New()
	v.SetEnvPrefix("YANGCTL")
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	v.AutomaticEnv()
	for _, k := range append([]string{KeyProfile}, append(profileKeys, KeyPassword)...) {
		if f := fs.Lookup(k); f != nil {
			if err := v.BindPFlag(k, f); err != nil {
				return nil, err
			}
		}
	}

	name := v.GetString(KeyProfile)
	if name == "" {
		name = cfg.GetString("default-profile")
	}
	if name == "" {
		name = "default"
	}

	// File values are the lowest layer: set them as viper defaults so that
	// env and flags win.
	v.SetDefault(KeyPort, 830)
	v.SetDefault(KeyTimeout, "30s")
	foundProfile := cfg.IsSet("profiles." + name)
	for _, k := range profileKeys {
		if p := "profiles." + name + "." + k; cfg.IsSet(p) {
			v.SetDefault(k, cfg.Get(p))
		}
	}
	for _, k := range credentialKeys {
		if p := name + "." + k; creds.IsSet(p) {
			v.SetDefault(k, creds.Get(p))
		}
	}

	p := &Profile{
		Name:     name,
		Host:     v.GetString(KeyHost),
		Port:     v.GetInt(KeyPort),
		Username: v.GetString(KeyUsername),
		Password: v.GetString(KeyPassword),
		KeyFile:  expandHome(v.GetString(KeyKeyFile)),
		Models:   expandHome(v.GetString(KeyModels)),
		Timeout:  v.GetDuration(KeyTimeout),
	}
	if p.Host == "" {
		if !foundProfile {
			return nil, fmt.Errorf("profile %q not found in %s and no --host given", name, filepath.Join(home, "config"))
		}
		return nil, fmt.Errorf("profile %q has no host", name)
	}
	if p.Username == "" {
		return nil, fmt.Errorf("profile %q has no username", name)
	}
	if p.Timeout <= 0 {
		p.Timeout = 30 * time.Second
	}
	return p, nil
}

func readYAML(path string, secret bool) (*viper.Viper, error) {
	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("yaml")
	st, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return nil, err
	}
	if secret && st.Mode().Perm()&0o077 != 0 {
		fmt.Fprintf(os.Stderr, "warning: %s is accessible by others (mode %o); run: chmod 600 %s\n", path, st.Mode().Perm(), path)
	}
	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	return v, nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[1:])
		}
	}
	return p
}
