package cmd

import (
	"reflect"
	"testing"

	"github.com/rogersacchelli/yangctl/internal/schema"
)

func TestSelectionColumns(t *testing.T) {
	leaf := func(n string) *schema.Node { return &schema.Node{Name: n, Kind: schema.Leaf} }
	name, class, oper, admin := leaf("name"), leaf("class"), leaf("oper-state"), leaf("admin-state")
	state := &schema.Node{Name: "state", Kind: schema.Container, Children: []*schema.Node{admin, oper}}

	got := selectionColumns([]string{"name"},
		[]string{"name", "class", "/state/oper-state", "state", "class"},
		[][]*schema.Node{{name}, {class}, {state, oper}, {state}, {class}})
	want := []string{"name", "class", "state/oper-state", "state/admin-state"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestSelected(t *testing.T) {
	leaf := func(n string) *schema.Node { return &schema.Node{Name: n, Kind: schema.Leaf} }
	name, class, oper, admin := leaf("name"), leaf("class"), leaf("oper-state"), leaf("admin-state")
	state := &schema.Node{Name: "state", Kind: schema.Container, Children: []*schema.Node{admin, oper}}
	list := &schema.Node{Name: "component", Kind: schema.List, Keys: []string{"name"}}

	sels := [][]*schema.Node{{class}, {state, oper}}
	for _, tc := range []struct {
		sel  []*schema.Node
		want bool
	}{
		{[]*schema.Node{name}, true},          // key: always returned
		{[]*schema.Node{class}, true},         // selected itself
		{[]*schema.Node{state, oper}, true},   // selected itself
		{[]*schema.Node{state, admin}, false}, // sibling of a selected leaf
		{[]*schema.Node{state}, false},        // wider than the selection
	} {
		if got := selected(list, sels, tc.sel); got != tc.want {
			t.Errorf("%v: got %v, want %v", tc.sel[len(tc.sel)-1].Name, got, tc.want)
		}
	}
	if !selected(list, [][]*schema.Node{{state}}, []*schema.Node{state, admin}) {
		t.Error("inside a selected container: want true")
	}
}
