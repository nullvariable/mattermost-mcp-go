package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nullvariable/mattermost-mcp-go/internal/tailauth"
)

type remoteSession struct {
	*mcp.StreamableServerTransport
	session *mcp.ServerSession
	conn    *extensionConnection
	hub     *notificationHub
	once    sync.Once
}

// The SDK HTTP transport rejects unknown methods before the connection
// decorator can read them. Handle the private notification here, after the
// tailauth handler has authenticated this request and checked session ownership.
func (s *remoteSession) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "Invalid or oversized request", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var msg struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if json.Unmarshal(body, &msg) == nil && msg.JSONRPC == "2.0" && len(msg.ID) == 0 && msg.Method == permissionRequest && len(msg.Params) > 0 && msg.Params[0] == '{' {
			select {
			case s.conn.permission <- msg.Params:
				w.WriteHeader(http.StatusAccepted)
			case <-r.Context().Done():
				http.Error(w, "Request cancelled", http.StatusRequestTimeout)
			}
			return
		}
	}
	s.StreamableServerTransport.ServeHTTP(w, r)
}

func (s *remoteSession) Close() error {
	var err error
	s.once.Do(func() { s.hub.remove(s.conn); err = s.session.Close() })
	return err
}

type notificationHub struct {
	mu    sync.Mutex
	conns map[*extensionConnection]bool
}

func (h *notificationHub) add(c *extensionConnection) { h.mu.Lock(); h.conns[c] = true; h.mu.Unlock() }
func (h *notificationHub) remove(c *extensionConnection) {
	h.mu.Lock()
	delete(h.conns, c)
	h.mu.Unlock()
}
func (h *notificationHub) notify(ctx context.Context, method string, params any) error {
	h.mu.Lock()
	all := make([]*extensionConnection, 0, len(h.conns))
	for c := range h.conns {
		all = append(all, c)
	}
	h.mu.Unlock()
	var err error
	for _, c := range all {
		err = errors.Join(err, c.Notify(ctx, method, params))
	}
	return err
}

// ServeTailnet shares one Mattermost worker and tool implementation across stdio
// and all authenticated HTTP sessions. Remote-only clients need not initialize stdio.
func (b *Bridge) ServeTailnet(parent context.Context, transport mcp.Transport, rt *tailauth.Runtime) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	b.lifetime = ctx
	defer b.typing.Stop()
	permissions := make(chan json.RawMessage, 64)
	hub := &notificationHub{conns: map[*extensionConnection]bool{}}
	b.notify = hub.notify
	ext := &extensionTransport{base: transport, permission: permissions}
	stdio, e := b.newServer(nil).Connect(ctx, ext, nil)
	if e != nil {
		return e
	}
	defer stdio.Close()
	hub.add(ext.conn)
	stdioDone := make(chan error, 1)
	go func() { stdioDone <- stdio.Wait() }()
	// Refuse startup before exposing tools if Mattermost identity lookup fails.
	if e = b.client.FetchBotID(ctx); e != nil {
		return e
	}
	handler := tailauth.NewHandler(rt.WhoIs, b.cfg.TSNET.Allow, func(id string) (tailauth.Session, error) {
		t := &mcp.StreamableServerTransport{SessionID: id}
		wrap := &extensionTransport{base: t, permission: permissions}
		session, e := b.newServer(nil).Connect(ctx, wrap, nil)
		if e != nil {
			return nil, e
		}
		s := &remoteSession{StreamableServerTransport: t, session: session, conn: wrap.conn, hub: hub}
		hub.add(wrap.conn)
		return s, nil
	})
	defer handler.Close()
	httpDone := make(chan error, 1)
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10, ErrorLog: log.New(discardLog{}, "", 0)}
	if rt.Listener != nil {
		go func() { httpDone <- server.Serve(rt.Listener) }()
		defer server.Close()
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
	var result error
	select {
	case <-ctx.Done():
	case result = <-stdioDone:
	case result = <-rt.Failed:
	case result = <-httpDone:
		if errors.Is(result, http.ErrServerClosed) {
			result = nil
		}
	case result = <-mmDone:
		return result
	}
	cancel()
	<-mmDone
	return result
}

type discardLog struct{}

func (discardLog) Write(p []byte) (int, error) { return len(p), nil }
