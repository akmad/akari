# Spec: Antigravity Session Support — V1

## Assumptions

The following assumptions shape this V1 spec. Correct any that should change before planning begins:

1. **Agent identifier is `antigravity`.** Sessions run through T3 Code's Antigravity provider and standalone Antigravity share one on-disk format and map to a single agent value (`"antigravity"`), rather than a separate `"t3"` agent.
2. **Both T3 and standalone roots are discovered by default.** Built-in optional roots cover `~/.t3/userdata/providers/antigravity` (all `<instance-hash>/antigravity-acp/brain/...` trees) and `~/.gemini/antigravity/brain`, plus user-configured `extra_roots` with `agent = "antigravity"`.
3. **`transcript_full.jsonl` is the canonical transcript source and is append-only.** Observed sessions only write `status: "DONE"` records to `brain/<conversation-id>/.system_generated/logs/transcript_full.jsonl`, so V1 ingests it directly via Akari's standard append-only JSONL upload path (no SQLite materialization cache).
4. **Working directory comes from `conversation_summaries.db`.** Because `transcript_full.jsonl` omits `cwd`, the client reads `workspace_uris` from the sibling `conversation_summaries.db` SQLite database (using the existing `modernc.org/sqlite` dependency) to resolve each session to its git project, falling back to `orphaned` if unavailable.
5. **Model effort suffixes are stripped before recording/pricing, and unverified models stay unpriced.** Slugs like `gemini-4-neon-high` normalize to a base model ID (or remain explicit — see Open Questions), and V1 does not invent unverified or undisclosed prices; unknown models follow Akari's fail-closed `pricing.go` rules (`$0`, hidden on public overviews until explicitly added).
6. **Subagents upload as independent sessions in V1.** Subagent conversations under `brain/<child-id>/` are ingested normally; parent-child family linking and spend deduplication are deferred to V2.

---

## Objective

Enable Akari to automatically discover, resolve, back up, parse, and display Gemini (and other model) tasks executed through Antigravity — specifically Antigravity driven via T3 Code, as well as standalone Antigravity using the same storage layout.

### Why

Today Akari supports `claude`, `codex`, `pi`, `cursor`, `grok`, and `opencode`. Tasks run in T3 Code using the Antigravity harness write transcripts under `~/.t3/userdata/providers/antigravity/<hash>/antigravity-acp/`, which Akari neither discovers nor understands. Users running Gemini models through Antigravity via T3 therefore have a blind spot in their session history, token accounting, tool health, and observed-thinking analytics.

### User Stories & Functional Requirements

1. **Automatic discovery (`akari sync` / `akari watch`):**
   - As a developer running Antigravity tasks through T3 Code, my sessions are automatically discovered under `~/.t3/userdata/providers/antigravity` (and optionally `~/.gemini/antigravity/brain`) without manual `extra_roots` setup.
   - Only `.../.system_generated/logs/transcript_full.jsonl` files match; compact `transcript.jsonl`, `chunks/`, step output logs, and unrelated JSONL files are ignored.
   - `config.toml` `extra_roots` accepts `agent = "antigravity"` (with existing `excludes` and closed symlink policies preserved).

2. **Project & identity resolution:**
   - Each session's `SourceID` is stably derived from its `<conversation-id>` path segment (scoped by root/relative path where needed so two instances never collide).
   - `PeekHeader` verifies a positive Antigravity session signature (`step_index` integer + `source` + `type` in `USER_INPUT`, `PLANNER_RESPONSE`, `GENERIC`, or `SYSTEM_MESSAGE`) before accepting a file.
   - `Cwd` is resolved from the sibling `conversation_summaries.db` (`SELECT workspace_uris FROM conversation_summaries WHERE conversation_id = ?`, taking the first `file://` URI decoded to a local filesystem path). Missing DB, missing row, or missing directory on disk degrades cleanly to `KindOrphaned` rather than failing sync.

3. **Server-side parsing & projection (`internal/parser/antigravity.go`):**
   - **`USER_INPUT`**:
     - Emits a `RoleUser` turn with `created_at`.
     - When wrapped in T3 Code framing (`<USER_REQUEST>` containing `<t3_code_instructions>...</t3_code_instructions>`, `<user_request>...</user_request>`, and/or `<runtime_info>...</runtime_info>`), extracts the inner `<user_request>` body as the `RoleUser` message and records the T3 instructions/runtime framing as `RoleContext` (so session titles, `user_message_count`, and prompt-hygiene signals evaluate the human prompt rather than T3 boilerplate). Unwrapped prompts pass through verbatim as `RoleUser`.
   - **`SYSTEM_MESSAGE`**:
     - Emits a `RoleSystem` (or `RoleContext` for mid-session notices) turn with `created_at`.
   - **`PLANNER_RESPONSE`**:
     - Emits/extends a `RoleAssistant` turn with `created_at`, `Model`, `Content` (when present), and plaintext `ThinkingText` + `ThinkingBytes = len(thinking)` + `HasThinking = true` (when `thinking` is non-empty).
     - Emits a `Usage` record per `PLANNER_RESPONSE` carrying non-zero token counts (`Input: input_tokens`, `Output: output_tokens`, `CacheRead: cache_read_tokens`), attached to the turn's `MessageOrdinal`, with deterministic `DedupKey` (e.g. `step:<step_index>`) and `OccurredAt`.
     - Emits one `ToolCall` per entry in `tool_calls` (`name`, `args`), preserving call order (`CallIndex`), deriving `Category` (`toolCategory`), `FilePath` (`toolFilePath`), and `Detail` (`toolDetail`).
   - **`GENERIC` (tool results)**:
     - Pairs each `GENERIC` step positionally with the next unresolved `ToolCall` from the preceding `PLANNER_RESPONSE` (recording a synthetic `CallUID` derived from `<planner_step_index>:<call_index>` so both in-region and cross-region back-patching work uniformly).
     - Stores `content` as `ResultBody` (`text/plain`) and derives `ResultStatus`: `"error"` when the output clearly indicates tool failure (e.g. `Command exited with code N` with `N != 0`, or explicit error prefix), `"ok"` otherwise.
     - Unpaired `GENERIC` records (e.g. truncated history or standalone step) are safely ignored without erroring the parse.

4. **CAS body lifting & streaming parity (`extract.go` / `locate.go`):**
   - Client lifts bulky `PLANNER_RESPONSE.tool_calls[].args` and `GENERIC.content` bodies to the CAS using the same sentinel mechanism (`__akari_cas__`) as all other agents.
   - Buffered (`RewriteLine`) and streaming (`LocateSpans`) paths produce byte-identical sentinels.
   - `filePathKeys` adds `"Path"`, `detailKeys` adds `"CommandLine"` and `"toolSummary"`, and `toolCategory` maps Antigravity's tool names (`run_command` → `"bash"`, `read_file` → `"read"`, `write_file` → `"write"`, `edit_file` → `"edit"`).

5. **Database, API, Signals, Pricing & UI integration:**
   - Postgres migration `0064_antigravity_agent.sql` extends `sessions_agent_check` to include `'antigravity'`.
   - OpenAPI spec (`internal/server/httpapi/openapi.json`), generated frontend types (`frontend/src/api.generated.ts`), embedded frontend bundle (`internal/server/frontend/dist/`), MCP server schema (`internal/server/mcpserver/dto.go`), and `akari-server reparse -agent` help text all include `antigravity`.
   - Observed thinking calibration adds `"antigravity": 4.0` (plaintext reasoning trace) to `internal/quality/thinking.go` and mirrors it in `frontend/src/components/session-quality.ts`.
   - `parse.Epoch` bumps from `54` to `55` (documenting the new agent and any shared key/pricing additions).

---

## Tech Stack

- **Backend & CLI:** Go `1.27.5`
  - JSON scanning/parsing: `github.com/tidwall/gjson` `v1.21.2`
  - SQLite reader (for `conversation_summaries.db`): `modernc.org/sqlite` `v1.64.0` (already in `go.mod`)
  - Postgres driver: `github.com/jackc/pgx/v5` `v5.13.0`
  - Filesystem watching: `github.com/fsnotify/fsnotify` `v1.10.1`
  - Config: `github.com/BurntSushi/toml` `v1.6.0`
  - Error templates: `github.com/a-h/templ` `v0.3.1118`
- **Database:** PostgreSQL (managed via `eph` locally; migrations embedded from `migrations/`)
- **Frontend:** React `19.3.1`, TypeScript `7.0.2`, Vite `8.4.1`, Vitest `5.1.2`, Biome `2.6.10`, Redocly CLI `2.87.0` (run via Bun)
- **No new external dependencies required.**

---

## Commands

```sh
# Regenerate OpenAPI TypeScript types and templ files
go generate ./internal/server/httpapi
make generate

# Rebuild embedded frontend (required after OpenAPI or frontend/ changes)
make frontend

# Frontend lint (OpenAPI lint + Biome + TypeScript) and unit tests
make frontend-check
make frontend-test

# Build all Go packages (rebuilds frontend + templ first)
make build

# Run full Go test suite with race detector AND Postgres integration tests (via eph)
eph run go test -race ./...

# Targeted package tests during development
go test -race ./internal/parser/... ./internal/client/discover/... ./internal/client/resolve/... ./internal/config/... ./internal/quality/... ./internal/pricing/...
eph run go test -race ./internal/server/parse/... ./internal/server/httpapi/... ./internal/server/store/...

# Refresh golden projection snapshots after intentional parser/epoch changes
go test ./internal/server/parse -run TestGoldenProjection -update

# Static checks
make vet
make fmt
```

---

## Project Structure

Files created or modified by this feature:

```text
migrations/
  0064_antigravity_agent.sql              # Extend sessions_agent_check with 'antigravity'

internal/config/
  client.go                               # Admit "antigravity" in extra_roots validation
  client_test.go                          # Config validation test coverage

internal/client/discover/
  discover.go                             # Default roots + Matches("antigravity", path)
  discover_test.go                        # Discovery unit tests (T3 & standalone layouts, filtering)

internal/client/resolve/
  resolve.go                              # sessionSignature, SourceID, conversation_summaries.db Cwd lookup
  resolve_test.go                         # Header peek, SQLite sidecar Cwd, orphaned fallback tests

internal/parser/
  types.go                                # AgentAntigravity constant & Agents slice
  antigravity.go                          # New reducer for Antigravity transcript_full.jsonl
  antigravity_test.go                     # Unit tests (T3 framing, tool pairing, errors, usage, thinking)
  reduce.go                               # Dispatch AgentAntigravity in reducer
  extract.go                              # CAS body extraction/rewriting + filePathKeys/detailKeys
  locate.go                               # Streaming span locator for AgentAntigravity
  parser.go                               # toolCategory mappings for Antigravity tools
  extract_test.go / locate_test.go        # CAS rewrite & streaming-locator parity tests
  testdata/antigravity.jsonl              # Representative Antigravity transcript fixture

internal/pricing/
  pricing.go / pricing_test.go            # Gemini model rate entries / normalization (per Open Questions)

internal/quality/
  thinking.go / thinking_test.go          # Add "antigravity": 4.0 bytes/token calibration

internal/server/parse/
  epoch.go / epoch_test.go                # Bump parse.Epoch (54 -> 55) + register antigravity golden fixture
  testdata/golden/antigravity.jsonl       # Golden input fixture
  testdata/golden/antigravity.json        # Golden expected projection snapshot

internal/server/httpapi/
  openapi.json                            # Add "antigravity" to agent enum

internal/server/mcpserver/
  dto.go                                  # Update agent filter jsonschema description

cmd/akari-server/
  reparse.go                              # Update -agent flag help text

frontend/src/
  api.generated.ts                        # Regenerated from openapi.json (never hand-edited)
  components/session-quality.ts           # Mirror antigravity: 4.0 thinking divisor
  components/session-quality.test.ts      # Unit test for antigravity divisor

internal/server/frontend/dist/            # Rebuilt embedded frontend bundle (committed)

docs/
  DESIGN.md, docs/user-guide/the-client.md  # Document Antigravity roots & format
```

---

## Code Style

Akari's parsers use single-pass `gjson` line reducers with deterministic CAS sentinel rewriting and zero external allocations where avoidable. Follow the style of `internal/parser/cursor.go` and `internal/parser/grok.go`:

```go
// reduceAntigravity advances an Antigravity session over one raw region.
// The session file is brain/<id>/.system_generated/logs/transcript_full.jsonl:
// each line is one completed trajectory step (USER_INPUT, SYSTEM_MESSAGE,
// PLANNER_RESPONSE, or GENERIC).
func (r *reducer) reduceAntigravity(region []byte, base int64) error {
	return eachLine(region, base, func(line []byte, offset int64) error {
		if !gjson.ValidBytes(line) {
			return nil
		}
		e := gjson.ParseBytes(line)
		ts := parseTime(e.Get("created_at").String())
		r.observe(ts)

		switch e.Get("type").String() {
		case "USER_INPUT":
			r.closeTurn()
			prompt, ctxText := antigravityUserPrompt(e.Get("content").String())
			if ctxText != "" {
				r.addContext(ctxText, ts)
			}
			if prompt != "" {
				r.addUser(prompt, ts)
			}
		case "PLANNER_RESPONSE":
			// ... emit assistant turn, plaintext thinking, tool_calls, usage
		case "GENERIC":
			// ... back-patch next pending tool call result + status
		}
		return nil
	})
}
```

### Key Conventions
- **Deterministic byte stability:** Rewriting a transcript line for CAS lifting must be byte-identical across runs and between buffered (`RewriteLine`) and streaming (`LocateSpans`) paths.
- **No symlinks:** Discovery and header peek use `os.Lstat` and `openSameFile` — never silently follow symlinks inside walked trees or for `conversation_summaries.db`.
- **Read-only SQLite access:** Open `conversation_summaries.db` strictly read-only (`?mode=ro&_pragma=busy_timeout(2000)` or equivalent immutable/read-only options matching `internal/client/discover/opencode.go`), never creating or modifying WAL/DB files in Antigravity's directory.
- **Fail-closed pricing & disclosure:** Never add prefix-matching wildcards to `internal/pricing/pricing.go`; keys are exact canonical model IDs.
- **Keep OpenAPI authoritative:** Edit `internal/server/httpapi/openapi.json` first, then run `go generate ./internal/server/httpapi` and `make frontend`; never hand-edit `frontend/src/api.generated.ts`.
- **Single-source `parse.Epoch`:** Bump `parse.Epoch` in the same commit as parser/pricing/thinking changes and update golden snapshots via `-update`.

---

## Testing Strategy

| Layer | Location | What it verifies |
|---|---|---|
| Discovery | `internal/client/discover/discover_test.go` | Discovers `~/.t3/userdata/providers/antigravity/<hash>/antigravity-acp/brain/<id>/.system_generated/logs/transcript_full.jsonl` and standalone root; ignores `transcript.jsonl`, `chunks/`, step files; enforces symlink & exclude rules |
| Resolution | `internal/client/resolve/resolve_test.go` | Positive `sessionSignature` check (rejects non-Antigravity JSONL); `SourceID` uniqueness; SQLite `conversation_summaries.db` `workspace_uris` → `Cwd` (including URL-encoded spaces and `file://` decoding); graceful `KindOrphaned` fallback when DB/row is missing |
| Parser | `internal/parser/antigravity_test.go` | `USER_INPUT` T3 wrapper stripping into `RoleContext` + `RoleUser`; unwrapped `USER_INPUT`; `SYSTEM_MESSAGE`; `PLANNER_RESPONSE` text, plaintext `ThinkingBytes`, `Model`, `Usage`, multiple `tool_calls`; positional `GENERIC` pairing across single & parallel calls; error status detection; PascalCase `FilePath` and `Detail` extraction |
| CAS Parity | `internal/parser/extract_test.go`, `locate_test.go` | `RewriteLine` vs `LocateSpans` byte-identical sentinel parity on `antigravity.jsonl`; re-parsing CAS-lifted transcript produces identical `Session` projection (except inline vs SHA body) |
| Golden & Epoch | `internal/server/parse/epoch_test.go` | End-to-end server rebuild of `testdata/golden/antigravity.jsonl` against `antigravity.json`, including signals & rollups under Postgres (`eph run`) |
| API & Store | `internal/server/httpapi/...`, `internal/server/store/...` | Announce endpoint accepts `agent: "antigravity"`; migration `0064` applies cleanly; OpenAPI contract tests pass; stale generated TS rejected |
| Quality & Frontend | `internal/quality/thinking_test.go`, `frontend/src/components/session-quality.test.ts` | `ThinkingBytesPerToken("antigravity") == 4.0` in Go and TS; `make frontend-check` (Redocly + Biome + tsc) and `make frontend-test` pass |

All Go tests must pass under `eph run go test -race ./...` (so DB-backed tests actually execute rather than skipping).

---

## Boundaries

### Always
- Run `eph run go test -race ./...`, `make frontend-check`, `make frontend-test`, `make vet`, and `make fmt` before finalizing.
- Open `conversation_summaries.db` strictly read-only without mutating Antigravity's WAL or directory state.
- Maintain byte-identical parity between `extract.go` (buffered) and `locate.go` (streaming) CAS body lifting.
- Bump `parse.Epoch` and commit updated golden snapshots and `internal/server/frontend/dist/` in the same change.
- Sanitize any real transcripts before placing them in `testdata/` (no real user paths, tokens, or proprietary code).

### Ask First
- Adding new pricing rates to `internal/pricing/pricing.go` (especially for any unreleased/EAP Gemini model that belongs in `undisclosedRates` vs `table`).
- Changing `internal/client/watch/watch.go` to add a SQLite materialization cache (only needed if `transcript_full.jsonl` proves not to be append-only).
- Expanding `filePathKeys`, `detailKeys`, or `toolCategory` if a shared change alters existing agents' golden snapshots.

### Never
- Never hand-edit `frontend/src/api.generated.ts` or loosen `internal/server/httpapi/tsgen` checks.
- Never write projection rows outside the server's rebuild transaction.
- Never follow symlinks inside walked session roots or read files outside discovered/configured roots.
- Never commit secrets, real user transcripts containing credentials, or files under `scratch/`.
- Never ship with Postgres integration tests skipped (`AKARI_TEST_DATABASE_URL` unset).

---

## Success Criteria

1. Running `akari sync` on a machine with Antigravity sessions under `~/.t3/userdata/providers/antigravity/<hash>/antigravity-acp/brain/<id>/.system_generated/logs/transcript_full.jsonl` discovers, resolves to the right git project (via `conversation_summaries.db` `workspace_uris`), and uploads them without errors or duplicate ingestion of `transcript.jsonl`.
2. Uploaded sessions appear in the Akari web UI and API with `agent = "antigravity"`, clean human-authored titles (free of `<t3_code_instructions>` boilerplate), rendered assistant messages, plaintext thinking traces + observed-thinking bands, paired tool calls with `FilePath`/`Detail`/status, and per-turn token usage (`input`, `output`, `cache_read`).
3. CAS body lifting strips large tool args and tool outputs identically via both buffered and streaming upload paths, and the server rebuild produces an identical projection from both raw and CAS-lifted bytes.
4. Sessions whose `conversation_summaries.db` is absent or whose workspace directory no longer exists upload cleanly as `orphaned` rather than failing `akari sync`.
5. `eph run go test -race ./...`, `make frontend-check`, `make frontend-test`, `make build`, `make vet`, and `make fmt` all pass cleanly with zero skipped Postgres suites.

---

## Out of Scope (Deferred)

- **Subagent parent-child family linking & spend deduplication (V2):** Linking child conversations via `conversation_summaries.db.parent_conversation_id` / `invoke_subagent` calls (like Grok/OpenCode families) — deferred so V1 stays focused; subagents still ingest as standalone sessions.
- **Direct protobuf parsing of `conversations/<id>.db` (V2):** Decoding binary protobuf `steps` / `gen_metadata` blobs for structured `call_id`s, reasoning token counts, or cache-write counts not emitted in `transcript_full.jsonl` — deferred because `transcript_full.jsonl` already covers transcripts, thinking, tool calls, and core tokens without reverse-engineering private protobuf schemas.
- **Settle-window / materialization cache for mutable transcripts (V2 / conditional):** OpenCode-style SQLite materialization — deferred unless testing reveals Antigravity rewrites `transcript_full.jsonl` lines in place during live runs.
- **Gemini CLI (`~/.gemini/tmp/...`) support (V2):** Google's standalone Gemini CLI uses a separate directory layout and JSON format from Antigravity; tracked as its own agent if needed.
- **Antigravity / Google vendor billing API collector (V2):** Account-wide billing polling like `internal/client/provider/cursor` — not needed since `transcript_full.jsonl` already logs per-turn token usage.

---

## Open Questions

Please confirm or answer these before we move to Phase 2 (Planning):

1. **Discovery roots:** Should V1 include **both** `~/.t3/userdata/providers/antigravity` (T3 Code) and `~/.gemini/antigravity/brain` (standalone Antigravity), or T3 Code only?
2. **Model naming & pricing:** Antigravity logs slugs like `gemini-4-neon-high` (unqualified, with effort suffix). Should the parser:
   - **(a)** strip trailing effort suffixes (`-low`, `-medium`, `-high`) to record e.g. `gemini-4-neon` (and should we add rate entries to `pricing.go` in this PR, or leave Antigravity's models unpriced in V1 and price them in a follow-up)?
   - **(b)** keep the raw model string verbatim (e.g. `gemini-4-neon-high`)?
3. **Shared key changes (`filePathKeys` / `detailKeys` / `toolCategory`):** Extending `filePathKeys` with `"Path"`, `detailKeys` with `"CommandLine"` / `"toolSummary"`, and `toolCategory` with `run_command`/`write_file`/`edit_file` is small and clean; if any existing golden fixture happens to shift, is updating those snapshots alongside the `parse.Epoch` bump acceptable, or should Antigravity normalize those inside `antigravity.go` only?
4. **Live append-only verification:** Before implementing, would you like us to verify empirically on a live turn (or existing Antigravity binary/logs) whether `transcript_full.jsonl` ever rewrites an earlier line in place?
