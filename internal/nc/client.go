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

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	"golang.org/x/term"
	"nemith.io/netconf"
	ncssh "nemith.io/netconf/transport/ssh"

	"yangctl/internal/config"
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
}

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
		Timeout:         p.Timeout,
	}
	tr, err := ncssh.Dial(ctx, "tcp", p.Addr(), cfg)
	if err != nil {
		return nil, fmt.Errorf("ssh %s: %w", p.Addr(), err)
	}
	sess, err := netconf.NewSession(tr, netconf.WithLogger(slog.New(slog.DiscardHandler)))
	if err != nil {
		_ = tr.Close()
		return nil, fmt.Errorf("netconf hello with %s: %w", p.Addr(), err)
	}
	return &Client{sess: sess, tr: tr}, nil
}

// Close ends the session.
func (c *Client) Close(ctx context.Context) error { return c.sess.Close(ctx) }

// Capabilities returns the server's hello capabilities.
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
func (c *Client) Call(ctx context.Context, op string) ([]byte, error) {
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
	var reply struct {
		netconf.RPCReply
		Inner []byte `xml:",innerxml"`
	}
	if err := xml.Unmarshal(raw, &reply); err != nil {
		return nil, fmt.Errorf("parsing rpc-reply: %w", err)
	}
	if errs := reply.RPCErrors.Filter(netconf.SevError); len(errs) > 0 {
		return nil, errs
	}
	return reply.Inner, nil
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
	pw := p.Password
	if pw == "" && p.KeyFile == "" && term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprintf(os.Stderr, "%s@%s's password: ", p.Username, p.Host)
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return nil, err
		}
		pw = string(b)
	}
	if pw != "" {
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
		return nil, errors.New("no credentials: set a password (credentials file or YANGCTL_PASSWORD) or key-file")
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
