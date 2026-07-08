// Package main is the entry point for the IAM User Profile service.
//
// @title           IAM User Profile API
// @version         1.0
// @description     User profile microservice — owns display identity, availability, LLM preferences, notification preferences, and approver signatures.
// @description
// @description     **Tenant isolation:** All resource access is strictly scoped by x-tenant-id. Cross-tenant access is never permitted.
//
// @contact.name   BCBP Solutions
// @contact.email  sharmila.dayalan@bcbpsolutions.com
//
// @license.name   Proprietary
//
// @host      localhost:8080
// @BasePath  /api/v1
//
// @securityDefinitions.apikey UserID
// @in                         header
// @name                       x-user-id
// @description                Authenticated user UUID injected by the API gateway.
//
// @securityDefinitions.apikey TenantID
// @in                         header
// @name                       x-tenant-id
// @description                Tenant UUID injected by the API gateway.
//
// @securityDefinitions.apikey TenantRoles
// @in                         header
// @name                       x-tenant-roles
// @description                Comma-separated role list injected by the API gateway. Internal endpoints require the "iam-system" role.
//
// @tag.name         Users
// @tag.description  User profile read and write operations
//
// @tag.name         Availability
// @tag.description  User availability and OOO status management
//
// @tag.name         LLM Preferences
// @tag.description  LLM model and writing tone preferences
//
// @tag.name         Notification Preferences
// @tag.description  Per-event notification channel preferences
//
// @tag.name         Signature
// @tag.description  Approver signature upload, confirmation, and retrieval
//
// @tag.name         Internal
// @tag.description  Internal service-to-service endpoints (restricted — not for external callers)
//
// @x-rateLimit {"default":"100 req/min","burst":5,"scope":"per-user (keyed by x-user-id; each caller gets an independent token bucket)","headers":{"X-RateLimit-Limit":"Maximum requests per burst window","X-RateLimit-Remaining":"Remaining requests in the current window","X-RateLimit-Reset":"Unix timestamp when the limit fully resets"},"notes":"POST /users/batch enforces 20 req/s with burst=5 per caller (x-user-id). Idle per-user buckets are evicted after 1 hour. Rate-limited requests return HTTP 429."}
package main
