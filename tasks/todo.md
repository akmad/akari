# Todo: Antigravity Session Support (V1)

Source spec: [SPEC-antigravity.md](/Users/ibewes/.t3/worktrees/akari/t3-d947cd0b-a2ddeb4f611a73eb/SPEC-antigravity.md)
Implementation plan: [tasks/plan.md](/Users/ibewes/.t3/worktrees/akari/t3-d947cd0b-a2ddeb4f611a73eb/tasks/plan.md)

---

## Task 1: Verify append-only invariant and wire `antigravity` agent identity, migration, and client config

**Description:** Confirm empirically whether Antigravity's `transcript_full.jsonl` is strictly append-only during active turns (retiring the highest architectural risk first), then register `AgentAntigravity = "antigravity"` in the parser enum, add the Postgres `sessions_agent_check` migration, and admit `"antigravity"` in `config.Client` `extra_roots` validation.

**Acceptance criteria:**
- [x] Empirical check confirms whether `transcript_full.jsonl` appends only completed lines (if in-place rewrites occur, stop and revise Tasks 4–5 for materialization before coding discovery).
- [x] `parser.AgentAntigravity = "antigravity"` is exported and listed in `parser.Agents` (`internal/parser/types.go`).
- [x] Migration `migrations/0064_antigravity_agent.sql` drops and re-adds `sessions_agent_check` including `'antigravity'`.
- [x] `config.LoadClient` accepts `agent = "antigravity"` in `extra_roots` and error message lists `antigravity`.

**Verification:**
- [x] Tests pass: `go test -race ./internal/config/... ./internal/parser/...`
- [x] Migration check: `eph run go test -race ./internal/server/store/... -run TestMigrate` (or full `./internal/server/store/...`)
- [x] Build succeeds: `go build ./...`

**Dependencies:** None

**Files likely touched:**
- `migrations/0064_antigravity_agent.sql`
- `internal/parser/types.go`
- `internal/config/client.go`
- `internal/config/client_test.go`

**Estimated scope:** Medium (4 files)

---

## Task 2: Implement Antigravity transcript reducer (`internal/parser/antigravity.go`)

**Description:** Build the server-side `gjson` reducer for Antigravity `transcript_full.jsonl` files, wire it into `NewReducer` and `Reducer.Feed`, map Antigravity's tool names in `toolCategory`, and add a sanitized fixture + comprehensive unit tests covering T3 framing extraction, thinking traces, token usage, positional tool-result pairing, and error-banner detection.

**Acceptance criteria:**
- [x] `USER_INPUT` lines wrapped in T3 `<USER_REQUEST>` emit `<t3_code_instructions>`/`<runtime_info>` boilerplate as `RoleContext` and the inner `<user_request>` text as `RoleUser`; unwrapped `USER_INPUT` lines pass through as `RoleUser`; `SYSTEM_MESSAGE` emits `RoleSystem`.
- [x] `PLANNER_RESPONSE` lines emit `RoleAssistant` with `Content`, plaintext `ThinkingText` + `ThinkingBytes` + `HasThinking`, normalized `Model`, per-step `Usage` (`Input`, `Output`, `CacheRead`, deterministic `DedupKey`), and ordered `ToolCalls` with synthetic `CallUID`s.
- [x] `GENERIC` lines pair positionally with unresolved `ToolCalls` from the preceding `PLANNER_RESPONSE`, attach `ResultBody` (`text/plain`), and classify `ResultStatus` (`"error"` on non-zero exit / error banner via `antigravityResultIsErr`, `"ok"` otherwise); unpaired `GENERIC` lines are safely ignored.

**Verification:**
- [x] Tests pass: `go test -race ./internal/parser/...`
- [x] Build succeeds: `go build ./internal/parser/...`
- [x] Manual check: verify sanitized `internal/parser/testdata/antigravity.jsonl` contains no real user paths, tokens, or sensitive data.

**Dependencies:** Task 1

**Files likely touched:**
- `internal/parser/antigravity.go`
- `internal/parser/antigravity_test.go`
- `internal/parser/reduce.go`
- `internal/parser/parser.go`
- `internal/parser/testdata/antigravity.jsonl`

**Estimated scope:** Medium (5 files)

---

## Task 3: Add CAS body lifting and streaming-locator parity for Antigravity

**Description:** Implement buffered (`toolBodyFields` / `antigravityBodyFields`) and streaming (`LocateToolBodies` / `locateAntigravity`) CAS body lifting for `PLANNER_RESPONSE.tool_calls[].args` and `GENERIC.content`, preserving `FilePath` (`Path`), `Detail` (`CommandLine`, `toolSummary`), and `IsError` (`antigravityResultReaderIsErr`) on lifted sentinels.

**Acceptance criteria:**
- [x] `RewriteLine` and `LocateToolBodies` extract the exact same bodies (`tool_calls[].args` as `application/json`, `GENERIC.content` as `text/plain`) and produce byte-identical sentinels, including `FilePath`, `Detail`, and `IsError`.
- [x] Re-parsing a CAS-lifted Antigravity transcript produces an identical `Session` projection (messages, tool metadata, `ResultStatus`, usage, thinking) as parsing the raw transcript.
- [x] Already-lifted lines are idempotent no-ops on re-extraction.

**Verification:**
- [x] Tests pass: `go test -race ./internal/parser/... -run 'Test.*Extract|Test.*Locate|Test.*Antigravity'`
- [x] Full parser suite passes: `go test -race ./internal/parser/...`
- [x] Build succeeds: `go build ./...`

**Dependencies:** Task 2

**Files likely touched:**
- `internal/parser/extract.go`
- `internal/parser/locate.go`
- `internal/parser/extract_test.go`
- `internal/parser/locate_test.go`

**Estimated scope:** Medium (4 files)

---

## Checkpoint: Foundation & Parser Core (After Tasks 1–3)
- [x] `go test -race ./internal/parser/... ./internal/config/...` passes
- [x] `eph run go test -race ./internal/server/store/...` passes with migration `0064`
- [x] Review parser output shape and any shared `filePathKeys`/`detailKeys` impact before proceeding

---

## Task 4: Add Antigravity discovery roots and `transcript_full.jsonl` matching

**Description:** Register built-in optional discovery roots for Antigravity in `discover.Roots` (`~/.t3/userdata/providers/antigravity` and `~/.gemini/antigravity/brain`) and restrict `discover.Matches("antigravity", path)` to `.../.system_generated/logs/transcript_full.jsonl` so compact `transcript.jsonl`, `chunks/`, and step outputs are never ingested.

**Acceptance criteria:**
- [x] `discover.Roots` includes optional roots for `~/.t3/userdata/providers/antigravity` and `~/.gemini/antigravity/brain` (in addition to `cfg.ExtraRoots`).
- [x] `discover.Matches("antigravity", path)` returns true only for paths ending in `/.system_generated/logs/transcript_full.jsonl` (slash-normalized for cross-platform safety) and false for `transcript.jsonl`, `chunks/*.jsonl`, and arbitrary `*.jsonl`.
- [x] Existing symlink rejection and `Excluder` pruning apply identically to Antigravity roots and files.

**Verification:**
- [x] Tests pass: `go test -race ./internal/client/discover/...`
- [x] Build succeeds: `go build ./internal/client/...`

**Dependencies:** Task 1

**Files likely touched:**
- `internal/client/discover/discover.go`
- `internal/client/discover/discover_test.go`

**Estimated scope:** Small (2 files)

---

## Task 5: Add Antigravity header signature, `SourceID`, and read-only SQLite CWD resolution

**Description:** Implement Antigravity support in `internal/client/resolve/resolve.go`: positive `sessionSignature` validation, stable `<conversation-id>` `SourceID` extraction, and `antigravityPathHeader` reading `workspace_uris` from the sibling `conversation_summaries.db` SQLite database in strict read-only mode.

**Acceptance criteria:**
- [x] `sessionSignature("antigravity", e)` accepts valid Antigravity records (`step_index` + `source` + `type` in `USER_INPUT`/`PLANNER_RESPONSE`/`GENERIC`/`SYSTEM_MESSAGE`) and rejects unrelated JSONL with `errNotSession`.
- [x] `SourceID` uniquely identifies each conversation from its `<conversation-id>` path segment (preventing collisions across conversations whose files are all named `transcript_full.jsonl`).
- [x] `antigravityPathHeader` locates the sibling `conversation_summaries.db` (refusing symlinks via `os.Lstat`), opens it strictly read-only (`?mode=ro&_pragma=busy_timeout(5000)`), decodes the first `file://` URI in `workspace_uris` to `h.Cwd`, and degrades gracefully to `KindOrphaned` when the DB, row, or directory is missing.

**Verification:**
- [x] Tests pass: `go test -race ./internal/client/resolve/...`
- [x] Build succeeds: `go build ./internal/client/... ./cmd/akari/...`
- [x] Manual check: verify `resolve.PeekHeader` resolves the local `~/.t3/userdata/providers/antigravity/.../transcript_full.jsonl` CWD to the worktree path without modifying `conversation_summaries.db` mtime/WAL.

**Dependencies:** Task 4

**Files likely touched:**
- `internal/client/resolve/resolve.go`
- `internal/client/resolve/resolve_test.go`

**Estimated scope:** Small (2 files)

---

## Checkpoint: Client Discovery & Resolution (After Tasks 4–5)
- [x] `go test -race ./internal/client/discover/... ./internal/client/resolve/... ./internal/client/watch/...` passes
- [x] End-to-end client discovery + resolution verified against real local Antigravity directory layout

---

## Task 6: Wire observed-thinking calibration, model pricing/normalization, and `parse.Epoch` golden fixtures

**Description:** Add `"antigravity": 4.0` to `internal/quality/thinking.go`, finalize any approved Gemini model pricing entries in `internal/pricing/pricing.go` (keeping unverified models fail-closed), bump `parse.Epoch` from `54` to `55` with changelog documentation, and add the `antigravity` golden fixture + snapshot to `internal/server/parse/epoch_test.go`.

**Acceptance criteria:**
- [x] `quality.ThinkingBytesPerToken("antigravity")` returns `4.0` and `ThinkingCalibratedAgents()` includes `"antigravity"`.
- [x] `parse.Epoch` is bumped to `55` with a clear comment in `internal/server/parse/epoch.go`.
- [x] `internal/server/parse/testdata/golden/antigravity.jsonl` and `antigravity.json` are registered in `epoch_test.go` and pass `TestGoldenProjection` under Postgres.
- [x] Any pricing changes (if approved in Open Questions) follow exact-match rules and pass `pricing_test.go` (`TestTableWindowsSorted`, `TestUnlistedModelsAreUnknown`).

**Verification:**
- [x] Tests pass: `go test -race ./internal/quality/... ./internal/pricing/...`
- [x] Golden & Postgres tests pass: `eph run go test -race ./internal/server/parse/...`
- [x] Build succeeds: `go build ./internal/server/...`

**Dependencies:** Task 3

**Files likely touched:**
- `internal/quality/thinking.go`
- `internal/quality/thinking_test.go`
- `internal/server/parse/epoch.go`
- `internal/server/parse/epoch_test.go`
- `internal/server/parse/testdata/golden/antigravity.jsonl` (+ generated `antigravity.json`)
- *(conditional on Open Question 2)* `internal/pricing/pricing.go`, `internal/pricing/pricing_test.go`

**Estimated scope:** Medium (5 files)

---

## Task 7: Update OpenAPI contract, frontend thinking calibration, and rebuild embedded frontend

**Description:** Add `"antigravity"` to the OpenAPI agent enum, mirror `"antigravity": 4.0` in the frontend session-quality helper, regenerate `frontend/src/api.generated.ts`, and rebuild the committed embedded frontend bundle in `internal/server/frontend/dist/`.

**Acceptance criteria:**
- [x] `internal/server/httpapi/openapi.json` includes `"antigravity"` in the agent enum and passes Redocly lint.
- [x] `frontend/src/api.generated.ts` is regenerated via `go generate ./internal/server/httpapi` (never hand-edited).
- [x] `frontend/src/components/session-quality.ts` includes `antigravity: 4.0` and is covered by `session-quality.test.ts`.
- [x] `internal/server/frontend/dist/` is freshly rebuilt via `make frontend`.

**Verification:**
- [x] Frontend checks pass: `make frontend-check && make frontend-test && make frontend`
- [x] API contract tests pass: `eph run go test -race ./internal/server/httpapi/...`
- [x] Build succeeds: `make build`

**Dependencies:** Task 6

**Files likely touched:**
- `internal/server/httpapi/openapi.json`
- `frontend/src/api.generated.ts` (generated)
- `frontend/src/components/session-quality.ts`
- `frontend/src/components/session-quality.test.ts`
- `internal/server/frontend/dist/` (generated)

**Estimated scope:** Medium (4 hand-edited files + generated outputs)

---

## Task 8: Update MCP/CLI agent lists and documentation

**Description:** Update remaining user- and agent-facing references to supported agents (`internal/server/mcpserver/dto.go`, `cmd/akari-server/reparse.go`, `docs/DESIGN.md`, and `docs/user-guide/the-client.md`) so Antigravity is documented consistently across CLI help, MCP tool schemas, and the user guide.

**Acceptance criteria:**
- [x] `internal/server/mcpserver/dto.go` `jsonschema` agent filter lists `antigravity`.
- [x] `cmd/akari-server/reparse.go` `-agent` flag help lists `antigravity`.
- [x] `docs/DESIGN.md` and `docs/user-guide/the-client.md` document Antigravity's default roots (`~/.t3/userdata/providers/antigravity` and `~/.gemini/antigravity/brain`), `transcript_full.jsonl` format, and `conversation_summaries.db` CWD lookup.

**Verification:**
- [x] Tests pass: `eph run go test -race ./internal/server/mcpserver/... ./cmd/...`
- [x] Static checks pass: `make vet && make fmt`

**Dependencies:** Task 6

**Files likely touched:**
- `internal/server/mcpserver/dto.go`
- `cmd/akari-server/reparse.go`
- `docs/DESIGN.md`
- `docs/user-guide/the-client.md`

**Estimated scope:** Medium (4 files)

---

## Checkpoint: Complete (After Tasks 6–8)
- [x] Full suite passes with Postgres active: `eph run go test -race ./...`
- [x] Frontend lint, unit tests, and build pass: `make frontend-check && make frontend-test && make build`
- [x] Static checks clean: `make vet` and `make fmt` (empty diff)
- [x] All Success Criteria in [SPEC-antigravity.md](/Users/ibewes/.t3/worktrees/akari/t3-d947cd0b-a2ddeb4f611a73eb/SPEC-antigravity.md) satisfied
- [x] Ready for human review
