// Package nc is a thin read-only NETCONF-over-SSH client.
package nc

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	"nemith.io/netconf"
	ncssh "nemith.io/netconf/transport/ssh"

	"github.com/rogersacchelli/yangctl/internal/config"
)

// Well-known capability / namespace URIs.
const (
	NSBase       = "urn:ietf:params:xml:ns:netconf:base:1.0"
	NSMonitoring = "urn:ietf:params:xml:ns:yang:ietf-netconf-monitoring"
	NSYangLib    = "urn:ietf:params:xml:ns:yang:ietf-yang-library"
	NSNMDA       = "urn:ietf:params:xml:ns:yang:ietf-netconf-nmda"
)

// Client is an open NETCONF session.
type Client struct {
	sess *netconf.Session
	tr   *ncssh.Transport
	// ShowRPC, when set, receives every request and reply.
	ShowRPC io.Writer
	// Timeout bounds each RPC, from sending it to reading the whole reply.
	// On expiry the session is closed (a stalled reply cannot be resumed).
	Timeout time.Duration
	// OnBaseFallback, when set, is called once the device has closed the
	// session on its first chunked (NETCONF 1.1) RPC and the same RPC then
	// succeeded on a new session with base:1.0 framing.
	OnBaseFallback func()

	profile config.Profile // what Dial used, for the base:1.0 retry
	lost    error          // set once the session is gone; later calls fail fast
	replies int            // replies read on this session
	chunked bool           // base:1.1 (chunked framing) negotiated
}

// ErrSessionLost is wrapped by errors after which the session is unusable
// (connection closed, reply timed out). errors.Is(err, ErrSessionLost).
var ErrSessionLost = errors.New("NETCONF session lost")

type lostError struct{ err error }

func (e *lostError) Error() string   { return e.err.Error() }
func (e *lostError) Unwrap() []error { return []error{e.err, ErrSessionLost} }

// Dial opens an SSH connection and a NETCONF session to the profile's target.
// Host keys are trust-on-first-use, recorded in <yangctl home>/known_hosts.
func Dial(ctx context.Context, p *config.Profile) (*Client, error) {
	hk, err := hostKeyCallback()
	if err != nil {
		return nil, err
	}
	auth, err := authMethods(p)
	if err != nil {
		return nil, err
	}
	cfg := &ssh.ClientConfig{
		User:            p.Username,
		Auth:            auth,
		HostKeyCallback: hk,
		Timeout:         p.TimeoutOr(config.DefaultTimeout),
	}
	tr, err := ncssh.Dial(ctx, "tcp", p.Addr(), cfg)
	if err != nil {
		return nil, fmt.Errorf("ssh %s: %w", p.Addr(), err)
	}
	opts := []netconf.SessionOption{netconf.WithLogger(slog.New(slog.DiscardHandler))}
	if p.NetconfBase == "1.0" {
		// Advertise base:1.0 only: end-of-message framing instead of
		// chunked. Some devices drop the session on
		// the first chunked RPC.
		opts = append(opts, netconf.WithCapability(netconf.CapNetConf10))
	}
	sess, err := netconf.NewSession(tr, opts...)
	if err != nil {
		_ = tr.Close()
		return nil, fmt.Errorf("netconf hello with %s: %w", p.Addr(), err)
	}
	c := &Client{sess: sess, tr: tr, Timeout: p.TimeoutOr(config.DefaultTimeout), profile: *p}
	c.chunked = p.NetconfBase != "1.0" && c.HasCapability(netconf.CapNetConf11)
	return c, nil
}

// Close ends the session.
func (c *Client) Close(ctx context.Context) error { return c.sess.Close(ctx) }

// Abort drops the connection without a close-session, unblocking an RPC
// stuck reading its reply. The session is lost afterwards.
func (c *Client) Abort() {
	if c.lost == nil {
		c.lost = &lostError{errors.New("session aborted")}
	}
	_ = c.tr.Close()
}

// Capabilities returns the server's hello capabilities.
func (c *Client) lose(err error) error {
	c.lost = &lostError{err}
	return c.lost
}

// SessionID is the session id from the server's hello.
func (c *Client) SessionID() uint64 { return c.sess.SessionID() }

func (c *Client) Capabilities() []string {
	var out []string
	for s := range c.sess.ServerCaps().All() {
		out = append(out, s)
	}
	return out
}

// HasCapability reports whether any server capability starts with uri
// (ignoring any ?query part on the server side).
func (c *Client) HasCapability(uri string) bool {
	for s := range c.sess.ServerCaps().All() {
		if base, _, _ := strings.Cut(s, "?"); base == uri || s == uri {
			return true
		}
	}
	return false
}

// Call sends op (the XML inside <rpc>) and returns the inner XML of
// <rpc-reply>. rpc-errors of severity error are returned as an error.
//
// If the device closes a chunked (NETCONF 1.1) session on its first RPC, as
// some do, Call opens a new session advertising base:1.0 only and sends op
// again (every yangctl RPC is read-only, so this is safe); OnBaseFallback
// is called when that works.
func (c *Client) Call(ctx context.Context, op string) ([]byte, error) {
	if c.lost != nil {
		return nil, c.lost
	}
	raw, err := c.timedCall(ctx, op)
	if err != nil && c.lost == nil && ctx.Err() == nil && c.replies == 0 && c.chunked {
		raw, err = c.retryBase10(ctx, op, err)
	}
	if err != nil {
		if c.lost != nil || ctx.Err() != nil { // timed out, or interrupted (Ctrl-C)
			return nil, err
		}
		return nil, c.lose(err)
	}
	c.replies++
	var reply struct {
		netconf.RPCReply
		Inner []byte `xml:",innerxml"`
	}
	if err := xml.Unmarshal(raw, &reply); err != nil {
		return nil, fmt.Errorf("parsing rpc-reply: %w", err)
	}
	if errs := reply.RPCErrors.Filter(netconf.SevError); len(errs) > 0 {
		return nil, newRPCErrors(errs)
	}
	return reply.Inner, nil
}

// timedCall runs call under c.Timeout. On expiry the transport is closed
// and the session marked lost.
func (c *Client) timedCall(ctx context.Context, op string) ([]byte, error) {
	if c.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.Timeout)
		defer cancel()
		// Do honours ctx only until the reply starts; reading a reply that
		// stalls midway blocks on the transport, so close it on expiry.
		tr := c.tr
		done := make(chan struct{})
		exited := make(chan struct{})
		defer func() { close(done); <-exited }()
		go func() {
			defer close(exited)
			select {
			case <-ctx.Done():
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					_ = tr.Close()
				}
			case <-done:
			}
		}()
	}
	raw, err := c.call(ctx, op)
	// Checked even without an error: a reply cut short by closing the
	// transport can read as a clean EOF.
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, c.lose(fmt.Errorf("no reply within %s (raise --timeout for large replies)", c.Timeout))
	}
	return raw, err
}

// retryBase10 handles a session closed on its first chunked RPC: it opens a
// new session with base:1.0 framing and sends op again. first is the
// error from the chunked attempt.
func (c *Client) retryBase10(ctx context.Context, op string, first error) ([]byte, error) {
	// The old transport is closed by the netconf session's receive loop,
	// which ends when the device drops the connection; closing it here
	// too would race with that.
	p := c.profile
	p.NetconfBase = "1.0"
	dctx, cancel := context.WithTimeout(ctx, p.TimeoutOr(config.DefaultTimeout))
	n, err := Dial(dctx, &p)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("%w; the device closed the session on its first RPC, which some devices do with chunked framing (NETCONF 1.1), and reconnecting with NETCONF 1.0 failed: %v", first, err)
	}
	c.sess, c.tr, c.chunked, c.profile = n.sess, n.tr, false, p
	if c.ShowRPC != nil {
		fmt.Fprintf(c.ShowRPC, "-- device closed the chunked session; reconnected with NETCONF 1.0 (session-id %d)\n", c.SessionID())
	}
	raw, err := c.timedCall(ctx, op)
	if err != nil {
		if c.lost != nil || ctx.Err() != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w; the device closed the session on its first RPC with chunked (NETCONF 1.1) and with NETCONF 1.0 framing", first)
	}
	if c.OnBaseFallback != nil {
		c.OnBaseFallback()
	}
	return raw, nil
}

func (c *Client) call(ctx context.Context, op string) ([]byte, error) {
	rpc := c.sess.Prepare(netconf.NewRPC(op) /* string innerxml is sent verbatim */)
	if c.ShowRPC != nil {
		b, _ := xml.MarshalIndent(rpc, "", "  ")
		fmt.Fprintf(c.ShowRPC, "--> rpc\n%s\n", b)
	}
	msg, err := c.sess.Do(ctx, rpc)
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(msg)
	_ = msg.Close()
	if err != nil {
		return nil, fmt.Errorf("reading reply: %w", err)
	}
	if c.ShowRPC != nil {
		fmt.Fprintf(c.ShowRPC, "<-- rpc-reply\n%s\n", raw)
	}
	return raw, nil
}

// Get runs <get> with an optional subtree filter and returns the inner XML
// of <data>.
func (c *Client) Get(ctx context.Context, subtree string) ([]byte, error) {
	op := "<get/>"
	if subtree != "" {
		op = `<get><filter type="subtree">` + subtree + `</filter></get>`
	}
	inner, err := c.Call(ctx, op)
	if err != nil {
		return nil, err
	}
	return innerOf(inner, "data")
}

// Query is a read request.
type Query struct {
	Subtree      string // subtree filter content; "" = everything
	WithDefaults string // "", report-all, trim, explicit, report-all-tagged
}

const nsWithDefaults = "urn:ietf:params:xml:ns:yang:ietf-netconf-with-defaults"

// GetQ runs <get> and returns the inner XML of <data>.
func (c *Client) GetQ(ctx context.Context, q Query) ([]byte, error) {
	var b strings.Builder
	b.WriteString("<get>")
	if q.Subtree != "" {
		b.WriteString(`<filter type="subtree">` + q.Subtree + `</filter>`)
	}
	if q.WithDefaults != "" {
		b.WriteString(`<with-defaults xmlns="` + nsWithDefaults + `">` + q.WithDefaults + `</with-defaults>`)
	}
	b.WriteString("</get>")
	return c.data(ctx, b.String())
}

// GetConfig runs <get-config> on running and returns the inner XML of <data>.
func (c *Client) GetConfig(ctx context.Context, q Query) ([]byte, error) {
	var b strings.Builder
	b.WriteString("<get-config><source><running/></source>")
	if q.Subtree != "" {
		b.WriteString(`<filter type="subtree">` + q.Subtree + `</filter>`)
	}
	if q.WithDefaults != "" {
		b.WriteString(`<with-defaults xmlns="` + nsWithDefaults + `">` + q.WithDefaults + `</with-defaults>`)
	}
	b.WriteString("</get-config>")
	return c.data(ctx, b.String())
}

// GetData runs NMDA <get-data> (RFC 8526) on ds:<datastore> and returns the
// inner XML of <data>.
func (c *Client) GetData(ctx context.Context, datastore string, q Query) ([]byte, error) {
	var b strings.Builder
	b.WriteString(`<get-data xmlns="` + NSNMDA + `" xmlns:ds="urn:ietf:params:xml:ns:yang:ietf-datastores">`)
	b.WriteString(`<datastore>ds:` + datastore + `</datastore>`)
	if q.Subtree != "" {
		b.WriteString(`<subtree-filter>` + q.Subtree + `</subtree-filter>`)
	}
	if q.WithDefaults != "" {
		b.WriteString(`<with-defaults>` + q.WithDefaults + `</with-defaults>`)
	}
	b.WriteString("</get-data>")
	return c.data(ctx, b.String())
}

func (c *Client) data(ctx context.Context, op string) ([]byte, error) {
	inner, err := c.Call(ctx, op)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(inner)) == 0 || bytes.Contains(inner, []byte("<ok")) && !bytes.Contains(inner, []byte("<data")) {
		return nil, nil
	}
	return innerOf(inner, "data")
}

// GetSchema runs <get-schema> (RFC 6022) and returns the YANG text.
func (c *Client) GetSchema(ctx context.Context, identifier, version string) (string, error) {
	var b strings.Builder
	b.WriteString(`<get-schema xmlns="` + NSMonitoring + `"><identifier>`)
	_ = xml.EscapeText(&b, []byte(identifier))
	b.WriteString(`</identifier>`)
	if version != "" {
		b.WriteString(`<version>`)
		_ = xml.EscapeText(&b, []byte(version))
		b.WriteString(`</version>`)
	}
	b.WriteString(`<format>yang</format></get-schema>`)
	inner, err := c.Call(ctx, b.String())
	if err != nil {
		return "", err
	}
	var data struct {
		Text string `xml:",chardata"`
	}
	d, err := innerElement(inner, "data")
	if err != nil {
		return "", err
	}
	if err := xml.Unmarshal(d, &data); err != nil {
		return "", fmt.Errorf("decoding get-schema reply: %w", err)
	}
	if strings.TrimSpace(data.Text) == "" {
		return "", fmt.Errorf("get-schema %s: empty reply", identifier)
	}
	return data.Text, nil
}

// innerElement returns the first element with the given local name in a
// fragment, including its start and end tags.
func innerElement(fragment []byte, local string) ([]byte, error) {
	d := xml.NewDecoder(bytes.NewReader(fragment))
	for {
		start := d.InputOffset()
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("no <%s> in reply", local)
		}
		if err != nil {
			return nil, err
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == local {
			if err := d.Skip(); err != nil {
				return nil, err
			}
			return fragment[start:d.InputOffset()], nil
		}
	}
}

// innerOf returns the inner XML of the first element named local.
func innerOf(fragment []byte, local string) ([]byte, error) {
	el, err := innerElement(fragment, local)
	if err != nil {
		return nil, err
	}
	var v struct {
		Inner []byte `xml:",innerxml"`
	}
	if err := xml.Unmarshal(el, &v); err != nil {
		return nil, err
	}
	return v.Inner, nil
}

func authMethods(p *config.Profile) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod
	if p.KeyFile != "" {
		pem, err := os.ReadFile(p.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("reading key file: %w", err)
		}
		signer, err := ssh.ParsePrivateKey(pem)
		if err != nil {
			return nil, fmt.Errorf("parsing key file %s: %w", p.KeyFile, err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if pw := p.Password; pw != "" {
		methods = append(methods,
			ssh.Password(pw),
			// ConfD and others often only offer keyboard-interactive.
			ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
				ans := make([]string, len(qs))
				for i := range ans {
					ans[i] = pw
				}
				return ans, nil
			}))
	}
	if len(methods) == 0 {
		return nil, errors.New("no credentials: need a password or key file")
	}
	return methods, nil
}

// hostKeyCallback implements trust-on-first-use against
// <yangctl home>/known_hosts. A changed key is always an error.
func hostKeyCallback() (ssh.HostKeyCallback, error) {
	home, err := config.Home()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(home, "known_hosts")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	check, err := knownhosts.New(path)
	if err != nil {
		return nil, fmt.Errorf("loading %s: %w", path, err)
	}
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := check(hostname, remote, key)
		var ke *knownhosts.KeyError
		if errors.As(err, &ke) && len(ke.Want) == 0 {
			line := knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key)
			af, ferr := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
			if ferr != nil {
				return ferr
			}
			defer af.Close()
			if _, ferr := fmt.Fprintln(af, line); ferr != nil {
				return ferr
			}
			fmt.Fprintf(os.Stderr, "Added %s host key for %s to %s (fingerprint %s)\n",
				key.Type(), hostname, path, ssh.FingerprintSHA256(key))
			return nil
		}
		if errors.As(err, &ke) {
			return fmt.Errorf("host key for %s does not match %s; if the device was reinstalled, remove its line from that file: %w", hostname, path, err)
		}
		return err
	}, nil
}
