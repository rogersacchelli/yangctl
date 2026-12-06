package schema

import (
	"testing"
)

const hw = `module hw {
  namespace "urn:hw"; prefix hw;
  revision 2020-01-01;
  container hardware {
    list component {
      key name;
      leaf name { type string; }
      leaf class { type string; }
      leaf serial-num { type string; config false; }
      leaf firmware-rev { type string; config false; }
      choice ch { case a { leaf in-case { type int32; } } }
    }
  }
  rpc reset { input { leaf x { type string; } } }
  notification boom { leaf y { type string; } }
}`

const dev = `module hw-dev {
  namespace "urn:hw-dev"; prefix hwd;
  import hw { prefix hw; }
  revision 2026-02-14;
  deviation /hw:hardware/hw:component/hw:firmware-rev { deviate not-supported; }
}`

const aug = `module hw-aug {
  namespace "urn:hw-aug"; prefix hwa;
  import hw { prefix hw; }
  augment /hw:hardware/hw:component { leaf temperature { type int32; units celsius; config false; } }
}`

func find(ns []*Node, name string) *Node {
	for _, n := range ns {
		if n.Name == name {
			return n
		}
	}
	return nil
}

func TestBuild(t *testing.T) {
	ix := Build([]Source{
		{Key: "hw@2020-01-01", Name: "hw", Implemented: true, Content: hw},
		{Key: "hw-dev@2026-02-14", Name: "hw-dev", Implemented: true, Content: dev},
		{Key: "hw-aug@x", Name: "hw-aug", Implemented: true, Content: aug},
	}, "fp")
	if len(ix.Warnings) > 0 {
		t.Fatalf("warnings: %v", ix.Warnings)
	}
	if len(ix.Roots) != 1 || ix.Roots[0].Name != "hardware" {
		t.Fatalf("roots: %+v (rpc/notification must not be data roots)", ix.Roots)
	}
	comp := find(ix.Roots[0].Children, "component")
	if comp == nil || comp.Kind != List || len(comp.Keys) != 1 || comp.Keys[0] != "name" {
		t.Fatalf("component: %+v", comp)
	}
	if find(comp.Children, "firmware-rev") != nil {
		t.Error("deviate not-supported node still present")
	}
	if n := find(comp.Children, "serial-num"); n == nil || n.Config {
		t.Errorf("serial-num should exist and be state: %+v", n)
	}
	if find(comp.Children, "in-case") == nil {
		t.Error("choice/case should be flattened")
	}
	tmp := find(comp.Children, "temperature")
	if tmp == nil || tmp.Module != "hw-aug" || tmp.Namespace != "urn:hw-aug" || tmp.Units != "celsius" {
		t.Errorf("augmented leaf: %+v", tmp)
	}
	if comp.Module != "hw" || comp.Prefix != "hw" {
		t.Errorf("component module: %+v", comp)
	}
}

func TestBuildBadModuleIsWarning(t *testing.T) {
	ix := Build([]Source{
		{Key: "hw@2020-01-01", Name: "hw", Implemented: true, Content: hw},
		{Key: "broken@1", Name: "broken", Implemented: true, Content: "module broken {"},
	}, "fp")
	if len(ix.Warnings) == 0 {
		t.Error("expected a warning for the broken module")
	}
	if len(ix.Roots) != 1 {
		t.Errorf("good module should still be indexed: %+v", ix.Roots)
	}
}
