package bridge

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nullvariable/mattermost-mcp-go/internal/tailauth"
	"github.com/nullvariable/mattermost-mcp-go/internal/testutil"
)

func TestRemoteToolsNotificationsAndPermissionRelay(t *testing.T) {
	b, f := fixture(t)
	b.cfg.TSNET = &tailauth.Config{Allow: []string{"*"}}
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer ln.Close()
	var checks atomic.Int32
	rt := &tailauth.Runtime{Listener: ln, WhoIs: func(context.Context, string) (tailauth.Identity, error) {
		checks.Add(1)
		return tailauth.Identity{ID: "fixture-node", Device: "fixture-device"}, nil
	}, Failed: make(chan error)}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	serverT, clientT := mcp.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- b.ServeTailnet(ctx, serverT, rt) }()
	// HTTP is usable before stdio initialization.
	var sseReady atomic.Bool
	httpTransport := http.DefaultTransport.(*http.Transport).Clone()
	defer httpTransport.CloseIdleConnections()
	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		res, err := httpTransport.RoundTrip(r)
		if err == nil && r.Method == http.MethodGet && res.StatusCode == http.StatusOK && res.Header.Get("Content-Type") == "text/event-stream" {
			sseReady.Store(true)
		}
		return res, err
	})}
	remoteEvents := make(chan *jsonrpc.Request, 20)
	remoteTransport := &captureTransport{base: &mcp.StreamableClientTransport{Endpoint: "http://" + ln.Addr().String() + "/mcp", HTTPClient: httpClient}}
	remoteTap := &mcp.LoggingTransport{Transport: remoteTransport, Writer: notificationLog{events: remoteEvents}}
	client := mcp.NewClient(&mcp.Implementation{Name: "remote-fixture", Version: "1"}, nil)
	remote, e := client.Connect(ctx, remoteTap, &mcp.ClientSessionOptions{ProtocolVersion: "2025-03-26"})
	if e != nil {
		t.Fatal(e)
	}
	defer remote.Close()
	stdioTap := &tapTransport{base: clientT, events: make(chan *jsonrpc.Request, 20)}
	stdio, e := mcp.NewClient(&mcp.Implementation{Name: "stdio-fixture", Version: "1"}, nil).Connect(ctx, stdioTap, &mcp.ClientSessionOptions{ProtocolVersion: "2025-03-26"})
	if e != nil {
		t.Fatal(e)
	}
	defer stdio.Close()
	if remote.InitializeResult().Instructions != stdio.InitializeResult().Instructions {
		t.Fatal("instructions differ")
	}
	a, e := remote.ListTools(ctx, nil)
	if e != nil || len(a.Tools) != 5 {
		t.Fatal(a, e)
	}
	z, e := stdio.ListTools(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	ab, _ := json.Marshal(a)
	zb, _ := json.Marshal(z)
	if string(ab) != string(zb) {
		t.Fatal("tool schema drift")
	}
	for _, name := range []string{"reply", "post"} {
		if got := callTool(t, ctx, remote, name, map[string]any{"text": "hello", "channel_id": "channel"}, false); got != "sent" {
			t.Fatal(got)
		}
	}
	callTool(t, ctx, remote, "react", map[string]any{"post_id": "p1", "emoji": ":bookmark:"}, false)
	callTool(t, ctx, remote, "history", map[string]any{}, false)
	callTool(t, ctx, remote, "search", map[string]any{"query": "fixture"}, false)
	testutil.Eventually(t, func() bool { _, _, a := f.Counts(); return a == 1 })
	// Wait until the SDK's standalone SSE GET is established; ordinary RPCs above
	// may finish before its asynchronous connection starts.
	testutil.Eventually(t, sseReady.Load)
	t.Logf("identity checks after SSE readiness: %d", checks.Load())
	f.Send(testutil.Post("remote-chat", 200))
	for _, events := range []chan *jsonrpc.Request{remoteEvents, stdioTap.events} {
		n := testutil.Receive(t, events)
		if n.Method != "notifications/claude/channel" || !strings.Contains(string(n.Params), "remote-chat") {
			t.Fatal(n)
		}
	}
	// The private-method adapter must remain behind the HTTP auth/session gates
	// and must not turn calls (with an ID) into notifications.
	for _, tc := range []struct {
		name, session, origin, body string
		want                        int
	}{
		{"origin", remoteTransport.conn.SessionID(), "https://browser.example.invalid", `{"jsonrpc":"2.0","method":"` + permissionRequest + `","params":{}}`, 403},
		{"unknown session", "unknown-session", "", `{"jsonrpc":"2.0","method":"` + permissionRequest + `","params":{}}`, 404},
		{"call", remoteTransport.conn.SessionID(), "", `{"jsonrpc":"2.0","id":99,"method":"` + permissionRequest + `","params":{}}`, 400},
		{"oversized", remoteTransport.conn.SessionID(), "", strings.Repeat("x", (1<<20)+1), 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+ln.Addr().String()+"/mcp", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			req.Header.Set("Mcp-Session-Id", tc.session)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			res, err := httpClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != tc.want {
				t.Fatalf("status = %d, want %d", res.StatusCode, tc.want)
			}
		})
	}
	raw := json.RawMessage(`{"request_id":"abcde","tool_name":"shell","description":"fixture","input_preview":"echo fixture"}`)
	if e = remoteTransport.conn.Write(ctx, &jsonrpc.Request{Method: permissionRequest, Params: raw}); e != nil {
		t.Fatal(e)
	}
	testutil.Eventually(t, func() bool {
		for _, c := range f.Snapshot() {
			if c.Path == "/api/v4/posts" && strings.Contains(string(c.Body), "abcde") {
				return true
			}
		}
		return false
	})
	p := testutil.Post("remote-permission", 300)
	p.Message = "yes abcde"
	f.Send(p)
	for _, events := range []chan *jsonrpc.Request{remoteEvents, stdioTap.events} {
		if n := testutil.Receive(t, events); n.Method != "notifications/claude/channel/permission" {
			t.Fatal(n)
		}
	}
	// Client DELETE removes the remote session while stdio remains usable.
	remote.Close()
	callTool(t, ctx, stdio, "post", map[string]any{"text": "after remote close"}, false)
	cancel()
	if e := testutil.Receive(t, done); e != nil {
		t.Fatal(e)
	}
}

func TestRemoteNodeFailureTerminatesBridge(t *testing.T) {
	b, _ := fixture(t)
	b.cfg.TSNET = &tailauth.Config{}
	failed := make(chan error, 1)
	rt := &tailauth.Runtime{Failed: failed}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, _ := mcp.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- b.ServeTailnet(ctx, s, rt) }()
	failed <- http.ErrServerClosed
	if e := testutil.Receive(t, done); e == nil {
		t.Fatal("node failure ignored")
	}
}

// roundTripFunc observes response headers without replacing the HTTP transport.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Return the SDK connection unchanged: wrapping it in tapConnection hides the
// private clientSessionUpdated hook that starts the standalone SSE stream.
type captureTransport struct {
	base mcp.Transport
	conn mcp.Connection
}

func (t *captureTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	c, err := t.base.Connect(ctx)
	t.conn = c
	return c, err
}

// LoggingTransport preserves SDK hooks. Observe only incoming private notices;
// the SDK may ignore these unknown notifications after they have been recorded.
type notificationLog struct{ events chan *jsonrpc.Request }

func (l notificationLog) Write(p []byte) (int, error) {
	if raw, ok := strings.CutPrefix(string(p), "read: "); ok {
		var msg struct {
			Method string
			Params json.RawMessage
		}
		if json.Unmarshal([]byte(raw), &msg) == nil && strings.HasPrefix(msg.Method, "notifications/claude/channel") {
			l.events <- &jsonrpc.Request{Method: msg.Method, Params: msg.Params}
		}
	}
	return len(p), nil
}
