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
	"github.com/nullvariable/mattermost-mcp-go/internal/tailauth"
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
	if cfg.TSNET == nil {
		err = bridge.New(cfg).Serve(ctx, &mcp.StdioTransport{})
	} else {
		err = serveTailnet(ctx, cfg)
	}
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func serveTailnet(ctx context.Context, cfg config.Config) error {
	rt, err := tailauth.Start(ctx, cfg.TSNET, cfg.URL)
	if err != nil {
		return err
	}
	defer rt.Close()
	return bridge.NewWithHTTPClient(cfg, rt.Client).ServeTailnet(ctx, &mcp.StdioTransport{}, rt)
}
