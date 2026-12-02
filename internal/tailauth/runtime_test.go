package tailauth

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"tailscale.com/ipn/ipnstate"
	"testing"
	"time"
)

type fakeNode struct {
	closed    atomic.Bool
	failed    atomic.Bool
	upErr     bool
	listenErr bool
	listener  net.Listener
}

func (n *fakeNode) Up(context.Context) (*ipnstate.Status, error) {
	if n.upErr {
		return nil, errors.New("secret")
	}
	st := peerStatus()
	st.CurrentTailnet = &ipnstate.TailnetStatus{MagicDNSEnabled: true}
	st.CertDomains = []string{"fixture.example.invalid"}
	return st, nil
}
func (n *fakeNode) Status(ctx context.Context) (*ipnstate.Status, error) {
	if n.failed.Load() {
		return nil, errors.New("secret")
	}
	return n.Up(ctx)
}
func (n *fakeNode) Listen(string, string) (net.Listener, error) {
	if n.listenErr {
		return nil, errors.New("secret")
	}
	l, e := net.Listen("tcp", "127.0.0.1:0")
	n.listener = l
	return l, e
}
func (n *fakeNode) Dial(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("unused")
}
func (n *fakeNode) WhoIs(context.Context, string) (Identity, error) { return fixture, nil }
func (n *fakeNode) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return nil, errors.New("unused")
}
func (n *fakeNode) Close() error {
	n.closed.Store(true)
	if n.listener != nil {
		return n.listener.Close()
	}
	return nil
}
func TestRuntimeLifecycle(t *testing.T) {
	cfg := &Config{StateDir: filepath.Join(t.TempDir(), "state"), Listen: ":8443", AuthKey: "tskey-auth-PLACEHOLDER", Allow: []string{"*"}}
	n := &fakeNode{}
	r, e := start(context.Background(), cfg, "https://mm-device", func() node { return n }, time.Millisecond)
	if e != nil {
		t.Fatal(e)
	}
	fi, e := os.Stat(cfg.StateDir)
	if e != nil || fi.Mode().Perm() != 0700 {
		t.Fatal(fi, e)
	}
	if _, e = start(context.Background(), cfg, "https://mm-device", func() node { t.Fatal("node started without lock"); return nil }, time.Millisecond); e == nil {
		t.Fatal("shared state accepted")
	}
	n.failed.Store(true)
	select {
	case e := <-r.Failed:
		if e == nil {
			t.Fatal("nil failure")
		}
	case <-time.After(time.Second):
		t.Fatal("failure not reported")
	}
	r.Close()
	r.Close()
	if !n.closed.Load() {
		t.Fatal("node not closed")
	}
	for _, n := range []*fakeNode{{upErr: true}, {listenErr: true}} {
		if _, e = start(context.Background(), cfg, "https://mm-device", func() node { return n }, time.Millisecond); e == nil || !n.closed.Load() {
			t.Fatal("startup failure cleanup", e)
		}
	}
	n = &fakeNode{}
	r, e = start(context.Background(), cfg, "https://mm-device", func() node { return n }, time.Millisecond)
	if e != nil {
		t.Fatal("lock not released", e)
	}
	r.Close()
}
