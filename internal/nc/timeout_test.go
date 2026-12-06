package nc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/rogersacchelli/yangctl/internal/config"
)

// stallServer is a NETCONF-over-SSH server that sends its hello and then
// never answers an RPC. With partial=true it speaks base:1.1 (chunked
// framing, as many devices do) and sends part of a chunk, then stalls: the
// reply has started, so only closing the transport unblocks the reader.
func stallServer(t *testing.T, partial bool, sent chan<- struct{}) string {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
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
				for nc := range chans {
					ch, creqs, _ := nc.Accept()
					go func() {
						for r := range creqs {
							r.Reply(r.Type == "subsystem", nil)
						}
					}()
					base := "urn:ietf:params:netconf:base:1.0"
					if partial {
						base = "urn:ietf:params:netconf:base:1.1"
					}
					io.WriteString(ch, `<hello xmlns="urn:ietf:params:xml:ns:netconf:base:1.0"><capabilities><capability>`+base+`</capability></capabilities><session-id>1</session-id></hello>]]>]]>`)
					buf := make([]byte, 4096)
					seen := ""
					for {
						n, err := ch.Read(buf)
						if err != nil {
							return
						}
						seen += string(buf[:n])
						if partial && strings.Contains(seen, "\n##\n") { // the rpc's end-of-chunks
							io.WriteString(ch, "\n#500\n"+`<rpc-reply xmlns="urn:ietf:params:xml:ns:netconf:base:1.0" message-id="1"><data>`)
							partial = false
							close(sent)
						}
					}
				}
			}()
		}
	}()
	return ln.Addr().String()
}

func TestCallTimeout(t *testing.T) {
	for _, partial := range []bool{false, true} {
		t.Setenv("YANGCTL_HOME", t.TempDir())
		sent := make(chan struct{})
		host, port, _ := net.SplitHostPort(stallServer(t, partial, sent))
		var p config.Profile
		p.Host, p.Username, p.Password, p.Timeout = host, "u", "p", 300*time.Millisecond
		p.Port, _ = strconv.Atoi(port)

		c, err := Dial(context.Background(), &p)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		start := time.Now()
		_, err = c.GetQ(context.Background(), Query{})
		if err == nil || !strings.Contains(err.Error(), "no reply within 300ms") {
			t.Errorf("partial=%v: got %v", partial, err)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("partial=%v: took %s", partial, d)
		}
		if partial {
			select {
			case <-sent:
			default:
				t.Error("server never sent the partial reply: the stalled-read case was not exercised")
			}
		}
	}
}
