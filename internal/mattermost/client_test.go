package mattermost_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/nullvariable/mattermost-mcp-go/internal/mattermost"
	"github.com/nullvariable/mattermost-mcp-go/internal/testutil"
)

func start(t *testing.T, f *testutil.Fake, o mattermost.Options) *mattermost.Client {
	t.Helper()
	o.URL = f.Server.URL
	o.Token = "placeholder-token"
	o.ChannelID = "channel"
	if o.ReconnectDelay == 0 {
		o.ReconnectDelay = 10 * time.Millisecond
	}
	c := mattermost.New(o)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := testutil.Receive(t, done); err != nil {
			t.Error(err)
		}
	})
	return c
}
func state(t *testing.T, at int64) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "last-seen.json")
	if at >= 0 {
		b, _ := json.Marshal(map[string]any{"create_at": at, "post_id": "p0"})
		if err := os.WriteFile(p, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return p
}
func position(path string) string {
	b, _ := os.ReadFile(path)
	var p struct {
		ID string `json:"post_id"`
	}
	_ = json.Unmarshal(b, &p)
	return p.ID
}
func TestPingKeepalive(t *testing.T) {
	for _, reply := range []string{`{"status":"OK"}`, `not-json`} {
		t.Run(reply, func(t *testing.T) {
			f := testutil.New(t)
			f.SetPingReply(reply)
			start(t, f, mattermost.Options{PingInterval: 20 * time.Millisecond})
			testutil.Eventually(t, func() bool { _, p, _ := f.Counts(); return p >= 4 })
			n, _, a := f.Counts()
			if n != 1 || a != 1 {
				t.Fatalf("connections=%d auths=%d", n, a)
			}
			seq := f.Sequence()
			for i, v := range seq {
				if v != i+1 {
					t.Fatalf("sequence %v", seq)
				}
			}
		})
	}
}
func TestHalfDeadReconnectExactlyOneLossPerSocket(t *testing.T) {
	f := testutil.New(t)
	f.SetPingReply("")
	losses := make(chan struct{}, 20)
	retries := make(chan time.Duration, 20)
	start(t, f, mattermost.Options{PingInterval: 20 * time.Millisecond, OnDisconnected: func() { losses <- struct{}{} }, OnRetry: func(d time.Duration) { retries <- d }})
	testutil.Receive(t, losses)
	testutil.Receive(t, retries)
	testutil.Eventually(t, func() bool { n, _, _ := f.Counts(); return n == 2 })
	if len(losses) != 0 || len(retries) != 0 {
		t.Fatal("duplicate loss/reconnect")
	}
	f.SetPingReply(`{}`)
	testutil.Eventually(t, func() bool { _, p, _ := f.Counts(); return p >= 4 })
	n, _, _ := f.Counts()
	if n != 2 {
		t.Fatalf("unexpected reconnect count %d", n)
	}
}
func TestPingDisabledAndCloseReconnect(t *testing.T) {
	f := testutil.New(t)
	start(t, f, mattermost.Options{})
	testutil.Eventually(t, func() bool { _, _, a := f.Counts(); return a == 1 })
	time.Sleep(60 * time.Millisecond)
	_, p, _ := f.Counts()
	if p != 0 {
		t.Fatal("disabled keepalive sent ping")
	}
	f.CloseSockets()
	testutil.Eventually(t, func() bool { n, _, _ := f.Counts(); return n == 2 })
}
func TestBackoffDoublesCapsAndResets(t *testing.T) {
	f := testutil.New(t)
	f.SetReject(true)
	delays := make(chan time.Duration, 20)
	start(t, f, mattermost.Options{ReconnectDelay: 5 * time.Millisecond, MaxReconnectDelay: 20 * time.Millisecond, OnRetry: func(d time.Duration) { delays <- d }})
	for _, want := range []time.Duration{5, 10, 20, 20} {
		if got := testutil.Receive(t, delays); got != want*time.Millisecond {
			t.Fatalf("delay %v want %v ms", got, want)
		}
	}
	f.SetReject(false)
	testutil.Eventually(t, func() bool { _, _, a := f.Counts(); return a == 1 })
	f.CloseSockets()
	if got := testutil.Receive(t, delays); got != 5*time.Millisecond {
		t.Fatalf("backoff did not reset: %v", got)
	}
}
func TestBackfillOldestFirstSkipsOwnAndPersists(t *testing.T) {
	f := testutil.New(t)
	own := testutil.Post("own", 250)
	own.UserID = "bot-user"
	f.SetPosts(testutil.Post("p0", 100), testutil.Post("p1", 200), own, testutil.Post("p2", 300))
	path := state(t, 100)
	events := make(chan mattermost.Event, 10)
	start(t, f, mattermost.Options{StateFile: path, OnPosted: func(_ context.Context, e mattermost.Event) { events <- e }})
	for _, id := range []string{"p1", "p2"} {
		ev := testutil.Receive(t, events)
		if ev.Post.ID != id || ev.SenderName != "alice" {
			t.Fatalf("event %+v", ev)
		}
	}
	if position(path) != "p2" {
		t.Fatal("position not saved")
	}
	if len(events) != 0 {
		t.Fatal("echo delivered")
	}
	// Reconnect performs another fetch and catches posts made offline.
	f.SetPosts(testutil.Post("p3", 400))
	f.CloseSockets()
	if got := testutil.Receive(t, events).Post.ID; got != "p3" {
		t.Fatal(got)
	}
}
func TestFirstConnectRecordsWithoutReplay(t *testing.T) {
	for _, corrupt := range []bool{false, true} {
		t.Run(fmt.Sprint(corrupt), func(t *testing.T) {
			f := testutil.New(t)
			f.SetPosts(testutil.Post("p0", 100), testutil.Post("p1", 200))
			path := state(t, -1)
			if corrupt {
				_ = os.WriteFile(path, []byte(`{"create_at":"bad"}`), 0600)
			}
			events := make(chan mattermost.Event, 10)
			start(t, f, mattermost.Options{StateFile: path, OnPosted: func(_ context.Context, e mattermost.Event) { events <- e }})
			testutil.Eventually(t, func() bool { return position(path) == "p1" })
			if len(events) != 0 {
				t.Fatal("replayed initial history")
			}
		})
	}
}
func TestLiveHeldDuringBackfillAndOverlapDeduped(t *testing.T) {
	f := testutil.New(t)
	release := make(chan struct{})
	f.PostsEntered = make(chan struct{}, 1)
	f.PostsRelease = release
	f.SetPosts(testutil.Post("p1", 200))
	events := make(chan mattermost.Event, 10)
	start(t, f, mattermost.Options{StateFile: state(t, 100), OnPosted: func(_ context.Context, e mattermost.Event) { events <- e }})
	testutil.Receive(t, f.PostsEntered)
	f.Send(testutil.Post("p1", 200))
	f.Send(testutil.Post("p2", 300))
	time.Sleep(20 * time.Millisecond)
	if len(events) != 0 {
		t.Fatal("live delivery escaped backfill hold")
	}
	close(release)
	for _, id := range []string{"p1", "p2"} {
		if got := testutil.Receive(t, events).Post.ID; got != id {
			t.Fatalf("got %s want %s", got, id)
		}
	}
	time.Sleep(20 * time.Millisecond)
	if len(events) != 0 {
		t.Fatal("duplicate overlap delivered")
	}
}
func TestLivePersistenceNeverBackwardsAndMalformedFramesIgnored(t *testing.T) {
	f := testutil.New(t)
	path := state(t, 100)
	events := make(chan mattermost.Event, 10)
	start(t, f, mattermost.Options{StateFile: path, OnPosted: func(_ context.Context, e mattermost.Event) { events <- e }})
	testutil.Eventually(t, func() bool { _, _, a := f.Counts(); return a == 1 })
	f.Raw([]byte(`garbage`))
	f.Raw([]byte(`{"event":"posted","broadcast":{"channel_id":"channel"},"data":{"post":"oops"}}`))
	wrong := testutil.Post("wrong", 500)
	wrong.ChannelID = "other"
	f.Send(wrong)
	own := testutil.Post("own", 600)
	own.UserID = "bot-user"
	f.Send(own)
	for _, p := range []mattermost.Post{testutil.Post("p9", 900), testutil.Post("older", 200), testutil.Post("same-time", 900)} {
		f.Send(p)
		if got := testutil.Receive(t, events).Post.ID; got != p.ID {
			t.Fatal(got)
		}
	}
	if position(path) != "p9" {
		t.Fatal("cursor went backwards or moved on equal timestamp")
	}
}
func TestDeliveredIDsBounded(t *testing.T) {
	f := testutil.New(t)
	events := make(chan mattermost.Event, 510)
	start(t, f, mattermost.Options{OnPosted: func(_ context.Context, e mattermost.Event) { events <- e }})
	testutil.Eventually(t, func() bool { _, _, a := f.Counts(); return a == 1 })
	for i := 0; i < 501; i++ {
		p := testutil.Post(fmt.Sprintf("p%d", i), int64(i))
		f.Send(p)
		testutil.Receive(t, events)
	}
	f.Send(testutil.Post("p500", 500))
	f.Send(testutil.Post("p0", 0))
	if got := testutil.Receive(t, events).Post.ID; got != "p0" {
		t.Fatal("oldest ID not evicted")
	}
	if len(events) != 0 {
		t.Fatal("recent ID not deduped")
	}
}
func TestRESTWireAndBestEffort(t *testing.T) {
	f := testutil.New(t)
	ctx := context.Background()
	c := mattermost.New(mattermost.Options{URL: f.Server.URL, Token: "placeholder-token", ChannelID: "channel"})
	if err := c.React(ctx, "post", ":bookmark:"); err != nil {
		t.Fatal(err)
	}
	if err := c.PostMessage(ctx, "destination", "hello"); err != nil {
		t.Fatal(err)
	}
	c.Typing(ctx)
	other := testutil.Post("other", 300)
	other.ChannelID = "elsewhere"
	f.SetPosts(testutil.Post("p1", 200), other)
	posts, err := c.Search(ctx, "query")
	if err != nil || len(posts) != 1 {
		t.Fatalf("search %v %v", posts, err)
	}
	_, _ = c.Search(ctx, "again")
	_, _ = c.Posts(ctx, 999)
	calls := f.Snapshot()
	teams := 0
	for _, call := range calls {
		switch call.Path {
		case "/api/v4/channels/channel":
			teams++
		case "/api/v4/reactions":
			var body map[string]string
			_ = json.Unmarshal(call.Body, &body)
			if !reflect.DeepEqual(body, map[string]string{"post_id": "post", "emoji_name": "bookmark", "user_id": "bot-user"}) {
				t.Fatal(body)
			}
		case "/api/v4/channels/channel/posts":
			if call.Query != "per_page=200" {
				t.Fatal(call.Query)
			}
		case "/api/v4/teams/team/posts/search":
			var body map[string]any
			_ = json.Unmarshal(call.Body, &body)
			if body["is_or_search"] != false {
				t.Fatal(body)
			}
		}
	}
	if teams != 1 {
		t.Fatal("team not cached")
	}
	f.SetFail("/api/v4/users/ids")
	if len(c.Usernames(ctx, posts)) != 0 {
		t.Fatal("username error was not best effort")
	}
	f.SetFail("/api/v4/users/bot-user/typing")
	c.Typing(ctx)
	f.SetFail("/api/v4/posts")
	if c.PostMessage(ctx, "channel", "hello") == nil {
		t.Fatal("REST failure hidden")
	}
}

func TestFailedBackfillStillFlushesLive(t *testing.T) {
	f := testutil.New(t)
	f.SetFail("/api/v4/channels/channel/posts")
	events := make(chan mattermost.Event, 1)
	start(t, f, mattermost.Options{StateFile: state(t, 100), OnPosted: func(_ context.Context, e mattermost.Event) { events <- e }})
	testutil.Eventually(t, func() bool { _, _, a := f.Counts(); return a == 1 })
	f.Send(testutil.Post("live", 200))
	if got := testutil.Receive(t, events).Post.ID; got != "live" {
		t.Fatal(got)
	}
}

func TestCancellationUnblocksBackfill(t *testing.T) {
	f := testutil.New(t)
	release := make(chan struct{})
	f.PostsRelease = release
	f.PostsEntered = make(chan struct{}, 1)
	c := mattermost.New(mattermost.Options{URL: f.Server.URL, Token: "placeholder-token", ChannelID: "channel", StateFile: state(t, 100)})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	testutil.Receive(t, f.PostsEntered)
	cancel()
	if err := testutil.Receive(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestSharedStateNeverRegresses(t *testing.T) {
	f := testutil.New(t)
	path := state(t, 100)
	events := make(chan mattermost.Event, 4)
	opts := mattermost.Options{StateFile: path, OnPosted: func(_ context.Context, e mattermost.Event) { events <- e }}
	start(t, f, opts)
	start(t, f, opts)
	testutil.Eventually(t, func() bool { _, _, a := f.Counts(); return a == 2 })
	f.Send(testutil.Post("newest", 900))
	testutil.Receive(t, events)
	testutil.Receive(t, events)
	f.Send(testutil.Post("older", 200))
	testutil.Receive(t, events)
	testutil.Receive(t, events)
	if position(path) != "newest" {
		t.Fatal("shared cursor regressed")
	}
}
