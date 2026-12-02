package tailauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/tailcfg"
)

var fixture = Identity{ID: "node-one", Device: "mm-device", Login: "agent@example.invalid"}

func TestDecode(t *testing.T) {
	raw := &apitype.WhoIsResponse{Node: &tailcfg.Node{StableID: "node-one", Hostinfo: (&tailcfg.Hostinfo{Hostname: "MM-DEVICE."}).View()}, UserProfile: &tailcfg.UserProfile{LoginName: "agent@example.invalid"}}
	i, e := DecodeWhoIs(raw)
	if e != nil || i.Device != "mm-device" || i.Login != fixture.Login {
		t.Fatal(i, e)
	}
	for _, raw := range []*apitype.WhoIsResponse{nil, {}, {Node: &tailcfg.Node{}}, {Node: &tailcfg.Node{StableID: "id"}}} {
		if _, e := DecodeWhoIs(raw); e == nil {
			t.Fatal("missing identity")
		}
	}
	// Typed LocalAPI decoding must reject non-string tags before our adapter.
	if json.Unmarshal([]byte(`{"Node":{"Tags":[1]}}`), &raw) == nil {
		t.Fatal("malformed tags accepted")
	}
}

type sdkSession struct {
	*mcp.StreamableServerTransport
	s *mcp.ServerSession
}

func (s sdkSession) Close() error { return s.s.Close() }
func makeSession(t *testing.T) func(string) (Session, error) {
	return func(id string) (Session, error) {
		tr := &mcp.StreamableServerTransport{SessionID: id}
		s := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, &mcp.ServerOptions{Instructions: "fixture instructions", SupportedProtocolVersions: []string{"2025-03-26"}})
		ss, e := s.Connect(context.Background(), tr, nil)
		return sdkSession{tr, ss}, e
	}
}

const initBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}`

func request(h http.Handler, method, path, sid, body string, edit func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "100.64.0.10:1234"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if sid != "" {
		r.Header.Set("Mcp-Session-Id", sid)
	}
	if edit != nil {
		edit(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestHTTPAuthenticationAndSessions(t *testing.T) {
	calls := 0
	current := fixture
	fail := false
	h := NewHandler(func(ctx context.Context, addr string) (Identity, error) {
		calls++
		if addr != "100.64.0.10:1234" {
			t.Error(addr)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("unbounded lookup")
		}
		if fail {
			return Identity{}, errors.New("secret")
		}
		return current, nil
	}, []string{"*"}, makeSession(t))
	defer h.Close()
	w := request(h, "POST", "/mcp", "", initBody, func(r *http.Request) { r.Header.Set("X-Forwarded-For", "forged") })
	sid := w.Header().Get("Mcp-Session-Id")
	if w.Code != 200 || sid == "" || !strings.Contains(w.Body.String(), "fixture instructions") {
		t.Fatal(w.Code, w.Body.String())
	}
	body := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	if w = request(h, "POST", "/mcp", sid, body, nil); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	current.ID = "replacement"
	if w = request(h, "POST", "/mcp", sid, body, nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
	current = fixture
	fail = true
	if w = request(h, "POST", "/mcp", sid, body, nil); w.Code != 403 {
		t.Fatal(w.Code)
	}
	fail = false
	if calls != 4 {
		t.Fatal(calls)
	}
	for _, tc := range []struct {
		method, path, sid, body string
		edit                    func(*http.Request)
		want                    int
	}{
		{"POST", "/other", "", initBody, nil, 404}, {"POST", "/mcp", "", initBody, func(r *http.Request) { r.Header["Origin"] = []string{""} }, 403},
		{"GET", "/mcp", "", "", nil, 400}, {"POST", "/mcp", "unknown", body, nil, 404}, {"PUT", "/mcp", "", "", nil, 405},
		{"POST", "/mcp", "", body, nil, 400}, {"POST", "/mcp", "", strings.Repeat("x", (1<<20)+1), nil, 413},
		{"POST", "/mcp", "", initBody, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, 415},
		{"POST", "/mcp", "", initBody, func(r *http.Request) { r.Header.Set("Mcp-Protocol-Version", "2099-01-01") }, 400},
	} {
		if w = request(h, tc.method, tc.path, tc.sid, tc.body, tc.edit); w.Code != tc.want {
			t.Errorf("%s %s: %d want %d", tc.method, tc.path, w.Code, tc.want)
		}
	}
	if w = request(h, "DELETE", "/mcp", sid, "", nil); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w = request(h, "POST", "/mcp", sid, body, nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
}
func TestHTTPDenyPathsAndRules(t *testing.T) {
	for _, tc := range []struct {
		name   string
		i      Identity
		err    error
		rules  []string
		addr   string
		cancel bool
		want   int
	}{
		{"user", fixture, nil, []string{"user:agent@example.invalid"}, "100.64.0.10:1", false, 400},
		{"device", fixture, nil, []string{"device:MM-DEVICE"}, "[fd7a:115c:a1e0::1]:1", false, 400},
		{"tag", Identity{ID: "node", Device: "mm-device", Tags: []string{"tag:agents"}}, nil, []string{"tag:agents"}, "100.64.0.10:1", false, 400},
		{"tagged-user", Identity{ID: "node", Device: "mm-device", Login: fixture.Login, Tags: []string{"tag:agents"}}, nil, []string{"user:agent@example.invalid"}, "100.64.0.10:1", false, 403},
		{"unknown", Identity{}, nil, []string{"*"}, "100.64.0.10:1", false, 403},
		{"failure", fixture, errors.New("secret"), []string{"*"}, "100.64.0.10:1", false, 403},
		{"timeout", fixture, context.DeadlineExceeded, []string{"*"}, "100.64.0.10:1", false, 403},
		{"cancel", fixture, nil, []string{"*"}, "100.64.0.10:1", true, 403},
		{"badaddr", fixture, nil, []string{"*"}, "forged", false, 403},
		{"deny", fixture, nil, []string{"tag:other"}, "100.64.0.10:1", false, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHandler(func(context.Context, string) (Identity, error) { return tc.i, tc.err }, tc.rules, nil)
			w := request(h, "GET", "/mcp", "", "", func(r *http.Request) {
				r.RemoteAddr = tc.addr
				if tc.cancel {
					ctx, cancel := context.WithCancel(r.Context())
					cancel()
					*r = *r.WithContext(ctx)
				}
			})
			if w.Code != tc.want {
				t.Fatal(w.Code)
			}
		})
	}
}
func TestSessionCap(t *testing.T) {
	h := NewHandler(func(context.Context, string) (Identity, error) { return fixture, nil }, []string{"*"}, makeSession(t))
	defer h.Close()
	for i := 0; i < 128; i++ {
		w := request(h, "POST", "/mcp", "", initBody, nil)
		if w.Code != 200 {
			t.Fatal(i, w.Code)
		}
	}
	w := request(h, "POST", "/mcp", "", initBody, nil)
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
}
