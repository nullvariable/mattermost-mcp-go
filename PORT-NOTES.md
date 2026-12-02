# Port notes

Recorded December 2, 2026, on Linux amd64 with Go 1.26.1. The brief and the full
reference client, server, inbound helpers/tests, client tests, access helper,
and production bridge document were read before implementation. Reference files
were never modified. Go caches, builds, and test temporary files were directed
inside this checkout; runtime claim paths are exercised through a temporary
directory override in tests.

## Dependencies and SDK findings

`go list -m -json github.com/modelcontextprotocol/go-sdk@latest` resolved
**v1.9.0**, dated November 17, 2026. The official module is
`github.com/modelcontextprotocol/go-sdk`; the server imports its `/mcp` package.
The version is pinned in go.mod/go.sum. The official repository and release
listing were checked as well. Module resolution was more current than one of
the search result snippets.

The SDK supports experimental capability declarations, but its public session
API does not provide a general arbitrary-method notification sender/receiver.
A small transport decorator wraps the official `mcp.StdioTransport` connection:

- Standard initialize, tools/list, tools/call, framing, and session management
  remain SDK responsibilities.
- Outbound private notifications are `jsonrpc.Request` messages with no ID,
  written through that same connection. A shared mutex serializes SDK and
  extension writes.
- Incoming permission-request notifications are intercepted before standard
  dispatch and passed to a bounded queue. A worker performs the REST request,
  avoiding synchronous HTTP work in the reader.

The SDK's newest default protocol is `2026-07-28`, whose discovery/subscription
lifecycle differs from the requested initialize/unsolicited-notification
contract. This server explicitly advertises the four supported stateful
versions from `2024-11-05` through `2025-11-25`. The integration test requests
`2025-11-25`; newer stateless behavior is not claimed as supported.

The generic `mcp.AddTool` helper infers schemas. The lower-level
`Server.AddTool` accepts the exact reference schemas and avoids inferred schema
differences, but leaves argument validation to the handler. The port checks
argument types, required meaningful values, and limits itself. Tool descriptions,
schemas, and instructions were extracted verbatim from the reference.

Websocket library: **github.com/coder/websocket v1.8.15**, also verified through
`go list -m ...@latest`. It supports context cancellation, concurrent reader and
writer operations, and immediate close without a handshake wait. Mattermost's
keepalive is an application JSON `ping` action, not the library's WebSocket
control-frame ping API.

`golang.org/x/sys/unix` supplies advisory file locking. This makes the current
port Unix-only; only Linux amd64 was built and tested. No cgo is required for
the executable. Race-detector instrumentation uses cgo separately.

## Implementation decisions and issues resolved

The brief overrides three reference details: `post` returns `sent` (the
reference says `sent to <channel>`); every search result has a count header,
including zero results; and disk claims apply to notification delivery although
the reference only invokes them from tmux injection. Any reply/post/react call
stops typing, whereas the reference stops after successful calls. These are
intentional contract choices, not accidental parity differences.

Cursor persistence uses a separate lock inode around read/compare/write,
followed by a flushed temporary file and atomic rename. This prevents concurrent
processes from overwriting newer state with older positions and prevents partial
JSON reads. Equal timestamps do not advance the position. Parent-directory
fsync is not performed, so sudden power-loss durability is not guaranteed.

A source review caught typing being tied to the socket context: reconnect would
prematurely stop it. Typing now uses the MCP session lifetime and has a regression
test. Review also caught treating `all` inside a comma-separated allowlist as a
wildcard; only the whole trimmed setting `all` is special, matching TypeScript.
Search headers use the literal query between quotes, matching the contract.

The original `.gitignore` entry `mattermost-mcp` also ignored the command source
directory. It was anchored to `/mattermost-mcp`; the command is now tracked.
The first build and functional test runs passed; these review findings were
corrected before final validation. No SDK fork or alternate MCP implementation
was needed.

HTTP calls have a 15-second timeout. Websocket messages have an 8 MiB read limit;
REST JSON decoding is limited to 16 MiB. HTTP failures report method/status and
network failures report an operation-level error; upstream response bodies and
configured hosts/tokens are not copied into logs or tool errors. This is less
detailed than the reference's HTTP errors. Filename-safe channel/post IDs are
required for state and claim paths.

## Concurrency and recovery

One `Client.Run` loop owns reconnect scheduling, sequence numbers, delivery
ordering, and the bounded 500-ID set. Each socket has a reader and a backfill
worker. The loop consumes a 256-entry live-event channel, queues events during
backfill, delivers recovered posts oldest first, then flushes held live events.
The held slice is not bounded: a busy channel during a slow backfill can increase
memory use. Backfill HTTP requests are time-bounded and cancel with the socket.

Every received websocket data message clears an atomic awaiting-ping flag,
even if its JSON is malformed. The socket loop sends numbered application pings.
A shared `sync.Once` loss function handles both reader failure and timeout;
workers are cancelled and joined before the next socket opens. Backoff defaults
to 1 second, doubles on failed attempts, caps at 30 seconds, and resets after a
successful websocket dial. This success criterion, like the reference's open
event, does not wait for an authentication-success reply.

Delivery callbacks run serially. A blocked MCP output consumer can therefore
stall delivery and the socket loop's ping scheduling. The reader continues until
its queue fills. There is no durable outbound spool.

REST identity/team caches use a mutex. The typing worker sends immediately,
then every four seconds; a context deadline enforces five minutes. Start/Stop
cancel and join the previous worker, preventing ticks after Stop returns.
A separate permission worker isolates prompt posting from MCP message dispatch.

## Test coverage and actual results

The fake Mattermost service uses `httptest.Server` and actual websocket upgrades;
client tests do not replace REST/websocket calls with mock implementations.
Timer intervals/backoff caps are shortened through internal constructor options
for tests; production defaults are unchanged. Typing's five-minute cutoff is
tested with a shortened deadline rather than a five-minute wall-clock wait.

| Brief behavior | Automated proof |
|---|---|
| 1. Ping, any frame proves life, disabled at zero | `TestPingKeepalive`, `TestPingDisabledAndCloseReconnect` |
| 2. One loss handler per socket | `TestHalfDeadReconnectExactlyOneLossPerSocket` |
| 3. Exponential backoff, cap, reset | `TestBackoffDoublesCapsAndResets` |
| 4. Last-seen persistence, no regression | `TestLivePersistenceNeverBackwardsAndMalformedFramesIgnored`, `TestSharedStateNeverRegresses` |
| 5. Backfill every connection, first-run baseline, no bot echoes | `TestBackfillOldestFirstSkipsOwnAndPersists`, `TestFirstConnectRecordsWithoutReplay` |
| 6. Live-hold and failure recovery | `TestLiveHeldDuringBackfillAndOverlapDeduped`, `TestFailedBackfillStillFlushesLive` |
| 7. Delivered-ID overlap suppression and bounded eviction | `TestLiveHeldDuringBackfillAndOverlapDeduped`, `TestDeliveredIDsBounded` |
| 8. Atomic cross-process claim, pruning | `TestCrossProcessClaimAndPruning` runs eight competing child processes |
| 9. System filtering and type allowlist | `TestSystemEvents`, `TestAllOnlySpecialAsWholeSpec`, pipeline tests |
| 10. Sender gating, missing/corrupt defaults | `TestSenderGating`, `TestPipelineGatesBeforeTypingAndClaims` |
| 11. Typing repeat/deadline/tool cancellation | `TestTypingRepeatsStopsAndTimesOut`, `TestTypingSurvivesSocketLoss` |
| 12. Empty text errors | `TestMCPToolsAndContract` checks exact reply/post error strings |
| 13. Permission request/verdict relay | `TestChannelGatingPrefixPermissionAndRelay`, `TestPermissionVerdict` |
| 14. Transcript formatting | `TestFormatChannelPosts`, `TestMCPToolsAndContract` |

Additional tests cover prefix byte preservation, configuration precedence and
validation, REST authentication/payloads, reaction colon stripping, search
channel filtering/team caching, best-effort usernames/typing, malformed frames,
cancellation during blocked backfill, and clean shutdown. All seven reference
client test scenarios and in-scope inbound helper tests are represented.

`TestRealStdioClient` builds the actual command, starts it using the official
SDK's `CommandTransport`, initializes, lists five tools, calls `post`, and
checks clean EOF shutdown. A second child verifies missing configuration gives
exit 1, a clear stderr error, and no stdout. In-process SDK sessions exercise
all tools and both notification directions using real Mattermost HTTP/WS paths.
No actual Mattermost credentials, production deployment, or interactive Claude
Code/Hermes session was used.

Final commands (Go caches and TMPDIR set inside the checkout):

```text
CGO_ENABLED=0 go build ./...
exit 0; no output

CGO_ENABLED=0 go vet ./...
exit 0; no output

CGO_ENABLED=0 go test ./...
?   github.com/nullvariable/mattermost-mcp-go/cmd/mattermost-mcp [no test files]
ok  github.com/nullvariable/mattermost-mcp-go/internal/bridge 0.664s
ok  github.com/nullvariable/mattermost-mcp-go/internal/config 0.005s
ok  github.com/nullvariable/mattermost-mcp-go/internal/inbound 0.098s
ok  github.com/nullvariable/mattermost-mcp-go/internal/mattermost 0.584s
?   github.com/nullvariable/mattermost-mcp-go/internal/testutil [no test files]

CGO_ENABLED=1 go test -race ./...
?   github.com/nullvariable/mattermost-mcp-go/cmd/mattermost-mcp [no test files]
ok  github.com/nullvariable/mattermost-mcp-go/internal/bridge 1.691s
ok  github.com/nullvariable/mattermost-mcp-go/internal/config 1.014s
ok  github.com/nullvariable/mattermost-mcp-go/internal/inbound 2.217s
ok  github.com/nullvariable/mattermost-mcp-go/internal/mattermost 1.677s
?   github.com/nullvariable/mattermost-mcp-go/internal/testutil [no test files]
```

There are 28 top-level behavioral tests plus one subprocess-only claim helper;
subtests add more cases. The command package is tested through the binary test,
not a command-package unit test. `internal/testutil` contains shared fixtures.

## Measurements

Build command: `CGO_ENABLED=0 go build -trimpath -o bin/mattermost-mcp
./cmd/mattermost-mcp`. These are individual local measurements, not comparative
benchmarks or performance guarantees.

| Measurement | Result |
|---|---|
| Binary | 12,680,222 bytes (12.09 MiB), Linux amd64 ELF, statically linked, unstripped with debug info |
| Empty build cache, dependencies already downloaded | 6.06 s elapsed, 342,884 KiB peak build-process RSS |
| Repeated identical cached build | 0.08 s elapsed, 30,132 KiB peak build-process RSS |
| Real child process through SDK initialize | 3.353547 ms in the verbose stdio integration run |
| Go production source | 1,172 lines |
| Go tests plus HTTP/WS fixture | 1,143 lines |
| Go total | 2,315 lines |
| Reference production | 1,583 lines (`mattermost.ts`, `server.ts`, `inbound.ts`, `access.ts`, `sentry.ts`) |
| Reference tests | 402 lines (`mattermost.test.ts`, `inbound.test.ts`) |

Line counts include comments, blank lines, and the exact embedded tool JSON;
they exclude docs, dependencies, and module metadata. The reference production
count includes intentionally excluded tmux/attachment/telemetry features; the
Go test count includes broader contract and concurrency coverage. These totals
are not a like-for-like language compactness comparison.

Initialization does not wait on a remote network request. Mattermost startup
begins after the MCP initialized notification; actual channel readiness includes
identity lookup, websocket dial, and backfill. The 3.35 ms figure measures MCP
readiness locally, not remote Mattermost readiness. No steady-state memory or
throughput benchmark was conducted. The recorded peak RSS figures belong to
builds, not the running server.

## Remaining gaps and deliberate omissions

- No required feature is stubbed. Tmux injection/idle detection/queue/direct
  commands, attachment downloads, GlitchTip/Sentry, optional cross-process typing
  stop markers, and optional tsnet HTTP/SSE are omitted. Logs use stderr.
- Attachment-only events can contain empty text. The port does not download,
  identify, or forward attachment references.
- Backfill fetches only the newest 50 posts. It cannot recover a larger outage
  window; strict `create_at > cursor` can miss same-millisecond boundary posts.
  Missing/corrupt state establishes a fresh baseline. An initially empty channel
  has no baseline until a post is observed, as in the reference.
- In-process delivery records the cursor before bridge gating and notification,
  matching the reference. Disk claims also precede notification. A crash or
  write failure after claiming can lose a delivery. There is no acknowledgement,
  durable queue, or exactly-once guarantee. Claims age out after 500 newer entries;
  independent /tmp namespaces do not dedupe. Unexpected claim I/O failures log
  and fail open, accepting duplicate risk. Concurrent pruning is best-effort.
- The initial bot-identity request fails startup rather than retrying forever.
  Websocket opens reset backoff before authentication acknowledgement. State
  write errors log and continue, so persistence failure can cause later replay.
- Access settings load once. Missing/corrupt access state defaults open by
  contract. The permission relay forwards syntactically valid gated verdicts
  without tracking pending requests; the consuming runtime must correlate IDs.
- Single-process typing cannot stop a sibling's timer. Permission verdicts also
  start typing, as in the reference, until a tool call or the safety deadline.
- Only Linux amd64 is verified. Unix locking, live-hold memory growth, output
  backpressure, and the older MCP protocol restriction are described above.
- Validation uses an actual SDK stdio client and fake Mattermost service, not
  production Mattermost or a human-facing agent runtime. TLS/proxy behavior,
  real server authentication expiry, production load, and power-loss recovery
  were not exercised.

## What Go made straightforward

`httptest` made real REST/websocket integration tests small and self-contained.
Contexts provide a common cancellation path for HTTP, websocket workers, typing,
and shutdown. `sync.Once` expresses the single-loss invariant directly; exclusive
file creation and advisory locks express cross-process coordination without cgo.
The race detector checked worker/cache interactions, and one static executable
removes the Bun/TypeScript runtime requirement.

## Tailscale authentication completion — December 2, 2026

The optional implementation is real embedded `tailscale.com/tsnet`, pinned at
v1.106.3; the current module selects Go 1.27.4. The earlier Go 1.26.1 measurements
above describe the core port before this dependency was added. Linux amd64 is
still the only validated platform. The runtime/contract and deployment guide is
[docs/tailscale-auth.md](docs/tailscale-auth.md).

The brief's API sketch needed three corrections against the pinned module:
state persistence is `tsnet.Server.Dir`, not StateDir; `Listen("tcp", ...)` does
not supply TLS; and WhoIs is on the node's LocalClient, not Server. The adapter
uses Up, LocalClient WhoIs/status/GetCertificate, explicit tls.NewListener, and
Server.Dial. Native HTTP DialContext injection also works for coder/websocket's
WSS path, avoiding the TS implementation's CONNECT proxy. Fake-dial integration
tests exercise actual HTTPS/WSS and verify that CA trust does not disable hostname
validation. There is no child daemon, CLI argument/key-file plumbing, Serve
backend or forwarded-address trust boundary. State ownership uses Unix flock.

The remote path uses SDK v1.9.0 StreamableServerTransport per authenticated
session, with a small session registry enforcing stable-node ownership and
per-request authorization. It shares the original tool implementations and one
Mattermost worker with stdio. Private outgoing notifications still use the
connection decorator. The generic SDK HTTP handler is not used because this
adapter owns authentication and session binding.

The interrupted test initially failed at its `checks >= 10` wait. Replacing the
magic count with successful SSE GET response headers revealed a deeper test bug:
its tapConnection wrapper hid the SDK's private clientSessionUpdated interface,
preventing the standalone SSE GET from ever starting. The corrected test returns
the SDK connection unchanged and observes incoming notifications using the SDK's
LoggingTransport, which preserves private hooks. The real initialized sequence
produces nine identity checks before additional refusal cases. Increasing the
wait or lowering the count would not fix the missing stream.

Once the stream worked, the same test exposed a production permission-relay bug:
StreamableServerTransport rejects unknown methods at the HTTP layer before the
connection decorator can intercept them. Its custom-method integration is not
available through the bare transport used here. A narrow remoteSession HTTP
adapter now recognizes only the private JSON-RPC notification (no request ID,
object params), queues it to the existing permission worker and returns 202.
Authentication, session ownership, Origin refusal and body limits run first.
Other traffic continues to the SDK. The test exercises the real remote client,
all five tools, matching stdio instructions/schemas, channel fan-out, inbound
permission prompts, outbound verdict fan-out, DELETE and continued stdio use.
It also checks Origin, unknown-session, call-with-ID and oversized-body refusal.
No SDK fork or timeout increase was needed.

Both previously untracked test files were gofmt'd and included: the config test
covers `.env` loading, process precedence, explicit-empty refusal and unknown
file settings. Existing tailauth tests cover policy, malformed identity, session
ownership, service pinning, lifecycle cleanup and node failure. The core stdio
tests remain unchanged. There is no new byte-for-byte executable comparison
against a historical binary; default-path evidence is the unchanged stdio branch,
existing executable/contract tests and disabled-config tests.

Validation during completion: `go build ./...` and `go vet ./...` exited 0 with
no output. `go test ./...` passed all five tested packages; bridge took 1.790s
and the other results were cached. `go test -race ./...` exited 0: bridge 2.551s,
config 1.028s, inbound 2.253s, mattermost 1.772s, tailauth 1.113s; cmd and testutil
have no test files. Final uncached runs after the added refusal cases also exited 0:

```text
package       go test -count=1 ./...    go test -race -count=1 ./...
bridge        1.406s                    2.496s
config        0.010s                    1.034s
inbound       0.095s                    2.254s
mattermost    0.566s                    1.700s
tailauth      0.031s                    1.130s
```

The remote integration/failure tests also passed 20 repetitions (0.383s).
A full `git diff origin/main` credential-pattern scan plus manual review of
credential assignments and URL/address fixtures found no real credentials or
deployment hosts. This was a local pattern scan, not an external secret-scanning
service.

Remaining integration gaps are explicit: no live enrollment, HTTPS certificate
issuance, ACL enforcement, real tsnet dial/RemoteAddr smoke test, custom control
plane test or saved-state restart was performed. These tests substitute the node
boundary; production uses the actual tsnet implementation. No live Mattermost
or interactive agent client was used. Node health failure is detected by polling,
not an immediate callback. Open SSE streams are not continuously reauthorized;
abandoned sessions retain capacity until restart; there is no event replay or
durable notification queue. Stdio EOF still ends the process, and a slow client
can delay notification fan-out. The embedded dependency increases the binary and
dependency graph even with TSNET disabled; the earlier size/timing measurements
should not be used as measurements of this build.
