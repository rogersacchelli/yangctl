package cmd

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/rogersacchelli/yangctl/internal/schema"
)

func TestScanWords(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
		open bool
	}{
		{"get /a/b  c", []string{"get", "/a/b", "c"}, true},
		{"get /a/b ", []string{"get", "/a/b"}, false},
		{"get /a[name=x y]/b", []string{"get", "/a[name=x y]/b"}, true},
		{"get /a[name='x]y'] --where 'b!=c d'", []string{"get", "/a[name='x]y']", "--where", "b!=c d"}, true},
		{`get a\ b ""`, []string{"get", "a b", ""}, true},
		{"get /a[name=", []string{"get", "/a[name="}, true},
	} {
		got, open, err := scanWords(tc.in)
		if err != nil || !reflect.DeepEqual(got, tc.want) || open != tc.open {
			t.Errorf("%q: %q open=%v err=%v", tc.in, got, open, err)
		}
	}
	if _, _, err := scanWords("get 'a"); err == nil {
		t.Error("unclosed quote should fail")
	}
}

func shellFixture(t *testing.T) *shell {
	t.Helper()
	ix := schema.Build([]schema.Source{{Key: "f@1", Name: "f", Implemented: true, Content: completeMod}}, "fp")
	if len(ix.Warnings) > 0 {
		t.Fatal(ix.Warnings)
	}
	t.Setenv("YANGCTL_HOME", t.TempDir())
	return &shell{name: "olt1", ix: ix}
}

func TestShellPaths(t *testing.T) {
	sh := shellFixture(t)
	for _, step := range []struct{ cd, want string }{
		{"/filter", "/filter"},
		{"ip-filter[filter-name=a/b]", "/filter/ip-filter[filter-name=a/b]"},
		{"entry", "/filter/ip-filter[filter-name=a/b]/entry"},
		{"../..", "/filter"},
		{"..", ""},
		{"filter/./pair", "/filter/pair"},
		{"/", ""},
	} {
		if err := sh.cd([]string{step.cd}); err != nil {
			t.Fatalf("cd %s: %v", step.cd, err)
		}
		if sh.cwd != step.want {
			t.Fatalf("cd %s: at %q, want %q", step.cd, sh.cwd, step.want)
		}
	}
	if err := sh.cd([]string{"/filter/ip-filter/filter-name"}); err == nil {
		t.Error("cd to a leaf should fail")
	}
	if err := sh.cd([]string{"/nope"}); err == nil {
		t.Error("cd to a missing node should fail")
	}
	sh.cwd = "/filter/ip-filter"
	if p, _ := sh.abs("[filter-name=a]/entry"); p != "/filter/ip-filter[filter-name=a]/entry" {
		t.Errorf("abs of a predicate: %s", p)
	}
	sh.cwd = "/filter"
	if p, _ := sh.abs("ip-filter[filter-name='x y']"); p != "/filter/ip-filter[filter-name=x y]" {
		t.Errorf("abs: %s", p)
	}
}

func TestShellComplete(t *testing.T) {
	sh := shellFixture(t)
	sh.cwd = "/filter"
	do := func(line string) []string {
		cands, _ := sh.Do([]rune(line), len([]rune(line)))
		var out []string
		for _, c := range cands {
			out = append(out, string(c))
		}
		return out
	}
	for _, tc := range []struct {
		line string
		want []string
	}{
		{"ge", []string{"t ", "t-config "}},
		{"get ip", []string{"-filter/"}},
		{"get /filter/p", []string{"air/"}},
		{"get ip-filter[", []string{"filter-name="}},
		{"get ip-filter entry/e", []string{"ntry-id"}},
		{"get -o ", []string{"tree ", "table ", "json ", "xml "}},
		{"tree -o ", []string{"text ", "json "}},
		{"get --with", []string{"-defaults "}},
		{"set ", []string{"output ", "show-rpc ", "timeout "}},
		{"set show-rpc ", []string{"on ", "off "}},
		{"cd ../fi", []string{}},
		{"cd ip-filter", []string{"/"}},
	} {
		got := do(tc.line)
		if len(got) == 0 && len(tc.want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q: %q, want %q", tc.line, got, tc.want)
		}
	}
}

func TestShellSetAndCommands(t *testing.T) {
	sh := shellFixture(t)
	sh.cwd = "/filter/ip-filter"
	if got, _ := sh.Do([]rune("get ["), 5); len(got) != 1 || string(got[0]) != "filter-name=" {
		t.Errorf("keys of the current list: %q", got)
	}
	sh.cwd = ""
	var out bytes.Buffer
	if err := sh.set(&out, []string{"output", "json"}); err != nil || sh.output != "json" {
		t.Fatalf("set output: %v", err)
	}
	if err := sh.set(&out, []string{"timeout", "2m"}); err != nil || sh.timeout.String() != "2m0s" {
		t.Fatalf("set timeout: %v", err)
	}
	for _, bad := range [][]string{{"output", "csv"}, {"timeout", "soon"}, {"show-rpc", "maybe"}, {"colour", "red"}} {
		if err := sh.set(&out, bad); err == nil {
			t.Errorf("set %v should fail", bad)
		}
	}
	root := sh.commands()
	get, _, err := root.Find([]string{"get"})
	if err != nil || get.Flags().Lookup("output").Value.String() != "json" {
		t.Errorf("get should default to the set output")
	}
	if !strings.HasPrefix(get.Use, "get [path]") {
		t.Errorf("get usage: %s", get.Use)
	}
	// Each line gets fresh flags.
	root.SetArgs([]string{"get", "--where", "a=b", "--help"})
	root.SetOut(&out)
	_ = root.Execute()
	if len(getOpts.where) != 1 {
		t.Fatalf("where not parsed: %v", getOpts.where)
	}
	sh.commands()
	if len(getOpts.where) != 0 {
		t.Errorf("flags should reset for the next line: %v", getOpts.where)
	}
}
