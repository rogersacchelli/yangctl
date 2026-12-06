package cmd

import (
	"reflect"
	"testing"
)

func TestSplitDevice(t *testing.T) {
	for _, tc := range []struct {
		args []string
		dev  string
		rest []string
	}{
		{[]string{"fx", "get", "/a"}, "fx", []string{"get", "/a"}},
		{[]string{"--show-rpc", "fx", "get"}, "fx", []string{"--show-rpc", "get"}},
		{[]string{"--port", "832", "10.0.0.1", "schema", "sync"}, "10.0.0.1", []string{"--port", "832", "schema", "sync"}},
		{[]string{"-u", "admin", "fx", "get"}, "fx", []string{"-u", "admin", "get"}},
		{[]string{"--port=832", "fx", "get"}, "fx", []string{"--port=832", "get"}},
		{[]string{"get", "/a"}, "", []string{"get", "/a"}},
		{[]string{"help", "get"}, "", []string{"help", "get"}},
		{[]string{"completion", "bash"}, "", []string{"completion", "bash"}},
		{[]string{"--help"}, "", []string{"--help"}},
	} {
		dev, rest, _ := splitDevice(tc.args)
		if dev != tc.dev || !reflect.DeepEqual(rest, tc.rest) {
			t.Errorf("%v: got %q %v, want %q %v", tc.args, dev, rest, tc.dev, tc.rest)
		}
	}
}
