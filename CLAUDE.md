# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project

`kit-glm-refresh` — a single-binary Go CLI for the GLM Coding Plan: one-shot usage quota queries (default mode) and a resident daemon (`-refresh`) that auto-renews the 5-hour usage window by firing a refresh command (by default `claude -p "1"`) right after the window expires.

**This project is not a git repository** — no commit steps are expected or possible.

## Commands

```bash
go build ./...          # build (compile check)
go test ./...           # run all tests
go test ./internal/refresh -run TestRunLoop   # run a single test
./build.sh              # release build (-w -s -trimpath) + copy to ~/bin
docker compose build    # container build (distroless static binary)
docker compose config   # validate compose file
```

## Hard constraints

- **Standard library only.** No third-party dependencies; `go.mod` must stay without a `require` block.
- **API key handling.** `ZHIPU_API_KEY` goes only in the `Authorization` header (raw value, no `Bearer` prefix). No log line, error message, or output may ever contain the key. Error messages that echo response bodies are truncated to 200 bytes on a UTF-8 boundary.
- **User-facing output and logs are in Chinese**; code comments follow the existing style (Chinese, explaining *why*).
- **Exit codes (single-query mode):** 0 success, 1 request failure, 2 config error. In `--json` mode failures emit a single-line `{"error":"..."}` JSON object to stderr. (In `-refresh` mode a config/CA error logs and exits 2; runtime failures never exit.)
- **Monitor URL derivation:** always `{scheme}://{host}/api/monitor/usage/quota/limit` — only scheme+host are taken from `ZHIPU_BASE_URL`, its path and trailing slash are discarded (the base URL defaults to a chat-completions path, so the path must not be reused).
- The binary imports `_ "time/tzdata"` because the distroless runtime image has no zoneinfo; don't remove it or `TZ=Asia/Shanghai` silently falls back to UTC.
- On disputes about intended behavior, the main spec in `openspec/specs/glm-usage-query/spec.md` is authoritative (the originating change is archived at `openspec/changes/archive/2026-11-20-add-glm-usage-query/`, which keeps the proposal/design rationale); implementation plans live in `docs/superpowers/plans/`.

## Architecture

Dependency direction: `main` → `config` / `client` / `output` / `refresh`. Everything is injectable for tests: `config.LoadConfig(getenv func(string) string)`, `runOnce` takes `getenv`/writers, and `refresh.LoopDeps` carries every external dependency (Query, Fire, Sleep, Now, Logf).

- `internal/config` — env loading; derives `MonitorURL` from `ZHIPU_BASE_URL`, reads `GLM_REFRESH_COMMAND` and `GLM_CA_CERT_FILE` (optional extra root CA).
- `internal/client` — HTTP client construction (30s timeout, optional CA) and `FetchQuota`, which calls the monitor endpoint and **leniently parses** the response: unknown fields ignored, `TOKENS_LIMIT`/`TIME_LIMIT` items become `*TokenLimit`/`*TimeLimit` (nil when absent — callers must nil-check), and the raw `data` is kept in `QuotaStatus.Raw` for pass-through.
- `internal/output` — renders `QuotaStatus` as fixed-format Chinese text (default) or JSON (`--json`, with explicit `null` for absent limits and the raw `limits` array preserved verbatim).
- `internal/refresh` — `RunLoop`, the resident renewal state machine: query → sleep until `nextResetTime` (+3s fire margin so it fires strictly *after* expiry) → fire refresh command (120s timeout, split on whitespace, no shell) → wait 30s → verify by checking `nextResetTime > fireTime` (the API lags, so a stale `nextResetTime` right after firing is data delay, not failure) → retry up to 5× at 30s intervals → 60s cooldown on exhaustion. Never returns an error: every failure is logged and the loop continues. With `QuietHours` enabled, a fire moment landing in local [00:00, 05:00) is skipped ("soft refresh"): the loop sleeps through to 05:00 instead of firing (zero API calls / child processes at night; the missing-`TOKENS_LIMIT` fallback fire is suppressed too); verification/retries are exempt — once the first fire happens outside the window, the round finishes normally.
- `cmd/kit-glm-refresh/` — CLI entry (`main.go` wires the above; `runOnce` query mode, pure-ish and writer-injected; `runRefresh` daemon mode with `-quiet-hours` flag for the night quiet window, default off; SIGINT/SIGTERM via `signal.NotifyContext` stops the loop).
- `cmd/kit-glm-menubar/` — macOS menu-bar entry (binary `kit-glm-menubar`, darwin-only, cgo + AppKit `NSStatusItem`); reuses `config`/`client`, title shows `GLM <pct>%`, display refresh interval from `GLM_MENU_INTERVAL` (minutes, default 1). Also embeds `refresh.RunLoop` in a goroutine, so launching it doubles as `-refresh` daemon (same renewal wiring, quiet window fixed ON). `runtime.LockOSThread()` on the first line of `main` is required — AppKit calls must stay on the process main thread, and current Go runtimes no longer pin the main goroutine there; UI updates go through `dispatch_async` to the main queue. `./build.sh` builds both binaries into `~/bin`.

Note: the default refresh command hardcodes a host-specific path (`/usr/local/node/node-v24/bin/claude`) that does **not** exist inside the distroless Docker image — `-refresh` in containers requires overriding `GLM_REFRESH_COMMAND` (documented in `docker-compose.yml` comments).
