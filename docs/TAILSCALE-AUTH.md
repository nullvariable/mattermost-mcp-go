# Port brief: optional Tailscale identity authentication → Go

You are adding the OPTIONAL Tailscale identity authentication feature to this Go
port of janus's `mattermost-channel` MCP server. The TypeScript reference
implementation has LOCKED the env contract; you implement the same contract with
Go's native mechanism.

**Read first (READ-ONLY — never modify):**

1. `/home/nullvariable/projects/janus-public/docs/tailscale-auth.md` — the locked
   contract: env table, unset-vs-empty semantics, unknown-name fail-fast, the
   `ALLOW` OR-grammar and exact matching semantics, deny-on-WhoIs-failure,
   per-request reauth, `/mcp` endpoint only, Origin refusal.
2. The TS implementation on the same branch: `mattermost-channel/tailscale-auth.ts`
   (policy/config), `tailscale-runtime.ts` (mechanism), the `server.ts` wiring, and
   the three `tailscale-*.test.ts` files. Match their semantics and test intent.
3. This repo's `docs/PORTING.md` and `PORT-NOTES.md` for the core port's conventions.

## What you build

Same two halves as the reference:

1. **Client auth (inbound).** With `MATTERMOST_TSNET_LISTEN` set, serve the same
   five MCP tools (Streamable HTTP) on the tailnet; every HTTP request is
   authenticated by Tailscale identity and checked against `MATTERMOST_TSNET_ALLOW`.
2. **Service auth (outbound).** With `MATTERMOST_TSNET_EXPECT_MM_DEVICE` set,
   verify the Mattermost host is the expected tailnet device before connecting;
   refuse on mismatch.

## Go mechanism: REAL tsnet (this is the deviation, by design)

Where the TS reference spawns a child `tailscaled` + Serve, Go embeds **tsnet**
directly (`tailscale.com/tsnet` — verify the current module version):

- `tsnet.Server{Hostname, AuthKey, StateDir, ControlURL}`; the node persists
  identity in the state dir; AUTHKEY is required even with saved state (same as
  the TS contract).
- Inbound: `srv.Listen("tcp", ":<port>")` gives a tailnet-only listener with
  automatic TLS — **no Serve, no loopback backend, no X-Forwarded-For trust
  boundary at all**: take the caller identity from `srv.WhoIs(conn.RemoteAddr())`
  per request. This is cleaner than the TS mechanism; document it as such.
- Outbound: dial Mattermost THROUGH the node (`srv.Dial`) and WhoIs the remote
  address for the EXPECT_MM_DEVICE check.
- Graceful shutdown closes the listener and the node; unexpected node failure
  terminates the process — never fall back to unauthenticated networking.
- Serving MCP over the listener: the official SDK (already pinned) — verify its
  Streamable HTTP support; if the SDK's HTTP transport needs adaptation (like
  the stdio wrap you did before), do the minimal adaptation and document it.

## Contract parity (exact)

- Same env names, defaults, and semantics as the TS reference table, including:
  trimmed values; unset and empty differ (explicitly empty TSNET var = startup
  error); unknown `MATTERMOST_TSNET_*` names = startup error; a nonempty TSNET
  config must enable at least one half; errors never echo the auth key.
- `ALLOW` grammar and matching identical to the contract: `user:<login>` exact
  case-sensitive WhoIs LoginName, `tag:<t>` exact Node.Tags entry, `device:<h>`
  Hostinfo.Hostname case-insensitive, `*` any identified device. OR across
  rules; malformed entries fail startup.
- WhoIs failure, timeout, unknown address, missing identity → deny and log,
  even for `*`. Sessions bound to the node's stable ID; every request
  re-authenticated; only `/mcp`; refuse browser `Origin` headers.
- With no `MATTERMOST_TSNET_*` env: no tsnet node starts, behavior byte-identical
  to today, all existing tests untouched and green.

## Tests

`go test ./...` and `go test -race ./...` green. New tests mirroring the TS
suite's intent: config table (every fail-fast case), allowlist matcher (each rule
form + deny paths), request-auth middleware with a fake WhoIs (accept/deny per
rule + all failure modes), service-auth accept/refuse with fake WhoIs and fake
dial, and default-path identity. No live tailnet in tests; integration notes go
in the docs.

## Deliverables

- Implementation + tests, on `main`, committed as you go. Do NOT push.
- `docs/tailscale-auth.md` in THIS repo: the contract summary plus the Go/tsnet
  mechanism, how it differs from the TS child approach (and why it's cleaner),
  and a deployment sketch (authkey sourcing, state-dir persistence, ACL notes).
- `PORT-NOTES.md` addendum: tsnet integration friction, SDK transport findings,
  honest gaps (e.g. no live-tailnet smoke test, whatever you actually hit).
- No real keys, hosts, or tailnet names — `tskey-auth-PLACEHOLDER` fixtures only.
- Secret-scan your own diff (`git diff origin/main`) before declaring done.
