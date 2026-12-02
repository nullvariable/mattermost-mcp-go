You are FINISHING the optional Tailscale identity authentication feature in this repo (/home/nullvariable/projects/mattermost-mcp-go). A previous run was interrupted by a usage limit at roughly 90% completion. Read docs/TAILSCALE-AUTH.md (the brief) and PROMPT-AUTH.md, plus the locked contract at /home/nullvariable/projects/janus-public/docs/tailscale-auth.md — all the parity requirements there still apply.

Current state (verified by your orchestrator, re-check yourself):
- Commit 1a94c78 carries the tsnet auth implementation; internal/tailauth/* and its tests are complete and PASSING.
- Two test files are UNTRACKED and not gofmt'd: internal/bridge/remote_test.go and internal/config/tailscale_test.go.
- go build ./... and go vet ./... are clean.
- go test ./... has exactly ONE failure: TestRemoteToolsNotificationsAndPermissionRelay at remote_test.go:78 ("condition did not become true within 3s"). All other tests pass.

Your job:
1. gofmt the untracked test files.
2. Fix TestRemoteToolsNotificationsAndPermissionRelay — debug whether the bug is in the test or the remote-serving/relay code it exercises — until go test ./... AND go test -race ./... are fully green.
3. Write the docs that were never written: docs/tailscale-auth.md (contract summary + the Go/tsnet mechanism + how it differs from the TS child-tailscaled approach and why it's cleaner + deployment sketch: authkey sourcing, state-dir persistence, ACL notes, how to point an MCP client at the tailnet listener). Then git rm the seed brief docs/TAILSCALE-AUTH.md (same path case as the TS reference must be the only file there — case-only collisions break macOS/Windows clones).
4. Add a PORT-NOTES.md addendum: honest integration findings — tsnet API friction, SDK transport workarounds for the remote serving path, what you fixed in the interrupted test, remaining gaps (e.g. no live-tailnet smoke test).
5. Commit everything on main with meaningful messages. Do NOT push. No real keys/hosts anywhere — tskey-auth-PLACEHOLDER fixtures only. Secret-scan your full diff (git diff origin/main) before declaring done.

Rules: work only in this repo; /home/nullvariable/projects/janus-public and /home/nullvariable/projects/janus are read-only reference. Run the tests yourself; report real output, not intentions. Finish with a printed summary: test results, what you fixed, the mechanism as built, honest gaps.
