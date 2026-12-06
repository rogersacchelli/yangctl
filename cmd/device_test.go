package cmd

import (
	"bytes"
	"strings"
	"testing"
)

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	device, profile = "", nil
	wireDevices(rootCmd)
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	rootCmd.SetArgs(args)
	err := rootCmd.Execute()
	return out.String(), err
}

func TestDeviceArgument(t *testing.T) {
	t.Setenv("YANGCTL_HOME", t.TempDir())
	for _, tc := range []struct {
		args []string
		err  string
	}{
		{[]string{"get"}, "missing device: yangctl get <device> <path> [leaf...]"},
		{[]string{"schema", "sync"}, "missing device: yangctl schema sync <device>"},
		{[]string{"configure"}, "missing device: yangctl configure <device>"},
		{[]string{"get", "lab9", "/a"}, `device "lab9" is not in`},
		{[]string{"get", "lab9"}, "requires at least 1 arg"},
		{[]string{"schema", "sync", "lab9", "extra"}, "unknown command"},
		{[]string{"schema", "tree", "10.0.0.1", "-u", "a", "--password", "b"}, `no schema index for device "10.0.0.1"`},
		{[]string{"configure", "list", "a", "b"}, "too many arguments"},
	} {
		_, err := run(t, tc.args...)
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%v: got %v, want %q", tc.args, err, tc.err)
		}
	}
	out, err := run(t, "configure", "list")
	if err != nil || !strings.Contains(out, "No devices") {
		t.Errorf("configure list: %q %v", out, err)
	}
	out, _ = run(t, "get", "--help")
	if !strings.Contains(out, "yangctl get <device> <path> [leaf...] [flags]") {
		t.Errorf("usage line:\n%s", out)
	}
}
