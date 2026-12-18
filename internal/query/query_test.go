package query

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rogersacchelli/yangctl/internal/schema"
)

const hwMod = `module hw {
  namespace "urn:hw"; prefix hw;
  container hardware-state {
    config false;
    list component {
      key name;
      leaf name { type string; }
      leaf class { type string; }
      leaf parent { type string; }
      leaf is-fru { type boolean; }
      leaf parent-rel-pos { type int32; }
      container state { leaf oper-state { type string; } }
    }
  }
}`

const extMod = `module ext {
  namespace "urn:ext"; prefix ext;
  import hw { prefix hw; }
  augment /hw:hardware-state/hw:component { leaf mac { type string; } }
}`

func index(t *testing.T) *schema.Index {
	t.Helper()
	ix := schema.Build([]schema.Source{
		{Key: "hw@1", Name: "hw", Implemented: true, Content: hwMod},
		{Key: "ext@1", Name: "ext", Implemented: true, Content: extMod},
	}, "fp")
	if len(ix.Warnings) > 0 {
		t.Fatal(ix.Warnings)
	}
	return ix
}

const reply = `<hardware-state xmlns="urn:hw">
  <component><name>Board-1</name><class xmlns:vnd-hwi="urn:n">vnd-hwi:lt</class><parent>Slot-1</parent>
    <is-fru>true</is-fru><parent-rel-pos>1</parent-rel-pos>
    <state><oper-state>enabled</oper-state></state><mac xmlns="urn:ext">00:19</mac></component>
  <component><name>Board-Fan.TEMP1</name><class>ianahw:sensor</class><parent>Board-Fan</parent>
    <state><oper-state>disabled</oper-state></state></component>
</hardware-state>`

func TestFilter(t *testing.T) {
	ix := index(t)
	chain, segs, err := ix.ResolvePath("/hardware-state/component[name=a<b]/mac")
	if err != nil {
		t.Fatal(err)
	}
	got := Filter(chain, segs)
	want := `<hardware-state xmlns="urn:hw"><component><name>a&lt;b</name><mac xmlns="urn:ext"/></component></hardware-state>`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestFilterSelections(t *testing.T) {
	ix := index(t)
	chain, segs, err := ix.ResolvePath("/hardware-state/component")
	if err != nil {
		t.Fatal(err)
	}
	sel := func(rel string) []*schema.Node {
		full, err := ix.Resolve("/hardware-state/component/" + rel)
		if err != nil {
			t.Fatal(err)
		}
		return full[2:]
	}
	got := Filter(chain, segs, sel("class"), sel("state/oper-state"), sel("mac"), sel("state"))
	want := `<hardware-state xmlns="urn:hw"><component><name/><class/><state/><mac xmlns="urn:ext"/></component></hardware-state>`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	// With a key predicate the key is a content match, not a selection.
	chain, segs, _ = ix.ResolvePath("/hardware-state/component[name=B1]")
	got = Filter(chain, segs, sel("state/oper-state"), sel("class"))
	want = `<hardware-state xmlns="urn:hw"><component><name>B1</name><state><oper-state/></state><class/></component></hardware-state>`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func parse(t *testing.T) ([]*Elem, []*Elem, []*Elem, *schema.Node) {
	ix := index(t)
	chain, _ := ix.Resolve("/hardware-state/component")
	elems, err := Parse([]byte(reply), ix.Roots)
	if err != nil {
		t.Fatal(err)
	}
	entries, parents := Entries(elems, chain)
	return elems, entries, parents, chain[1]
}

func TestTableAndWhere(t *testing.T) {
	elems, entries, parents, list := parse(t)
	if len(entries) != 2 || entries[0].Node == nil || entries[0].Child("mac").Node.Module != "ext" {
		t.Fatalf("entries/annotation: %+v", entries)
	}
	var conds []Cond
	for _, w := range []string{"parent=Slot-*", "state/oper-state!=disabled", "class=lt"} {
		c, err := ParseWhere(w)
		if err != nil {
			t.Fatal(err)
		}
		conds = append(conds, c)
	}
	elems, entries = Apply(elems, entries, parents, conds)
	if len(entries) != 1 || len(elems[0].Children) != 1 {
		t.Fatalf("where kept %d", len(entries))
	}
	var b bytes.Buffer
	if err := WriteTable(&b, entries, DefaultColumns(list, entries)); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "NAME") || !strings.Contains(lines[1], "vnd-hwi:lt") {
		t.Errorf("table:\n%s", b.String())
	}
	b.Reset()
	_ = WriteTable(&b, entries, []string{"name", "state/oper-state", "nope"})
	if !strings.Contains(b.String(), "Board-1  enabled           -") {
		t.Errorf("columns:\n%s", b.String())
	}
}

func TestJSONAndTree(t *testing.T) {
	elems, _, _, _ := parse(t)
	var b bytes.Buffer
	if err := WriteJSON(&b, elems); err != nil {
		t.Fatal(err)
	}
	s := b.String()
	for _, want := range []string{`"hw:hardware-state": {`, `"component": [`, `"is-fru": true`, `"parent-rel-pos": 1`, `"ext:mac": "00:19"`} {
		if !strings.Contains(s, want) {
			t.Errorf("json missing %s:\n%s", want, s)
		}
	}
	b.Reset()
	WriteTree(&b, elems)
	if !strings.Contains(b.String(), "  component[name=Board-1]\n") {
		t.Errorf("tree:\n%s", b.String())
	}
}

func TestLookupListColumn(t *testing.T) {
	portNode := &schema.Node{Name: "port", Kind: schema.List, Keys: []string{"port-id"}}
	leaf := func(n, v string) *Elem { return &Elem{Name: n, Text: v} }
	port := func(id string) *Elem {
		return &Elem{Name: "port", Text: "\n  ", Node: portNode, Children: []*Elem{leaf("port-id", id), leaf("oper-state", "up")}}
	}
	lag := &Elem{Name: "lag", Children: []*Elem{leaf("lag-index", "1"), port("1/1/c1/1"), port("1/3/c1/1"),
		{Name: "stats", Text: " ", Children: []*Elem{leaf("rx", "1")}}}}

	if got := strings.Join(lag.Lookup("port"), ","); got != "1/1/c1/1,1/3/c1/1" {
		t.Errorf("list column: %q", got)
	}
	if got := strings.Join(lag.Lookup("stats"), ","); got != "" {
		t.Errorf("container column: %q", got)
	}
	if got := strings.Join(lag.Lookup("port/oper-state"), ","); got != "up,up" {
		t.Errorf("leaf under list: %q", got)
	}
	c, _ := ParseWhere("port=1/3/c1/1")
	if !c.Matches(lag) {
		t.Error("--where on a list column should match a key")
	}
}

func TestKeyValues(t *testing.T) {
	elems, _, _, _ := parse(t)
	got := KeyValues(elems)
	want := []string{"Board-1", "Board-Fan.TEMP1"}
	if v := got["/hardware-state/component/name"]; len(got) != 1 || strings.Join(v, ",") != strings.Join(want, ",") {
		t.Errorf("got %v", got)
	}
}

func TestEmptyLeafAndPresence(t *testing.T) {
	ix := schema.Build([]schema.Source{{Key: "f@1", Name: "f", Implemented: true, Content: `module f {
  namespace "urn:f"; prefix f;
  container filters {
    list filter {
      key name;
      leaf name { type string; }
      leaf shutdown { type empty; }
      leaf description { type string; }
      container log { presence "logging on"; leaf level { type string; } }
    }
  }
}`}}, "fp")
	if len(ix.Warnings) > 0 {
		t.Fatal(ix.Warnings)
	}
	chain, err := ix.Resolve("/filters/filter")
	if err != nil {
		t.Fatal(err)
	}
	elems, err := Parse([]byte(`<filters xmlns="urn:f">
  <filter><name>a</name><shutdown/><log/></filter>
  <filter><name>b</name><description>x</description></filter>
</filters>`), ix.Roots)
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := Entries(elems, chain)
	cols := DefaultColumns(chain[1], entries)
	if strings.Join(cols, ",") != "name,description,shutdown" {
		t.Errorf("default columns: %v", cols)
	}
	var b bytes.Buffer
	_ = WriteTable(&b, entries, []string{"name", "shutdown", "log"})
	want := "NAME  SHUTDOWN  LOG\na     yes       yes\nb     -         -\n"
	if b.String() != want {
		t.Errorf("table:\n%s\nwant:\n%s", b.String(), want)
	}
	c, _ := ParseWhere("shutdown=yes")
	if !c.Matches(entries[0]) || c.Matches(entries[1]) {
		t.Error("--where shutdown=yes")
	}
}

func TestStrip(t *testing.T) {
	elems, entries, _, _ := parse(t)
	Strip(entries, "class")
	Strip(entries, "state/oper-state")
	Strip(entries, "nope/x")
	for _, e := range entries {
		if e.Child("class") != nil || e.Child("state") != nil {
			t.Errorf("%s: class or empty state left", e.Lookup("name"))
		}
	}
	if len(entries[0].Lookup("mac")) != 1 || len(elems[0].Children) != 2 {
		t.Errorf("stripped too much: %+v", entries[0].Children)
	}

	// A container keeps the leaves that were asked for.
	_, entries, _, _ = parse(t)
	entries[0].Child("state").Children = append(entries[0].Child("state").Children, &Elem{Name: "admin-state", Text: "unlocked"})
	Strip(entries[:1], "state/oper-state")
	if got := entries[0].Lookup("state/admin-state"); len(got) != 1 || entries[0].Lookup("state/oper-state") != nil {
		t.Errorf("state: %+v", entries[0].Child("state").Children)
	}
}
