package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nullvariable/mattermost-mcp-go/internal/config"
	"github.com/nullvariable/mattermost-mcp-go/internal/mattermost"
	"github.com/nullvariable/mattermost-mcp-go/internal/testutil"
)

// Tap private notifications before the standard SDK client dispatches them.
type tapTransport struct {
	base   mcp.Transport
	conn   *tapConnection
	events chan *jsonrpc.Request
}

func (t *tapTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	c, err := t.base.Connect(ctx)
	if err != nil {
		return nil, err
	}
	t.conn = &tapConnection{Connection: c, events: t.events}
	return t.conn, nil
}

type tapConnection struct {
	mcp.Connection
	events chan *jsonrpc.Request
}

func (c *tapConnection) Read(ctx context.Context) (jsonrpc.Message, error) {
	for {
		m, err := c.Connection.Read(ctx)
		if err != nil {
			return nil, err
		}
		if r, ok := m.(*jsonrpc.Request); ok && strings.HasPrefix(r.Method, "notifications/claude/channel") {
			select {
			case c.events <- r:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			continue
		}
		return m, nil
	}
}
func fixture(t *testing.T) (*Bridge, *testutil.Fake) {
	f := testutil.New(t)
	b := New(config.Config{URL: f.Server.URL, Token: "placeholder-token", ChannelID: "channel", StateDir: t.TempDir(), Prefix: "Follow spec."})
	b.dedupDir = t.TempDir()
	return b, f
}
func connect(t *testing.T, b *Bridge) (*mcp.ClientSession, *tapTransport, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	serverT, clientT := mcp.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- b.Serve(ctx, serverT) }()
	tap := &tapTransport{base: clientT, events: make(chan *jsonrpc.Request, 20)}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil)
	session, err := client.Connect(ctx, tap, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = session.Close()
		cancel()
		if err := testutil.Receive(t, done); err != nil {
			t.Error(err)
		}
	})
	return session, tap, ctx
}
func callTool(t *testing.T, ctx context.Context, s *mcp.ClientSession, name string, args any, wantError bool) string {
	t.Helper()
	r, err := s.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	if r.IsError != wantError || len(r.Content) != 1 {
		t.Fatalf("%s: %+v", name, r)
	}
	return r.Content[0].(*mcp.TextContent).Text
}
func TestMCPToolsAndContract(t *testing.T) {
	b, f := fixture(t)
	s, _, ctx := connect(t, b)
	init := s.InitializeResult()
	if init.ServerInfo.Name != "mattermost" || init.ServerInfo.Version != "0.1.0" || init.Instructions != instructions || init.Capabilities.Tools == nil {
		t.Fatalf("bad initialize: %+v", init)
	}
	for _, k := range []string{"claude/channel", "claude/channel/permission"} {
		if _, ok := init.Capabilities.Experimental[k]; !ok {
			t.Fatal("missing capability " + k)
		}
	}
	list, err := s.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 5 {
		t.Fatalf("tools: %+v %v", list, err)
	}
	var expected []*mcp.Tool
	_ = json.Unmarshal([]byte(toolJSON), &expected)
	byName := map[string]*mcp.Tool{}
	for _, tool := range expected {
		byName[tool.Name] = tool
	}
	for _, tool := range list.Tools {
		a, _ := json.Marshal(tool)
		e, _ := json.Marshal(byName[tool.Name])
		if string(a) != string(e) {
			t.Fatalf("contract drift: %s != %s", a, e)
		}
	}
	for _, name := range []string{"reply", "post"} {
		for _, text := range []string{"", " \n\t"} {
			got := callTool(t, ctx, s, name, map[string]any{"text": text, "channel_id": "channel"}, true)
			want := fmt.Sprintf("error: %s text is empty. Do not call the %s tool with empty text — stay silent instead.", name, name)
			if got != want {
				t.Fatal(got)
			}
		}
		if got := callTool(t, ctx, s, name, map[string]any{"text": "hello", "channel_id": "channel"}, false); got != "sent" {
			t.Fatal(got)
		}
	}
	callTool(t, ctx, s, "react", map[string]any{"post_id": "p1"}, true)
	if got := callTool(t, ctx, s, "react", map[string]any{"post_id": "p1", "emoji": ":bookmark:"}, false); got != "reacted" {
		t.Fatal(got)
	}
	f.SetPosts(testutil.Post("older", 100), testutil.Post("newer", 200))
	got := callTool(t, ctx, s, "history", map[string]any{"limit": 999}, false)
	if strings.Index(got, "older") > strings.Index(got, "newer") || !strings.Contains(got, "alice:") {
		t.Fatal(got)
	}
	for _, limit := range []float64{0, 0.5, -2, 2.9, 2000} {
		callTool(t, ctx, s, "history", map[string]any{"limit": limit}, false)
	}
	callTool(t, ctx, s, "search", map[string]any{"query": "  "}, true)
	got = callTool(t, ctx, s, "search", map[string]any{"query": " msg "}, false)
	if !strings.HasPrefix(got, "2 match(es) for \"msg\":\n") {
		t.Fatal(got)
	}
	f.SetPosts()
	got = callTool(t, ctx, s, "search", map[string]any{"query": "missing"}, false)
	if got != "0 match(es) for \"missing\":\n(no messages found)" {
		t.Fatal(got)
	}
	f.SetFail("/api/v4/posts")
	if got := callTool(t, ctx, s, "post", map[string]any{"text": "hello"}, true); !strings.Contains(got, "HTTP 503") {
		t.Fatal(got)
	}
	// Raw handlers must reject wrong argument types themselves.
	callTool(t, ctx, s, "post", map[string]any{"text": 123}, true)
}
func TestChannelGatingPrefixPermissionAndRelay(t *testing.T) {
	b, f := fixture(t)
	_, tap, ctx := connect(t, b)
	testutil.Eventually(t, func() bool { _, _, a := f.Counts(); return a == 1 })
	p := testutil.Post("system", 100)
	p.Type = "system_join_channel"
	f.Send(p)
	f.Send(testutil.Post("chat", 200))
	n := testutil.Receive(t, tap.events)
	if n.Method != "notifications/claude/channel" {
		t.Fatal(n.Method)
	}
	var got struct {
		Content string            `json:"content"`
		Meta    map[string]string `json:"meta"`
	}
	if err := json.Unmarshal(n.Params, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"channel_id": "channel", "post_id": "chat", "user_id": "user-id", "username": "alice", "ts": "1970-01-01T00:00:00.200Z"}
	if got.Content != "Follow spec.\n\nmsg chat" || !reflect.DeepEqual(got.Meta, want) {
		t.Fatalf("%+v", got)
	}
	if _, err := os.Stat(filepath.Join(b.dedupDir, "system")); !os.IsNotExist(err) {
		t.Fatal("suppressed system post claimed")
	}
	raw := json.RawMessage(`{"request_id":"abcde","tool_name":"example","description":"example operation","input_preview":"unused"}`)
	if err := tap.conn.Write(ctx, &jsonrpc.Request{Method: permissionRequest, Params: raw}); err != nil {
		t.Fatal(err)
	}
	testutil.Eventually(t, func() bool {
		for _, c := range f.Snapshot() {
			if c.Path == "/api/v4/posts" && strings.Contains(string(c.Body), "yes abcde") {
				return true
			}
		}
		return false
	})
	for i, verdict := range []string{"YES ABCDE", "no zyxwv"} {
		p = testutil.Post(fmt.Sprintf("verdict%d", i), int64(300+i))
		p.Message = verdict
		f.Send(p)
		n = testutil.Receive(t, tap.events)
		if n.Method != "notifications/claude/channel/permission" {
			t.Fatal(n.Method)
		}
		var v map[string]string
		_ = json.Unmarshal(n.Params, &v)
		want := "allow"
		id := "abcde"
		if i == 1 {
			want = "deny"
			id = "zyxwv"
		}
		if v["behavior"] != want || v["request_id"] != id {
			t.Fatal(v)
		}
	}
	if len(tap.events) != 0 {
		t.Fatal("verdict forwarded as chat")
	}
}
func TestPipelineGatesBeforeTypingAndClaims(t *testing.T) {
	b, f := fixture(t)
	_ = f
	b.access.Policy = "allowlist"
	b.access.AllowFrom = []string{"allowed"}
	var calls atomic.Int32
	b.typing.send = func(context.Context) { calls.Add(1) }
	b.notify = func(context.Context, string, any) error { return nil }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer b.typing.Stop()
	p := testutil.Post("denied", 1)
	b.onPosted(ctx, mattermost.Event{Post: p})
	p.UserID = "allowed"
	p.Type = "system_join_channel"
	b.onPosted(ctx, mattermost.Event{Post: p})
	if calls.Load() != 0 {
		t.Fatal("blocked event started typing")
	}
	entries, _ := os.ReadDir(b.dedupDir)
	if len(entries) != 0 {
		t.Fatal("blocked event claimed")
	}
	p.Type = ""
	b.onPosted(ctx, mattermost.Event{Post: p})
	testutil.Eventually(t, func() bool { return calls.Load() == 1 })
	b.typing.Stop()
	b.onPosted(ctx, mattermost.Event{Post: p})
	if calls.Load() != 1 {
		t.Fatal("duplicate restarted typing")
	}
}
func TestTypingRepeatsStopsAndTimesOut(t *testing.T) {
	b, f := fixture(t)
	ctx := context.Background()
	if err := b.client.FetchBotID(ctx); err != nil {
		t.Fatal(err)
	}
	b.typing.interval = 10 * time.Millisecond
	b.typing.max = 55 * time.Millisecond
	count := func() int {
		n := 0
		for _, c := range f.Snapshot() {
			if strings.HasSuffix(c.Path, "/typing") {
				n++
			}
		}
		return n
	}
	b.typing.Start(ctx)
	testutil.Eventually(t, func() bool { return count() >= 3 })
	time.Sleep(70 * time.Millisecond)
	n := count()
	time.Sleep(30 * time.Millisecond)
	if count() != n {
		t.Fatal("hard deadline failed")
	}
	for _, name := range []string{"post", "reply", "react"} {
		b.typing.max = time.Second
		b.typing.Start(ctx)
		testutil.Eventually(t, func() bool { return count() > n })
		_, err := b.call(ctx, &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: name, Arguments: json.RawMessage(`{}`)}})
		if err != nil {
			t.Fatal(err)
		}
		n = count()
		time.Sleep(30 * time.Millisecond)
		if count() != n {
			t.Fatalf("%s failed to stop typing", name)
		}
	}
	b.typing.Stop()
}
func TestRealStdioClient(t *testing.T) {
	f := testutil.New(t)
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "mattermost-mcp")
	build := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", binary, "./cmd/mattermost-mcp")
	build.Dir = root
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %s: %v", out, err)
	}
	cmd := exec.Command(binary)
	cmd.Env = append(os.Environ(), "MATTERMOST_URL="+f.Server.URL, "MATTERMOST_BOT_TOKEN=placeholder-token", "MATTERMOST_CHANNEL_ID=channel", "MATTERMOST_STATE_DIR="+t.TempDir(), "MATTERMOST_PING_INTERVAL_MS=0")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "stdio-integration", Version: "1"}, nil)
	start := time.Now()
	s, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd, TerminateDuration: time.Second}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("stdio initialization: %s", time.Since(start))
	list, err := s.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 5 {
		t.Fatalf("list: %v %v", list, err)
	}
	if got := callTool(t, ctx, s, "post", map[string]any{"text": "placeholder message"}, false); got != "sent" {
		t.Fatal(got)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if !cmd.ProcessState.Success() {
		t.Fatal("stdio EOF did not exit cleanly")
	}
	// Missing configuration is a process-level exit 1 with stderr, no stdout.
	missing := exec.Command(binary)
	missing.Env = append(os.Environ(), "MATTERMOST_STATE_DIR="+t.TempDir(), "MATTERMOST_URL=", "MATTERMOST_BOT_TOKEN=", "MATTERMOST_CHANNEL_ID=")
	out, err := missing.Output()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 1 || len(out) != 0 || !strings.Contains(string(exit.Stderr), "missing required config") {
		t.Fatalf("missing config: %q %v", out, err)
	}
}

func TestTypingSurvivesSocketLoss(t *testing.T) {
	b, _ := fixture(t)
	lifetime, stop := context.WithCancel(context.Background())
	defer stop()
	b.lifetime = lifetime
	socket, loss := context.WithCancel(lifetime)
	var n atomic.Int32
	b.typing.interval = 5 * time.Millisecond
	b.typing.send = func(context.Context) { n.Add(1) }
	b.notify = func(context.Context, string, any) error { return nil }
	defer b.typing.Stop()
	b.onPosted(socket, mattermost.Event{Post: testutil.Post("typing", 1)})
	testutil.Eventually(t, func() bool { return n.Load() > 0 })
	loss()
	before := n.Load()
	testutil.Eventually(t, func() bool { return n.Load() > before })
}
