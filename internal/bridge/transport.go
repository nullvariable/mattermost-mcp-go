package bridge

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const permissionRequest = "notifications/claude/channel/permission_request"

// extensionTransport delegates framing and I/O to the official transport.
// Only the private permission notification is intercepted before SDK dispatch.
type extensionTransport struct {
	base       mcp.Transport
	permission chan json.RawMessage
	conn       *extensionConnection
}

func (t *extensionTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	c, err := t.base.Connect(ctx)
	if err != nil {
		return nil, err
	}
	t.conn = &extensionConnection{Connection: c, permission: t.permission}
	return t.conn, nil
}

type extensionConnection struct {
	mcp.Connection
	mu         sync.Mutex
	permission chan json.RawMessage
}

func (c *extensionConnection) Read(ctx context.Context) (jsonrpc.Message, error) {
	for {
		msg, err := c.Connection.Read(ctx)
		if err != nil {
			return nil, err
		}
		if r, ok := msg.(*jsonrpc.Request); ok && !r.ID.IsValid() && r.Method == permissionRequest {
			select {
			case c.permission <- r.Params:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			continue
		}
		return msg, nil
	}
}
func (c *extensionConnection) Write(ctx context.Context, msg jsonrpc.Message) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Connection.Write(ctx, msg)
}
func (c *extensionConnection) Notify(ctx context.Context, method string, params any) error {
	b, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.Write(ctx, &jsonrpc.Request{Method: method, Params: b})
}
