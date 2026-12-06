package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// MaxValuesPerKey bounds how many values are remembered for one list key.
const MaxValuesPerKey = 1000

// Values are the list-key values seen in a device's replies, by schema path
// of the key leaf without predicates (/interfaces/interface/name), most
// recent first. They are only used to complete key predicates.
type Values map[string][]string

func (s *Store) valuesPath(profile string) (string, error) {
	d, err := s.ProfileDir(profile)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "values.json"), nil
}

// LoadValues returns the remembered key values; none yet is not an error.
func (s *Store) LoadValues(profile string) (Values, error) {
	p, err := s.valuesPath(profile)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return Values{}, nil
	}
	if err != nil {
		return nil, err
	}
	v := Values{}
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("corrupt %s: %w", p, err)
	}
	return v, nil
}

// AddValues merges newly seen values into the profile's file: new values
// go first, older ones follow, each key keeps at most MaxValuesPerKey.
func (s *Store) AddValues(profile string, seen Values) error {
	if len(seen) == 0 {
		return nil
	}
	v, err := s.LoadValues(profile)
	if err != nil {
		v = Values{} // a corrupt file is replaced
	}
	for key, vals := range seen {
		v[key] = mergeValues(vals, v[key])
	}
	p, err := s.valuesPath(profile)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(p, append(b, '\n'))
}

func mergeValues(newer, older []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range [][]string{newer, older} {
		for _, x := range list {
			if !seen[x] && len(out) < MaxValuesPerKey {
				seen[x] = true
				out = append(out, x)
			}
		}
	}
	return out
}
