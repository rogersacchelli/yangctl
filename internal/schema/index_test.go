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

// goyang fails to load a module with two augments under one uses; it must
// still load (without those augments) and deviations must still be applied.
const twoAugUses = `module rt4 {
  namespace "urn:rt4"; prefix rt4;
  import hw { prefix hw; }
  grouping nh { container next-hop { leaf a { type string; } leaf b { type string; } } }
  augment /hw:hardware {
    container route {
      uses nh {
        augment "next-hop" { leaf first { type string; } }
        augment "next-hop" { leaf second { type string; } }
      }
    }
  }
}`

func TestBuildUsesWithTwoAugments(t *testing.T) {
	ix := Build([]Source{
		{Key: "hw@2020-01-01", Name: "hw", Implemented: true, Content: hw},
		{Key: "hw-dev@2026-02-14", Name: "hw-dev", Implemented: true, Content: dev},
		{Key: "rt4@1", Name: "rt4", Implemented: true, Content: twoAugUses},
	}, "fp")
	route := find(ix.Roots[0].Children, "route")
	if route == nil {
		t.Fatalf("rt4 augment missing; warnings: %v", ix.Warnings)
	}
	if nh := find(route.Children, "next-hop"); nh == nil || len(nh.Children) != 2 {
		t.Errorf("next-hop should have the grouping's leaves: %+v", nh)
	}
	comp := find(ix.Roots[0].Children, "component")
	if find(comp.Children, "firmware-rev") != nil {
		t.Error("deviation not applied")
	}
	if len(ix.Warnings) != 1 {
		t.Errorf("want one warning about the dropped augments, got %v", ix.Warnings)
	}
}

// A module importing something unavailable must not stop deviations.
func TestBuildUnresolvedImportKeepsDeviations(t *testing.T) {
	orphan := `module orphan { namespace "urn:o"; prefix o; import gone { prefix g; } container o { leaf x { type string; } } }`
	user := `module user { namespace "urn:u"; prefix u; import orphan { prefix o; } container u { leaf y { type string; } } }`
	ix := Build([]Source{
		{Key: "hw@2020-01-01", Name: "hw", Implemented: true, Content: hw},
		{Key: "hw-dev@2026-02-14", Name: "hw-dev", Implemented: true, Content: dev},
		{Key: "orphan@1", Name: "orphan", Implemented: true, Content: orphan},
		{Key: "user@1", Name: "user", Implemented: true, Content: user},
	}, "fp")
	if len(ix.Roots) != 1 || ix.Roots[0].Name != "hardware" {
		t.Fatalf("roots: %+v; warnings %v", ix.Roots, ix.Warnings)
	}
	comp := find(ix.Roots[0].Children, "component")
	if find(comp.Children, "firmware-rev") != nil {
		t.Error("deviation not applied")
	}
	last := ix.Warnings[len(ix.Warnings)-1]
	if last != "left out 2 modules whose imports could not be resolved: orphan, user" {
		t.Errorf("warning: %q", last)
	}
}

// An entry-level error (unknown type) in one module makes goyang's Process
// return before augments and deviations; they must still be applied.
func TestBuildBrokenTypeKeepsAugmentsAndDeviations(t *testing.T) {
	broken := `module broken { namespace "urn:b"; prefix b; container b { leaf x { type nope; } leaf ok { type string; } } }`
	ix := Build([]Source{
		{Key: "hw@2020-01-01", Name: "hw", Implemented: true, Content: hw},
		{Key: "hw-dev@2026-02-14", Name: "hw-dev", Implemented: true, Content: dev},
		{Key: "hw-aug@x", Name: "hw-aug", Implemented: true, Content: aug},
		{Key: "broken@1", Name: "broken", Implemented: true, Content: broken},
	}, "fp")
	hwRoot := find(ix.Roots, "hardware")
	if hwRoot == nil {
		t.Fatalf("roots %+v", ix.Roots)
	}
	comp := find(hwRoot.Children, "component")
	if find(comp.Children, "firmware-rev") != nil {
		t.Error("deviation not applied")
	}
	if find(comp.Children, "temperature") == nil {
		t.Error("augment not applied")
	}
	if b := find(ix.Roots, "b"); b == nil || find(b.Children, "ok") == nil {
		t.Errorf("rest of the broken module should be indexed: %+v", b)
	}
	if len(ix.Warnings) == 0 {
		t.Error("expected a warning for the unknown type")
	}
}
