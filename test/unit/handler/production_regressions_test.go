package handler_test

// Regression tests for the production-readiness fixes in the HTTP layer.

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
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

// "/users:batch" registered "/users" + a `batch` param, so POST
// /api/v1/usersXYZ reached BatchGetUsers. The escaped route matches only the
// literal path (unmatched paths 404 before any middleware runs).
func TestRouter_UsersBatch_IsLiteral(t *testing.T) {
	h := inboundhttp.NewRouter(minimalRouterCfg()).Handler()
	for path, notFound := range map[string]bool{"/api/v1/usersXYZ": true, "/api/v1/users:batch": false} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodPost, path, bytes.NewBufferString(`{}`)))
		if notFound {
			assert.Equal(t, http.StatusNotFound, w.Code, path)
		} else {
			assert.NotEqual(t, http.StatusNotFound, w.Code, path+" must still be routed")
		}
	}
}

// iam-system callers carry the nil UUID as their user ID: a GET of that ID is
// not "self" and must not lazily create a nil-UUID user.
func TestGetUser_NilUUIDCaller_NoSelfProvision(t *testing.T) {
	repo := newFakeUserRepo()
	h := inboundhttp.NewUserHandler(newTestUserSvc(repo), newTestAvailSvc(repo), nopLogger{})
	r := gin.New()
	r.Use(withRC(uuid.Nil, uuid.New(), "iam-system"))
	r.GET("/users/:id", h.GetUser)

	w := serveWith(r, http.MethodGet, "/users/"+uuid.Nil.String())
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Empty(t, repo.users, "no user may be created for the nil UUID")
}

// The provision Idempotency-Key is tenant-scoped: tenant B reusing tenant A's
// key gets its own provision, not A's cached record.
func TestProvisionUser_IdempotencyKey_TenantScoped(t *testing.T) {
	repo := newFakeUserRepo()
	cache := fixtures.NewMockCache()
	provSvc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(), cache, nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	provision := func(tenantID, userID uuid.UUID, email string) *httptest.ResponseRecorder {
		r := gin.New()
		r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
		r.POST("/internal/users", h.ProvisionUser)
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
			bytes.NewBufferString(`{"user_id":"`+userID.String()+`","tenant_id":"`+tenantID.String()+`","email":"`+email+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "shared-key")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	userA, userB := uuid.New(), uuid.New()
	require.Equal(t, http.StatusOK, provision(uuid.New(), userA, "a@example.com").Code)
	w := provision(uuid.New(), userB, "b@example.com")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), userB.String(), "tenant B must not receive tenant A's cached record")
	assert.NotContains(t, w.Body.String(), "a@example.com")
}

// A rejected request (400/422) releases its Idempotency-Key lock, so the
// corrected retry is processed instead of getting 409 for 24 h.
func TestProvisionUser_ValidationFailure_ReleasesLock(t *testing.T) {
	repo := newFakeUserRepo()
	cache := fixtures.NewMockCache()
	provSvc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(), cache, nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})
	tenantID, userID := uuid.New(), uuid.New()
	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	send := func(email string) int {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
			bytes.NewBufferString(`{"user_id":"`+userID.String()+`","tenant_id":"`+tenantID.String()+`","email":"`+email+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "retry-key")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	require.Equal(t, http.StatusUnprocessableEntity, send("not-an-email"))
	assert.Equal(t, http.StatusOK, send("fixed@example.com"), "the corrected retry must not hit a leftover lock")
}

// Presign is refused (409) while the previous signature is still being erased.
func TestPresignSignature_ErasurePending_Returns409(t *testing.T) {
	tenantID, userID, userRepo, _, _, h := newSignatureHandlerTestHarness(t)
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = domain.SignatureObjectKey(tenantID, userID)
	u.SignatureErasurePending = true
	userRepo.users[userID] = u

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.POST("/users/:id/signature/presign", h.PresignSignature)
	w := serveWith(r, http.MethodPost, "/users/"+userID.String()+"/signature/presign", `{"content_type":"image/png","byte_size":1024}`)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "SIGNATURE_ERASURE_PENDING")
}

// DELETE /internal/users/:id/availability/delegate (DEL-6) clears the pointer
// without touching status, and is a no-op 204 when nothing is set.
func TestInternalDeleteDelegatePointer(t *testing.T) {
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	tenantID, userID, delegate := uuid.New(), uuid.New(), uuid.New()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	until := time.Now().UTC().Add(24 * time.Hour)
	availRepo.Avails[userID] = &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityOOO, OOOUntil: &until, DelegateUserID: &delegate}
	availSvc := service.NewAvailabilityService(availRepo, repo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.DELETE("/internal/users/:id/availability/delegate", h.InternalDeleteDelegatePointer)

	w := serveWith(r, http.MethodDelete, "/internal/users/"+userID.String()+"/availability/delegate")
	require.Equal(t, http.StatusNoContent, w.Code)
	assert.Nil(t, availRepo.Avails[userID].DelegateUserID)
	assert.Equal(t, domain.AvailabilityOOO, availRepo.Avails[userID].Status, "status is preserved")

	w = serveWith(r, http.MethodDelete, "/internal/users/"+userID.String()+"/availability/delegate")
	assert.Equal(t, http.StatusNoContent, w.Code, "already clear → idempotent 204")

	w = serveWith(r, http.MethodDelete, "/internal/users/not-a-uuid/availability/delegate")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w = serveWith(r, http.MethodDelete, "/internal/users/"+uuid.New().String()+"/availability/delegate")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// Like every internal handler, the delegate-pointer clear re-checks the
// iam-system role itself (defence in depth on top of RequireSystemRole).
func TestInternalDeleteDelegatePointer_RequiresSystemRole(t *testing.T) {
	repo := newFakeUserRepo()
	availSvc := service.NewAvailabilityService(fixtures.NewFakeAvailabilityRepo(), repo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})
	r := gin.New()
	r.Use(withRC(uuid.New(), uuid.New(), "tenant_admin"))
	r.DELETE("/internal/users/:id/availability/delegate", h.InternalDeleteDelegatePointer)

	w := serveWith(r, http.MethodDelete, "/internal/users/"+uuid.New().String()+"/availability/delegate")
	assert.Equal(t, http.StatusForbidden, w.Code)
}
