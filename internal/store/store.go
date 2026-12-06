// Package store is the on-disk cache:
//
//	<home>/cache/modules/<name>@<revision|sha256>.yang   shared by all profiles
//	<home>/cache/profiles/<profile>/manifest.json         module list from the device
//	<home>/cache/profiles/<profile>/index.gob             prebuilt schema tree
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/rogersacchelli/yangctl/internal/yanglib"
)

// Store is rooted at <yangctl home>/cache.
type Store struct{ Root string }

// New returns a store under home, creating directories as needed.
func New(home string) (*Store, error) {
	s := &Store{Root: filepath.Join(home, "cache")}
	if err := os.MkdirAll(s.modulesDir(), 0o700); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) modulesDir() string { return filepath.Join(s.Root, "modules") }

// validKey guards against path traversal from device-provided names.
func validKey(key string) error {
	name, ver, ok := strings.Cut(key, "@")
	if !ok || !yanglib.ValidName(name) || ver == "" || strings.ContainsAny(ver, `/\`) || strings.Contains(ver, "..") {
		return fmt.Errorf("invalid module key %q", key)
	}
	return nil
}

// ModulePath is the file for a store key.
func (s *Store) ModulePath(key string) (string, error) {
	if err := validKey(key); err != nil {
		return "", err
	}
	return filepath.Join(s.modulesDir(), key+".yang"), nil
}

// HasModule reports whether key is in the store.
func (s *Store) HasModule(key string) bool {
	p, err := s.ModulePath(key)
	if err != nil {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && st.Size() > 0
}

// ReadModule returns the YANG text for key.
func (s *Store) ReadModule(key string) (string, error) {
	p, err := s.ModulePath(key)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(p)
	return string(b), err
}

// WriteModule stores YANG text under key.
func (s *Store) WriteModule(key, content string) error {
	p, err := s.ModulePath(key)
	if err != nil {
		return err
	}
	return writeAtomic(p, []byte(content))
}

var reDeviceDir = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@\-]*$`)

// DeviceDirName maps a device name (profile, host, host:port, IPv6) to a
// safe directory name: ':' becomes '_'; anything else unusual is refused.
func DeviceDirName(device string) (string, error) {
	n := strings.NewReplacer(":", "_", "[", "", "]", "").Replace(device)
	if !reDeviceDir.MatchString(n) || strings.Contains(n, "..") || len(n) > 255 {
		return "", fmt.Errorf("device name %q cannot be used as a cache directory", device)
	}
	return n, nil
}

// ProfileDir returns (and creates) the per-device directory.
func (s *Store) ProfileDir(profile string) (string, error) {
	name, err := DeviceDirName(profile)
	if err != nil {
		return "", err
	}
	d := filepath.Join(s.Root, "profiles", name)
	return d, os.MkdirAll(d, 0o700)
}

// Manifest is what the device told us, plus where each module is stored.
type Manifest struct {
	Profile     string           `json:"profile"`
	Synced      time.Time        `json:"synced"`
	Fingerprint string           `json:"fingerprint"`
	Library     *yanglib.Library `json:"library"`
	Missing     []string         `json:"missing,omitempty"` // modules that could not be fetched
}

// LoadManifest returns nil, nil when the profile was never synced.
func (s *Store) LoadManifest(profile string) (*Manifest, error) {
	d, err := s.ProfileDir(profile)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(d, "manifest.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("corrupt manifest for %s: %w", profile, err)
	}
	return &m, nil
}

// SaveManifest writes the manifest.
func (s *Store) SaveManifest(m *Manifest) error {
	d, err := s.ProfileDir(m.Profile)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(d, "manifest.json"), append(b, '\n'))
}

// IndexPath is where the profile's gob index lives.
func (s *Store) IndexPath(profile string) (string, error) {
	d, err := s.ProfileDir(profile)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "index.gob"), nil
}

// WriteFile writes a file atomically (temp file + rename).
func WriteFile(path string, data []byte) error { return writeAtomic(path, data) }

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
