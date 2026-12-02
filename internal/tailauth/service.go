package tailauth

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"tailscale.com/ipn/ipnstate"
	"time"
)

type Dial func(context.Context, string, string) (net.Conn, error)

func resolvePeer(st *ipnstate.Status, host string) (string, error) {
	name := hostname(host)
	var matches []*ipnstate.PeerStatus
	if st != nil {
		for _, p := range st.Peer {
			if p == nil {
				continue
			}
			match := hostname(p.DNSName) == name || (!strings.Contains(name, ".") && strings.Split(hostname(p.DNSName), ".")[0] == name)
			for _, ip := range p.TailscaleIPs {
				if ip.String() == name {
					match = true
				}
			}
			if match {
				matches = append(matches, p)
			}
		}
	}
	if len(matches) != 1 {
		return "", fmt.Errorf("Mattermost host must resolve to exactly one tailnet peer")
	}
	if ip, e := netip.ParseAddr(name); e == nil {
		return ip.String(), nil
	}
	for _, ip := range matches[0].TailscaleIPs {
		if ip.IsValid() {
			return ip.String(), nil
		}
	}
	return "", fmt.Errorf("Mattermost peer has no tailnet address")
}

// ServiceClient pins the authenticated netmap destination and stable identity.
// TLS is still handled by net/http against the original URL hostname.
func ServiceClient(ctx context.Context, rawURL, expected string, st *ipnstate.Status, who WhoIs, dial Dial) (*http.Client, error) {
	u, e := url.Parse(rawURL)
	if e != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("TSNET service auth requires an HTTPS Mattermost URL without credentials")
	}
	ip, e := resolvePeer(st, u.Hostname())
	if e != nil {
		return nil, e
	}
	id, e := verify(ctx, who, ip, expected, "")
	if e != nil {
		log.Print("[tsnet] Mattermost device verification failed; refusing startup")
		return nil, errIdentity
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	authority := net.JoinHostPort(u.Hostname(), port)
	destination := net.JoinHostPort(ip, port)
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, network, addr string) (conn net.Conn, err error) {
		defer func() {
			if err != nil {
				log.Print("[tsnet] Mattermost connection denied: device verification or tailnet dial failed")
			}
		}()
		if network != "tcp" || addr != authority {
			return nil, errIdentity
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if _, e := verify(ctx, who, ip, expected, id.ID); e != nil {
			return nil, errIdentity
		}
		c, e := dial(ctx, "tcp", destination)
		if e != nil {
			return nil, errIdentity
		}
		remote, e := netip.ParseAddrPort(c.RemoteAddr().String())
		if e != nil || remote.Addr().String() != ip || int(remote.Port()) != mustPort(port) {
			c.Close()
			return nil, errIdentity
		}
		if _, e := verify(ctx, who, c.RemoteAddr().String(), expected, id.ID); e != nil {
			c.Close()
			return nil, errIdentity
		}
		return c, nil
	}
	return &http.Client{Transport: tr, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return fmt.Errorf("Mattermost redirects refused") }}, nil
}
func mustPort(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return -1
		}
		n = n*10 + int(c-'0')
		if n > 65535 {
			return -1
		}
	}
	return n
}
