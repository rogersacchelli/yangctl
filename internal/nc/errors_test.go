package nc

import (
	"encoding/xml"
	"testing"

	"nemith.io/netconf"
)

func TestRPCErrorFormat(t *testing.T) {
	raw := `<rpc-reply xmlns="urn:ietf:params:xml:ns:netconf:base:1.0">
<rpc-error>
  <error-type>application</error-type>
  <error-tag>unknown-element</error-tag>
  <error-severity>error</error-severity>
  <error-app-tag>x-app</error-app-tag>
  <error-path xmlns:hw="urn:hw">
    /hw:hardware-state/hw:foo
  </error-path>
  <error-message xml:lang="en">Unexpected
     element</error-message>
  <error-info><bad-element>foo</bad-element></error-info>
</rpc-error>
<rpc-error><error-type>protocol</error-type><error-tag>operation-failed</error-tag><error-severity>error</error-severity></rpc-error>
</rpc-reply>`
	var r netconf.RPCReply
	if err := xml.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	got := newRPCErrors(r.RPCErrors).Error()
	want := "unknown-element: Unexpected element (path /hw:hardware-state/hw:foo, bad-element foo, app-tag x-app); operation-failed: protocol error"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
