package tailauth

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/types/key"
)

func peerStatus() *ipnstate.Status {
	return &ipnstate.Status{BackendState: "Running", Peer: map[key.NodePublic]*ipnstate.PeerStatus{key.NodePublic{}: {DNSName: "mm-device.example.invalid.", TailscaleIPs: []netip.Addr{netip.MustParseAddr("100.64.0.10")}}}}
}
func TestResolvePeer(t *testing.T) {
	st := peerStatus()
	for _, host := range []string{"mm-device", "MM-DEVICE.EXAMPLE.INVALID.", "100.64.0.10"} {
		ip, e := resolvePeer(st, host)
		if e != nil || ip != "100.64.0.10" {
			t.Fatal(ip, e)
		}
	}
	for _, host := range []string{"public.example.invalid", "100.64.0.11"} {
		if _, e := resolvePeer(st, host); e == nil {
			t.Fatal(host)
		}
	}
	st.Peer[key.NewNode().Public()] = st.Peer[key.NodePublic{}]
	if _, e := resolvePeer(st, "mm-device"); e == nil {
		t.Fatal("ambiguous")
	}
}

type addressedConn struct {
	net.Conn
	addr net.Addr
}

func (c addressedConn) RemoteAddr() net.Addr { return c.addr }
func fakeAddr() net.Addr                     { return &net.TCPAddr{IP: net.ParseIP("100.64.0.10"), Port: 443} }
func TestServiceRefusal(t *testing.T) {
	current := fixture
	checks, dials := 0, 0
	var other net.Conn
	who := func(context.Context, string) (Identity, error) { checks++; return current, nil }
	dial := func(context.Context, string, string) (net.Conn, error) {
		dials++
		a, b := net.Pipe()
		other = b
		return addressedConn{a, fakeAddr()}, nil
	}
	ctx := context.Background()
	for _, url := range []string{"http://mm-device", "https://u:p@mm-device"} {
		if _, e := ServiceClient(ctx, url, "mm-device", peerStatus(), who, dial); e == nil {
			t.Fatal(url)
		}
	}
	if _, e := ServiceClient(ctx, "https://mm-device", "wrong-device", peerStatus(), who, dial); e == nil {
		t.Fatal("mismatch")
	}
	c, e := ServiceClient(ctx, "https://mm-device", "MM-DEVICE.", peerStatus(), who, dial)
	if e != nil {
		t.Fatal(e)
	}
	defer c.CloseIdleConnections()
	tr := c.Transport.(*http.Transport)
	if _, e = tr.DialContext(ctx, "tcp", "other:443"); e == nil || dials != 0 {
		t.Fatal("authority", e, dials)
	}
	current.ID = "replacement"
	if _, e = tr.DialContext(ctx, "tcp", "mm-device:443"); e == nil || dials != 0 {
		t.Fatal("replacement", e, dials)
	}
	current = fixture
	conn, e := tr.DialContext(ctx, "tcp", "mm-device:443")
	if e != nil {
		t.Fatal(e)
	}
	conn.Close()
	other.Close()
	// A replacement between pre-dial and post-dial checks must close the socket.
	tr.DialContext = nil
	count := 0
	changing := func(context.Context, string) (Identity, error) {
		count++
		if count == 3 {
			return Identity{ID: "replacement", Device: "mm-device"}, nil
		}
		return fixture, nil
	}
	c, e = ServiceClient(ctx, "https://mm-device", "mm-device", peerStatus(), changing, dial)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.Transport.(*http.Transport).DialContext(ctx, "tcp", "mm-device:443"); e == nil {
		t.Fatal("postdial mismatch")
	}
	b := make([]byte, 1)
	if _, e = other.Read(b); e != io.EOF {
		t.Fatal("socket not closed", e)
	}
	other.Close()
	if checks < 4 {
		t.Fatal(checks)
	}
	for _, who := range []WhoIs{func(context.Context, string) (Identity, error) { return Identity{}, nil }, func(context.Context, string) (Identity, error) { return Identity{}, context.DeadlineExceeded }} {
		if _, e = ServiceClient(ctx, "https://mm-device", "mm-device", peerStatus(), who, dial); e == nil {
			t.Fatal("unknown accepted")
		}
	}
	c, e = ServiceClient(ctx, "https://mm-device", "mm-device", peerStatus(), func(context.Context, string) (Identity, error) { return fixture, nil }, func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("secret") })
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.Get("https://mm-device"); e == nil || strings.Contains(e.Error(), "secret") {
		t.Fatal(e)
	}
}
func TestServiceHTTPSAndWSS(t *testing.T) {
	var requests atomic.Int32
	backend := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/ws" {
			c, e := websocket.Accept(w, r, nil)
			if e != nil {
				return
			}
			defer c.CloseNow()
			typ, b, e := c.Read(r.Context())
			if e == nil {
				c.Write(r.Context(), typ, b)
			}
			return
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "https://other.example.invalid/", 302)
			return
		}
		io.WriteString(w, "verified HTTPS")
	}))
	defer backend.Close()
	var checks atomic.Int32
	who := func(context.Context, string) (Identity, error) { checks.Add(1); return fixture, nil }
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "100.64.0.10:443" {
			t.Error(addr)
		}
		c, e := (&net.Dialer{}).DialContext(ctx, network, backend.Listener.Addr().String())
		if e != nil {
			return nil, e
		}
		return addressedConn{c, fakeAddr()}, nil
	}
	// httptest's certificate includes example.com, not the tailnet device name.
	st := peerStatus()
	st.Peer[key.NodePublic{}].DNSName = "example.com."
	client, e := ServiceClient(context.Background(), "https://example.com", "mm-device", st, who, dial)
	if e != nil {
		t.Fatal(e)
	}
	defer client.CloseIdleConnections()
	roots := x509.NewCertPool()
	roots.AddCert(backend.Certificate())
	tr := client.Transport.(*http.Transport)
	tr.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	res, e := client.Get("https://example.com/")
	if e != nil {
		t.Fatal(e)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(b) != "verified HTTPS" {
		t.Fatal(string(b))
	}
	ws, _, e := websocket.Dial(context.Background(), "wss://example.com/ws", &websocket.DialOptions{HTTPClient: client})
	if e != nil {
		t.Fatal(e)
	}
	defer ws.CloseNow()
	if e = ws.Write(context.Background(), websocket.MessageText, []byte("verified WSS")); e != nil {
		t.Fatal(e)
	}
	_, b, e = ws.Read(context.Background())
	if e != nil || string(b) != "verified WSS" {
		t.Fatal(string(b), e)
	}
	if _, e = client.Get("https://example.com/redirect"); e == nil {
		t.Fatal("redirect accepted")
	}
	if checks.Load() < 5 {
		t.Fatal(checks.Load())
	}
	// Trusting the CA must not disable hostname validation.
	st.Peer[key.NodePublic{}].DNSName = "mm-device.example.invalid."
	wrong, e := ServiceClient(context.Background(), "https://mm-device", "mm-device", st, who, dial)
	if e != nil {
		t.Fatal(e)
	}
	defer wrong.CloseIdleConnections()
	wrong.Transport.(*http.Transport).TLSClientConfig = tr.TLSClientConfig.Clone()
	before := requests.Load()
	if _, e = wrong.Get("https://mm-device/"); e == nil {
		t.Fatal("wrong TLS hostname accepted")
	}
	if requests.Load() != before {
		t.Fatal("HTTP sent before TLS validation")
	}
}
