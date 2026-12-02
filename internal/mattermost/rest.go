// Package mattermost implements REST and resilient websocket channel delivery.
package mattermost

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type Post struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
	UserID    string `json:"user_id"`
	Message   string `json:"message"`
	CreateAt  int64  `json:"create_at"`
	RootID    string `json:"root_id"`
	Type      string `json:"type,omitempty"`
}
type Event struct {
	Post       Post
	SenderName string
}
type Options struct {
	URL, Token, ChannelID, StateFile string
	PingInterval                     time.Duration
	ReconnectDelay                   time.Duration
	MaxReconnectDelay                time.Duration
	HTTPClient                       *http.Client
	OnPosted                         func(context.Context, Event)
	OnConnected, OnDisconnected      func()
	// OnRetry observes the actual scheduled delay, useful for diagnostics/tests.
	OnRetry func(time.Duration)
}
type Client struct {
	opts          Options
	http          *http.Client
	mu            sync.Mutex
	botID, teamID string
	seq           int
	delivered     map[string]bool
	order         []string
}

func New(o Options) *Client {
	o.URL = strings.TrimRight(o.URL, "/")
	if o.ReconnectDelay <= 0 {
		o.ReconnectDelay = time.Second
	}
	if o.MaxReconnectDelay <= 0 {
		o.MaxReconnectDelay = 30 * time.Second
	}
	h := o.HTTPClient
	if h == nil {
		h = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{opts: o, http: h, seq: 1, delivered: map[string]bool{}}
}
func (c *Client) request(ctx context.Context, method, path string, body, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.opts.URL+"/api/v4"+path, r)
	if err != nil {
		return fmt.Errorf("invalid REST request")
	}
	req.Header.Set("Authorization", "Bearer "+c.opts.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("Mattermost %s request failed", method)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("Mattermost %s: HTTP %d", method, res.StatusCode)
	}
	if out != nil {
		if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(out); err != nil {
			return fmt.Errorf("invalid Mattermost JSON response: %w", err)
		}
	}
	return nil
}
func (c *Client) FetchBotID(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.botID != "" {
		return nil
	}
	var u struct {
		ID string `json:"id"`
	}
	if err := c.request(ctx, "GET", "/users/me", nil, &u); err != nil {
		return err
	}
	if u.ID == "" {
		return fmt.Errorf("Mattermost bot user has no id")
	}
	c.botID = u.ID
	return nil
}
func (c *Client) BotID() string { c.mu.Lock(); defer c.mu.Unlock(); return c.botID }
func (c *Client) PostMessage(ctx context.Context, channel, text string) error {
	return c.request(ctx, "POST", "/posts", map[string]string{"channel_id": channel, "message": text}, nil)
}
func (c *Client) React(ctx context.Context, post, emoji string) error {
	if err := c.FetchBotID(ctx); err != nil {
		return err
	}
	return c.request(ctx, "POST", "/reactions", map[string]string{"user_id": c.BotID(), "post_id": post, "emoji_name": strings.Trim(emoji, ":")}, nil)
}

type postList struct {
	Order []string        `json:"order"`
	Posts map[string]Post `json:"posts"`
}

func (p postList) ordered(channel string) []Post {
	out := []Post{}
	for _, id := range p.Order {
		if v, ok := p.Posts[id]; ok && (channel == "" || v.ChannelID == channel) {
			out = append(out, v)
		}
	}
	return out
}
func (c *Client) Posts(ctx context.Context, limit int) ([]Post, error) {
	if limit == 0 {
		limit = 50
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 200 {
		limit = 200
	}
	var p postList
	err := c.request(ctx, "GET", fmt.Sprintf("/channels/%s/posts?per_page=%d", url.PathEscape(c.opts.ChannelID), limit), nil, &p)
	return p.ordered(c.opts.ChannelID), err
}
func (c *Client) team(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.teamID != "" {
		return c.teamID, nil
	}
	var ch struct {
		TeamID string `json:"team_id"`
	}
	err := c.request(ctx, "GET", "/channels/"+url.PathEscape(c.opts.ChannelID), nil, &ch)
	if err == nil && ch.TeamID == "" {
		err = fmt.Errorf("Mattermost channel has no team_id")
	}
	if err == nil {
		c.teamID = ch.TeamID
	}
	return c.teamID, err
}
func (c *Client) Search(ctx context.Context, query string) ([]Post, error) {
	team, err := c.team(ctx)
	if err != nil {
		return nil, err
	}
	var p postList
	err = c.request(ctx, "POST", "/teams/"+url.PathEscape(team)+"/posts/search", map[string]any{"terms": query, "is_or_search": false}, &p)
	return p.ordered(c.opts.ChannelID), err
}
func (c *Client) Usernames(ctx context.Context, posts []Post) map[string]string {
	names := map[string]string{}
	seen := map[string]bool{}
	ids := []string{}
	for _, p := range posts {
		if p.UserID != "" && !seen[p.UserID] {
			ids = append(ids, p.UserID)
			seen[p.UserID] = true
		}
	}
	if len(ids) == 0 {
		return names
	}
	var users []struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	}
	if c.request(ctx, "POST", "/users/ids", ids, &users) == nil {
		for _, u := range users {
			names[u.ID] = u.Username
		}
	}
	return names
}
func (c *Client) Typing(ctx context.Context) {
	if id := c.BotID(); id != "" {
		_ = c.request(ctx, "POST", "/users/"+url.PathEscape(id)+"/typing", map[string]string{"channel_id": c.opts.ChannelID}, nil)
	}
}
