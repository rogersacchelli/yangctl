package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"
)

func setup(t *testing.T, cfg, creds string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("YANGCTL_HOME", home)
	for _, k := range []string{"USERNAME", "PASSWORD", "PORT", "KEY_FILE", "MODELS", "TIMEOUT", "NETCONF_BASE"} {
		t.Setenv("YANGCTL_"+k, "")
		os.Unsetenv("YANGCTL_" + k)
	}
	if cfg != "" {
		if err := os.WriteFile(filepath.Join(home, "config"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if creds != "" {
		if err := os.WriteFile(filepath.Join(home, "credentials"), []byte(creds), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func flags(args ...string) *pflag.FlagSet {
	fs := pflag.NewFlagSet("t", pflag.ContinueOnError)
	fs.Int(KeyPort, 0, "")
	fs.String(KeyUsername, "", "")
	fs.String(KeyPassword, "", "")
	fs.String(KeyKeyFile, "", "")
	fs.Duration(KeyTimeout, 0, "")
	fs.String(KeyNetconfBase, "", "")
	_ = fs.Parse(args)
	return fs
}

const cfg = `
profiles:
  olt1:
    host: 192.0.2.10
    port: 832
    username: admin
  nopass:
    host: 192.0.2.1
    username: admin
  nouser:
    host: 192.0.2.2
`

const creds = `
olt1:
  password: secret
nouser:
  password: x
"10.0.0.9":
  username: ops
  password: pw
`

func TestResolve(t *testing.T) {
	setup(t, cfg, creds)

	p, err := Resolve("olt1", flags())
	if err != nil {
		t.Fatal(err)
	}
	if p.Addr() != "192.0.2.10:832" || p.Username != "admin" || p.Password != "secret" {
		t.Errorf("olt1: %+v", p)
	}

	// Flags beat env beat files.
	t.Setenv("YANGCTL_USERNAME", "envuser")
	p, _ = Resolve("olt1", flags())
	if p.Username != "envuser" {
		t.Errorf("env should beat file: %q", p.Username)
	}
	p, _ = Resolve("olt1", flags("--username", "flaguser", "--port", "830"))
	if p.Username != "flaguser" || p.Port != 830 {
		t.Errorf("flags should win: %+v", p)
	}
	os.Unsetenv("YANGCTL_USERNAME")

	// A device keyed by IP in credentials only (dots in the key).
	p, err = Resolve("10.0.0.9", flags())
	if err != nil || p.Host != "10.0.0.9" || p.Username != "ops" || p.Port != 830 {
		t.Errorf("ip in credentials: %+v %v", p, err)
	}

	// Unknown endpoint with credentials on the command line.
	p, err = Resolve("192.0.2.50:2022", flags("--username", "u", "--password", "p"))
	if err != nil || p.Host != "192.0.2.50" || p.Port != 2022 {
		t.Errorf("endpoint: %+v %v", p, err)
	}
	p, err = Resolve("[2001:db8::1]:830", flags("--username", "u", "--password", "p"))
	if err != nil || p.Addr() != "[2001:db8::1]:830" {
		t.Errorf("ipv6 endpoint: %+v %v", p, err)
	}
}

func TestResolveErrors(t *testing.T) {
	setup(t, cfg, creds)
	for _, tc := range []struct {
		device string
		args   []string
		want   string
	}{
		{"", nil, "missing device"},
		{"lab9", nil, `device "lab9" is not in`},
		{"lab9", []string{"--username", "u"}, `device "lab9" is not in`},
		{"lab9", []string{"--password", "p"}, `device "lab9" is not in`},
		{"nopass", nil, `no password for device "nopass"`},
		{"nouser", nil, `no username for device "nouser"`},
		{"host:99999", []string{"--username", "u", "--password", "p"}, "bad port"},
	} {
		_, err := Resolve(tc.device, flags(tc.args...))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q %v: got %v, want %q", tc.device, tc.args, err, tc.want)
		}
	}
}

func TestDevices(t *testing.T) {
	setup(t, cfg, creds)
	if got := strings.Join(Devices(), " "); got != "10.0.0.9 nopass nouser olt1" {
		t.Errorf("devices: %s", got)
	}
}

func TestNetconfBaseAndTimeout(t *testing.T) {
	setup(t, `
profiles:
  hub:
    host: 192.0.2.1
    username: admin
    netconf-base: 1.0
  nt:
    host: 192.0.2.1
    username: admin
`, `
hub: {password: x}
nt: {password: x}
`)
	p, err := Resolve("hub", flags())
	if err != nil || p.NetconfBase != "1.0" {
		t.Fatalf("hub: %+v %v", p, err)
	}
	if p.Timeout != 0 || p.TimeoutOr(DefaultTimeout) != DefaultTimeout {
		t.Errorf("unset timeout: %v", p.Timeout)
	}
	if p, _ := Resolve("nt", flags()); p.NetconfBase != "" {
		t.Errorf("nt: %q", p.NetconfBase)
	}
	if p, _ := Resolve("nt", flags("--netconf-base", "1.0", "--timeout", "2m")); p.NetconfBase != "1.0" || p.TimeoutOr(time.Second) != 2*time.Minute {
		t.Errorf("flags: %+v", p)
	}
	t.Setenv("YANGCTL_NETCONF_BASE", "1.0")
	if p, _ := Resolve("nt", flags()); p.NetconfBase != "1.0" {
		t.Errorf("env: %q", p.NetconfBase)
	}
	t.Setenv("YANGCTL_NETCONF_BASE", "1.1")
	if p, _ := Resolve("hub", flags()); p.NetconfBase != "" {
		t.Errorf("1.1 means negotiate: %q", p.NetconfBase)
	}
	if _, err := Resolve("nt", flags("--netconf-base", "2")); err == nil || !strings.Contains(err.Error(), "netconf-base") {
		t.Errorf("bad value: %v", err)
	}
}
