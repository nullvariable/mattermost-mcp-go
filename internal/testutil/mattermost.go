// Package testutil provides a real HTTP/websocket stand-in used by integration tests.
package testutil

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nullvariable/mattermost-mcp-go/internal/mattermost"
)

type Call struct {
	Method, Path, Query string
	Body                json.RawMessage
}
type Fake struct {
	Server                    *httptest.Server
	mu                        sync.Mutex
	sockets                   map[*websocket.Conn]bool
	posts                     []mattermost.Post
	Connections, Pings, Auths int
	Seqs                      []int
	Calls                     []Call
	PingReply                 string
	RejectWS                  bool
	FailPath                  string
	PostsEntered              chan struct{}
	PostsRelease              <-chan struct{}
}

func New(t *testing.T) *Fake {
	t.Helper()
	f := &Fake{sockets: map[*websocket.Conn]bool{}, PingReply: `{"status":"OK"}`}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(func() { f.CloseSockets(); f.Server.Close() })
	return f
}
func Post(id string, at int64) mattermost.Post {
	return mattermost.Post{ID: id, ChannelID: "channel", UserID: "user-id", Message: "msg " + id, CreateAt: at}
}
func (f *Fake) SetPosts(posts ...mattermost.Post) { f.mu.Lock(); defer f.mu.Unlock(); f.posts = posts }
func (f *Fake) SetPingReply(s string)             { f.mu.Lock(); defer f.mu.Unlock(); f.PingReply = s }
func (f *Fake) SetReject(v bool)                  { f.mu.Lock(); defer f.mu.Unlock(); f.RejectWS = v }
func (f *Fake) SetFail(path string)               { f.mu.Lock(); defer f.mu.Unlock(); f.FailPath = path }
func (f *Fake) Counts() (int, int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Connections, f.Pings, f.Auths
}
func (f *Fake) Snapshot() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.Calls...)
}
func (f *Fake) Sequence() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.Seqs...)
}
func (f *Fake) Raw(b []byte) {
	f.mu.Lock()
	ws := []*websocket.Conn{}
	for c := range f.sockets {
		ws = append(ws, c)
	}
	f.mu.Unlock()
	for _, c := range ws {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = c.Write(ctx, websocket.MessageText, b)
		cancel()
	}
}
func (f *Fake) Send(p mattermost.Post) {
	b, _ := json.Marshal(p)
	frame, _ := json.Marshal(map[string]any{"event": "posted", "broadcast": map[string]string{"channel_id": p.ChannelID}, "data": map[string]string{"post": string(b), "sender_name": "alice"}})
	f.Raw(frame)
}
func (f *Fake) CloseSockets() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for c := range f.sockets {
		_ = c.CloseNow()
	}
}
func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/v4/websocket" {
		f.mu.Lock()
		reject := f.RejectWS
		f.mu.Unlock()
		if reject {
			http.Error(w, "unavailable", 503)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		f.mu.Lock()
		f.sockets[ws] = true
		f.Connections++
		f.mu.Unlock()
		defer func() { _ = ws.CloseNow(); f.mu.Lock(); delete(f.sockets, ws); f.mu.Unlock() }()
		for {
			_, b, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var msg struct {
				Action string `json:"action"`
				Seq    int    `json:"seq"`
				Data   struct {
					Token string `json:"token"`
				} `json:"data"`
			}
			if json.Unmarshal(b, &msg) != nil {
				return
			}
			f.mu.Lock()
			f.Seqs = append(f.Seqs, msg.Seq)
			reply := ""
			if msg.Action == "ping" {
				f.Pings++
				reply = f.PingReply
			}
			if msg.Action == "authentication_challenge" && msg.Data.Token == "placeholder-token" {
				f.Auths++
			}
			f.mu.Unlock()
			if reply != "" {
				_ = ws.Write(r.Context(), websocket.MessageText, []byte(reply))
			}
		}
	}
	if r.Header.Get("Authorization") != "Bearer placeholder-token" {
		http.Error(w, "unauthorized", 401)
		return
	}
	var raw json.RawMessage
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&raw)
	}
	f.mu.Lock()
	f.Calls = append(f.Calls, Call{r.Method, r.URL.Path, r.URL.RawQuery, raw})
	posts := append([]mattermost.Post(nil), f.posts...)
	fail := f.FailPath == r.URL.Path
	f.mu.Unlock()
	if fail {
		http.Error(w, "placeholder upstream failure", 503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/api/v4/users/me":
		json.NewEncoder(w).Encode(map[string]string{"id": "bot-user"})
	case strings.HasSuffix(r.URL.Path, "/posts") && r.Method == "GET":
		if f.PostsEntered != nil {
			select {
			case f.PostsEntered <- struct{}{}:
			default:
			}
		}
		if f.PostsRelease != nil {
			select {
			case <-f.PostsRelease:
			case <-r.Context().Done():
				return
			}
		}
		writePosts(w, posts)
	case strings.HasSuffix(r.URL.Path, "/posts/search"):
		writePosts(w, posts)
	case r.URL.Path == "/api/v4/users/ids":
		json.NewEncoder(w).Encode([]map[string]string{{"id": "user-id", "username": "alice"}})
	case r.URL.Path == "/api/v4/channels/channel":
		json.NewEncoder(w).Encode(map[string]string{"team_id": "team"})
	default:
		json.NewEncoder(w).Encode(map[string]any{})
	}
}
func writePosts(w http.ResponseWriter, posts []mattermost.Post) {
	sort.SliceStable(posts, func(i, j int) bool { return posts[i].CreateAt > posts[j].CreateAt })
	order := []string{}
	byID := map[string]mattermost.Post{}
	for _, p := range posts {
		order = append(order, p.ID)
		byID[p.ID] = p
	}
	json.NewEncoder(w).Encode(map[string]any{"order": order, "posts": byID})
}
func Eventually(t *testing.T, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("condition did not become true within 3s")
}
func Receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for event")
		var zero T
		return zero
	}
}
