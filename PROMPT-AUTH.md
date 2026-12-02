You are adding the optional Tailscale identity authentication feature to the Go port of janus's mattermost-channel MCP server, in this repo (/home/nullvariable/projects/mattermost-mcp-go). Your brief is docs/TAILSCALE-AUTH.md: read it fully first, then read the LOCKED contract at /home/nullvariable/projects/janus-public/docs/tailscale-auth.md and the TS implementation on that branch (mattermost-channel/tailscale-auth.ts, tailscale-runtime.ts, server.ts wiring, tests) — all READ-ONLY.

Key points:
- Same env contract and semantics as the TS reference, but Go's mechanism is REAL embedded tsnet (tailscale.com/tsnet): tsnet.Server + Listen for the tailnet listener (no Serve/XFF layer — WhoIs straight from conn.RemoteAddr()), srv.Dial + WhoIs for the service-auth check. The brief details the exact parity requirements (unset-vs-empty, unknown-name fail-fast, ALLOW grammar, deny-on-WhoIs-failure, per-request reauth, /mcp only, Origin refused).
- With no MATTERMOST_TSNET_* env: no node, behavior byte-identical, all existing tests green.
- go build/vet clean; go test ./... and go test -race ./... green; new tests mirror the TS suite's intent. No live tailnet in tests.
- Docs: docs/tailscale-auth.md (Go mechanism + contract summary + deployment sketch) and a PORT-NOTES.md addendum with honest findings.
- Work only in this repo; /home/nullvariable/projects/janus-public and ~/projects/janus are read-only. No real keys/hosts (tskey-auth-PLACEHOLDER fixtures only). Commit as you go on main; do NOT push. Run the tests yourself and report real output.

Finish with a printed summary: test results, what the tsnet integration actually required, what's stubbed or missing, honest gaps.
