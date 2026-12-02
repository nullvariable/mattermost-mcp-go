package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/nullvariable/mattermost-mcp-go/internal/bridge"
	"github.com/nullvariable/mattermost-mcp-go/internal/config"
)

func main() {
	log.SetPrefix("[mattermost-mcp] ")
	log.SetFlags(0)
	cfg, err := config.Load()
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err = bridge.New(cfg).Serve(ctx, &mcp.StdioTransport{}); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
