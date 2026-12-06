// Package query turns schema paths into NETCONF filters and renders replies.
package query

import (
	"encoding/xml"
	"strings"

	"yangctl/internal/schema"
)

// Filter builds subtree filter content for a resolved path. Predicates
// become content-match nodes; the last node is the selection node.
// An empty chain returns "" (no filter: everything).
func Filter(chain []*schema.Node, segs []schema.Segment) string {
	var b strings.Builder
	var rec func(i int)
	rec = func(i int) {
		n := chain[i]
		b.WriteString("<" + n.Name)
		if i == 0 || n.Namespace != chain[i-1].Namespace {
			b.WriteString(` xmlns="`)
			_ = xml.EscapeText(&b, []byte(n.Namespace))
			b.WriteString(`"`)
		}
		last := i == len(chain)-1
		if last && len(segs[i].Keys) == 0 {
			b.WriteString("/>")
			return
		}
		b.WriteString(">")
		for _, kv := range segs[i].Keys {
			b.WriteString("<" + kv.Name + ">")
			_ = xml.EscapeText(&b, []byte(kv.Value))
			b.WriteString("</" + kv.Name + ">")
		}
		if !last {
			rec(i + 1)
		}
		b.WriteString("</" + n.Name + ">")
	}
	if len(chain) > 0 {
		rec(0)
	}
	return b.String()
}
