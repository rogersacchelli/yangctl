package nc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/rogersacchelli/yangctl/internal/config"
)

// closingServer offers base:1.0 and 1.1 and closes the channel when the
// first RPC arrives, as the SR OS IHUB does with chunked framing. It sends
// the client's hello on hellos so the test can see what was advertised.
func closingServer(t *testing.T, hellos chan<- string) string {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					ch, creqs, _ := newCh.Accept()
					go func() {
						for r := range creqs {
							r.Reply(r.Type == "subsystem", nil)
						}
					}()
					io.WriteString(ch, `<hello xmlns="urn:ietf:params:xml:ns:netconf:base:1.0"><capabilities><capability>urn:ietf:params:netconf:base:1.0</capability><capability>urn:ietf:params:netconf:base:1.1</capability></capabilities><session-id>7</session-id></hello>]]>]]>`)
					buf := make([]byte, 8192)
					seen := ""
					for {
						n, err := ch.Read(buf)
						if err != nil {
							return
						}
						seen += string(buf[:n])
						hello, rest, ok := strings.Cut(seen, "]]>]]>")
						if !ok {
							continue
						}
						if hellos != nil {
							hellos <- hello
							hellos = nil
						}
						if strings.Contains(rest, "<rpc") {
							ch.Close()
							return
						}
					}
				}
			}()
		}
	}()
	return ln.Addr().String()
}

func dialTest(t *testing.T, addr, base string) *Client {
	t.Helper()
	t.Setenv("YANGCTL_HOME", t.TempDir())
	host, port, _ := net.SplitHostPort(addr)
	p := &config.Profile{Host: host, Username: "u", Password: "p", NetconfBase: base}
	p.Port, _ = strconv.Atoi(port)
	c, err := Dial(context.Background(), p)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return c
}

func TestSessionLostOnFirstRPC(t *testing.T) {
	c := dialTest(t, closingServer(t, nil), "")
	_, err := c.GetQ(context.Background(), Query{})
	if !errors.Is(err, ErrSessionLost) {
		t.Fatalf("want ErrSessionLost, got %v", err)
	}
	if !strings.Contains(err.Error(), "--netconf-base 1.0") {
		t.Errorf("no netconf-base hint for a chunked session: %v", err)
	}
	// Later calls fail at once with the same error, sending nothing.
	_, err2 := c.GetQ(context.Background(), Query{})
	if !errors.Is(err2, ErrSessionLost) || err2.Error() != err.Error() {
		t.Errorf("second call: %v", err2)
	}
}

func TestNetconfBase10(t *testing.T) {
	hellos := make(chan string, 1)
	c := dialTest(t, closingServer(t, hellos), "1.0")
	if h := <-hellos; strings.Contains(h, "base:1.1") || !strings.Contains(h, "base:1.0") {
		t.Errorf("client hello with netconf-base 1.0:\n%s", h)
	}
	_, err := c.GetQ(context.Background(), Query{})
	if !errors.Is(err, ErrSessionLost) || strings.Contains(err.Error(), "--netconf-base") {
		t.Errorf("with base 1.0 forced there is no framing hint to give: %v", err)
	}
}
