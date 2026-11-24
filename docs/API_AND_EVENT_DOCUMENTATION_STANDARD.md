# User Profile Service (UP) — API & Event Integration Documentation Standard

This document establishes the **standard documentation framework** for the `iam-user-profile` service. Whenever a new API endpoint, SQS queue consumer, or SNS fan-out event is introduced, it must be documented following the standard structure below.

---

## Part 1: Asynchronous Queue Integrations Reference

### 1. `delegation-cascade-q`
* **The Issue:**
  When an admin disables or offboards a user, that user may currently be acting as an active delegate by approving tasks or tenders for someone else. Without this queue, the Delegation service would not know that the user was disabled, so the disabled user could remain an active delegate indefinitely.
* **Producer:** `iam-user-profile` (UP)  
  Publishes a `UserStatusChanged` event on every status transition (the queue subscribes to that event type only); `iam-delegation` acts when `new_status` is `disabled`.
* **Consumer:** `iam-delegation` (DEL)  
  Reads from this queue.
* **Why this SQS exists:**
  It tells `iam-delegation` to immediately terminate the active delegation with `ended_reason = delegate_disabled` and alert tenant admins so approvals are not sent to a disabled person.

### 2. `delegation-ended-user-profile-q`
* **The Issue:**
  When a delegation ends or expires, `iam-delegation` attempts to notify UP through a direct synchronous HTTP call to clear the `delegate_user_id` pointer (`DELETE /api/v1/internal/users/:id/availability/delegate`). If UP is restarting, deploying, or experiencing transient network drops, that HTTP call may fail. As a result, UP could retain a stale delegate pointer indefinitely, falsely showing that the user still has an active delegate.
* **Producer:** `iam-delegation` (DEL)  
  Publishes a `DelegationEnded` event whenever a delegation ends.
* **Consumer:** `iam-user-profile` (UP)  
  Reads from this queue via `DelegationEventConsumer`.
* **Why this SQS exists:**
  It acts as an asynchronous backup and self-healing mechanism. Even if the direct HTTP call fails, UP receives this event from the queue and reliably sets `delegate_user_id = nil` in PostgreSQL.

### Quick Comparison Matrix
| Queue Name | Producer | Consumer | Issue | Architectural Fix |
| :--- | :--- | :--- | :--- | :--- |
| **`delegation-cascade-q`** | `iam-user-profile` | `iam-delegation` | A disabled/offboarded user might still approve tasks for others. | DEL immediately ends the delegation (`ended_reason: delegate_disabled`). |
| **`delegation-ended-user-profile-q`** | `iam-delegation` | `iam-user-profile` | HTTP call failure leaves UP with a stale delegate pointer. | UP receives `DelegationEnded` via SQS and self-heals by setting `delegate_user_id = nil`. |

---

## Part 2: Master Real-World Scenario Reference Table

| # | Test Case / ID | Real-World Scenario | User A (Delegator) | User B (Delegate) | Action / API Call | User A Status (Before &rarr; After) | User B Status | Affected Service | Solution / Behavior in One Line |
| :---: | :--- | :--- | :--- | :--- | :--- | :---: | :---: | :---: | :--- |
| **1** | **TC-DEL-01**<br>Happy Path Clear | Sharmila went on leave and delegated approvals to Pooja. Delegation period completed normally. | **Sharmila** | **Pooja** | `DELETE /api/v1/internal/users/:id/availability/delegate` | `ooo`<br>(`delegate_user_id`: Pooja &rarr; `null`) | `available` | `iam-user-profile` | Dedicated `DELETE` endpoint clears pointer with `204 No Content` without modifying leave status. |
| **2** | **TC-DEL-02**<br>Status Preserved | Sharmila is on leave for 7 days (Sep 18–25), but Pooja was delegated for 2 days (Sep 18–20). On Sep 20, Pooja's delegation ends while Sharmila is still away. | **Sharmila** | **Pooja** | DEL calls `DELETE .../availability/delegate` on Sep 20 | `ooo` &rarr; **`ooo`** | `available` | `iam-user-profile` | Sharmila's leave status is **never overwritten** to `available`; she safely remains `ooo` until Sep 25. |
| **3** | **TC-DEL-03**<br>Leave Window Preserved | Sharmila's HR leave dates are recorded as Sep 18–25. When Pooja's delegation ends, Sharmila's leave dates in the database must not be erased or corrupted. | **Sharmila** | **Pooja** | DEL clears pointer | `ooo_from` & `ooo_until` **remain Sep 18 & Sep 25** | N/A | `iam-user-profile` | Leave start and end calendar timestamps are completely untouched. |
| **4** | **TC-DEL-04**<br>Note Preserved | Sharmila left a custom note: *"On medical leave, Pooja handling tenders"*. When Pooja is removed, the reason note must stay visible on Sharmila's profile. | **Sharmila** | **Pooja** | DEL clears pointer | Note text **remains intact** | N/A | `iam-user-profile` | The `note` column in PostgreSQL is preserved intact. |
| **5** | **TC-DEL-05**<br>Idempotent Retries | Due to network latency, DEL retries the clear-delegate HTTP call a second time for Sharmila whose delegate is already `null`. | **Sharmila** | **Pooja** | DEL calls `DELETE` twice with same headers | `ooo` &rarr; `ooo`<br>(pointer already `null`) | `available` | `iam-user-profile` | Second call returns `204 No Content` safely without 404 or duplicate event generation. |
| **6** | **TC-DEL-10**<br>OOO Pre-flight Check | Sharmila tries to delegate approvals to Pooja, but Pooja is currently marked Out of Office. | **Sharmila** | **Pooja** | DEL calls `GET /api/v1/users/:id/availability` | Sharmila: `available` | Pooja: `ooo` | `iam-delegation` + `iam-user-profile` | DEL blocks the delegation immediately with `422 delegate_unavailable`. |
| **7** | **TC-DEL-15**<br>Self-Healing SQS Backup | DEL HTTP call to UP dropped during deployment; DEL emitted `DelegationEnded` to SQS instead. | **Sharmila** | **Pooja** | UP SQS Consumer handles `DelegationEnded` | `ooo`<br>(`delegate_user_id`: Pooja &rarr; `null`) | `available` | `iam-user-profile` | UP consumer clears `delegate_user_id` pointer asynchronously to eliminate stale state. |
| **8** | **TC-EC-07**<br>Admin Disable Event | Keycloak admin disables Pooja's account because she transitioned to another team. | **Sharmila** | **Pooja** | EC calls `PATCH /api/v1/internal/users/:id` with `status: disabled` | N/A | `active` &rarr; **`disabled`** | `iam-user-profile` | UP updates status to `disabled` and publishes `UserUpdated` event to `delegation-cascade-q`. |
| **9** | **TC-EC-09**<br>Recency Guard | Keycloak webhooks for user attribute changes arrive out-of-order due to network retries. | **User** | N/A | EC calls `PATCH /api/v1/internal/users/:id` with older `event_time` | Attributes unchanged | N/A | `iam-user-profile` | UP recency guard compares `event_time <= last_idp_sync_at` and silently returns `200` with `X-IdP-Sync-Skipped: true`. |
| **10** | **TC-EC-11**<br>GDPR Soft-Delete | Admin deletes a user account; GDPR right to erasure requires immediate scrubbing. | **User** | N/A | EC calls `DELETE /api/v1/internal/users/:id` | `active` &rarr; **`deleted`** | N/A | `iam-user-profile` + Downstream Services | UP soft-deletes profile, scrubs PII, and emits `UserDeleted` so downstream queues (Audit, ACL) purge references. |

---

## Part 3: Standard Template for Any New API in User Profile

When adding a new API or event in this repository, create or update documentation following this **exact 6-section template**:

```markdown
### [FEATURE / COMPONENT NAME]

#### 1. Real-World Business Context
- **The Problem:** Why is this API or event needed? What user problem or edge case does it solve?
- **Real-World Example:** "User A goes on leave from Date X to Date Y, User B acts as backup..."
- **Participating Services:** Which services initiate, process, or react to this call?

#### 2. Technical Specification
- **Method & Route / Queue:** `METHOD /api/v1/...` or SQS `<queue-name>`
- **Caller (Producer):** Service name & required role (`x-tenant-roles: iam-system` or `member`)
- **Receiver (Consumer):** Service name, controller/handler package
- **Payload / Headers Schema:**
  - Headers: `x-user-id`, `x-tenant-id`, `x-tenant-roles`, `Idempotency-Key`
  - Request Body: JSON snippet
  - Response Body: Success HTTP status & schema

#### 3. State Progression (Before &rarr; After)
| Persona / Entity | State Before Action | Triggering Action | State After Action | Side Effects (Outbox / Events) |
| :--- | :--- | :--- | :--- | :--- |
| **Entity A** | e.g. `status: active` | e.g. `DELETE ...` | e.g. `status: deleted` | Emits `UserDeleted` to SNS `iam.user.events` |

#### 4. Resiliency, Idempotency & Edge Cases
- **Concurrent Requests:** How is race condition prevented? (e.g. `SELECT FOR UPDATE`, Redis lock, optimistic version check)
- **Retry Behavior:** What happens if the caller sends the exact same request twice? (e.g. `200/204` idempotent no-op)
- **Failure Mode:** If database or dependency is unreachable, what is returned? (e.g. `503`, circuit breaker, dead-letter queue)

#### 5. Verification Commands (cURL / SQS CLI)
```bash
# Executable verification curl command with realistic test UUIDs
curl -i -X <METHOD> "http://localhost:8080/api/v1/..." \
  -H "Content-Type: application/json" \
  -H "x-user-id: 00000000-0000-0000-0000-0000000000a1" \
  -H "x-tenant-id: aaaa0001-0001-0001-0001-000000000001" \
  -H "x-tenant-roles: iam-system" \
  -d '{ ... }'
```

#### 6. LLD & Test Mapping
- **LLD Section Reference:** e.g. LLD §8.8.15 / GAP-DEL-3
- **Unit / Integration Test File:** e.g. `test/unit/handler/handler_availability_test.go:TestClearDelegate`
- **Manual Test Suite ID:** e.g. `TC-DEL-01`
```
