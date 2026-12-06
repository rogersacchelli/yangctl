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
