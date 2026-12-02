# Mattermost MCP Go

A stdio MCP server bridging one Mattermost channel to an agent. Incoming posts
become `notifications/claude/channel` events; the agent can reply, post, react,
read history, or search through five MCP tools. Permission prompts and verdicts
use the experimental Claude channel permission notifications.

The core port is implemented and tested against local HTTP/websocket servers and
an official MCP SDK client launching the executable over stdio. All 14 behaviors
in [the port brief](docs/PORTING.md) have automated coverage. No live Mattermost
installation or interactive agent runtime was used for validation.

The client must understand the experimental channel notifications to receive
chat. Ordinary MCP clients can use the tools but may ignore inbound messages.
The server supports the stateful MCP versions `2025-11-25`, `2025-06-18`,
`2025-03-26`, and `2024-11-05`.

## Build and test

Go 1.27.4 or newer (as selected by go.mod); Linux is the tested platform. File locking uses Unix APIs;
Windows builds are not supported. The executable does not require cgo.

```sh
export PATH="/usr/local/go/bin:$PATH"
CGO_ENABLED=0 go build ./...
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go build -trimpath -o bin/mattermost-mcp ./cmd/mattermost-mcp
```

For a race-detector run, use `go test -race ./...` with a C compiler available.
That test instrumentation requires cgo; the production binary does not.

To keep all Go caches and temporary test files inside this checkout:

```sh
mkdir -p .local/gopath .local/gocache .local/tmp
export GOPATH="$PWD/.local/gopath"
export GOCACHE="$PWD/.local/gocache"
export TMPDIR="$PWD/.local/tmp"
```

Optional embedded tsnet provides tailnet HTTPS MCP access and Mattermost device
verification. See [Tailscale authentication](docs/tailscale-auth.md) for the locked
environment contract, deployment instructions and integration limits. No live
tailnet has been used for validation.

## Configuration and running

| Environment variable | Default | Purpose |
|---|---|---|
| `MATTERMOST_URL` | Required | HTTP(S) base URL; trailing slashes removed |
| `MATTERMOST_BOT_TOKEN` | Required | Bot bearer token |
| `MATTERMOST_CHANNEL_ID` | Required | Channel to bridge |
| `MATTERMOST_STATE_DIR` | `~/.claude/channels/mattermost` | Configuration and last-seen state |
| `MATTERMOST_PING_INTERVAL_MS` | `30000` | Application ping interval in milliseconds; `0` disables |
| `MATTERMOST_ALLOW_SYSTEM_EVENTS` | Unset | Suppress system posts unless `all` or a comma-separated list of allowed types |
| `MATTERMOST_INBOUND_PREFIX` | Unset | Trimmed standing instruction prepended with a blank line; blank is a byte-identical no-op |

The optional `$MATTERMOST_STATE_DIR/.env` accepts literal `KEY=VALUE` lines.
Existing environment variables win, including explicitly empty values. There is
no shell expansion or quote removal. Select the state directory in the process
environment before loading the file. Missing required values print a clear
stderr error and exit with status 1. Malformed URLs, unsafe channel filenames,
and negative/invalid ping intervals are rejected.

Example MCP client configuration (replace every placeholder):

```json
{
  "mcpServers": {
    "mattermost": {
      "command": "/path/to/mattermost-mcp-go/bin/mattermost-mcp",
      "env": {
        "MATTERMOST_URL": "https://mattermost.example.invalid",
        "MATTERMOST_BOT_TOKEN": "placeholder-bot-token",
        "MATTERMOST_CHANNEL_ID": "placeholder-channel-id",
        "MATTERMOST_STATE_DIR": "/path/to/private/mattermost-state"
      }
    }
  }
}
```

The executable expects MCP JSON-RPC on stdin and writes only MCP messages to
stdout. Logs go to stderr. After the client sends `notifications/initialized`,
it fetches the bot ID and connects to Mattermost. Closing stdin or sending
SIGINT/SIGTERM shuts it down. Failure to fetch the initial bot identity exits;
websocket connection failures retry with exponential backoff.

An optional `access.json` in the state directory controls inbound senders:

```json
{"allowFrom": ["placeholder-user-id"], "policy": "allowlist"}
```

`open` admits everyone. Missing or corrupt files fall back to open. This file is
read at startup; restart after changing it. System-event suppression precedes
sender gating, claims, typing, and notification delivery.

State is written to `last-seen-<channel-id>.json`, with an adjacent `.lock` file
for cross-process cursor protection. Atomic claims under
`/tmp/mm-channel-dedup-<channel-id>/<post-id>` suppress duplicate deliveries
across processes sharing that directory; only the newest 500 claims are kept.
Runtime state is private to the OS user. Tests use repository-local temporary
locations when `TMPDIR` is configured as above.

## Tools and delivery

| Tool | Arguments | Result |
|---|---|---|
| `reply` | `channel_id`, `text` | Sends an unthreaded message; `sent` |
| `post` | `text` | Sends to the configured channel; `sent` |
| `react` | `post_id`, `emoji` | Adds a reaction, stripping surrounding colons; `reacted` |
| `history` | Optional numeric `limit` | Default 50, capped at 200; oldest-first UTC transcript |
| `search` | `query` | Channel-filtered results with match count and oldest-first transcript |

Empty reply/post text and blank search queries are tool errors. Any
reply/post/react invocation stops the local typing indicator, including invalid
or failed calls. Otherwise typing repeats every four seconds, stopping after
five minutes. A new inbound post restarts that deadline.

First connection without valid saved state records the newest post without
replaying history. Every subsequent connection fetches up to 50 posts newer
than the saved timestamp, oldest first; live posts wait until backfill finishes.
Bot echoes and recently delivered IDs are filtered. History/search collapse
newlines and display unknown users as `user:<first 8 chars>`.

The channel notification includes `content` and metadata `channel_id`,
`post_id`, `user_id`, `username`, and an ISO 8601 UTC `ts`. Incoming permission
requests post a `yes <id>` / `no <id>` prompt. Matching verdicts are consumed as
permission notifications, never forwarded as chat. The five-letter ID alphabet
excludes `l`; matching is case-insensitive.

## Boundaries

Not implemented: tmux injection and direct commands, attachment downloads,
GlitchTip/Sentry, and cross-process typing stop markers. Attachment-only inbound posts may have empty content.
There are no placeholder implementations for required features.

Backfill is limited to 50 posts and uses a strict timestamp comparison, so long
outages and equal-timestamp boundary posts can be missed. Claims and state are
recorded before agent acknowledgement; crashes can lose a claimed notification.
Dedupe is bounded and is not an exactly-once delivery guarantee. See
[PORT-NOTES.md](PORT-NOTES.md) for design decisions, measurements, test mapping,
and remaining gaps.

MIT licensed; original license preserved.
