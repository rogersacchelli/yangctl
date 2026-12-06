package schema

import (
	"strings"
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
// still load, with both augments applied, and deviations must still apply.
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
	nh := find(route.Children, "next-hop")
	if nh == nil || len(nh.Children) != 4 || find(nh.Children, "first") == nil || find(nh.Children, "second") == nil {
		t.Errorf("next-hop should have the grouping's leaves and both augments: %+v", nh)
	}
	comp := find(ix.Roots[0].Children, "component")
	if find(comp.Children, "firmware-rev") != nil {
		t.Error("deviation not applied")
	}
	if len(ix.Warnings) != 0 {
		t.Errorf("warnings: %v", ix.Warnings)
	}
}

// An augment inside uses adds its nodes like a top-level augment would
// (the reproducer from issue #11).
const augInUses = `module augment-in-uses {
  yang-version 1.1;
  namespace "urn:yangctl:test:augment-in-uses";
  prefix aiu;
  revision 2026-12-06;
  feature fast;
  grouping entry-state {
    container counters {
      leaf packets { type uint64; }
      choice mode { case a { leaf in-a { type string; } } }
    }
  }
  grouping backup-counters {
    leaf packets-backup { type uint64; }
  }
  container broken {
    config false;
    uses entry-state {
      augment "counters" {
        when "../packets > 0";
        if-feature fast;
        description "with { braces } and a // in a string; and an escaped \" quote";
        uses backup-counters;
      }
      augment "aiu:counters/aiu:mode" {
        case b { if-feature fast; leaf in-b { type string; } }
      }
      augment "counters/packets" { if-feature fast; } // adds no nodes
    }
  }
  container control {
    config false;
    uses entry-state;
  }
  augment "/aiu:control/aiu:counters" {
    uses backup-counters;
  }
}`

// A grouping with an augment inside uses, defined in one module and used in
// another: the added nodes take the namespace of the module using it.
const ext = `module ext {
  namespace "urn:ext"; prefix ext;
  import augment-in-uses { prefix aiu; }
  grouping wrapped {
    container w {
      uses aiu:entry-state {
        augment "counters" { leaf extra { type string; } }
      }
    }
  }
}`

const user = `module user {
  namespace "urn:user"; prefix u;
  import ext { prefix ext; }
  container top { uses ext:wrapped; }
}`

func TestBuildAugmentInUses(t *testing.T) {
	ix := Build([]Source{
		{Key: "augment-in-uses@2026-12-06", Name: "augment-in-uses", Implemented: true, Content: augInUses},
		{Key: "ext@1", Name: "ext", Content: ext},
		{Key: "user@1", Name: "user", Implemented: true, Content: user},
	}, "fp")
	if len(ix.Warnings) > 0 {
		t.Fatalf("warnings: %v", ix.Warnings)
	}
	names := func(n *Node) string {
		var s []string
		for _, c := range n.Children {
			s = append(s, c.Name)
		}
		return strings.Join(s, ",")
	}
	for _, root := range []string{"broken", "control"} {
		r := find(ix.Roots, root)
		if r == nil {
			t.Fatalf("no /%s", root)
		}
		c := find(r.Children, "counters")
		want := "in-a,packets,packets-backup"
		if root == "broken" {
			want = "in-a,in-b,packets,packets-backup"
		}
		if got := names(c); got != want {
			t.Errorf("/%s/counters: %s, want %s", root, got, want)
		}
		if pb := find(c.Children, "packets-backup"); pb.Config || pb.Namespace != "urn:yangctl:test:augment-in-uses" || pb.BaseType != "uint64" {
			t.Errorf("/%s/counters/packets-backup: %+v", root, pb)
		}
	}
	top := find(ix.Roots, "top")
	if top == nil {
		t.Fatal("no /top")
	}
	c := find(find(top.Children, "w").Children, "counters")
	extra := find(c.Children, "extra")
	if extra == nil || extra.Namespace != "urn:user" || !extra.Config {
		t.Errorf("/top/w/counters/extra: %+v (children %s)", extra, names(c))
	}
	for _, r := range ix.Roots {
		if strings.HasPrefix(r.Name, usesAugmentGrouping) {
			t.Errorf("generated grouping leaked into the tree: %s", r.Name)
		}
	}
}

func TestBuildAugmentInUsesTargetMissing(t *testing.T) {
	ix := Build([]Source{{Key: "m@1", Name: "m", Implemented: true, Content: `module m {
  namespace "urn:m"; prefix m;
  grouping g { container c; }
  container top { uses g { augment "nope" { leaf x { type string; } } } }
}`}}, "fp")
	if len(ix.Warnings) != 1 || !strings.Contains(ix.Warnings[0], `m@1.yang:4:19: augment "nope" in uses g: target not found`) {
		t.Errorf("warnings: %v", ix.Warnings)
	}
}

// An augment whose target a deviation removed has nothing to add to: no
// warning.
func TestBuildAugmentInUsesTargetDeviated(t *testing.T) {
	ix := Build([]Source{
		{Key: "augment-in-uses@2026-12-06", Name: "augment-in-uses", Implemented: true, Content: augInUses},
		{Key: "d@1", Name: "d", Implemented: true, Content: `module d {
  namespace "urn:d"; prefix d;
  import augment-in-uses { prefix aiu; }
  deviation /aiu:broken/aiu:counters { deviate not-supported; }
}`},
	}, "fp")
	if len(ix.Warnings) > 0 {
		t.Errorf("warnings: %v", ix.Warnings)
	}
	if b := find(ix.Roots, "broken"); b == nil || len(b.Children) != 0 {
		t.Errorf("/broken: %+v", b)
	}
}

// The text blanked out of a module keeps line numbers, so goyang's own
// warnings still point at the right line.
func TestPrepareKeepsLines(t *testing.T) {
	p, _, err := prepare(Source{Key: "m@1", Name: "m", Content: "module m {\n  namespace urn:m; prefix m;\n  grouping g { container c; }\n  container top {\n    uses g {\n      augment c {\n        leaf x { type string; }\n      }\n    }\n  }\n  leaf bad { type nope; }\n}\n"})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(p.Content, "\n")
	if len(lines) < 11 || strings.TrimSpace(lines[10]) != "leaf bad { type nope; }" || strings.TrimSpace(lines[5]) != "" {
		t.Errorf("content:\n%s", p.Content)
	}
	if len(p.augs) != 1 || p.augs[0].uses != "m@1.yang:5:5" || p.augs[0].path != "c" {
		t.Errorf("augs: %+v", p.augs)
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

const acl = `module acl {
  namespace "urn:acl"; prefix acl;
  identity LOG_ACTION;
  identity LOG_NONE { base LOG_ACTION; }
  container actions {
    container config {
      leaf log-action { type identityref { base LOG_ACTION; } default LOG_NONE; }
      leaf mode { type string; default fast; }
      leaf level { type string; default high; }
    }
    container state {
      config false;
      leaf log-action { type identityref { base LOG_ACTION; } default LOG_NONE; }
    }
  }
}`

// Issue #12: one warning per failed deviate delete of a default, with the
// deviation's line, the target and both values.
const aclDev = `module acl-dev {
  namespace "urn:acl-dev"; prefix ad;
  import acl { prefix oc-acl; }
  deviation /oc-acl:actions/oc-acl:config/oc-acl:log-action {
    deviate delete { default oc-acl:LOG_NONE; }
  }
  deviation /oc-acl:actions/oc-acl:state/oc-acl:log-action {
    deviate delete { default oc-acl:LOG_NONE; }
  }
  deviation /oc-acl:actions/oc-acl:config/oc-acl:mode {
    deviate delete { default slow; }
  }
  deviation /oc-acl:actions/oc-acl:config/oc-acl:level {
    deviate delete { default high; }
  }
}`

func TestBuildDeviateDeleteDefault(t *testing.T) {
	ix := Build([]Source{
		{Key: "acl@1", Name: "acl", Implemented: true, Content: acl},
		{Key: "acl-dev@1", Name: "acl-dev", Implemented: true, Content: aclDev},
	}, "fp")
	want := []string{
		`acl-dev@1.yang:4:3: deviate delete default "oc-acl:LOG_NONE" is written differently from target default "LOG_NONE" at /actions/config/log-action (the same identity); default deleted`,
		`acl-dev@1.yang:7:3: deviate delete default "oc-acl:LOG_NONE" is written differently from target default "LOG_NONE" at /actions/state/log-action (the same identity); default deleted`,
		`acl-dev@1.yang:10:3: deviate delete default "slow" does not match target default "fast" at /actions/config/mode; default kept`,
	}
	if len(ix.Warnings) != len(want) {
		t.Fatalf("warnings: %q", ix.Warnings)
	}
	for i, w := range want {
		if !strings.HasPrefix(ix.Warnings[i], w) {
			t.Errorf("warning %d:\n got %s\nwant %s", i, ix.Warnings[i], w)
		}
	}
	cfg := find(find(ix.Roots[0].Children, "config").Children, "log-action")
	st := find(find(ix.Roots[0].Children, "state").Children, "log-action")
	mode := find(find(ix.Roots[0].Children, "config").Children, "mode")
	level := find(find(ix.Roots[0].Children, "config").Children, "level")
	if len(cfg.Default) != 0 || len(st.Default) != 0 || len(level.Default) != 0 || len(mode.Default) != 1 {
		t.Errorf("defaults: config %v state %v level %v mode %v", cfg.Default, st.Default, level.Default, mode.Default)
	}
}
