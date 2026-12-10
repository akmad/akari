# Implementation Plan: Antigravity Session Support (V1)

Source spec: [SPEC-antigravity.md](/Users/ibewes/.t3/worktrees/akari/t3-d947cd0b-a2ddeb4f611a73eb/SPEC-antigravity.md)

## Overview

Add first-class `antigravity` agent support to Akari so Gemini (and other) sessions run through Antigravity — via T3 Code (`~/.t3/userdata/providers/antigravity/<hash>/antigravity-acp/`) and standalone (`~/.gemini/antigravity/`) — are automatically discovered, resolved to their git project via `conversation_summaries.db`, uploaded with CAS body lifting, parsed on the server into normalized messages/tool calls/usage/thinking traces, and surfaced in the API, MCP server, and React UI.

## Architecture Decisions

- **Single `antigravity` agent format:** Both T3 Code's isolated Antigravity ACP root and standalone Antigravity write the same `brain/<conversation-id>/.system_generated/logs/transcript_full.jsonl` + `conversation_summaries.db` layout, so they share one agent enum (`parser.AgentAntigravity = "antigravity"`).
- **Direct append-only JSONL ingestion (verified first in Task 1):** Observed `transcript_full.jsonl` files only append completed (`status: "DONE"`) steps. Task 1 empirically verifies this before building the direct-JSONL pipeline; if in-place rewrites ever occur, we pivot before Task 4 to an OpenCode-style settle/materialization cache.
- **Read-only SQLite sidecar for CWD resolution:** `transcript_full.jsonl` omits working directory. `resolve.PeekHeader` reads `workspace_uris` from the sibling `conversation_summaries.db` using Akari's existing `modernc.org/sqlite` dependency with `file:<abs>?mode=ro&_pragma=busy_timeout(5000)` and an `os.Lstat` no-symlink guard (mirroring `internal/client/discover/opencode.go`). Missing DB/row degrades cleanly to `KindOrphaned`.
- **Positional tool-result pairing with CAS-preserved error status:** Because `transcript_full.jsonl` emits `tool_calls` on `PLANNER_RESPONSE` without `call_id`s and writes tool outputs as subsequent `GENERIC` steps, the reducer assigns deterministic synthetic `CallUID`s (`<planner_step_index>:<call_index>`) and pairs `GENERIC` steps in order. Error detection (`Command exited with code N` where `N != 0`, or explicit error prefix) mirrors Codex's `codexResultIsErr` / `codexResultReaderIsErr` pair so CAS-lifted `GENERIC.content` preserves `status: "error"` across both buffered (`extract.go`) and streaming (`locate.go`) paths.
- **T3 prompt-framing split into `RoleContext`:** `USER_INPUT` lines wrapped in `<USER_REQUEST>` with `<t3_code_instructions>` / `<runtime_info>` emit the boilerplate as `RoleContext` and the inner `<user_request>` body as `RoleUser`, keeping session titles, `user_message_count`, and prompt-hygiene signals accurate.
- **Plaintext observed thinking (`4.0` bytes/token):** Antigravity logs unredacted `thinking` text on `PLANNER_RESPONSE`, matching `pi`, `grok`, and `opencode` (`4.0` bytes/token in both `internal/quality/thinking.go` and `frontend/src/components/session-quality.ts`).

## Dependency Graph

```text
Task 1: Append-only check + AgentAntigravity enum + DB migration + config
   ├──► Task 2: Antigravity parser reducer (antigravity.go)
   │       └──► Task 3: CAS body lifting & streaming-locator parity (extract.go, locate.go)
   │               │
   ├──► Task 4: Client discovery (T3 & standalone roots, Matches filter)
   │       └──► Task 5: Header resolution & SQLite conversation_summaries.db CWD lookup
   │
   └──► [After Tasks 2 & 3] Task 6: Thinking calibration, pricing/model handling & Epoch 55 golden fixtures
           ├──► Task 7: OpenAPI enum, frontend thinking divisor, regenerated TS & dist/
           └──► Task 8: MCP/CLI agent help strings & user/design docs
```

## Task List

Detailed acceptance criteria, verification commands, and file lists live in [tasks/todo.md](/Users/ibewes/.t3/worktrees/akari/t3-d947cd0b-a2ddeb4f611a73eb/tasks/todo.md).

### Phase 1: Foundation & Parser Core
- [x] Task 1: Verify append-only invariant and wire `antigravity` agent identity, migration, and client config
- [x] Task 2: Implement Antigravity transcript reducer (`internal/parser/antigravity.go`)
- [x] Task 3: Add CAS body lifting and streaming-locator parity for Antigravity

### Checkpoint: Foundation & Parser Core (After Tasks 1–3)
- [x] `go test -race ./internal/parser/... ./internal/config/...` passes (including `extract_test.go` and `locate_test.go` parity)
- [x] Migration `0064_antigravity_agent.sql` applies cleanly under `eph run go test -race ./internal/server/store/...`

### Phase 2: Client Discovery & Project Resolution
- [x] Task 4: Add Antigravity discovery roots and `transcript_full.jsonl` matching
- [x] Task 5: Add Antigravity header signature, `SourceID`, and read-only SQLite CWD resolution

### Checkpoint: Client Discovery & Resolution (After Tasks 4–5)
- [x] `go test -race ./internal/client/discover/... ./internal/client/resolve/...` passes
- [x] Dry-run verification against real local `~/.t3/userdata/providers/antigravity/` layout resolves project CWD cleanly without creating or mutating DB/WAL files

### Phase 3: Server Signals, Pricing, API Contract, UI & Docs
- [x] Task 6: Wire observed-thinking calibration, model normalization/pricing, and `parse.Epoch` golden fixtures
- [x] Task 7: Update OpenAPI contract, frontend thinking calibration, and rebuild embedded frontend
- [x] Task 8: Update MCP/CLI agent lists and documentation

### Checkpoint: Complete (After Tasks 6–8)
- [x] `eph run go test -race ./...` passes with Postgres integration suites running (not skipped)
- [x] `make frontend-check`, `make frontend-test`, `make build`, `make vet`, and `make fmt` all pass cleanly
- [x] All acceptance criteria in [SPEC-antigravity.md](/Users/ibewes/.t3/worktrees/akari/t3-d947cd0b-a2ddeb4f611a73eb/SPEC-antigravity.md) verified

## Parallelization Opportunities

- **After Task 1 completes:** The parser track (**Tasks 2 → 3**) and the client track (**Tasks 4 → 5**) are completely independent and can be built in parallel.
- **After Task 6 completes:** The OpenAPI/frontend track (**Task 7**) and the MCP/CLI/docs track (**Task 8**) are independent and can run in parallel.
- **Must stay sequential:** Task 1 before everything (owns `AgentAntigravity` enum and DB constraint); Task 2 before Task 3 (shared error-banner classifier and fixture); Tasks 2–3 before Task 6 (golden projection snapshots and `parse.Epoch` bump).

## Risks and Mitigations

| Risk | Impact | Mitigation |
|---|---|---|
| `transcript_full.jsonl` rewrites an earlier line in place mid-turn | High (breaks Akari's append-only prefix-hash upload) | Empirically verify in Task 1 before building discovery; if mutable, switch Task 4 to an OpenCode-style settle/materialization cache |
| CAS lifting erases `GENERIC.content` error banners before server parsing | Medium (silently drops tool failure signals on lifted sessions) | Implement paired `antigravityResultIsErr` + `antigravityResultReaderIsErr` (mirroring Codex) and enforce via `locate_test.go` / `extract_test.go` parity tests |
| Opening `conversation_summaries.db` while Antigravity holds WAL locks | Medium (transient `SQLITE_BUSY` or accidental WAL creation) | Open strictly `?mode=ro&_pragma=busy_timeout(5000)`, short read-only query, `os.Lstat` no-symlink guard, and degrade to `KindOrphaned` on missing/unreadable DB |
| Adding PascalCase `filePathKeys` (`Path`) / `detailKeys` (`CommandLine`, `toolSummary`) shifts existing agent golden snapshots | Low–Medium | Check `TestGoldenProjection` immediately in Task 3/6; if existing fixtures drift unexpectedly, scope PascalCase key lookup or explicitly document the intentional delta in `epoch.go` |
| Unverified or unreleased Gemini model names leaking to public overviews or mispricing | Medium | Follow `internal/pricing/pricing.go`'s fail-closed exact-match rules (`table` vs `undisclosedRates`); never use prefix matching |

## Open Questions

Carry-over decisions from [SPEC-antigravity.md](/Users/ibewes/.t3/worktrees/akari/t3-d947cd0b-a2ddeb4f611a73eb/SPEC-antigravity.md) to confirm before starting Task 1 (defaults applied in the plan if not changed):

1. **Standalone root inclusion:** Plan assumes **both** `~/.t3/userdata/providers/antigravity` and `~/.gemini/antigravity/brain` as optional built-in roots. Confirm if T3-only is preferred.
2. **Model effort suffix & pricing in V1:** Plan defaults to stripping trailing `-low`/`-medium`/`-high` effort suffixes in `antigravity.go` (preserving exact base model IDs) and leaving unverified models unpriced in `pricing.go` unless you specify which Google/Gemini rates to add in V1.
3. **Shared vs. local PascalCase tool keys:** Plan adds `"Path"` to `filePathKeys`, `"CommandLine"` / `"toolSummary"` to `detailKeys`, and `run_command`/`write_file`/`edit_file` to `toolCategory`, updating any affected golden snapshots under the `Epoch 55` bump.
