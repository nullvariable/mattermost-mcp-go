// Package bridge exposes the Mattermost channel over the official MCP SDK.
package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nullvariable/mattermost-mcp-go/internal/config"
	"github.com/nullvariable/mattermost-mcp-go/internal/inbound"
	"github.com/nullvariable/mattermost-mcp-go/internal/mattermost"
)

type Bridge struct {
	cfg      config.Config
	client   *mattermost.Client
	typing   *typer
	access   inbound.Access
	allow    inbound.SystemAllowlist
	dedupDir string
	notify   func(context.Context, string, any) error
	lifetime context.Context
}

func New(cfg config.Config) *Bridge { return NewWithHTTPClient(cfg, nil) }

func NewWithHTTPClient(cfg config.Config, client *http.Client) *Bridge {
	b := &Bridge{cfg: cfg, access: inbound.LoadAccess(filepath.Join(cfg.StateDir, "access.json")), allow: inbound.ParseSystemAllowlist(cfg.SystemEvents), dedupDir: filepath.Join("/tmp", "mm-channel-dedup-"+cfg.ChannelID)}
	b.client = mattermost.New(mattermost.Options{HTTPClient: client, URL: cfg.URL, Token: cfg.Token, ChannelID: cfg.ChannelID, StateFile: filepath.Join(cfg.StateDir, "last-seen-"+cfg.ChannelID+".json"), PingInterval: cfg.PingInterval, OnPosted: b.onPosted, OnConnected: func() { log.Print("Mattermost websocket connected") }, OnDisconnected: func() { log.Print("Mattermost websocket disconnected") }})
	b.typing = &typer{interval: 4 * time.Second, max: 5 * time.Minute, send: b.client.Typing}
	return b
}
func (b *Bridge) onPosted(ctx context.Context, ev mattermost.Event) {
	p := ev.Post
	if b.allow.Suppressed(p.Type) || !b.access.Allowed(p.UserID) {
		return
	}
	if !inbound.Claim(b.dedupDir, p.ID) {
		return
	}
	typingContext := b.lifetime
	if typingContext == nil {
		typingContext = ctx
	}
	b.typing.Start(typingContext)
	var err error
	if id, behavior, ok := inbound.Verdict(p.Message); ok {
		err = b.notify(ctx, "notifications/claude/channel/permission", map[string]string{"request_id": id, "behavior": behavior})
	} else {
		err = b.notify(ctx, "notifications/claude/channel", map[string]any{"content": inbound.Prefix(p.Message, b.cfg.Prefix), "meta": map[string]string{"channel_id": p.ChannelID, "post_id": p.ID, "user_id": p.UserID, "username": ev.SenderName, "ts": time.UnixMilli(p.CreateAt).UTC().Format("2006-01-02T15:04:05.000Z")}})
	}
	if err != nil {
		log.Print("channel notification failed")
	}
}
func (b *Bridge) permission(ctx context.Context, raw json.RawMessage) {
	var p struct {
		RequestID    *string `json:"request_id"`
		ToolName     *string `json:"tool_name"`
		Description  *string `json:"description"`
		InputPreview *string `json:"input_preview"`
	}
	if json.Unmarshal(raw, &p) != nil || p.RequestID == nil || p.ToolName == nil || p.Description == nil || p.InputPreview == nil {
		return
	}
	prompt := fmt.Sprintf("🔒 Claude wants to run **%s**: %s\n\nReply `yes %s` or `no %s`", *p.ToolName, *p.Description, *p.RequestID, *p.RequestID)
	if b.client.PostMessage(ctx, b.cfg.ChannelID, prompt) != nil {
		log.Print("permission prompt failed")
	}
}
func result(text string, isError bool) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: isError}
}
func (b *Bridge) call(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	name := req.Params.Name
	if name == "reply" || name == "post" || name == "react" {
		b.typing.Stop()
	}
	var args struct {
		ChannelID string   `json:"channel_id"`
		Text      string   `json:"text"`
		PostID    string   `json:"post_id"`
		Emoji     string   `json:"emoji"`
		Limit     *float64 `json:"limit"`
		Query     string   `json:"query"`
	}
	raw := req.Params.Arguments
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return result("error: invalid tool arguments", true), nil
	}
	var err error
	var posts []mattermost.Post
	switch name {
	case "reply", "post":
		if strings.TrimSpace(args.Text) == "" {
			return result(fmt.Sprintf("error: %s text is empty. Do not call the %s tool with empty text — stay silent instead.", name, name), true), nil
		}
		channel := b.cfg.ChannelID
		if name == "reply" {
			channel = args.ChannelID
			if channel == "" {
				return result("error: reply requires channel_id", true), nil
			}
		}
		err = b.client.PostMessage(ctx, channel, args.Text)
		if err == nil {
			return result("sent", false), nil
		}
	case "react":
		if args.PostID == "" || args.Emoji == "" {
			return result("error: react requires both post_id and emoji", true), nil
		}
		err = b.client.React(ctx, args.PostID, args.Emoji)
		if err == nil {
			return result("reacted", false), nil
		}
	case "history":
		limit := 50
		if args.Limit != nil {
			n := math.Floor(*args.Limit)
			if n != 0 {
				limit = int(max(1, min(200, n)))
			}
		}
		posts, err = b.client.Posts(ctx, limit)
		if err == nil {
			return result(inbound.FormatPosts(posts, b.client.Usernames(ctx, posts)), false), nil
		}
	case "search":
		query := strings.TrimSpace(args.Query)
		if query == "" {
			return result("error: search requires a non-empty query", true), nil
		}
		posts, err = b.client.Search(ctx, query)
		if err == nil {
			return result(fmt.Sprintf("%d match(es) for \"%s\":\n", len(posts), query)+inbound.FormatPosts(posts, b.client.Usernames(ctx, posts)), false), nil
		}
	default:
		return result("error: unknown tool", true), nil
	}
	return result("error: "+err.Error(), true), nil
}

// Serve waits for the MCP initialized notification before starting Mattermost.
// SDK protocol versions are restricted to the stateful initialize contract.
func (b *Bridge) Serve(parent context.Context, transport mcp.Transport) error {
	ctx, cancel := context.WithCancel(parent)
	b.lifetime = ctx
	defer cancel()
	defer b.typing.Stop()
	ready := make(chan struct{})
	var once sync.Once
	s := b.newServer(func(context.Context, *mcp.InitializedRequest) { once.Do(func() { close(ready) }) })
	permissions := make(chan json.RawMessage, 64)
	ext := &extensionTransport{base: transport, permission: permissions}
	session, err := s.Connect(ctx, ext, nil)
	if err != nil {
		return err
	}
	defer session.Close()
	b.notify = ext.conn.Notify
	done := make(chan error, 1)
	go func() { done <- session.Wait() }()
	select {
	case <-ctx.Done():
		return nil
	case err := <-done:
		return err
	case <-ready:
	}
	mmDone := make(chan error, 1)
	go func() { mmDone <- b.client.Run(ctx) }()
	var workers sync.WaitGroup
	workers.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case p := <-permissions:
				b.permission(ctx, p)
			}
		}
	})
	defer func() { cancel(); workers.Wait() }()
	select {
	case <-ctx.Done():
		<-mmDone
		return nil
	case err := <-done:
		cancel()
		<-mmDone
		return err
	case err := <-mmDone:
		return err
	}
}

func (b *Bridge) newServer(initialized func(context.Context, *mcp.InitializedRequest)) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "mattermost", Version: "0.1.0"}, &mcp.ServerOptions{Instructions: instructions, Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}, Experimental: map[string]any{"claude/channel": map[string]any{}, "claude/channel/permission": map[string]any{}}}, SupportedProtocolVersions: []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}, InitializedHandler: initialized})
	var defs []*mcp.Tool
	if err := json.Unmarshal([]byte(toolJSON), &defs); err != nil {
		panic(err)
	}
	for _, t := range defs {
		s.AddTool(t, b.call)
	}
	return s
}
