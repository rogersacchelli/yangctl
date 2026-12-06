package yanglib

import (
	"strings"
	"testing"
)

func TestParseYangLibrary(t *testing.T) {
	data := `<yang-library xmlns="urn:ietf:params:xml:ns:yang:ietf-yang-library">
  <module-set><name>complete</name>
    <module><name>ietf-hardware</name><revision>2018-03-13</revision>
      <namespace>urn:ietf:params:xml:ns:yang:ietf-hardware</namespace>
      <feature>entity-mib</feature>
      <deviation>nokia-ietf-hardware-common-dev</deviation></module>
    <module><name>nokia-ietf-hardware-common-dev</name><revision>2026-02-14</revision>
      <namespace>urn:x</namespace></module>
    <module><name>vendor</name><namespace>urn:v</namespace>
      <submodule><name>vendor-sub</name></submodule></module>
    <import-only-module><name>ietf-inet-types</name><revision>2013-07-15</revision>
      <namespace>urn:ietf:params:xml:ns:yang:ietf-inet-types</namespace></import-only-module>
  </module-set>
  <module-set><name>other</name>
    <module><name>ietf-inet-types</name><revision>2013-07-15</revision></module>
  </module-set>
  <content-id>42</content-id>
</yang-library>`
	lib, err := ParseYangLibrary([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if lib.ContentID != "42" || len(lib.Modules) != 4 {
		t.Fatalf("got %+v", lib)
	}
	hw := lib.Modules[0]
	if hw.Name != "ietf-hardware" || !hw.Implemented || hw.Deviations[0] != "nokia-ietf-hardware-common-dev" || hw.Features[0] != "entity-mib" {
		t.Errorf("hardware: %+v", hw)
	}
	inet := lib.Modules[1]
	if inet.Name != "ietf-inet-types" || !inet.Implemented {
		t.Errorf("import-only in one set, implemented in another should be implemented: %+v", inet)
	}
	if v := lib.Modules[3]; v.Name != "vendor" || v.Revision != "" || v.Submodules[0].Name != "vendor-sub" {
		t.Errorf("vendor: %+v", v)
	}
}

func TestParseModulesState(t *testing.T) {
	data := `<modules-state xmlns="urn:ietf:params:xml:ns:yang:ietf-yang-library">
  <module-set-id>abc</module-set-id>
  <module><name>ietf-interfaces</name><revision>2014-05-08</revision>
    <namespace>urn:ietf:params:xml:ns:yang:ietf-interfaces</namespace>
    <conformance-type>implement</conformance-type>
    <deviation><name>dev-mod</name><revision>2020-01-01</revision></deviation></module>
  <module><name>ietf-yang-types</name><revision>2013-07-15</revision>
    <conformance-type>import</conformance-type></module>
</modules-state>`
	lib, err := ParseModulesState([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if lib.ContentID != "abc" || len(lib.Modules) != 2 {
		t.Fatalf("got %+v", lib)
	}
	if m := lib.Modules[0]; !m.Implemented || m.Deviations[0] != "dev-mod" {
		t.Errorf("interfaces: %+v", m)
	}
	if lib.Modules[1].Implemented {
		t.Error("import conformance should not be implemented")
	}
}

func TestParseHello(t *testing.T) {
	lib := ParseHello([]string{
		"urn:ietf:params:netconf:base:1.1",
		"urn:ietf:params:xml:ns:yang:ietf-interfaces?module=ietf-interfaces&amp;revision=2014-05-08&amp;features=if-mib&amp;deviations=a,b",
		"urn:ietf:params:netconf:capability:yang-library:1.1?revision=2019-01-04&content-id=1",
	})
	if len(lib.Modules) != 1 {
		t.Fatalf("got %+v", lib.Modules)
	}
	m := lib.Modules[0]
	if m.Revision != "2014-05-08" || strings.Join(m.Deviations, ",") != "a,b" || m.Features[0] != "if-mib" {
		t.Errorf("%+v", m)
	}
}

func TestValidName(t *testing.T) {
	for _, bad := range []string{"", "../x", "a/b", "-x", "a b"} {
		if ValidName(bad) {
			t.Errorf("%q should be invalid", bad)
		}
	}
	if !ValidName("nokia-ietf-hardware-common-dev") {
		t.Error("valid name rejected")
	}
}
