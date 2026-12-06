// Package query turns schema paths into NETCONF filters and renders replies.
package query

import (
	"encoding/xml"
	"strings"

	"github.com/rogersacchelli/yangctl/internal/schema"
)

// Filter builds subtree filter content for a resolved path. Predicates
// become content-match nodes. With no selections the last node is the
// selection node (its whole subtree comes back); otherwise each selection
// (a chain below the last node, e.g. state/oper-state) becomes a selection
// node and only those come back, plus the list keys so entries stay
// identifiable. An empty chain returns "" (no filter: everything).
func Filter(chain []*schema.Node, segs []schema.Segment, selections ...[]*schema.Node) string {
	if len(chain) == 0 {
		return ""
	}
	var b strings.Builder
	for i, n := range chain {
		open(&b, n, i == 0 || n.Namespace != chain[i-1].Namespace)
		last := i == len(chain)-1
		if last && len(segs[i].Keys) == 0 && len(selections) == 0 {
			b.WriteString("/>")
			break
		}
		b.WriteString(">")
		matched := map[string]bool{}
		for _, kv := range segs[i].Keys {
			matched[kv.Name] = true
			b.WriteString("<" + kv.Name + ">")
			_ = xml.EscapeText(&b, []byte(kv.Value))
			b.WriteString("</" + kv.Name + ">")
		}
		if last && len(selections) > 0 {
			sel := &selTree{}
			// Keys first, so every returned entry carries them.
			for _, k := range n.Keys {
				if !matched[k] {
					if kn := child(n, k); kn != nil {
						sel.add([]*schema.Node{kn})
					}
				}
			}
			for _, s := range selections {
				sel.add(s)
			}
			sel.write(&b, n.Namespace)
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		if i == len(chain)-1 && len(segs[i].Keys) == 0 && len(selections) == 0 {
			continue // self-closed above
		}
		b.WriteString("</" + chain[i].Name + ">")
	}
	return b.String()
}

func open(b *strings.Builder, n *schema.Node, withNS bool) {
	b.WriteString("<" + n.Name)
	if withNS {
		b.WriteString(` xmlns="`)
		_ = xml.EscapeText(b, []byte(n.Namespace))
		b.WriteString(`"`)
	}
}

func child(n *schema.Node, name string) *schema.Node {
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// selTree merges selection chains that share a prefix, so state/oper-state
// and state/admin-state become one <state> with two selection nodes.
type selTree struct {
	node *schema.Node
	kids []*selTree
	all  bool // the whole node is selected: no narrower selection inside
}

func (t *selTree) add(chain []*schema.Node) {
	cur := t
	for i, n := range chain {
		var next *selTree
		for _, k := range cur.kids {
			if k.node == n {
				next = k
			}
		}
		if next == nil {
			next = &selTree{node: n}
			cur.kids = append(cur.kids, next)
		}
		if i == len(chain)-1 {
			next.all = true
		}
		cur = next
	}
}

func (t *selTree) write(b *strings.Builder, parentNS string) {
	for _, k := range t.kids {
		open(b, k.node, k.node.Namespace != parentNS)
		if k.all || len(k.kids) == 0 {
			b.WriteString("/>")
			continue
		}
		b.WriteString(">")
		k.write(b, k.node.Namespace)
		b.WriteString("</" + k.node.Name + ">")
	}
}
