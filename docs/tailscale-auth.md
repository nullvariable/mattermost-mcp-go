# Optional Tailscale identity authentication

The bridge retains stdio and can expose the same five MCP tools and instructions
at `https://<actual-node-DNS-name>:<port>/mcp`, using Streamable HTTP and SSE
notifications. Tailnet identity authorizes remote MCP clients. The Mattermost bot
token and the existing Mattermost sender access rules still apply independently.

`LISTEN` enables inbound client authentication; `EXPECT_MM_DEVICE` independently
enables outbound Mattermost device verification. With no `MATTERMOST_TSNET_*`
settings, the existing stdio path runs without starting a node, listener or
identity lookup. Tailscale is compiled into the binary even when disabled.

## Locked environment contract

The state-directory `.env` loader supplies values; process environment wins.
Every TSNET value is trimmed. Unset differs from explicitly empty: an empty
value, unknown `MATTERMOST_TSNET_*` name, or configuration enabling neither half
fails startup. Diagnostics do not echo the auth key.

| Variable | Default | Meaning |
| --- | --- | --- |
| `MATTERMOST_TSNET_AUTHKEY` | unset | Required for either half, even with saved state. Must start with `tskey-`. Supply an ephemeral-device enrollment key; the control plane enforces validity, expiry, reuse and ephemeral status. |
| `MATTERMOST_TSNET_LISTEN` | unset | Enables HTTPS MCP; only `:<decimal port>` with port 1–65535 is accepted. No bind host or URL. |
| `MATTERMOST_TSNET_ALLOW` | unset | Required with LISTEN, invalid without it. Comma-separated OR rules below; no implicit allow-all. |
| `MATTERMOST_TSNET_HOSTNAME` | `mattermost-mcp-<first 8 characters of MATTERMOST_CHANNEL_ID>` | Node hostname: ASCII letters, digits and hyphens, starting/ending with a letter or digit. Tailscale can disambiguate the DNS name. |
| `MATTERMOST_TSNET_STATE_DIR` | `<effective MATTERMOST_STATE_DIR>/tsnet` | Persistent private node state. The effective Mattermost default is `~/.claude/channels/mattermost`. Relative overrides resolve from the working directory. One process per directory. |
| `MATTERMOST_TSNET_EXPECT_MM_DEVICE` | unset | Enables service verification against WhoIs `Node.Hostinfo.Hostname`, case-insensitive, ignoring one terminal dot. Requires HTTPS MATTERMOST_URL without embedded credentials. This is the device hostname, not necessarily its MagicDNS FQDN. |
| `MATTERMOST_TSNET_CONTROL_URL` | unset | Optional HTTP(S) control-plane URL passed to tsnet's ControlURL. No credentials or fragment. Unset selects the default control plane. Custom control planes still require identity checks. |

ALLOW trims each rule and matches any one of them:

- `user:agent@example.invalid`: exact, case-sensitive WhoIs LoginName, only for
  untagged nodes. Tagged nodes cannot inherit their enrolling user's authority.
- `tag:agents`: exact Node.Tags entry; the whole rule is the tag. Do not double
  the prefix (`tag:tag:agents`).
- `device:workstation`: exact Hostinfo.Hostname, case-insensitive. Hostname
  syntax only: no wildcard, port or URL.
- `*`: any successfully identified device. This deliberately grants broad access.

Empty entries (including a trailing comma) and malformed rules fail startup.
WhoIs errors, timeouts, unknown addresses, malformed identity data, missing stable
ID or missing hostname deny and log, including under `*`. Typed LocalAPI decoding
rejects malformed tags. Every HTTP request is authenticated again. Sessions are
bound to the stable node ID; a session ID alone grants no access. Browser Origin
headers are refused and only `/mcp` is exposed. Forwarded identity/address headers
are ignored.

## Embedded Go mechanism

This implementation pins `tailscale.com v1.106.3` and MCP Go SDK `v1.9.0`.
`tsnet.Server` receives Hostname, AuthKey, **Dir** and ControlURL. `Up` has a
35-second startup deadline. The node's `LocalClient()` supplies typed WhoIs,
status and certificate APIs; WhoIs calls have a five-second deadline.

`Server.Listen("tcp", ":8443")` returns **plain TCP**, not automatic TLS.
The runtime wraps it with `tls.NewListener`, TLS 1.2 minimum, and LocalClient's
GetCertificate callback. Startup checks MagicDNS and certificate provisioning
availability. Certificate retrieval happens during TLS handshakes; successful
startup alone does not prove issuance works. HTTP RemoteAddr retains the actual
peer IP/port and is resolved through this same node's WhoIs on each request.

The TypeScript implementation launches a child tailscaled, manages a CLI and
Unix socket, serves a loopback HTTP backend through Tailscale Serve, and trusts
Serve's overwritten X-Forwarded-For. Go needs none of those boundaries: the
embedded listener provides the peer address directly. There is no Serve route,
Funnel, loopback MCP backend, temporary enrollment-key file, or child lifecycle.
This is cleaner because identity policy can operate directly on the connection
owned by the embedded node, without proxy-header trust or CLI orchestration.

The authenticated handler owns sessions and delegates standard MCP traffic to
SDK StreamableServerTransport. A connection decorator sends private channel
notifications. A small HTTP adapter accepts the private permission-request
notification after authentication and session ownership checks, because the SDK
otherwise rejects unknown methods before the decorator sees them. One Mattermost
worker and permission queue serve stdio and remote sessions; notifications fan
out to both. Remote clients can initialize before stdio initializes. Closing
stdio ends the process, so remote deployments must keep stdin open.

For outbound verification, the Mattermost URL must select exactly one peer in
the authenticated netmap by tailnet IP, full MagicDNS name, or unambiguous short
name. Arbitrary aliases, public destinations, service VIPs and subnet-router
hosts are unsupported. Startup verifies the expected device and pins its IP and
stable ID for this process. An injected HTTP transport serves both REST and WSS:
it rejects unexpected authorities, disables ambient proxies, checks WhoIs before
each new dial, uses `Server.Dial`, verifies the returned remote address, and
checks identity again before releasing the connection. TLS still validates the
original URL hostname and CA. REST redirects are rejected. There is no direct
network fallback. Unlike TypeScript, no loopback CONNECT proxy is necessary.

A hostname is not an immutable enrollment credential. A newly enrolled device
with the same hostname can satisfy the initial check after a restart. Stable-ID
replacement is detected during the process lifetime; pinning is not persisted.
Tailnet admission policy, ACLs and normal HTTPS verification remain necessary.

The runtime creates/chmods the state directory to 0700 and holds an exclusive
Unix advisory lock on owner.lock. Kernel release makes the remaining lock file
harmless after a crash; do not delete it while a process owns it. Normal shutdown
closes sessions, listener, idle HTTP connections and node, then releases the
lock. Status is polled every five seconds with a five-second timeout; errors or
a non-Running state terminate the bridge. Detection is polling-based, not
instantaneous. Startup failure cleans up the node and lock.

## Deployment sketch

Build with the toolchain selected by go.mod (currently Go 1.27.4):

```sh
go build -o mattermost-mcp ./cmd/mattermost-mcp
export MATTERMOST_TSNET_AUTHKEY=tskey-auth-PLACEHOLDER
export MATTERMOST_TSNET_LISTEN=:8443
export MATTERMOST_TSNET_ALLOW='tag:agents,device:workstation'
export MATTERMOST_TSNET_HOSTNAME=mattermost-mcp
export MATTERMOST_TSNET_STATE_DIR=/var/lib/mattermost-mcp/tsnet
./mattermost-mcp
```

The key above is a nonfunctional placeholder. Source the real key from deployment
secret storage into the process environment or a private state-directory `.env`
file, never source control or command-line arguments. Also supply the usual
MATTERMOST_URL, MATTERMOST_BOT_TOKEN and MATTERMOST_CHANNEL_ID. Persist the tsnet
state directory on a private volume and give each process/channel its own
volume. Saved state reuses node identity but does not remove the AUTHKEY
requirement. Expired/deleted ephemeral devices may need fresh enrollment; state
files cannot prevent control-plane garbage collection. Key refresh is external.

Enable MagicDNS and tailnet HTTPS certificate provisioning. Configure ACLs/grants
to allow intended client devices to reach this node's listening TCP port, and,
for service auth, this node to reach Mattermost's HTTPS port. Enrollment tag
ownership must allow the intended tags. The application allowlist adds a check
to tailnet network policy; neither replaces the other. Custom control-plane
certificate interoperability has not been exercised.

In the MCP client's remote-server configuration select **Streamable HTTP** and
set the URL to `https://<actual-node-DNS-name>:8443/mcp`. Obtain the actual DNS
name from the tailnet's device administration view; do not assume the requested
hostname survived collision handling. Run the client from an allowed tailnet
device and use the certificate's DNS name. No inbound bearer token is needed.
The client must support the private Claude channel notifications to receive
channel events and permission verdicts. Stateful protocol versions through
2025-11-25 are supported; the SDK's newer stateless protocol is not enabled.

Add `MATTERMOST_TSNET_EXPECT_MM_DEVICE=mm-device` for outbound verification.
For service-only mode, omit LISTEN and ALLOW entirely. LISTEN alone does not
reroute Mattermost traffic through tsnet.

## Validation and limits

Automated tests use fake identity/node APIs plus real loopback HTTP, HTTPS,
WebSocket and MCP SDK connections. They require no enrollment key or live tailnet.
Run `go test ./...` and `go test -race ./...`. The current state-lock implementation
is Unix-specific; validation was on Linux amd64.

There is a 1 MiB POST limit and a 128-session cap. Clients should DELETE sessions;
abandoned sessions occupy slots until restart. There is no event replay store,
persistent session store or durable notification spool. An already-open SSE
stream is not continuously reauthenticated; revocation can require closing
sessions or restarting. A slow notification consumer can delay fan-out.

No live-tailnet smoke test has been performed: enrollment, certificate issuance,
ACL enforcement, real tsnet peer addressing, control-plane interoperability and
saved-state restart remain deployment checks. Verify allowed and denied clients,
all five tools and both notification directions, spoofed-header refusal to change
identity, expected-device mismatch before credentials are sent, saved-state
restart, and listener/node cleanup on shutdown. No authentication path is stubbed
in production; fakes are confined to tests.
