package schema

import (
	"bytes"
	"strings"
	"testing"
)

func TestParsePath(t *testing.T) {
	segs, err := ParsePath(`/hardware/component[name='Board/LT2'][x = y]/ietf-hardware:state/`)
	if err != nil {
		t.Fatal(err)
	}
	if len(segs) != 3 {
		t.Fatalf("%+v", segs)
	}
	if k := segs[1].Keys; len(k) != 2 || k[0] != (KeyValue{"name", "Board/LT2"}) || k[1] != (KeyValue{"x", "y"}) {
		t.Errorf("keys: %+v", k)
	}
	if segs[2].Prefix != "ietf-hardware" || segs[2].Name != "state" {
		t.Errorf("prefix: %+v", segs[2])
	}
	for _, bad := range []string{"/a//b", "/a[k]", "/a[k='x]", "/a[k=x", "/a[k=x]b"} {
		if _, err := ParsePath(bad); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
	if segs, err := ParsePath("/"); err != nil || len(segs) != 0 {
		t.Errorf("root: %v %v", segs, err)
	}
}

func testIndex(t *testing.T) *Index {
	t.Helper()
	ix := Build([]Source{
		{Key: "hw@2020-01-01", Name: "hw", Implemented: true, Content: hw},
		{Key: "hw-dev@2026-02-14", Name: "hw-dev", Implemented: true, Content: dev},
		{Key: "hw-aug@x", Name: "hw-aug", Implemented: true, Content: aug},
	}, "fp")
	if len(ix.Warnings) > 0 {
		t.Fatal(ix.Warnings)
	}
	return ix
}

func TestResolve(t *testing.T) {
	ix := testIndex(t)
	chain, err := ix.Resolve("/hardware/component[name=x]/hwa:temperature")
	if err != nil {
		t.Fatal(err)
	}
	if got := FormatPath(chain, true); got != "/hardware/component[name]/temperature" {
		t.Errorf("path %q", got)
	}
	for in, want := range map[string]string{
		"/hardwre":                           `did you mean hardware?`,
		"/hardware/component[x=1]":           `has keys [name] and no leaf "x"`,
		"/hardware[name=1]":                  `not a list`,
		"/hardware/component/nope":           `no node "nope" under /hardware/component`,
		"/hardware/component/hw:temperature": `no node "temperature"`,
	} {
		if _, err := ix.Resolve(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", in, err, want)
		}
	}
}

func TestWriteTree(t *testing.T) {
	ix := testIndex(t)
	var b bytes.Buffer
	WriteTree(&b, ix.Roots, "", TreeOptions{})
	want := `module: hw
  +--rw hardware
     +--rw component* [name]
        +--rw name              string
        +--rw class             string
        +--rw in-case           int32
        +--ro serial-num        string
        +--ro hwa:temperature   int32 (celsius)
`
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}

	b.Reset()
	WriteTree(&b, ix.Roots, "", TreeOptions{Depth: 2, StateOnly: true})
	if !strings.Contains(b.String(), "+--rw component* [name] ...") {
		t.Errorf("depth 2:\n%s", b.String())
	}
}
