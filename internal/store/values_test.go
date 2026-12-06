package store

import (
	"reflect"
	"testing"
)

func TestValues(t *testing.T) {
	st, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if v, err := st.LoadValues("dev"); err != nil || len(v) != 0 {
		t.Fatalf("empty: %v %v", v, err)
	}
	k := "/interfaces/interface/name"
	if err := st.AddValues("dev", Values{k: {"a", "b", "a"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddValues("dev", Values{k: {"c", "b"}, "/x/y": {"1"}}); err != nil {
		t.Fatal(err)
	}
	v, err := st.LoadValues("dev")
	if err != nil {
		t.Fatal(err)
	}
	// Newest first, each value once.
	if want := []string{"c", "b", "a"}; !reflect.DeepEqual(v[k], want) || len(v["/x/y"]) != 1 {
		t.Errorf("got %v", v)
	}

	many := make([]string, MaxValuesPerKey+10)
	for i := range many {
		many[i] = string(rune('a'+i%26)) + string(rune('0'+i/26%10)) + string(rune('0'+i/260))
	}
	if err := st.AddValues("dev", Values{k: many}); err != nil {
		t.Fatal(err)
	}
	if v, _ := st.LoadValues("dev"); len(v[k]) != MaxValuesPerKey {
		t.Errorf("kept %d values, want %d", len(v[k]), MaxValuesPerKey)
	}
}
