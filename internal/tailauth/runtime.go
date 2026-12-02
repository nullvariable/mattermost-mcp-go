package tailauth

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"
	"tailscale.com/client/local"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tsnet"
)

// node is the narrow boundary replaced by fakes in lifecycle tests.
type node interface {
	Up(context.Context) (*ipnstate.Status, error)
	Listen(string, string) (net.Listener, error)
	Dial(context.Context, string, string) (net.Conn, error)
	WhoIs(context.Context, string) (Identity, error)
	Status(context.Context) (*ipnstate.Status, error)
	GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error)
	Close() error
}
type embedded struct {
	*tsnet.Server
	local *local.Client
}

func (n *embedded) Up(ctx context.Context) (*ipnstate.Status, error) {
	st, e := n.Server.Up(ctx)
	if e != nil {
		return nil, e
	}
	n.local, e = n.Server.LocalClient()
	return st, e
}
func (n *embedded) WhoIs(ctx context.Context, addr string) (Identity, error) {
	r, e := n.local.WhoIs(ctx, addr)
	if e != nil {
		return Identity{}, errIdentity
	}
	return DecodeWhoIs(r)
}
func (n *embedded) Status(ctx context.Context) (*ipnstate.Status, error) { return n.local.Status(ctx) }
func (n *embedded) GetCertificate(h *tls.ClientHelloInfo) (*tls.Certificate, error) {
	return n.local.GetCertificate(h)
}

type Runtime struct {
	Listener net.Listener
	Client   *http.Client
	WhoIs    WhoIs
	Failed   <-chan error
	node     node
	lock     *os.File
	cancel   context.CancelFunc
	done     chan struct{}
	once     sync.Once
}

func Start(ctx context.Context, c *Config, mmURL string) (*Runtime, error) {
	return start(ctx, c, mmURL, func() node {
		quiet := func(string, ...any) {}
		return &embedded{Server: &tsnet.Server{Hostname: c.Hostname, AuthKey: c.AuthKey, Dir: c.StateDir, ControlURL: c.ControlURL, Logf: quiet, UserLogf: quiet}}
	}, 5*time.Second)
}
func start(parent context.Context, c *Config, mmURL string, makeNode func() node, poll time.Duration) (r *Runtime, err error) {
	if e := os.MkdirAll(c.StateDir, 0700); e != nil {
		return nil, fmt.Errorf("create private tsnet state directory failed")
	}
	if e := os.Chmod(c.StateDir, 0700); e != nil {
		return nil, fmt.Errorf("secure tsnet state directory failed")
	}
	lock, e := os.OpenFile(filepath.Join(c.StateDir, "owner.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, fmt.Errorf("open tsnet state lock failed")
	}
	if e = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		lock.Close()
		return nil, fmt.Errorf("tsnet state directory already in use")
	}
	ctx, cancel := context.WithCancel(parent)
	r = &Runtime{node: makeNode(), lock: lock, cancel: cancel, done: make(chan struct{})}
	defer func() {
		if err != nil {
			close(r.done)
			r.Close()
			r = nil
		}
	}()
	upCtx, upCancel := context.WithTimeout(ctx, 35*time.Second)
	defer upCancel()
	st, e := r.node.Up(upCtx)
	if e != nil || st == nil || st.BackendState != "Running" {
		return r, fmt.Errorf("tsnet startup failed; check enrollment and control plane")
	}
	r.WhoIs = r.node.WhoIs
	if c.ExpectedDevice != "" {
		r.Client, e = ServiceClient(ctx, mmURL, c.ExpectedDevice, st, r.WhoIs, r.node.Dial)
		if e != nil {
			return r, e
		}
	}
	if c.Listen != "" {
		if st.CurrentTailnet == nil || !st.CurrentTailnet.MagicDNSEnabled || len(st.CertDomains) == 0 {
			return r, fmt.Errorf("tsnet HTTPS requires MagicDNS and certificate provisioning")
		}
		ln, e := r.node.Listen("tcp", c.Listen)
		if e != nil {
			return r, fmt.Errorf("tsnet listen failed")
		}
		// Listen itself is plain TCP. Wrap it explicitly, retaining RemoteAddr.
		r.Listener = tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: r.node.GetCertificate})
	}
	failed := make(chan error, 1)
	r.Failed = failed
	go func() {
		defer close(r.done)
		ticker := time.NewTicker(poll)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				check, cancel := context.WithTimeout(ctx, 5*time.Second)
				st, e := r.node.Status(check)
				cancel()
				if ctx.Err() != nil {
					return
				}
				if e != nil || st == nil || st.BackendState != "Running" {
					failed <- fmt.Errorf("tsnet node failed; terminating bridge")
					return
				}
			}
		}
	}()
	return r, nil
}
func (r *Runtime) Close() {
	r.once.Do(func() {
		r.cancel()
		if r.Listener != nil {
			r.Listener.Close()
		}
		if r.Client != nil {
			r.Client.CloseIdleConnections()
		}
		r.node.Close()
		<-r.done
		unix.Flock(int(r.lock.Fd()), unix.LOCK_UN)
		r.lock.Close()
	})
}
