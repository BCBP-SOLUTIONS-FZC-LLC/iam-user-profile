# LLD ↔ Implementation Gap Analysis — `iam-user-profile`

**Date:** 2026-06-29
**Branch audited:** `feat/asyncapi-events-contract` (HEAD `c5cdbdb`)
**LLD reference:** *User Profile Service — Low-Level Design* v0.5 (refines IAM HLD v1.47 §5.5)
**Scope:** Full audit — LLD §4 (data model), §5/§17 (API + errors), §6 (cache), §7 (events), §8 (flows), §9 (concurrency), §10 (security), §11 (observability), §12 (config), §13 (deploy), §14 (testing), §3.1/§3.3 (library wiring).

> The service is substantially implemented and follows the LLD's Clean Architecture layout closely. The gaps below are divergences between the *as-built* code and the *as-designed* LLD. Many are stricter-than-spec or naming differences; a smaller set are functional/security correctness issues. Severities: **🔴 Blocker · 🟠 High · 🟡 Medium · ⚪ Low**.

> **⚠️ Refresh note (2026-06-29).** This report was originally audited against migrations `000001–000008`. The repo has since advanced to **`000014`** and the **merge-conflict blocker is resolved**. The data-model / RLS layer is now largely fixed (see ✅-marked items). Migrations `000009–000014` resolve: `writing_tone` ENUM (009); notification `channels text[]` + `chk_channels_*` + `record_version`/`deleted_at`/`touch_row` (010); nullable `users.email` + `sync_primary_email` Case 2 (011); `record_version > 0` CHECKs (012); `chk_primary_must_be_verified` (013); and `FORCE ROW LEVEL SECURITY` + `REVOKE ALL FROM PUBLIC` (014). **Update 2 — fresh re-audit at HEAD `e2da2a2` (migrations now to `000016`):** nearly everything is closed. Migrations `000015` (RLS violation-logging: `log_rls_violation()` + `rls_check_tenant()`) and `000016` (`touch_row` WHEN-guard) landed; `writing_tone` HTTP enum fixed (`enums.go`); `credentials` added to the llm-context DTO + mapping; `processed_events` TTL env lever (`PROCESSED_EVENTS_TTL_DAYS`); `PrunePublished` wired into the sweep; presign rate-limit tests added (`http/ratelimit_test.go`); `record_version` trigger-bump test added; no merge markers. **Update 3 — re-audit at HEAD `3d35533` (migrations to `000017`).** Further fixes landed: batch-deleted (#8 batch — `FindManyByIDs` returns soft-deleted scrubbed, `5904115`); context_documents/templates CHECKs (migration `000017`); LOCALSTACK token placeholder (`3d35533`). **#8 now fully resolved** (`8a7710b`): single `FindByID` also returns soft-deleted users scrubbed with `status:deleted` (filter removed from both read paths; tests reconciled). **Update 4 — verified against `platform-pgcommon` v1.1.1 source (HEAD `1ea01d5`).** Confirmed the library API the LLD §3.3.2 names is real (`WithValidatedGUCSet`, `GUCSet.Validate()`, the three error sentinels, `SlowQueryTracer.SetLogTenantID`/`SetAllowFullStatements`/`SetSlowQueryHook`). The `WithGUCSet`-vs-`WithValidatedGUCSet` item was briefly re-opened, then **closed as accepted** (option b): the bridge correctly uses `WithGUCSet` because identity is pre-validated upstream (`mustRC` + typed `uuid.UUID` `RequestContext`) — re-validating already-typed UUIDs adds nothing; LLD §3.3.2 documents this. Also clarified `MinConns: 0` is kept only when `PGBouncerMode: true` (direct mode → 2) — LLD §3.3.2/§4 (rev 0.12), HLD §15.4 pin corrected to v1.1.1. **No open gaps remain.** Deferrals by decision: #10 (`current_version` in 409), `MAX_BATCH_IDS` (fixed cap). Re-scoped to infra: #5 (`content-length-range`). Everything else is resolved or a corrected doc.

---

## 0. Summary of the most important gaps

| # | Severity | Gap | Where |
|---|---|---|---|
| 1 | ✅ Resolved | ~~Unresolved git merge-conflict markers — will not compile~~ — **fixed**; no conflict markers remain (re-verified 2026-06-29) | `internal/adapter/outbound/postgres/user_repository.go` |
| 2 | ✅ Resolved | ~~RLS `ENABLE`d but not `FORCE`d, no `REVOKE`~~ — **fixed** by migration `000014_rls_hardening` (FORCE + REVOKE ALL FROM PUBLIC on all 5 tables) | `migrations/000014_rls_hardening.up.sql` |
| 3 | ✅ Resolved | ~~In-process rate limiter~~ — **fixed**: shared **Valkey** fixed-window counter (`RateLimitIncr` Lua `INCR`+PTTL), keyed `PresignRateLimitKey(tenant,user)` at 10/min, `X-RateLimit-*` headers; consistent across replicas | `signature_handler.go:78`, `valkey/cache.go:17`, `port/cache.go:23` |
| 4 | ✅ Resolved | ~~Provisioning returns 409 on existing row~~ — **fixed**: fully-provisioned row → idempotent no-op (`return existing, nil`, no dup event); provisional stub falls through to upsert-enrich + clears flag (§8.8.15/§9.1a). Test `TestProvision_IdempotentReplay_FullyProvisioned` | `provisioning_service.go:58-72` |
| 5 | ⚪ Infra (re-scoped) | Presigned PUT can't bind `content-length-range` (a presigned-POST feature absent from `aws-sdk-go-v2`); size **is** enforced server-side (413 before any DB write), just after the object lands in S3. Residual = oversized-object S3 waste → fix via **bucket policy**, not code | `s3/object_store.go`, infra |
| 6 | 🟠 High | `touch_row` triggers have **no `WHEN (OLD.* IS DISTINCT FROM NEW.*)` guard** → `record_version` churns on idempotent re-writes, breaking the §4.5 optimistic-lock-safety invariant | `migrations/000001_initial.up.sql` |
| 7 | ✅ Resolved | ~~HTTP `writing_tone` enum constants wrong~~ — **fixed**: now `formal, technical, concise, persuasive, neutral` (matches validator + DB ENUM from migration 009) | `internal/adapter/inbound/http/enums.go:16-20` |
| 8 | ✅ Resolved | Both read paths now return soft-deleted users scrubbed with `status:deleted` per LLD §5.4: batch `FindManyByIDs` (`5904115`) and single `FindByID` (`8a7710b`) — the `status != 'deleted'` filter is gone from both. Tests reconciled: `TestUserRepository_FindByID_ReturnsSoftDeletedUser` + `TestUserRepository_FindManyByIDs_IncludesSoftDeletedUser` (no more self-contradiction). | `user_repository.go` |
| 9 | ✅ Resolved | ~~No `503 / dependency_unavailable` mapping~~ — **fixed**: `ErrDependencyUnavailable` → 503 (`middleware.go:123`), `wrapConnErr` (db.go) + `wrapS3Err` (s3) classify DB/S3 outages | `middleware.go:123`, `postgres/db.go`, `s3/object_store.go` |
| 10 | ⏸️ Deferred (accepted) | `409 version_conflict` body omits `current_version` — clients re-GET on conflict; the extra round-trip is an accepted trade-off | `internal/core/domain/errors.go:24-37` |

The remaining sections detail these plus ~40 medium/low divergences.

---

## 1. ✅ Build blocker — RESOLVED

**Merge conflict fixed.** The earlier unresolved `<<<<<<< HEAD` / `>>>>>>>` markers in `user_repository.go` are gone (re-verified 2026-06-29 — no conflict markers anywhere in `*.go`). The `23505` handling is now reconciled. The tree compiles.

---

## 2. §4 Data Model

The migrations are the effective schema. The Go service validator enforces some rules the DB does not.

### Enums (§4.1) — migration `000002_enum_types`
- ✅ `user_status (active,disabled,deleted)`, `user_availability_status (available,ooo,busy)`, **`urgency_threshold_level (any,normal,high,critical)`**, `email_source`, `user_source` all match.
- ✅ ~~`writing_tone` DB CHECK missing~~ **RESOLVED by `000009_writing_tone_enum`** — now a native `writing_tone` ENUM `(formal,technical,concise,persuasive,neutral)` matching the validator (legacy `''` rows mapped to `neutral`). NB: the **HTTP** `enums.go` constants are still wrong — see item #7.
- ✅ ~~EXTRA `notification_channel` enum type~~ **NOT A GAP — orphaned but harmless.** Migration `000010` dropped the `channel` column that used it but didn't `DROP TYPE`, so the type is now unreferenced. PostgreSQL ignores unused types — no query errors, no perf or behavioral impact. A `DROP TYPE IF EXISTS notification_channel` is safe housekeeping for the next schema-cleanup pass; not worth a dedicated migration at ⚪ severity.

### Tables (§4.2)
- ✅ ~~`user_notification_preferences` single `channel` column; no `chk_channels_*`, `record_version`, `deleted_at`, trigger~~ **RESOLVED by `000010_notif_prefs_schema_align`** — now `channels text[]` with `chk_channels_max_4` + `chk_channels_no_nulls`, plus `record_version`, `deleted_at`, and a `touch_row` trigger. (PK remains `(user_id, tenant_id, event_type)` — includes `tenant_id`, a benign superset of the LLD's `(user_id, event_type)`.)
- ✅ ~~`users.credentials` JSONB vs LLD `text[]`~~ **NOT A GAP — LLD corrected (rev 0.6).** The implementation's `jsonb` `map[string]string` is the intended richer model (partial-merge PATCH + key-based `delete_credentials`), which a flat `text[]` cannot express. The `json.Marshal` pre-serialisation is a PgBouncer simple-protocol requirement, not a workaround. LLD updated (§2.1, §4.2, §5.4 (3), §16 A6); HLD §7.4 amendment pending.
- ✅ ~~`users.email` is `NOT NULL`~~ **RESOLVED by `000011_email_nullable`** — column made nullable and `sync_primary_email` extended to clear it to NULL on primary demotion/soft-delete.
- ✅ ~~`record_version` lacks `CHECK (> 0)` on users / user_availability / user_llm_preferences~~ **RESOLVED by `000012_record_version_check`** — CHECK added to all four tables (user_emails already had it from 007).
- ✅ ~~`user_llm_preferences`: `context_documents` TEXT[] vs `uuid[]`; `templates` vs `default_template_id`; defaults `''`~~ **NOT A GAP — LLD/HLD corrected (LLD rev 0.7, HLD v1.37).** `context_documents` and `templates` store **inline free text** (≤ 10 × ≤ 1000 chars / ≤ 20 × ≤ 500 chars), not UUID references — there is no document/template store to resolve against. The `''` defaults are intentional sentinels (the service writes every column; hard-coding a model name is a maintenance hazard). The LLD's old `max 64` was wrong; authoritative limit is 10.
  - ✅ ~~DB lacks the context_documents/templates CHECKs~~ **RESOLVED by `000017_llm_prefs_array_checks`** — adds `chk_context_documents_max_10` + `_no_nulls` and `chk_templates_max_20` + `_no_nulls` (closes the raw-SQL path; matches LLD §4.2).
- ✅ ~~`user_emails`: `chk_primary_must_be_verified` missing~~ **RESOLVED by `000013_email_primary_verified_check`** (`CHECK (NOT is_primary OR verified_at IS NOT NULL)`).
- ✅ ~~`user_availability` / `user_llm_preferences` lack `created_at`/`deleted_at`~~ **NOT A GAP — LLD corrected (rev 0.8).** Both are singleton shadows of the parent `users` row: `created_at` would always equal `users.created_at` (seeded in the same provisioning txn) and the rows are hard-deleted on GDPR delete, so a `deleted_at` marker would falsely imply soft-delete. They keep only `updated_at`. This already matched the HLD §7.4 baseline; the LLD had over-added the columns "for consistency."
- ✅ ~~Column renames: `delegate_user_id`→`delegate_id`, `auto_message`→`note`; `processed_events.event_id` TEXT, no `event_type`~~ **NOT A GAP — LLD/HLD corrected (LLD rev 0.9, HLD v1.38).** The implementation names are authoritative: `delegate_id`/`note` are the column and API names (only the event payload keeps `delegate_user_id`, by design); `note` is a display string, not an auto-sent message. `processed_events.event_id` is intentionally `TEXT` (also dedupes external broker message IDs) and needs no `event_type` (the `(event_id, consumer)` PK alone serves idempotency). The design docs carried the outdated names.
- ✅ `provisional`, `display_name_overridden`, `job_title_overridden`, `signature_key`/`signature_image_hash`, composite `(id, tenant_id)` FK target — **never gaps; correct since migration `000001`.** The FK target existed from day one as `users_id_tenant_uq UNIQUE (id, tenant_id)`; migration `000008` promoted it to a true composite primary key and re-pointed the FKs (an improvement, but the target was never missing).

### Composite FKs (§4.2)
- ✅ All four child tables carry `FOREIGN KEY (user_id, tenant_id) REFERENCES users(id, tenant_id) ON DELETE CASCADE`.

### Row-Level Security (§4.3)
- ✅ **Never a gap.** `ENABLE ROW LEVEL SECURITY` on all 5 tables since `000001`; policies fail-closed via `app_tenant_id()`, which returns NULL on a missing/malformed GUC (`EXCEPTION WHEN OTHERS THEN RETURN NULL`), and `tenant_id = NULL` is always false. Correct from day one.
- ✅ ~~`FORCE ROW LEVEL SECURITY` / `REVOKE ALL FROM PUBLIC` missing~~ **RESOLVED by `000014_rls_hardening`** on all 5 tables. `init-db.sql` grants `user_profile_migrator` `BYPASSRLS` so data migrations aren't filtered.
- The LLD §4.3 `rls_check_tenant(...)` design — four sub-claims, mixed verdicts:
  - ✅ **Named `rls_check_tenant()` wrapper — not a gap (style).** The inline `USING (tenant_id = app_tenant_id())` policy is functionally identical; wrapping it in a named function is a preference, not a missing capability.
  - ✅ ~~Violation-logging function missing (dead `rls_violation_log`)~~ **RESOLVED by `000015_rls_violation_logging`** — adds `log_rls_violation()` (VOLATILE SECURITY DEFINER, 1% sampled INSERT) and `rls_check_tenant()` (delegates to `app_tenant_id()`, emits a `missing_guc` violation when the GUC is absent), and recreates the five table policies to use it. The table is no longer dead, and the §11.2 `rls_violations_total` alerts now have a real writer.
  - ✅ **`rls_violation_log` schema "differs" — not a gap.** The as-built columns (`table_name, row_tenant_id, app_tenant_id, violation_type, logged_at`) capture the meaningful fields; extra LLD columns (`session_user`, `query_text`) are nice-to-have, not correctness.
  - ✅ **No `admin_readonly BYPASSRLS` role — not an application gap.** This is a Terraform/RDS-IAM concern; `init-db.sql` notes roles are infra-provisioned. Adding it to migrations would be cosmetic and misleading.

### Triggers (§4.5)
- ✅ `touch_row()` body (bumps `updated_at` + `record_version`) exists.
- ✅ ~~No `WHEN (OLD.* IS DISTINCT FROM NEW.*)` guard on `touch_row` triggers~~ **RESOLVED by `000016_touch_row_when_guard`** — all `touch_row` triggers (incl. the `000010` notif-prefs one) dropped and recreated with the `WHEN (OLD.* IS DISTINCT FROM NEW.*)` clause, so no-op updates no longer churn `record_version`.
- ✅ ~~`sync_primary_email` Case 2 missing~~ **RESOLVED by `000011_email_nullable`** — the trigger now clears `users.email` to NULL when the active primary is demoted/soft-deleted and no other active primary exists. (The `missing_primary_email` logging line is not implemented, consistent with the dead `rls_violation_log` above.)

### Indexes (§4.2)
- ✅ ~~Most named LLD indexes are absent~~ **NOT A GAP — access patterns are fully covered.** Every repository query keys on the PK leading columns (`users` PK `(id, tenant_id)`; child PKs `(user_id, tenant_id)`), and the only non-PK `WHERE` clauses each have a dedicated index: the OOO sweep (`user_availability_ooo_sweep_idx`, 003), the two TTL deletes (`processed_events_processed_at_idx`, `rls_violation_log_logged_at_idx`, 004), and email uniqueness/primary lookup (`users_tenant_email_active_idx`, `user_emails_primary_idx`). The LLD's named indexes would either duplicate the PK or index columns nothing filters on (`status`, `event_type`) — there is no list-by-status or list-all-in-tenant endpoint — so they'd be unused write overhead. The service should add an index only if/when such a query is introduced.

---

## 3. §5 / §17 API Contract & Errors

### Endpoints
- ✅ All 18 endpoints present with correct methods, registered in `cmd/server/main.go:444-468`.
- ✅ ~~Batch path `/users/batch` (slash) vs LLD `/users:batch` (colon)~~ **NOT A GAP.** `/users:batch` is Google-AIP custom-method notation; `/users/batch` is standard REST. Same handler, identical semantics. The LLD colon form was descriptive, not prescriptive; changing it would be a breaking contract change with zero functional benefit.
- ✅ ~~No `api/openapi.yaml`~~ **NOT A GAP — equivalent contract via swaggo.** Handler annotations are the source of truth; `make swag` generates a valid OpenAPI 3.0 `docs/swagger/swagger.yaml` (checked in), and CI (`validate-test.yml` "Swagger staleness check") fails on `git diff --exit-code docs/swagger/`, with CODEOWNERS guarding the path. A hand-authored `api/openapi.yaml` would add a second source of truth to keep in sync — strictly worse. The §5.5 "source of truth" was named in the abstract; the same guarantee is met by a more maintainable mechanism.

### Enum values
- ✅ ~~`writing_tone` HTTP constants wrong~~ **RESOLVED** — `enums.go:16-20` now `formal, technical, concise, persuasive, neutral`, matching the service validator and the DB ENUM (migration 009).
- ✅ `urgency_threshold (any,normal,high,critical)`, notification channels, availability status, signature content-types — all match.

### Authorization (§5.2)
- ✅ ~~`GetUser` (#1) and batch (#2) stricter than the LLD~~ **NOT A GAP — misread.** The code already implements §5.3: `GetUser`'s `userID == rc.UserID` branch only triggers lazy self-provisioning (`EnsureSelfProvisioned`); any other same-tenant id falls through to `h.svc.GetUser(ctx, rc.TenantID, userID)` with **no ownership guard** (`user_handler.go:164`), and `BatchGetUsers` calls `h.svc.BatchGetUsers(ctx, rc.TenantID, req.IDs)` with **no ownership check** at all. Any authenticated same-tenant member can read any member's profile; cross-tenant is blocked by RLS.
- ✅ ~~Signature presign/confirm allow admin~~ **NOT A GAP — misread.** Both enforce pure owner-only: `PresignSignature` (`:71`) and `ConfirmSignature` (`:139`) check `userID != rc.UserID` → 403 with no `IsAdmin()` bypass. Only `DeleteSignature` (`:222`) allows `rc.IsAdmin()`, which is correct per LLD #12 (self-or-admin erasure). The original claim cited the post-gate `ShouldBindJSON` lines, not the guard.
- ✅ Internal routes gated by `RequireSystemRole()` + per-handler `iam-system` role check; write others requires admin.
- ✅ ~~System principal matched by literal `"iam-system"` (→ `uuid.Nil`), not the reserved `…00a1` UUID~~ **NOT A GAP.** Authorization never keys on the UUID — every internal gate uses `rc.HasRole("iam-system")` (`middleware.go:80`). The UUID is used only as a sentinel at `helpers.go:54` (`rc.UserID != uuid.Nil`) to decide whether to stamp an event actor; `uuid.Nil` and `…00a1` are equally valid "no real user" sentinels. Cosmetic constant choice, no security/behavioral impact; the mapping is documented in the middleware (`middleware.go:26-28`).

### Validation (§5.1/§5.4) — field caps diverge
- ✅ ~~Field-length caps diverge~~ **RESOLVED / not gaps (verified at HEAD).** `display_name`/`job_title` now cap at **200** (`validator.go:80,264`); `context_documents` **≤10 × ≤1000 chars** and `templates` **≤20 × ≤500 chars** — `ValidateContextDocuments`/`ValidateTemplates` both exist and are wired (`preferences_handler.go:123,126`); `note` ≤500 (no `auto_message` field — that name was the old LLD's). `credentials` is **≤32 keys, key ≤64, value ≤64** (`validator.go:66-68`) — this matches the original LLD text[] caps; my rev-0.6 edit had drifted the LLD to 50/100, now **corrected back to 32/64/64** (§4.2/§5.1/§5.4(3)/§16 A6). All validators are invoked in the handlers.
- ✅ timezone IANA, locale BCP-47, `preferred_model` allow-list (dynamic, from RAG), batch ≤200, `expected_version` all present.

### Error taxonomy (§17) — several code strings renamed
- ✅ ~~`dependency_unavailable` / 503 missing~~ **RESOLVED** — `ErrDependencyUnavailable` (`errors.go:22`) maps to 503 (`middleware.go:123`); DB/S3 outages are classified by `wrapConnErr`/`wrapS3Err`.
- ✅ ~~Code strings diverge from §17~~ **NOT A CODE GAP — LLD §17 updated to the (richer) as-built vocabulary.** HTTP statuses are correct; the code's `error` strings are deliberately more granular (`invalid_id`/`invalid_request`/`empty_batch`/`empty_patch` vs generic `bad_request`; `too_many_ids`; `missing_context`/`invalid_identity`; `insufficient_permissions`) so clients can distinguish failure modes — collapsing them to the LLD's generic codes would reduce the API surface. Note two original "divergences" no longer apply: the code emits `signature_not_found` and `invalid_ooo_window` (matching §17 + the domain sentinels). LLD §17 rewritten to reflect the implementation + the extra domain codes.
- ✅ `user_not_found`, `version_conflict`, `hash_mismatch`, `invalid_delegate`, `unknown_model`, `invalid_channel`, `invalid_urgency_threshold`, `rate_limited` match.

### Status codes & shapes
- ✅ ~~Signature confirm always returns 200~~ **NOT A GAP (stale).** `ConfirmSignature` selects `status := http.StatusOK; if isNew { status = http.StatusCreated }` — `GetUserForSignatureUpdate` returns `isNew` (true when `SignatureKey` was previously empty), so it's **201 on first upload, 200 on replace** per LLD §5.4 #11; Swagger documents both.
- ✅ ~~Notification-prefs body uses singular `channel`~~ **RESOLVED.** The DTO is `NotifPrefItem.Channels []string` (plural array, `dto.go:119`) and the DB is `channels text[]` (migration `000010`) — both match the LLD.
- `llm-context` response shape — three sub-points, mixed verdicts:
  - ✅ ~~`credentials` omitted from the response~~ **RESOLVED** — `LLMContextResponse` now has the `credentials` field (`dto.go:231`) and the mapping copies it (`dto.go:332` from `lc.Credentials`).
  - ✅ ~~omits `default_template_id`~~ **NOT A GAP — spec corrected.** The LLD/HLD were updated to the inline `templates text[]` model (LLD rev 0.7 / HLD v1.37, §16 A7); the spec no longer specifies `default_template_id`. Restoring it would require an ID-keyed template redesign (migration + domain + handlers), which is out of scope by design.
  - ✅ **Extra `tenant_id` / `availability_status` — not gaps.** Both are useful to the RAG caller (OOO affects prompt generation; tenant id avoids URL parsing); removing them would only reduce utility.
- ✅ 204 on deletes, 201 on provision, `missing[]` for unknown ids, `signature_key` never in batch.

---

## 4. §6 Caching

- ✅ Keys `up:user:{tenant}:{id}` / `up:llmctx:{tenant}:{user}` (+ extras), 300 s TTL with jitter; batch MGET → Postgres backfill → request-order merge; post-commit invalidation on all writes; fail-open on cache errors.
- ✅ ~~Operation timeouts 1s/1s/2s, not the §6.4 50 ms budget~~ **NOT A GAP — misread (go-redis defaults).** `cache.New` sets `ReadTimeout = 50ms`, `WriteTimeout = 50ms`, `DialTimeout = 100ms` via `== 0` guards that override go-redis's built-in 1s/1s/2s defaults whenever the URL omits them (`valkey/cache.go:49-57`). Matches §6.4 (dial slightly looser since new connections are rare); a slow Valkey degrades to a fast miss as designed.

---

## 5. §7 Events

- ✅ JSON serialization (not protobuf); `api/asyncapi.yaml` present and richer than the LLD skeleton; `GlueCodec` 18-byte header + startup version prefetch (fail-fast); `ValidatingCodec` fail-closed for unregistered types (all 4 registered); single SNS publisher (no RoutingPublisher); outbox `Enqueue` inside the same `RunInTx` as the business write (no dual-write); SQS consumer wired but idle at MVP.
- ✅ ~~Event-type dot-notation vs LLD PascalCase~~ **NOT A GAP — implementation is self-consistent with the AsyncAPI contract (the wire SoT).** The `event_type` attribute **values** in `api/asyncapi.yaml` are dot-notation throughout (`value: user.provisioned`; filter examples `["user.updated", "user.availability.changed", "user.deleted"]`), the code constants (`domain/events.go`) match exactly, and the Glue schema names match. PascalCase appears only as AsyncAPI **component/message names** (structural YAML identifiers, standard practice) and in LLD prose/comments referring to events by name — not as wire values. Any subscriber following the spec already has dot-notation filter policies; changing the wire format would be a coordinated breaking change with no benefit. *(Minor: LLD §7.3/§7.3.1 prose calls the attribute "PascalCase" — loose wording vs the normative AsyncAPI; tighten only if precision is wanted, non-blocking.)*
- ✅ ~~Envelope `id` is UUID v4~~ **NOT A GAP — the wire ID is v7.** `platform-events.NewEnvelope` generates its own `uuid.Must(uuid.NewV7())` and that is what `insertEnvelope` writes to the outbox and what SNS receives. The `domain.DomainEvent.ID` set with `uuid.New()` (v4) in `helpers.go` is **never forwarded** to `NewEnvelope` (the publisher passes only type, source, payload, and opts) — it's effectively a dead field on the domain struct. Wire IDs satisfy the LLD's v7 requirement. *(Optional cleanup: drop the unused v4 field.)*
- ✅ ~~`processed_events` idempotency not implemented in the consumer~~ **NOT A GAP (now).** The consumer is an explicit MVP stub with **no registered handlers** — it logs a warning and ACKs. Idempotency guards only matter once a handler mutates state; wrapping a log-and-ACK no-op in `INSERT … ON CONFLICT` would protect nothing and add an unwanted DB dependency. It belongs inside the first real handler's transaction when one is wired. *(Minor: LLD §7.1's "implemented now" overclaims; the code comment is honest that there are no handlers at MVP.)*
- ✅ Payload fields for all four events match (`UserProvisioned`/`UserUpdated`/`UserAvailabilityChanged`/`UserDeleted`).

---

## 6. §8 Request Flows & §9 Concurrency

- ✅ ~~Provisioning returns 409 instead of enriching~~ **RESOLVED** — `ProvisioningService.Provision` (`:58-72`) now returns the existing row as an idempotent no-op when it's fully provisioned (no duplicate `UserProvisioned`), and **falls through to the upsert-enrich path** (clearing `provisional`) when the row is a lazy stub. Matches §8.8.15 / §9.1a; covered by `TestProvision_IdempotentReplay_FullyProvisioned`.
- ✅ ~~§9.1a lazy self-provision diverges~~ **NOT A GAP — intentional refinement; LLD §9.1a updated.** The `SetNX` lock + shared `Upsert` (`ON CONFLICT (id,tenant_id) DO UPDATE`) reuses the single upsert path (vs adding an insert-only variant) and prevents the loser from observing a half-committed winner (loser re-reads); the cache step **fails open** (rare duplicate event, accepted vs 404-ing a valid user). The `provisional+<uuid>@invalid` sentinel is the only viable approach — no real address exists at self-provision time (JWT has only `id`/`tenant_id`); it avoids a unique-email collision and is replaced by the real `user_emails` row when the authoritative `ProvisionUser` arrives. LLD §9.1a rewritten to describe the actual mechanism.
- ⏸️ **`409` body omits `current_version`** (`errors.go:24-37`) — **DEFERRED (accepted).** Diverges from §9.1 (which round-trips the token in the conflict body), but a client that gets a 409 simply re-GETs to obtain the current `record_version` and retries. The extra round-trip on the (rare) conflict path is an accepted trade-off; not scheduled for change.
- ✅ ~~No 503 dependency-failure mapping~~ **RESOLVED** — `wrapConnErr` (`db.go:131-149`) wraps non-protocol Postgres errors and `wrapS3Err` (`object_store.go:114-133`) wraps S3 5xx/network errors into `ErrDependencyUnavailable`, which `middleware.go:123` maps to 503.
- ✅ Optimistic CAS on `record_version` → 409; `RunInTx` discipline with SQLSTATE-based error mapping; GDPR soft-delete scrub present (and slightly **stricter** than §8.7 — also scrubs `job_title`/`timezone`/`locale`); OOO-with-delegate re-validates delegate (defense-in-depth); OOO expiry sweep emits `UserAvailabilityChanged` transactionally.

---

## 7. §10 Security

- ✅ No JWT parsing — trusts `x-user-id`/`x-tenant-id` under mesh mTLS (§10.2); SSE-KMS on presigned PUT; SVG rejected; presign TTL 5 min; GUC names correct.
- ✅ ~~Rate limiting is in-process~~ **RESOLVED** — now a shared **Valkey** fixed-window counter: `RateLimitIncr` (atomic Lua `INCR` + first-write PTTL, `valkey/cache.go:17`) via `port.Cache` (`cache.go:23`), keyed by `PresignRateLimitKey(tenant,user)`, enforced at 10/min in `checkPresignRateLimit` (`signature_handler.go:78-79`) with `X-RateLimit-Limit/Remaining/Reset` headers. Consistent across all replicas — the replica-multiplication issue is gone.
- ⚪ **Presigned PUT lacks `content-length-range`** — **re-scoped to an infra item; "advisory" was wrong.** Size **is** enforced server-side: `ComputeHash` (`object_store.go:99-106`) reads via `io.LimitReader(MaxSignatureSizeBytes+1)` and returns `ErrInvalidSize`→413, and `ConfirmSignature` calls it (`signature_handler.go:160`) **before** the DB write (`:173`) — an oversized upload never updates the user record. It cannot be a parameter addition: `content-length-range` is a presigned-**POST** policy feature, and `aws-sdk-go-v2`'s `PresignClient` exposes only `PresignPutObject` (no `PresignPostObject`); switching to POST is a breaking client/protocol redesign. Residual risk = an authenticated (rate-limited 10/min) user can still PUT oversized objects, wasting S3 storage. Correct remediation: an **S3 bucket policy** (`s3:content-length-range` condition on the signature prefix) + lifecycle rule — infrastructure, not service code.
- ✅ ~~Middleware uses `WithGUCSet`, not `WithValidatedGUCSet`~~ **CLOSED — accepted by decision; LLD §3.3.2 updated.** `WithValidatedGUCSet` does exist in v1.1.1 (`guccontext.go:35`) and the LLD reference was correct, but using `WithGUCSet` here is the **right** choice, not a divergence: by the time the bridge runs, identity is already validated upstream — `mustRC` aborts `401` on missing identity and `x-user-id`/`x-tenant-id` are parsed to `uuid.UUID` (401 on malformed). The `GUCSet` carries already-typed values, so `WithValidatedGUCSet`'s re-validation is redundant (it's aimed at callers handling raw-string GUC values). LLD §3.3.2 now documents the bridge as `WithGUCSet`-by-design, with `WithValidatedGUCSet` noted as the raw-string-caller option (rev 0.12).
- ✅ ~~Slow-query logger `SetLogTenantID`/`SetAllowFullStatements` never explicitly asserted~~ **NOT A GAP.** Both are Go `bool` whose zero value is `false` — the secure production setting — and neither is set anywhere in service code (confirmed), so the pool wires `false` through (`SetLogTenantID(cfg.LogTenantID)` etc.). Omitting the fields and setting them `false` are identical; an explicit `false` would be cargo-culting the zero value with no behavior or security change.
- ✅ ~~S3 key layout `{tenant_id}/{user_id}/signature` vs LLD `{tenant_id}/{user_id}.{ext}`~~ **NOT A GAP — LLD example updated (rev 0.11).** The key is opaque: content type lives in S3 object metadata (not the key name), consumers use the presigned GET URL directly without parsing the key, and the `ValidateSignatureKey` prefix check (`HasPrefix(tenantID+"/")`) is satisfied by either shape. Changing the format would orphan every stored `signature_key`. LLD §5.4 #14 / §10.3 examples updated to `{tenant_id}/{user_id}/signature`.

---

## 8. §11–§14 Observability, Config, Deployment, Testing

### §11 Observability
- ✅ `/healthz`, `/readyz` (pool + cache + outbox-ready gate); RED + `http_request_timeout_total` via gincommon.
- ✅ ~~Business metrics renamed (`iam_*` vs LLD `up_*`)~~ **NOT A GAP — LLD corrected (rev 0.10), code is source of truth.** Actual counters: `iam_users_provisioned_total`, `iam_users_deleted_total`, `iam_availability_changes_total`, `iam_signatures_uploaded_total`, `iam_signatures_deleted_total`. The `up_*` cache/batch/presign/outbox metrics were illustrative; cache behaviour is observable via RED/latency metrics and outbox depth via `outbox_leased_total`/`outbox_dead_letters_total`. ⚪ **Open decision (flagged in LLD §11.2):** confirm whether sibling IAM services share the `iam_` prefix; if so, `iam_user_profile_` disambiguates emitter. The `rls_violations_total` exporter depends on the (open) RLS violation-logging function — same root item as §4.3.

### §12 Configuration
- ✅ ~~Env var renames (`VALKEY_URL`/`S3_BUCKET`/`PG_MAX_CONNS`/`S3_PRESIGN_EXPIRY_SECONDS` vs LLD names)~~ **NOT A GAP — LLD corrected (rev 0.10), code is source of truth.** The shipped names are consistent across `main.go`, `.env-example`, Helm values/deployment/secret, and docker-compose, and are already operator-facing. Renaming to the LLD's `VALKEY_ADDR`/`SIGNATURE_BUCKET`/`DB_MAX_CONNS`/`SIGNATURE_PRESIGN_TTL` would churn Helm/CI/runbooks for zero benefit. LLD §12 table updated to match.
- Config env vars — four sub-items, now mostly resolved:
  - ✅ ~~`OUTBOX_CLAIM_LEASE_DURATION` never read~~ **RESOLVED** — read at `main.go:237` and passed as `ClaimLeaseDuration` to `outbox.NewRunner` (`:253`).
  - ✅ ~~`CACHE_TTL_SECONDS` not wired~~ **RESOLVED** — read at `main.go:260-261`, sets `service.CacheBaseTTL` (default 300 s, `helpers.go:43`) before service construction.
  - ✅ ~~`SERVICE_NAME` missing~~ **NOT A GAP** — the service name var is `APP_NAME` (`main.go:82`, `.env-example:6`), consistent across code/Helm; `SERVICE_NAME` was just the LLD's name for it. LLD §12 updated.
  - ⏸️ **`MAX_BATCH_IDS` hardcoded (200) — DEFERRED (accepted).** The 200 cap is a fixed constant (`dto.go:64`, `user_handler.go:214`), intentionally not env-configurable: it's a published API contract, and making it per-deploy tunable risks silently breaking clients. One-liner to wire if ever wanted. LLD §12 marked it *(fixed)*.
- ✅ ~~Divergent defaults (AWS_REGION / S3_BUCKET / OUTBOX_PUBLISH_CONCURRENCY / STARTUP_JITTER)~~ **NOT GAPS — LLD doc drift (corrected rev 0.10).** The deployed config (Helm `values.yaml` + `.env-example` + `docker-compose.yml`) is internally consistent and is the source of truth; the divergent values were code-level dead fallbacks or stale LLD numbers. `AWS_REGION`: `envOr` fallback `us-east-1` is never reached (Helm/compose set `ap-south-1`). `OUTBOX_PUBLISH_CONCURRENCY`/`STARTUP_JITTER`: code zero-value fallbacks are `1`/`0s`, but the env vars always supply `4`/`2s`. `S3_BUCKET` is operational config (real bucket set by Helm secret). LLD §12 updated to the deployed values.
- ✅ ~~Real-looking `LOCALSTACK_AUTH_TOKEN` committed~~ **RESOLVED** (`3d35533`) — now the placeholder `ls-your-token-here`.

### §13 Deployment
- ✅ ~~No `values-{dev,staging,prod}.yaml` / no ConfigMap template~~ **NOT GAPS.** The deployment template renders any `.Values.env` key as a direct env var, so per-environment overrides are applied with `-f values-<env>.yaml` at the **CD/GitOps layer** (not the service repo) — committing env-specific value files alongside app code would be a pattern violation. The chart already separates secrets (`envFromSecret`) from plain config (`env`); a ConfigMap would add indirection without a correctness benefit. LLD opinion on chart structure, not a gap.
- Maintenance/CronJob items — split:
  - ✅ **In-process sweep goroutines (`runOOOSweep`, `runMaintenanceSweep`) — not a gap.** Both are idempotent; per-replica execution is fine and re-runs on the next tick after a restart. K8s CronJobs would add ops overhead (job spec, image tagging, RBAC) for no correctness benefit — they matter only for exactly-once scheduling/independent scaling, neither of which applies.
  - ✅ ~~`PrunePublished` never called~~ **RESOLVED (and it was optional anyway)** — now invoked inside `runMaintenanceSweep` (`main.go:765`, `runner.PrunePublished(ctx, processedEventsTTL, outboxPruneLimit)`).
  - ✅ **No dead-letter-reprocess CronJob — not a code gap** (operational policy; dead-letters are alerted on).
  - ✅ ~~`processed_events` TTL hardcoded~~ **RESOLVED** — now reads `PROCESSED_EVENTS_TTL_DAYS` (`main.go:322-324`, default 7 d).
- ✅ ~~`terminationGracePeriodSeconds = 75` vs LLD ~45~~ **NOT A GAP — code is correct; LLD was unsafe.** `values.yaml:99` documents 75 s = 30 s HTTP drain + 30 s outbox `DrainTimeout` + 15 s buffer. The LLD's ~45 s ignores the 30 s outbox drain and would let Kubernetes force-kill the pod mid-publish (duplicate/lost events). LLD §11.4/§12 updated to 75 s with the breakdown.
- ✅ Distroless multi-stage Dockerfile (nonroot, SHA-pinned); HPA on RPS (min 3/max 10); PDB minAvailable 2; `httproute.yaml` + `securitypolicy.yaml`.

### §14 Testing
- ✅ Postgres RLS tests (cross-tenant zero-rows, missing-GUC, no-BYPASSRLS), validation, batch ordering, default-seeding, version-conflict→409, override flags, Glue round-trip per event, outbox+business atomic commit.
- Testing gaps — three buckets:
  - ✅ **Done & verified:** idempotency-replay (`TestProvision_IdempotentReplay_FullyProvisioned`) and `record_version` trigger-bump (`TestUserRepository_Update_BumpsRecordVersion`, `user_repository_test.go:190`) — both present on disk.
  - ✅ ~~Presign rate-limit tests missing~~ **RESOLVED** — `internal/adapter/inbound/http/ratelimit_test.go` (in-package, which is why an earlier `test/`-scoped grep missed it): `TestCheckPresignRateLimit_AllowsFirstRequest` / `_AllowsUpToLimit` / `_BlocksOnExceedance` + an `errRateLimitCache` fail-open case (committed in `e2da2a2`).
  - ✅ **Not gaps / out of scope:** real Valkey container (mock-based units by design; 50 ms timeout is ops tuning), S3/presign tests (thin SDK wrapper, `wrapS3Err` has no surprising logic), `PrunePublished` test (forwards to the library), contract tests (`asyncapi`/schema-gov validate in CI, not the service suite), `test/smoke/` (requires a live deployment).

### §3.1 / §3.3 Library wiring
- ✅ ~~`platform-events v1.3.0` vs LLD-pinned v1.2.0~~ **NOT A GAP — LLD corrected (rev 0.10).** `go.mod` v1.3.0 is the source of truth; the service relies on v1.3.0 features (`PrunePublished`). Downgrading to v1.2.0 would be a regression. LLD §3.1 pin bumped to v1.3.0.
- ✅ ~~`PGBouncerMode` default false; Glue×PgBouncer mutual exclusivity undocumented~~ **NOT CODE GAPS — LLD updated (rev 0.10).** (a) `false` is the correct default: dev/test run against direct Postgres (fixtures require false), prod/staging set `PG_BOUNCER_MODE=true` — the LLD's "= true" conflated default with the prod setting. (b) The `GLUE_REGISTRY_NAME` × `PG_BOUNCER_MODE=true` guard (`main.go:735-740`, panic) is **intentional and correct** — GlueCodec's binary 18-byte header isn't valid JSONB and would corrupt `outbox_events.payload` under simple-query protocol. LLD §3.3.2/§4/§12 now document both the env-driven default and the mutual exclusivity.
- ✅ ~~`outbox.NewRunner` omits `ClaimLeaseDuration`~~ **RESOLVED** — now passed (`main.go:253`). (`Logger` wiring not separately re-verified.)
- ✅ `GUCProvider: GUCSetFromContext`, `MinConns: 0` (kept at 0 only under `PGBouncerMode: true`; direct mode → default 2 — v1.1.1 behavior), middleware order, single SNS publisher, idle SQS consumer all match. gincommon v1.2.0 / pgcommon v1.1.1 match. *(Middleware uses `WithGUCSet` by design — identity is pre-validated upstream; accepted, see §10.)*

---

## 9. Recommended remediation order

1. **🔴 Resolve the merge conflict** in `user_repository.go` so the service builds.
2. **Security correctness:** *(Resolved: `FORCE RLS` + `REVOKE` via migration 014; signature rate-limiting is now a shared Valkey counter.)* Signature upload size cap is enforced in-service; for upload-time S3 binding apply an **S3 bucket policy** (`s3:content-length-range`) as infra rather than a presigned-POST redesign.
3. **✅ Contract correctness — all closed.** `writing_tone` HTTP enum fixed; `503/dependency_unavailable` mapping in place; event-type naming consistent dot-notation. *Deferred by decision: return-deleted-in-batch (#8), `current_version` in 409 (#10).*
4. **🟠 Triggers:** add the `WHEN (OLD.* IS DISTINCT FROM NEW.*)` guard to the `touch_row` triggers so `record_version` doesn't churn on no-op writes. *(Resolved: provisioning 409 → idempotent no-op / enrich.)*
5. **🟡 Reconcile schema vs LLD** (notification `channels[]`, `credentials text[]`, `uuid[]` + cap constraints, missing CHECKs, nullable email) — or amend the LLD if the implementation's model is the intended one.
6. **⚪ Ops (mostly reclassified as non-gaps):** in-process sweeps, single `values.yaml` + CD-layer overlays, and no dead-letter CronJob are all valid by design. Optional: wire `PrunePublished` into `runMaintenanceSweep` if outbox stragglers accumulate. Small fix: give `processed_events` TTL an env lever (`PROCESSED_EVENTS_TTL_DAYS`). *(Resolved: `ClaimLeaseDuration` wired; metric + env-var names + outbox defaults aligned in LLD rev 0.10.)*
7. **Decide direction of truth** for the many naming divergences (error codes, env vars, metrics, event types): either fix the code or update the LLD. Several "stricter-than-spec" items (authz, GDPR scrub) may be intentional and only need an LLD note.

> Note: the LLD audited (v0.5) refines **HLD v1.47**, but the project's saved instructions still reference **HLD v1.41** — reconcile the version pointer.
