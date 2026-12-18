package nc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/rogersacchelli/yangctl/internal/config"
)

// closingServer offers base:1.0 and 1.1 and closes the channel when the
// first RPC arrives, as some devices do with chunked framing. With
// chunkedOnly it does so only when the client advertised base:1.1, and
// answers RPCs on base:1.0 sessions with empty data. It sends each
// client hello on hellos (if not full) so the test can see what was
// advertised.
func closingServer(t *testing.T, hellos chan<- string, chunkedOnly bool) string {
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
					seen, hello, gotHello := "", "", false
					for {
						n, err := ch.Read(buf)
						if err != nil {
							return
						}
						seen += string(buf[:n])
						if !gotHello {
							h, rest, ok := strings.Cut(seen, "]]>]]>")
							if !ok {
								continue
							}
							hello, seen, gotHello = h, rest, true
							if hellos != nil {
								select {
								case hellos <- hello:
								default:
								}
							}
						}
						if !strings.Contains(seen, "<rpc") {
							continue
						}
						if !chunkedOnly || strings.Contains(hello, "base:1.1") {
							ch.Close()
							return
						}
						for {
							msg, rest, ok := strings.Cut(seen, "]]>]]>")
							if !ok {
								break
							}
							seen = rest
							id := msgID.FindStringSubmatch(msg)
							if id == nil {
								continue
							}
							io.WriteString(ch, `<rpc-reply xmlns="urn:ietf:params:xml:ns:netconf:base:1.0" message-id="`+id[1]+`"><data/></rpc-reply>]]>]]>`)
						}
					}
				}
			}()
		}
	}()
	return ln.Addr().String()
}

var msgID = regexp.MustCompile(`message-id="([^"]*)"`)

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
	c := dialTest(t, closingServer(t, nil, false), "")
	c.OnBaseFallback = func() { t.Error("OnBaseFallback called though the 1.0 retry failed too") }
	_, err := c.GetQ(context.Background(), Query{})
	if !errors.Is(err, ErrSessionLost) {
		t.Fatalf("want ErrSessionLost, got %v", err)
	}
	if !strings.Contains(err.Error(), "with NETCONF 1.0 framing") {
		t.Errorf("error does not say the 1.0 retry failed too: %v", err)
	}
	// Later calls fail at once with the same error, sending nothing.
	_, err2 := c.GetQ(context.Background(), Query{})
	if !errors.Is(err2, ErrSessionLost) || err2.Error() != err.Error() {
		t.Errorf("second call: %v", err2)
	}
}

func TestNetconfBase10(t *testing.T) {
	hellos := make(chan string, 1)
	c := dialTest(t, closingServer(t, hellos, false), "1.0")
	if h := <-hellos; strings.Contains(h, "base:1.1") || !strings.Contains(h, "base:1.0") {
		t.Errorf("client hello with netconf-base 1.0:\n%s", h)
	}
	_, err := c.GetQ(context.Background(), Query{})
	if !errors.Is(err, ErrSessionLost) || strings.Contains(err.Error(), "--netconf-base") {
		t.Errorf("with base 1.0 forced there is no framing hint to give: %v", err)
	}
}

func TestBaseFallback(t *testing.T) {
	hellos := make(chan string, 2)
	c := dialTest(t, closingServer(t, hellos, true), "")
	fallbacks := 0
	c.OnBaseFallback = func() { fallbacks++ }
	for i := range 2 {
		if _, err := c.GetQ(context.Background(), Query{}); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if fallbacks != 1 {
		t.Errorf("OnBaseFallback called %d times, want 1", fallbacks)
	}
	if h := <-hellos; !strings.Contains(h, "base:1.1") {
		t.Errorf("first hello should offer 1.1:\n%s", h)
	}
	if h := <-hellos; strings.Contains(h, "base:1.1") {
		t.Errorf("retry hello should offer 1.0 only:\n%s", h)
	}
	if c.profile.NetconfBase != "1.0" || c.chunked {
		t.Errorf("client after fallback: base %q chunked %v", c.profile.NetconfBase, c.chunked)
	}
}
