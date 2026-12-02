package mattermost

import (
	"context"
	"encoding/json"
	"log"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// Run owns delivery state. Call once, and cancel its context to stop and join
// all per-socket workers. Reconnect attempts are serialized in this loop.
func (c *Client) Run(ctx context.Context) error {
	if err := c.FetchBotID(ctx); err != nil {
		return err
	}
	delay := c.opts.ReconnectDelay
	for ctx.Err() == nil {
		ws, _, err := websocket.Dial(ctx, strings.Replace(c.opts.URL, "http", "ws", 1)+"/api/v4/websocket", &websocket.DialOptions{HTTPClient: c.http})
		if err == nil {
			delay = c.opts.ReconnectDelay
			c.socket(ctx, ws)
		}
		if ctx.Err() != nil {
			break
		}
		if c.opts.OnRetry != nil {
			c.opts.OnRetry(delay)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		delay = min(delay*2, c.opts.MaxReconnectDelay)
	}
	return nil
}
func (c *Client) send(ctx context.Context, ws *websocket.Conn, action string) error {
	v := map[string]any{"seq": c.seq, "action": action}
	c.seq++
	if action == "authentication_challenge" {
		v["data"] = map[string]string{"token": c.opts.Token}
	}
	b, _ := json.Marshal(v)
	return ws.Write(ctx, websocket.MessageText, b)
}

type backfillResult struct {
	posts []Post
	names map[string]string
	last  *position
	err   error
}

func (c *Client) socket(parent context.Context, ws *websocket.Conn) {
	ctx, cancel := context.WithCancel(parent)
	var once sync.Once
	loss := func() {
		once.Do(func() {
			cancel()
			_ = ws.CloseNow()
			if c.opts.OnDisconnected != nil {
				c.opts.OnDisconnected()
			}
		})
	}
	defer loss()
	ws.SetReadLimit(8 << 20)
	if c.send(ctx, ws, "authentication_challenge") != nil {
		return
	}
	if c.opts.OnConnected != nil {
		c.opts.OnConnected()
	}
	var awaiting atomic.Bool
	live := make(chan Event, 256)
	backfilled := make(chan backfillResult, 1)
	var workers sync.WaitGroup
	workers.Go(func() {
		defer loss()
		for {
			_, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			awaiting.Store(false)
			if ev, ok := c.parse(b); ok {
				select {
				case live <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
	})
	workers.Go(func() {
		r := backfillResult{last: loadPosition(c.opts.StateFile)}
		if c.opts.StateFile != "" {
			r.posts, r.err = c.Posts(ctx, 50)
			if r.err == nil && r.last != nil {
				r.names = c.Usernames(ctx, r.posts)
			}
		}
		backfilled <- r
	})
	// Ensure cancellation precedes joining even when a callback/write fails.
	defer func() { loss(); workers.Wait() }()
	var tick <-chan time.Time
	if c.opts.PingInterval > 0 {
		t := time.NewTicker(c.opts.PingInterval)
		defer t.Stop()
		tick = t.C
	}
	holding := true
	pending := []Event{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			if awaiting.Swap(true) {
				log.Print("ping unanswered; reconnecting")
				return
			}
			if c.send(ctx, ws, "ping") != nil {
				return
			}
		case ev := <-live:
			if holding {
				pending = append(pending, ev)
			} else {
				c.deliver(ctx, ev)
			}
		case r := <-backfilled:
			if r.err != nil {
				log.Print("backfill failed")
			} else if r.last == nil {
				if len(r.posts) > 0 {
					savePosition(c.opts.StateFile, r.posts[0])
				}
			} else {
				sort.SliceStable(r.posts, func(i, j int) bool { return r.posts[i].CreateAt < r.posts[j].CreateAt })
				for _, p := range r.posts {
					if p.CreateAt > r.last.CreateAt && p.ID != r.last.PostID {
						c.deliver(ctx, Event{p, r.names[p.UserID]})
					}
				}
			}
			holding = false
			for _, ev := range pending {
				c.deliver(ctx, ev)
			}
			pending = nil
		}
	}
}
func (c *Client) parse(b []byte) (Event, bool) {
	var frame struct {
		Event     string `json:"event"`
		Broadcast struct {
			ChannelID string `json:"channel_id"`
		} `json:"broadcast"`
		Data struct {
			Post   string `json:"post"`
			Sender string `json:"sender_name"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &frame) != nil || frame.Event != "posted" || frame.Broadcast.ChannelID != c.opts.ChannelID {
		return Event{}, false
	}
	var p Post
	if json.Unmarshal([]byte(frame.Data.Post), &p) != nil || p.ID == "" || p.ChannelID != c.opts.ChannelID {
		return Event{}, false
	}
	return Event{p, frame.Data.Sender}, true
}
func (c *Client) deliver(ctx context.Context, ev Event) {
	p := ev.Post
	if ctx.Err() != nil || p.UserID == c.BotID() || c.delivered[p.ID] {
		return
	}
	c.delivered[p.ID] = true
	c.order = append(c.order, p.ID)
	if len(c.order) > 500 {
		delete(c.delivered, c.order[0])
		c.order = c.order[1:]
	}
	savePosition(c.opts.StateFile, p)
	if c.opts.OnPosted != nil {
		c.opts.OnPosted(ctx, ev)
	}
}
