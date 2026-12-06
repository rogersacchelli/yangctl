package nc

import (
	"encoding/xml"
	"strings"

	"nemith.io/netconf"
)

// RPCError is an <rpc-error> printed on one line with everything that helps
// find the problem: tag, message, error-path, bad element, app tag.
type RPCError struct {
	netconf.RPCError
	BadElement   string
	BadAttribute string
	BadNamespace string
}

// RPCErrors is every error of one reply.
type RPCErrors []RPCError

func newRPCErrors(errs netconf.RPCErrors) RPCErrors {
	out := make(RPCErrors, 0, len(errs))
	for _, e := range errs {
		re := RPCError{RPCError: e}
		if len(e.Info) > 0 {
			var info struct {
				BadElement   string `xml:"bad-element"`
				BadAttribute string `xml:"bad-attribute"`
				BadNamespace string `xml:"bad-namespace"`
			}
			if xml.Unmarshal([]byte("<i>"+string(e.Info)+"</i>"), &info) == nil {
				re.BadElement = strings.TrimSpace(info.BadElement)
				re.BadAttribute = strings.TrimSpace(info.BadAttribute)
				re.BadNamespace = strings.TrimSpace(info.BadNamespace)
			}
		}
		out = append(out, re)
	}
	return out
}

// Error renders e.g.
//
//	unknown-element: Unexpected element (path /hw:hardware-state/hw:foo, bad-element foo)
func (e RPCError) Error() string {
	msg := strings.Join(strings.Fields(e.Message), " ")
	if msg == "" {
		msg = string(e.Type) + " error"
	}
	var details []string
	add := func(label, v string) {
		if v = strings.Join(strings.Fields(v), " "); v != "" {
			details = append(details, label+" "+v)
		}
	}
	add("path", e.Path)
	add("bad-element", e.BadElement)
	add("bad-attribute", e.BadAttribute)
	add("bad-namespace", e.BadNamespace)
	add("app-tag", e.AppTag)
	s := string(e.Tag) + ": " + msg
	if len(details) > 0 {
		s += " (" + strings.Join(details, ", ") + ")"
	}
	return s
}

func (errs RPCErrors) Error() string {
	parts := make([]string, len(errs))
	for i, e := range errs {
		parts[i] = e.Error()
	}
	return strings.Join(parts, "; ")
}
