package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveKeepsOtherContent(t *testing.T) {
	setup(t, `# my devices
profiles:
  lab:  # the lab box
    host: 192.0.2.1
    username: admin
  olt1:
    host: 1.1.1.1
`, `lab:
  password: keep-me
`)
	pw := "no" // YAML would read a plain no as a boolean
	cfgPath, credsPath, err := Save("olt1", Settings{Host: "192.0.2.10", Port: 832, Username: "admin", Password: &pw})
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := os.ReadFile(cfgPath)
	for _, want := range []string{"# my devices", "# the lab box", "host: 192.0.2.10", "port: 832"} {
		if !strings.Contains(string(cfg), want) {
			t.Errorf("config lost %q:\n%s", want, cfg)
		}
	}
	if st, _ := os.Stat(credsPath); st.Mode().Perm() != 0o600 {
		t.Errorf("credentials mode %o", st.Mode().Perm())
	}

	p, err := Resolve("olt1", flags())
	if err != nil || p.Password != "no" || p.Port != 832 || p.Username != "admin" {
		t.Fatalf("olt1 after save: %+v %v", p, err)
	}
	if p, err := Resolve("lab", flags()); err != nil || p.Password != "keep-me" {
		t.Errorf("lab changed: %+v %v", p, err)
	}

	// A device keyed by IP, and removing a key with an empty value.
	pw2 := "pw"
	if _, _, err := Save("10.0.0.9", Settings{Username: "ops", Password: &pw2}); err != nil {
		t.Fatal(err)
	}
	if p, err := Resolve("10.0.0.9", flags()); err != nil || p.Host != "10.0.0.9" || p.Username != "ops" {
		t.Errorf("ip device: %+v %v", p, err)
	}
	if _, _, err := Save("olt1", Settings{Host: "192.0.2.10", Username: "admin"}); err != nil {
		t.Fatal(err)
	}
	if p, _ := Resolve("olt1", flags()); p.Port != 830 || p.Password != "no" {
		t.Errorf("port should fall back to 830 and the password stay: %+v", p)
	}

	// netconf-base is written so that it reads back as the string "1.0".
	if _, _, err := Save("olt1", Settings{Host: "192.0.2.10", Username: "admin", NetconfBase: "1.0"}); err != nil {
		t.Fatal(err)
	}
	if p, err := Resolve("olt1", flags()); err != nil || p.NetconfBase != "1.0" {
		t.Errorf("netconf-base after save: %+v %v", p, err)
	}
	if s, _, _, _ := Stored("olt1"); s.NetconfBase != "1.0" {
		t.Errorf("Stored: %+v", s)
	}
}

func TestSaveCreatesFiles(t *testing.T) {
	setup(t, "", "")
	pw := "secret"
	cfgPath, _, err := Save("new", Settings{Host: "h", Username: "u", Password: &pw})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(cfgPath) != "config" {
		t.Fatal(cfgPath)
	}
	if p, err := Resolve("new", flags()); err != nil || p.Host != "h" {
		t.Errorf("%+v %v", p, err)
	}
}

func TestSetNetconfBase(t *testing.T) {
	setup(t, `profiles:
  olt1-hub:  # drops chunked sessions
    host: 192.0.2.10
    port: 831
`, `olt1-hub:
  username: admin
  password: pw
`)
	path, ok, err := SetNetconfBase("olt1-hub", "1.0")
	if err != nil || !ok {
		t.Fatalf("SetNetconfBase: ok %v, %v", ok, err)
	}
	b, _ := os.ReadFile(path)
	for _, want := range []string{"# drops chunked sessions", "port: 831", `netconf-base: "1.0"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("config missing %q:\n%s", want, b)
		}
	}
	if strings.Contains(string(b), "admin") {
		t.Errorf("credentials copied into config:\n%s", b)
	}
	p, err := Resolve("olt1-hub", flags())
	if err != nil || p.NetconfBase != "1.0" || p.NetconfBaseExplicit {
		t.Fatalf("after save: %+v %v", p, err)
	}

	// Only in credentials: no profile to write to.
	if _, ok, err := SetNetconfBase("other", "1.0"); ok || err != nil {
		t.Errorf("device without a profile: ok %v, %v", ok, err)
	}
}

func TestNetconfBaseExplicit(t *testing.T) {
	setup(t, "profiles:\n  olt1:\n    host: 192.0.2.10\n", "olt1:\n  username: a\n  password: b\n")
	if p, _ := Resolve("olt1", flags("--netconf-base", "1.1")); !p.NetconfBaseExplicit {
		t.Error("flag not marked explicit")
	}
	t.Setenv("YANGCTL_NETCONF_BASE", "")
	if p, _ := Resolve("olt1", flags()); !p.NetconfBaseExplicit {
		t.Error("env not marked explicit")
	}
}
