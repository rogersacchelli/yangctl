package cmd

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/rogersacchelli/yangctl/internal/schema"
	"github.com/rogersacchelli/yangctl/internal/store"
)

const completeMod = `module f {
  namespace "urn:f"; prefix f;
  container filter {
    list ip-filter {
      key filter-name;
      leaf filter-name { type string; }
      list entry { key entry-id; leaf entry-id { type uint32; } leaf description { type string; } }
    }
    list pair { key "a b"; leaf a { type string; } leaf b { type string; } }
  }
}`

func TestPathCompletionsKeys(t *testing.T) {
	ix := schema.Build([]schema.Source{{Key: "f@1", Name: "f", Implemented: true, Content: completeMod}}, "fp")
	if len(ix.Warnings) > 0 {
		t.Fatal(ix.Warnings)
	}
	vals := store.Values{
		"/filter/ip-filter/filter-name":    {"mgmt-permit", "mgmt-deny", "other", "a/b", "x]y"},
		"/filter/ip-filter/entry/entry-id": {"10", "20"},
		"/filter/pair/b":                   {"1"},
	}
	for _, tc := range []struct {
		in   string
		want []string
	}{
		{"/filter/ip-filter[", []string{"/filter/ip-filter[filter-name="}},
		{"/filter/ip-filter[filter-name=mgmt", []string{"/filter/ip-filter[filter-name=mgmt-deny]", "/filter/ip-filter[filter-name=mgmt-permit]"}},
		{"/filter/ip-filter[filter-name='mgmt-d", []string{"/filter/ip-filter[filter-name=mgmt-deny]"}},
		{"/filter/ip-filter[filter-name=a/", []string{"/filter/ip-filter[filter-name=a/b]"}},
		{"/filter/ip-filter[filter-name=x", []string{"/filter/ip-filter[filter-name='x]y']"}},
		{"/filter/ip-filter[filter-name=other]/entry[entry-id=", []string{"/filter/ip-filter[filter-name=other]/entry[entry-id=10]", "/filter/ip-filter[filter-name=other]/entry[entry-id=20]"}},
		{"/filter/ip-filter[filter-name=other]/e", []string{"/filter/ip-filter[filter-name=other]/entry/"}},
		{"/filter/pair[a=x][", []string{"/filter/pair[a=x][b="}},
		{"/filter/pair[a=x][b=", []string{"/filter/pair[a=x][b=1]"}},
		{"/filter/pair[a=", nil}, // nothing seen for a
		{"/filter/nope[", nil},
	} {
		if got := pathCompletions(ix, vals, tc.in, false); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.in, got, tc.want)
		}
	}
}

const configMod = `module c {
  namespace "urn:c"; prefix c;
  container sys {
    leaf name { type string; }
    container counters { config false; leaf in { type uint64; } }
    container status { leaf up { type boolean; config false; } }
    list port {
      key id;
      leaf id { type string; }
      leaf oper { type string; config false; }
    }
    list alarm { key id; config false; leaf id { type string; } }
  }
  container sys-state { config false; leaf uptime { type uint32; } }
}`

func TestPathCompletionsConfigOnly(t *testing.T) {
	ix := schema.Build([]schema.Source{{Key: "c@1", Name: "c", Implemented: true, Content: configMod}}, "fp")
	if len(ix.Warnings) > 0 {
		t.Fatal(ix.Warnings)
	}
	for _, tc := range []struct {
		in         string
		configOnly bool
		want       []string
	}{
		{"/", false, []string{"/sys-state/", "/sys/"}},
		{"/", true, []string{"/sys/"}},
		{"/sys/", false, []string{"/sys/alarm/", "/sys/counters/", "/sys/name", "/sys/port/", "/sys/status/"}},
		{"/sys/", true, []string{"/sys/name", "/sys/port/"}},
		{"/sys/port/", true, []string{"/sys/port/id"}},
		{"/sys-state/", true, nil},
	} {
		if got := pathCompletions(ix, nil, tc.in, tc.configOnly); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s (configOnly=%v): got %v, want %v", tc.in, tc.configOnly, got, tc.want)
		}
	}
}

func TestPatchBashCompletion(t *testing.T) {
	var b bytes.Buffer
	if err := rootCmd.GenBashCompletionV2(&b, true); err != nil {
		t.Fatal(err)
	}
	s, err := patchBashCompletion(b.String())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range bashFixes {
		if !strings.Contains(s, f.new) {
			t.Errorf("fix not applied: %s", f.new)
		}
	}
}

func TestUnshell(t *testing.T) {
	for in, want := range map[string]string{
		`/a/b\[name=x\]/c`: "/a/b[name=x]/c",
		`'/a/b[name=x`:     "/a/b[name=x",
		`"/a/b[name='x']"`: "/a/b[name='x']",
		`/a/b`:             "/a/b",
	} {
		if got := unshell(in); got != want {
			t.Errorf("unshell(%s) = %s, want %s", in, got, want)
		}
	}
}
