package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"go.yaml.in/yaml/v3"
)

// Settings are what `configure` writes for a device. Empty strings remove a
// key; Port 0 removes it (the default 830 applies).
type Settings struct {
	Host     string
	Port     int
	Username string
	KeyFile  string
	Models   string
	Timeout  string
	// NetconfBase "1.0" forces base:1.0 framing; "" negotiates.
	NetconfBase string
	// Password nil leaves the stored password alone; "" removes it.
	Password *string
}

// Save writes s for device: the profile to ~/.yangctl/config and the
// password to ~/.yangctl/credentials (mode 0600). Other devices, keys and
// comments in both files are kept.
func Save(device string, s Settings) (configPath, credsPath string, err error) {
	home, err := Home()
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", "", err
	}
	configPath = filepath.Join(home, "config")
	credsPath = filepath.Join(home, "credentials")

	port := ""
	if s.Port != 0 {
		port = strconv.Itoa(s.Port)
	}
	err = editYAML(configPath, func(root *yaml.Node) {
		prof := mapping(mapping(root, "profiles", true), device, true)
		set(prof, "host", s.Host)
		set(prof, "port", port)
		set(prof, "username", s.Username)
		set(prof, "key-file", s.KeyFile)
		set(prof, "models", s.Models)
		set(prof, "timeout", s.Timeout)
		set(prof, KeyNetconfBase, s.NetconfBase)
	})
	if err != nil {
		return "", "", err
	}
	if s.Password != nil {
		err = editYAML(credsPath, func(root *yaml.Node) {
			cred := mapping(root, device, *s.Password != "")
			if cred != nil {
				set(cred, "password", *s.Password)
				if len(cred.Content) == 0 {
					remove(root, device)
				}
			}
		})
	}
	return configPath, credsPath, err
}

// SetNetconfBase sets netconf-base for a device that has a profile in
// ~/.yangctl/config, leaving every other key and comment alone. It reports
// false (and writes nothing) when the device has no profile there.
func SetNetconfBase(device, base string) (configPath string, ok bool, err error) {
	f, err := readFiles()
	if err != nil {
		return "", false, err
	}
	if _, in := f.profiles[device]; !in {
		return f.configPath, false, nil
	}
	err = editYAML(f.configPath, func(root *yaml.Node) {
		if prof := mapping(mapping(root, "profiles", true), device, false); prof != nil {
			set(prof, KeyNetconfBase, base)
		}
	})
	return f.configPath, err == nil, err
}

// editYAML loads path (or starts an empty mapping), applies fn to the root
// mapping, and writes the file back atomically with mode 0600.
func editYAML(path string, fn func(root *yaml.Node)) error {
	var doc yaml.Node
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(bytes.TrimSpace(b)) > 0 {
		if err := yaml.Unmarshal(b, &doc); err != nil {
			return fmt.Errorf("reading %s: %w", path, err)
		}
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("%s: top level is not a mapping", path)
	}
	fn(root)

	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(out.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// mapping returns the mapping under key in m, creating it if asked.
func mapping(m *yaml.Node, key string, create bool) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			v := m.Content[i+1]
			if v.Kind != yaml.MappingNode { // e.g. "olt1:" with no value
				*v = yaml.Node{Kind: yaml.MappingNode}
			}
			return v
		}
	}
	if !create {
		return nil
	}
	v := &yaml.Node{Kind: yaml.MappingNode}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
	return v
}

// set sets a scalar; an empty value removes the key. Values are tagged as
// strings (port as int) so the encoder quotes passwords such as "yes",
// "null" or "0123" that YAML would otherwise read as other types.
func set(m *yaml.Node, key, value string) {
	tag := "!!str"
	if key == "port" {
		tag = "!!int"
	}
	if value == "" {
		remove(m, key)
		return
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1].Kind = yaml.ScalarNode
			m.Content[i+1].Value = value
			m.Content[i+1].Tag = tag
			m.Content[i+1].Style = 0
			m.Content[i+1].Content = nil
			return
		}
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value})
}

func remove(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

// Stored returns what the files hold for device (no env or flags), and
// whether a password is stored. configure uses it for its defaults so that
// values from the environment are never written to the files by accident.
func Stored(device string) (Settings, bool, Source, error) {
	f, err := readFiles()
	if err != nil {
		return Settings{}, false, Source{}, err
	}
	prof, inConfig := f.profiles[device]
	cred, inCreds := f.creds[device]
	s := Settings{
		Host: prof.Host, Port: prof.Port, Username: prof.Username,
		KeyFile: prof.KeyFile, Models: prof.Models, Timeout: prof.Timeout,
		NetconfBase: prof.NetconfBase,
	}
	if cred.Username != "" {
		s.Username = cred.Username
	}
	if cred.KeyFile != "" {
		s.KeyFile = cred.KeyFile
	}
	return s, cred.Password != "", Source{InConfig: inConfig, InCreds: inCreds}, nil
}

// Paths returns the config and credentials file paths.
func Paths() (configPath, credsPath string, err error) {
	home, err := Home()
	if err != nil {
		return "", "", err
	}
	return filepath.Join(home, "config"), filepath.Join(home, "credentials"), nil
}
