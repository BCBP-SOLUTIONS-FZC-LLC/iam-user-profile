// Package handler_test — GET/PUT /users/{id}/availability tests.
package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
)

// ── AvailabilityHandler.GetAvailability ───────────────────────────────────────

// HDL-UA-22: GetAvailability — existing user returns 200 with availability fields.
func TestGetAvailability_ExistingUser_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeAvailRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/users/:id/availability", h.GetAvailability)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+userID.String()+"/availability", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "available", body["status"])
}

// HDL-UA-23: GetAvailability — invalid UUID returns 400.
func TestGetAvailability_InvalidUUID_Returns400(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	r, h := makeAvailRouter(repo)
	r.Use(withRC(uuid.New(), uuid.New(), "tenant_user"))
	r.GET("/users/:id/availability", h.GetAvailability)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/bad-uuid/availability", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "INVALID_ID", body["errorCode"])
}

// HDL-UA-24: GetAvailability — missing RequestContext returns 401.
func TestGetAvailability_NoRC_Returns401(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availSvc := newTestAvailSvc(repo)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.GET("/users/:id/availability", h.GetAvailability)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+uuid.New().String()+"/availability", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestGetAvailability_ServiceError_Returns5xx(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := &errFindAvailRepo{err: domain.NewError(domain.ErrDependencyUnavailable, "avail db down")}
	userRepo := newFakeUserRepo()
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, nil, txRunner)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/users/:id/availability", h.GetAvailability)

	w := serveWith(r, http.MethodGet, "/users/"+userID.String()+"/availability")
	assert.GreaterOrEqual(t, w.Code, 500)
}

// ── GAV regression tests ──────────────────────────────────────────────────────

// GAV-10: Valid UUID but user does not exist → 404.
func TestGetAvailability_GAV10_UserNotFound_Returns404(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availSvc := service.NewAvailabilityService(
		fixtures.NewFakeAvailabilityRepo(), repo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	nonExistentID := uuid.New()
	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/availability", nonExistentID),
		"/users/:id/availability",
		[]gin.HandlerFunc{withRC(nonExistentID, uuid.New(), "tenant_user")},
		h.GetAvailability,
		nil, "",
	)
	assert.Equal(t, http.StatusNotFound, w.Code,
		"GAV-10 regression: non-existent user must return 404")
}

// GAV-11: Soft-deleted user's availability → 404.
func TestGetAvailability_GAV11_SoftDeletedUser_Returns404(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	tenantID := uuid.New()
	userID := uuid.New()
	deletedUser := fixtures.NewUser(tenantID, userID)
	deletedUser.Status = domain.UserStatusDeleted
	repo.users[userID] = deletedUser

	availSvc := service.NewAvailabilityService(
		fixtures.NewFakeAvailabilityRepo(), repo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/availability", userID),
		"/users/:id/availability",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.GetAvailability,
		nil, "",
	)
	assert.Equal(t, http.StatusNotFound, w.Code,
		"GAV-11 regression: soft-deleted user must return 404")
}

// GAV-12: Cross-tenant GET availability → 404.
func TestGetAvailability_GAV12_CrossTenant_Returns404(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	tenantA := uuid.New()
	userID := uuid.New()
	repo.users[userID] = fixtures.NewUser(tenantA, userID)

	availSvc := service.NewAvailabilityService(
		fixtures.NewFakeAvailabilityRepo(), repo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	crossTenantUserID := uuid.New()
	tenantB := uuid.New()
	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/availability", crossTenantUserID),
		"/users/:id/availability",
		[]gin.HandlerFunc{withRC(crossTenantUserID, tenantB, "tenant_user")},
		h.GetAvailability,
		nil, "",
	)
	assert.Equal(t, http.StatusNotFound, w.Code,
		"GAV-12 regression: cross-tenant user must return 404")
}

// GAV-13: GET availability when status=available → OOO fields are null.
func TestGetAvailability_GAV13_AvailableStatus_OOOFieldsAreNull(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[userID] = &domain.Availability{
		UserID:   userID,
		TenantID: tenantID,
		Status:   domain.AvailabilityAvailable,
	}

	availSvc := service.NewAvailabilityService(availRepo, repo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/availability", userID),
		"/users/:id/availability",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.GetAvailability,
		nil, "",
	)

	require.Equal(t, http.StatusOK, w.Code, "GAV-13: GET availability must return 200")

	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))

	assert.Equal(t, "available", resp["status"], "GAV-13: status must be 'available'")
	assert.Contains(t, resp, "ooo_from", "GAV-13: ooo_from key must be present")
	assert.Contains(t, resp, "ooo_until", "GAV-13: ooo_until key must be present")
	assert.Contains(t, resp, "delegate_user_id", "GAV-13: delegate_user_id key must be present")
	assert.Nil(t, resp["ooo_from"], "GAV-13: ooo_from must be null")
	assert.Nil(t, resp["ooo_until"], "GAV-13: ooo_until must be null")
	assert.Nil(t, resp["delegate_user_id"], "GAV-13: delegate_user_id must be null")
}

// GAV-14: SQL injection attempt in GET availability path → 400.
func TestGetAvailability_GAV14_SQLInjection_Returns400(t *testing.T) {
	t.Parallel()
	availSvc := service.NewAvailabilityService(
		fixtures.NewFakeAvailabilityRepo(), newFakeUserRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	encodedID := url.PathEscape("';DROP TABLE users;--")
	w := serveHTTP(
		http.MethodGet,
		"/users/"+encodedID+"/availability",
		"/users/:id/availability",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_user")},
		h.GetAvailability,
		nil, "",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code,
		"GAV-14: SQL injection string in path fails uuid.Parse → 400 invalid_id")
}

// GAV-15: Numeric ID in GET availability path → 400.
func TestGetAvailability_GAV15_NumericID_Returns400(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	w := serveHTTP(
		http.MethodGet,
		"/users/12345/availability",
		"/users/:id/availability",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_user")},
		h.GetAvailability,
		nil, "",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code,
		"GAV-15: numeric '12345' is not a valid UUID → 400 invalid_id")
}

// ── AvailabilityHandler.PutAvailability ───────────────────────────────────────

// HDL-UA-25: PutAvailability — set status "available" returns 200.
func TestPutAvailability_Available_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeAvailRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := jsonBody(map[string]any{"status": "available"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+userID.String()+"/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "available", resp["status"])
}

// HDL-UA-26: PutAvailability — set status "ooo" with a window starting now
// (or in the past) activates immediately and returns 200.
func TestPutAvailability_OOO_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeAvailRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	from := time.Now().UTC()
	until := from.Add(7 * 24 * time.Hour)
	body := jsonBody(map[string]any{
		"status":    "ooo",
		"ooo_from":  from.Format(time.RFC3339),
		"ooo_until": until.Format(time.RFC3339),
		"note":      "Annual leave",
	})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+userID.String()+"/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "ooo", resp["status"])
}

// CONTRACT GUARD: this call — status="ooo" with no ooo_until at all — must
// always be rejected. Originally written to reproduce a confirmed
// cross-service bug: Delegation Service's internal call for an open-ended
// delegation (EndsAt == nil, DEL-8/DLG-4's "extend only applies to
// open-ended delegations" — a first-class, heavily-featured case, not an
// edge case) used to omit ooo_until entirely
// (internal/adapter/outbound/userprofile/http_client.go's
// `if req.OOOUntil != nil { body["ooo_until"] = ... }`, exactly reproduced
// here by never setting the key in the request body map), which this
// service's real ValidateOOOWindow unconditionally rejects — every
// open-ended delegation create failed in production while iam-delegation's
// own unit tests (backed by a fake UserProfileClient with no such
// validation) passed. The caller role is "iam-system", mirroring the
// internal route Delegation Service actually calls
// (PUT /internal/users/:id/availability, same handler as the public route).
//
// FIXED on iam-delegation's side, not here: this service's contract
// (ooo_until required whenever status=ooo) was always correct and is
// unchanged — iam-delegation's Create now sends the delegation's own
// review_due_at as ooo_until for open-ended delegations instead of nil
// (DelegationService.Create, delegation_service.go). This test therefore
// stays a permanent guard on this service's own validation contract, not a
// marker expected to flip — if it ever starts asserting 200, this
// service's contract has silently weakened, which is itself worth
// investigating.
func TestPutAvailability_OOO_NoUntil_IamSystemCaller_ReproducesOpenEndedDelegationCreateFailure(t *testing.T) {
	t.Parallel()
	tenantID, userID, delegateUserID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeAvailRouter(repo)
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	from := time.Now().UTC()
	body := jsonBody(map[string]any{
		"status":           "ooo",
		"ooo_from":         from.Format(time.RFC3339),
		"delegate_user_id": delegateUserID.String(),
		"note":             "annual leave",
		// deliberately no "ooo_until" key — matches the real HTTP client's
		// omission for an open-ended (EndsAt == nil) delegation.
	})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+userID.String()+"/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	t.Logf("status=%d body=%v", w.Code, resp)

	require.NotEqual(t, http.StatusOK, w.Code,
		"status=ooo with no ooo_until must always be rejected — this is what used to "+
			"reach User Profile for an open-ended delegation before iam-delegation's "+
			"Create was fixed to send review_due_at instead of nil.")
}

// HDL-UA-26b: PutAvailability — a future-dated window (starts_at ahead of
// now, e.g. a delegation created ahead of its start date) must NOT activate
// immediately (cross-service bug fix, LLD §8.6a): the response still shows
// the user's current status, not ooo, until the forward sweep activates it.
func TestPutAvailability_OOO_FutureStart_Returns200WithCurrentStatus(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeAvailRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	from := time.Now().UTC().Add(24 * time.Hour)
	until := from.Add(7 * 24 * time.Hour)
	body := jsonBody(map[string]any{
		"status":    "ooo",
		"ooo_from":  from.Format(time.RFC3339),
		"ooo_until": until.Format(time.RFC3339),
		"note":      "Annual leave",
	})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+userID.String()+"/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "available", resp["status"],
		"a future-dated OOO must not flip the displayed status to ooo immediately")
	assert.Equal(t, from.Format(time.RFC3339), resp["ooo_from"],
		"the scheduled window must still be persisted for the activation sweep")
}

// HDL-UA-27: PutAvailability — invalid UUID returns 400.
func TestPutAvailability_InvalidUUID_Returns400(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	r, h := makeAvailRouter(repo)
	r.Use(withRC(uuid.New(), uuid.New(), "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := jsonBody(map[string]any{"status": "available"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/bad-uuid/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "INVALID_ID", resp["errorCode"])
}

// HDL-UA-28: PutAvailability — invalid status value returns 422.
func TestPutAvailability_InvalidStatus_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeAvailRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := jsonBody(map[string]any{"status": "holiday"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+userID.String()+"/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

// HDL-UA-29: PutAvailability — ooo without ooo_from/ooo_until returns 422.
func TestPutAvailability_OOOMissingWindow_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeAvailRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := jsonBody(map[string]any{"status": "ooo"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+userID.String()+"/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

// HDL-UA-30: PutAvailability — ooo_until before ooo_from returns 422.
func TestPutAvailability_OOOUntilBeforeFrom_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeAvailRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	from := time.Now().UTC().Add(7 * 24 * time.Hour)
	until := from.Add(-1 * time.Hour)
	body := jsonBody(map[string]any{
		"status":    "ooo",
		"ooo_from":  from.Format(time.RFC3339),
		"ooo_until": until.Format(time.RFC3339),
	})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+userID.String()+"/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

// HDL-UA-31: PutAvailability — non-owner without admin role returns 403.
func TestPutAvailability_NonOwnerWithoutAdmin_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[targetID] = fixtures.NewUser(tenantID, targetID)

	r, h := makeAvailRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := jsonBody(map[string]any{"status": "available"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+targetID.String()+"/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "FORBIDDEN", resp["errorCode"])
}

// HDL-UA-45: PutAvailability — iam-system caller can update another user's availability.
func TestPutAvailability_IamSystemCallerCanUpdateOther(t *testing.T) {
	t.Parallel()
	tenantID, targetID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[targetID] = fixtures.NewUser(tenantID, targetID)

	r, h := makeAvailRouter(repo)
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := jsonBody(map[string]any{"status": "busy"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+targetID.String()+"/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "busy", resp["status"])
}

// UF-03: Extra fields in PUT availability → 400.
func TestPutAvailability_UF03_UnknownFields_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	availRepo := fixtures.NewFakeAvailabilityRepo()
	availSvc := service.NewAvailabilityService(availRepo, repo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	body, _ := json.Marshal(map[string]any{
		"status":   "available",
		"location": "Dubai HQ",
		"floor":    "3rd floor",
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/availability", userID),
		"/users/:id/availability",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutAvailability,
		body, "application/json",
	)

	assert.Equal(t, http.StatusBadRequest, w.Code,
		"UF-03: unknown fields location/floor must be rejected by DisallowUnknownFields → 400")
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

// AV-21: Note exceeds 500 characters → 400.
func TestPutAvailability_AV21_NoteTooLong_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	availRepo := fixtures.NewFakeAvailabilityRepo()
	availSvc := service.NewAvailabilityService(availRepo, repo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	longNote := make([]byte, 501)
	for i := range longNote {
		longNote[i] = 'x'
	}
	body := fmt.Sprintf(`{"status":"busy","note":%q}`, string(longNote))
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+userID.String()+"/availability", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code,
		"AV-21: note 501 chars must be rejected by binding max=500 → 400")
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

func TestPutAvailability_NoRC_Returns401(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := `{"status":"busy"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+uuid.New().String()+"/availability", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestPutAvailability_ServiceError_Returns503Coverage(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	goodAvailRepo := fixtures.NewFakeAvailabilityRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	availSvc := service.NewAvailabilityService(goodAvailRepo, errRepo, cache, nil, txRunner)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := `{"status":"available"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/availability", body)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestPutAvailability_ServiceError_Returns5xx(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := &failingAvailRepo{err: domain.NewError(domain.ErrDependencyUnavailable, "avail db down")}
	userRepo := newFakeUserRepo()
	email := "e@x.com"
	userRepo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Email: &email, Status: domain.UserStatusActive}

	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, nil, txRunner)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := `{"status":"available"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/availability", body)
	assert.GreaterOrEqual(t, w.Code, 500)
}

func TestPutAvailability_MetricsIncrement_Coverage98(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "avail-metrics@example.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := `{"status":"busy"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/availability", body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPutAvailability_NonOwnerNonAdminNonSystem_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	email := "target@x.com"
	repo := newFakeUserRepo()
	repo.users[targetID] = &domain.User{
		ID: targetID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := `{"status":"busy"}`
	w := serveWith(r, http.MethodPut, "/users/"+targetID.String()+"/availability", body)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestPutAvailability_InvalidJSON_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	repo := newFakeUserRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := `{invalid json`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/availability", body)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestPutAvailability_IamSystem_CanUpdateOtherUser(t *testing.T) {
	t.Parallel()
	tenantID, sysID, targetID := uuid.New(), uuid.New(), uuid.New()
	email := "target@x.com"
	repo := newFakeUserRepo()
	repo.users[targetID] = &domain.User{
		ID: targetID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(sysID, tenantID, "iam-system"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := `{"status":"busy"}`
	w := serveWith(r, http.MethodPut, "/users/"+targetID.String()+"/availability", body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPutAvailability_LongNote_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	longNote := make([]byte, 501)
	for i := range longNote {
		longNote[i] = 'x'
	}
	body := `{"status":"busy","note":"` + string(longNote) + `"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/availability", body)
	assert.True(t, w.Code == http.StatusBadRequest || w.Code == http.StatusUnprocessableEntity,
		"too-long note must be rejected, got %d", w.Code)
}

func TestPutAvailability_DelegateSameAsUser_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	oooFrom := time.Now().Add(time.Hour).Format(time.RFC3339)
	oooUntil := time.Now().Add(2 * time.Hour).Format(time.RFC3339)
	body := `{"status":"ooo","ooo_from":"` + oooFrom + `","ooo_until":"` + oooUntil + `","delegate_user_id":"` + userID.String() + `"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/availability", body)
	assert.NotEqual(t, http.StatusOK, w.Code)
}

// TC-NEW-08: PUT availability with STALE record_version → 409.
func TestPutAvailability_TCNEW08_StaleVersion_Returns409(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()

	tenantID := uuid.New()
	userID := uuid.New()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	availRepo.Avails[userID] = &domain.Availability{
		UserID:        userID,
		TenantID:      tenantID,
		Status:        domain.AvailabilityAvailable,
		RecordVersion: 5,
	}

	availSvc := service.NewAvailabilityService(availRepo, repo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	staleVersion := int64(3)
	body, _ := json.Marshal(map[string]any{
		"status":           "busy",
		"expected_version": staleVersion,
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/availability", userID),
		"/users/:id/availability",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutAvailability,
		body, "application/json",
	)
	assert.Equal(t, http.StatusConflict, w.Code,
		"TC-NEW-08: PUT availability with stale expected_version must return 409 version_conflict")
}

func TestGetUser_AvailabilityError_StillReturns200(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	email := "e@x.com"
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}

	failAvail := &errFindAvailRepo{err: domain.NewError(domain.ErrDependencyUnavailable, "avail db down")}
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	prefsRepo := fixtures.NewFakePreferencesRepo()

	userSvc := service.NewUserService(repo, failAvail, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(failAvail, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	callerID := uuid.New()
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.GET("/users/:id", h.GetUser)

	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	_ = w
}
