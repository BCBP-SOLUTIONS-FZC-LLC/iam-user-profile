// Package handler_test — preferences, signature, and internal handler tests.
// Covers PreferencesHandler, SignatureHandler, and InternalHandler behaviour:
// happy paths, invalid UUID path params, domain-error mapping, and role guards.
//
// NOTE: nopLogger, fakeUserRepo, newFakeUserRepo, and withRC are already
// declared in handlers_user_avail_test.go / http_middleware_test.go (same
// package) and must NOT be re-declared here.
package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
)

// ── mockObjectStore ───────────────────────────────────────────────────────────

// mockObjectStore satisfies port.ObjectStore for signature handler tests.
type mockObjectStore struct {
	presignResult *port.PresignResult
	presignErr    error
	presignGetURL string
	presignGetErr error
	deleteErr     error
	computeHash   string
	computeErr    error
}

func (m *mockObjectStore) PresignPut(_ context.Context, _, _ uuid.UUID, _ string) (*port.PresignResult, error) {
	return m.presignResult, m.presignErr
}

func (m *mockObjectStore) PresignGet(_ context.Context, _ string) (string, error) {
	return m.presignGetURL, m.presignGetErr
}

func (m *mockObjectStore) Delete(_ context.Context, _ string) error { return m.deleteErr }

func (m *mockObjectStore) ComputeHash(_ context.Context, _ string) (string, error) {
	return m.computeHash, m.computeErr
}

// ── test harness builders ─────────────────────────────────────────────────────

func newPrefsHandlerTestHarness(t *testing.T) (
	tenantID uuid.UUID,
	userID uuid.UUID,
	userRepo *fakeUserRepo,
	prefsRepo *fixtures.FakePreferencesRepo,
	cache *fixtures.MockCache,
	txRunner *fixtures.FakeTxRunner,
	handler *inboundhttp.PreferencesHandler,
) {
	t.Helper()
	tenantID = uuid.New()
	userID = uuid.New()
	userRepo = newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo = fixtures.NewFakePreferencesRepo()
	cache = fixtures.NewMockCache()
	txRunner = &fixtures.FakeTxRunner{}

	prefsSvc := service.NewPreferencesService(
		prefsRepo,
		cache,
		txRunner,
		func() []string { return []string{"claude-sonnet-4-6"} },
	)
	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner)
	handler = inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})
	return
}

func newInternalHandlerTestHarness(t *testing.T) (
	tenantID uuid.UUID,
	userRepo *fakeUserRepo,
	cache *fixtures.MockCache,
	txRunner *fixtures.FakeTxRunner,
	handler *inboundhttp.InternalHandler,
) {
	t.Helper()
	tenantID = uuid.New()
	userRepo = newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache = fixtures.NewMockCache()
	txRunner = &fixtures.FakeTxRunner{}

	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, txRunner)
	handler = inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})
	return
}

func newSignatureHandlerTestHarness(t *testing.T) (
	tenantID uuid.UUID,
	userID uuid.UUID,
	userRepo *fakeUserRepo,
	store *mockObjectStore,
	cache *fixtures.MockCache,
	handler *inboundhttp.SignatureHandler,
) {
	t.Helper()
	tenantID = uuid.New()
	userID = uuid.New()
	userRepo = newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache = fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner)
	store = &mockObjectStore{}
	handler = inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})
	return
}

// serveHTTP builds a minimal gin engine, registers one route, fires the
// request, and returns the response recorder.
func serveHTTP(
	method, path, routePattern string,
	middleware []gin.HandlerFunc,
	handlerFn gin.HandlerFunc,
	body []byte,
	contentType string,
) *httptest.ResponseRecorder {
	r := gin.New()
	for _, m := range middleware {
		r.Use(m)
	}
	switch method {
	case http.MethodGet:
		r.GET(routePattern, handlerFn)
	case http.MethodPut:
		r.PUT(routePattern, handlerFn)
	case http.MethodPost:
		r.POST(routePattern, handlerFn)
	case http.MethodDelete:
		r.DELETE(routePattern, handlerFn)
	case http.MethodPatch:
		r.PATCH(routePattern, handlerFn)
	}
	w := httptest.NewRecorder()
	var req *http.Request
	if body != nil {
		req = httptest.NewRequestWithContext(context.Background(), method, path, bytes.NewReader(body))
	} else {
		req = httptest.NewRequestWithContext(context.Background(), method, path, nil)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	r.ServeHTTP(w, req)
	return w
}

// ── PreferencesHandler.GetLLMPrefs ────────────────────────────────────────────

func TestGetLLMPrefs_Success_200(t *testing.T) {
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.GetLLMPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Contains(t, resp, "preferred_model")
}

func TestGetLLMPrefs_InvalidUUID_400(t *testing.T) {
	_, _, _, _, _, _, h := newPrefsHandlerTestHarness(t)

	w := serveHTTP(
		http.MethodGet,
		"/users/not-a-uuid/llm-preferences",
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_user")},
		h.GetLLMPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestGetLLMPrefs_Forbidden_NonOwnerNonAdmin_403(t *testing.T) {
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	otherUserID := uuid.New()
	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(otherUserID, tenantID, "tenant_user")},
		h.GetLLMPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// ── PreferencesHandler.PutLLMPrefs ───────────────────────────────────────────

func TestPutLLMPrefs_Success_200(t *testing.T) {
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{"writing_tone": "formal"})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPutLLMPrefs_InvalidUUID_400(t *testing.T) {
	_, _, _, _, _, _, h := newPrefsHandlerTestHarness(t)

	body, _ := json.Marshal(map[string]any{"writing_tone": "formal"})
	w := serveHTTP(
		http.MethodPut,
		"/users/not-a-uuid/llm-preferences",
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestPutLLMPrefs_InvalidTone_422(t *testing.T) {
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{"writing_tone": "pirate"}) // not a valid tone
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "validation_failed", resp["code"])
}

// TestPutLLMPrefs_AdminCanUpdateOthersPrefs verifies admins bypass the owner check.
func TestPutLLMPrefs_AdminCanUpdateOthersPrefs(t *testing.T) {
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	adminID := uuid.New()
	body, _ := json.Marshal(map[string]any{"writing_tone": "technical"})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(adminID, tenantID, "tenant_admin")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusOK, w.Code)
}

// ── PreferencesHandler.GetNotifPrefs ─────────────────────────────────────────

func TestGetNotifPrefs_Success_200(t *testing.T) {
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.GetNotifPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Contains(t, resp, "preferences")
}

func TestGetNotifPrefs_InvalidUUID_400(t *testing.T) {
	_, _, _, _, _, _, h := newPrefsHandlerTestHarness(t)

	w := serveHTTP(
		http.MethodGet,
		"/users/bad-uuid/notification-preferences",
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_user")},
		h.GetNotifPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestGetNotifPrefs_AdminCanReadOthersPrefs verifies admins bypass the owner check.
func TestGetNotifPrefs_AdminCanReadOthersPrefs(t *testing.T) {
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	adminID := uuid.New()
	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(adminID, tenantID, "tenant_admin")},
		h.GetNotifPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusOK, w.Code)
}

// ── PreferencesHandler.PutNotifPrefs ─────────────────────────────────────────

func TestPutNotifPrefs_Success_200(t *testing.T) {
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{
		"preferences": []map[string]any{
			{
				"event_type":        "document.approved",
				"channels":          []string{"email"},
				"urgency_threshold": "normal",
			},
		},
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPutNotifPrefs_InvalidUUID_400(t *testing.T) {
	_, _, _, _, _, _, h := newPrefsHandlerTestHarness(t)

	body, _ := json.Marshal(map[string]any{
		"preferences": []map[string]any{
			{"event_type": "doc.approved", "channels": []string{"email"}, "urgency_threshold": "normal"},
		},
	})
	w := serveHTTP(
		http.MethodPut,
		"/users/not-a-uuid/notification-preferences",
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestPutNotifPrefs_DuplicateEventType_422(t *testing.T) {
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{
		"preferences": []map[string]any{
			{"event_type": "document.approved", "channels": []string{"email"}, "urgency_threshold": "normal"},
			{"event_type": "document.approved", "channels": []string{"sms"}, "urgency_threshold": "high"},
		},
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "validation_failed", resp["code"])
}

func TestPutNotifPrefs_InvalidChannel_422(t *testing.T) {
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{
		"preferences": []map[string]any{
			{
				"event_type":        "document.approved",
				"channels":          []string{"carrier_pigeon"}, // invalid
				"urgency_threshold": "normal",
			},
		},
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

// TestPutNotifPrefs_ForbiddenForNonOwnerNonAdmin_403 ensures non-owner non-admin gets 403.
func TestPutNotifPrefs_ForbiddenForNonOwnerNonAdmin_403(t *testing.T) {
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	otherID := uuid.New()
	body, _ := json.Marshal(map[string]any{
		"preferences": []map[string]any{
			{"event_type": "doc.approved", "channels": []string{"email"}, "urgency_threshold": "normal"},
		},
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(otherID, tenantID, "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// TestPutNotifPrefs_InvalidUrgencyThreshold_422 verifies 422 for invalid urgency.
func TestPutNotifPrefs_InvalidUrgencyThreshold_422(t *testing.T) {
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{
		"preferences": []map[string]any{
			{
				"event_type":        "doc.approved",
				"channels":          []string{"email"},
				"urgency_threshold": "super_urgent", // invalid
			},
		},
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

// ── InternalHandler.ProvisionUser ─────────────────────────────────────────────

func TestProvisionUser_Success_201(t *testing.T) {
	tenantID, _, _, _, h := newInternalHandlerTestHarness(t)

	body, _ := json.Marshal(map[string]any{
		"user_id":   uuid.New(),
		"tenant_id": tenantID,
		"email":     "alice@example.com",
	})
	w := serveHTTP(
		http.MethodPost,
		"/internal/users",
		"/internal/users",
		[]gin.HandlerFunc{withRC(uuid.New(), tenantID, "iam-system")},
		h.ProvisionUser,
		body, "application/json",
	)
	assert.Equal(t, http.StatusCreated, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.NotNil(t, resp["id"])
}

func TestProvisionUser_InvalidBody_400(t *testing.T) {
	_, _, _, _, h := newInternalHandlerTestHarness(t)

	w := serveHTTP(
		http.MethodPost,
		"/internal/users",
		"/internal/users",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "iam-system")},
		h.ProvisionUser,
		[]byte(`{broken json`), "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestProvisionUser_InvalidEmail_422(t *testing.T) {
	tenantID, _, _, _, h := newInternalHandlerTestHarness(t)

	// "ALICE@EXAMPLE.COM" passes the binding `required` check (non-empty) but
	// fails service.ValidateEmail (not lowercase) → 422 validation_failed.
	body, _ := json.Marshal(map[string]any{
		"user_id":   uuid.New(),
		"tenant_id": tenantID,
		"email":     "ALICE@EXAMPLE.COM",
	})
	w := serveHTTP(
		http.MethodPost,
		"/internal/users",
		"/internal/users",
		[]gin.HandlerFunc{withRC(uuid.New(), tenantID, "iam-system")},
		h.ProvisionUser,
		body, "application/json",
	)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "validation_failed", resp["code"])
}

// TestProvisionUser_ForbiddenWithoutIamSystem ensures non-iam-system callers get 403.
func TestProvisionUser_ForbiddenWithoutIamSystem_403(t *testing.T) {
	_, _, _, _, h := newInternalHandlerTestHarness(t)

	body, _ := json.Marshal(map[string]any{
		"user_id":   uuid.New(),
		"tenant_id": uuid.New(),
		"email":     "alice@example.com",
	})
	w := serveHTTP(
		http.MethodPost,
		"/internal/users",
		"/internal/users",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_user")}, // NOT iam-system
		h.ProvisionUser,
		body, "application/json",
	)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// TestProvisionUser_NoRC_Returns401 ensures missing RC aborts with 401.
func TestProvisionUser_NoRC_Returns401(t *testing.T) {
	_, _, _, _, h := newInternalHandlerTestHarness(t)

	body, _ := json.Marshal(map[string]any{
		"user_id":   uuid.New(),
		"tenant_id": uuid.New(),
		"email":     "alice@example.com",
	})
	r := gin.New()
	r.POST("/internal/users", h.ProvisionUser)
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// ── InternalHandler.PatchIdentity ────────────────────────────────────────────

func TestPatchIdentity_Success_200(t *testing.T) {
	tenantID, userRepo, _, _, h := newInternalHandlerTestHarness(t)

	userID := uuid.New()
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{"email": "patched@example.com"})
	w := serveHTTP(
		http.MethodPatch,
		fmt.Sprintf("/internal/users/%s/identity", userID),
		"/internal/users/:id/identity",
		[]gin.HandlerFunc{withRC(uuid.New(), tenantID, "iam-system")},
		h.PatchIdentity,
		body, "application/json",
	)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPatchIdentity_InvalidUUID_400(t *testing.T) {
	_, _, _, _, h := newInternalHandlerTestHarness(t)

	body, _ := json.Marshal(map[string]any{"email": "x@example.com"})
	w := serveHTTP(
		http.MethodPatch,
		"/internal/users/not-a-uuid/identity",
		"/internal/users/:id/identity",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "iam-system")},
		h.PatchIdentity,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestPatchIdentity_EmptyPatch_400 verifies 400 when no fields are provided.
func TestPatchIdentity_EmptyPatch_400(t *testing.T) {
	tenantID, userRepo, _, _, h := newInternalHandlerTestHarness(t)

	userID := uuid.New()
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{}) // empty patch
	w := serveHTTP(
		http.MethodPatch,
		fmt.Sprintf("/internal/users/%s/identity", userID),
		"/internal/users/:id/identity",
		[]gin.HandlerFunc{withRC(uuid.New(), tenantID, "iam-system")},
		h.PatchIdentity,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "empty_patch", resp["code"])
}

// ── InternalHandler.DeleteUser ────────────────────────────────────────────────

func TestDeleteUser_Success_204(t *testing.T) {
	tenantID, userRepo, _, _, h := newInternalHandlerTestHarness(t)

	userID := uuid.New()
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	w := serveHTTP(
		http.MethodDelete,
		fmt.Sprintf("/internal/users/%s", userID),
		"/internal/users/:id",
		[]gin.HandlerFunc{withRC(uuid.New(), tenantID, "iam-system")},
		h.DeleteUser,
		nil, "",
	)
	assert.Equal(t, http.StatusNoContent, w.Code)
}

func TestDeleteUser_InvalidUUID_400(t *testing.T) {
	_, _, _, _, h := newInternalHandlerTestHarness(t)

	w := serveHTTP(
		http.MethodDelete,
		"/internal/users/not-a-uuid",
		"/internal/users/:id",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "iam-system")},
		h.DeleteUser,
		nil, "",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestDeleteUser_NotFound_Returns204 verifies idempotent delete.
// ProvisioningService.SoftDelete returns nil when the user is already gone.
func TestDeleteUser_NotFound_Returns204(t *testing.T) {
	tenantID, _, _, _, h := newInternalHandlerTestHarness(t)

	missingID := uuid.New()
	w := serveHTTP(
		http.MethodDelete,
		fmt.Sprintf("/internal/users/%s", missingID),
		"/internal/users/:id",
		[]gin.HandlerFunc{withRC(uuid.New(), tenantID, "iam-system")},
		h.DeleteUser,
		nil, "",
	)
	assert.Equal(t, http.StatusNoContent, w.Code)
}

// TestDeleteUser_ForbiddenWithoutIamSystem ensures non-iam-system callers get 403.
func TestDeleteUser_ForbiddenWithoutIamSystem_403(t *testing.T) {
	_, _, _, _, h := newInternalHandlerTestHarness(t)

	w := serveHTTP(
		http.MethodDelete,
		fmt.Sprintf("/internal/users/%s", uuid.New()),
		"/internal/users/:id",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_admin")}, // NOT iam-system
		h.DeleteUser,
		nil, "",
	)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// ── SignatureHandler.PresignSignature ─────────────────────────────────────────

func TestPresignSignature_Success_200(t *testing.T) {
	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)
	store.presignResult = &port.PresignResult{
		URL:       "https://s3.example.com/upload",
		ObjectKey: tenantID.String() + "/signatures/sig.png",
	}

	body, _ := json.Marshal(map[string]any{"content_type": "image/png"})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/presign", userID),
		"/users/:id/signature/presign",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PresignSignature,
		body, "application/json",
	)
	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.NotEmpty(t, resp["upload_url"])
	assert.NotEmpty(t, resp["object_key"])
}

func TestPresignSignature_InvalidUUID_400(t *testing.T) {
	_, _, _, _, _, h := newSignatureHandlerTestHarness(t)

	body, _ := json.Marshal(map[string]any{"content_type": "image/png"})
	w := serveHTTP(
		http.MethodPost,
		"/users/not-a-uuid/signature/presign",
		"/users/:id/signature/presign",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_user")},
		h.PresignSignature,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestPresignSignature_InvalidContentType_422(t *testing.T) {
	tenantID, userID, userRepo, _, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{"content_type": "image/gif"}) // invalid
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/presign", userID),
		"/users/:id/signature/presign",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PresignSignature,
		body, "application/json",
	)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "validation_failed", resp["code"])
}

// TestPresignSignature_ForbiddenForOtherUser ensures only the owner can presign.
func TestPresignSignature_ForbiddenForOtherUser_403(t *testing.T) {
	tenantID, userID, userRepo, _, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	otherID := uuid.New()
	body, _ := json.Marshal(map[string]any{"content_type": "image/png"})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/presign", userID),
		"/users/:id/signature/presign",
		[]gin.HandlerFunc{withRC(otherID, tenantID, "tenant_user")},
		h.PresignSignature,
		body, "application/json",
	)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// ── SignatureHandler.ConfirmSignature ─────────────────────────────────────────

// testSHA256 is a well-formed 64-char lowercase hex SHA-256 used in confirm tests.
const testSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func TestConfirmSignature_Success_200(t *testing.T) {
	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = tenantID.String() + "/signatures/sig.png" // existing → replace → 200
	userRepo.users[userID] = u

	store.computeHash = testSHA256 // server-side hash matches client hash

	body, _ := json.Marshal(map[string]any{
		"object_key":           tenantID.String() + "/signatures/sig.png",
		"signature_image_hash": testSHA256,
	})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/confirm", userID),
		"/users/:id/signature/confirm",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.ConfirmSignature,
		body, "application/json",
	)
	// 200 when replacing, 201 on first upload.
	assert.True(t, w.Code == http.StatusOK || w.Code == http.StatusCreated,
		"expected 200 or 201, got %d", w.Code)
}

func TestConfirmSignature_InvalidUUID_400(t *testing.T) {
	_, _, _, _, _, h := newSignatureHandlerTestHarness(t)

	body, _ := json.Marshal(map[string]any{
		"object_key":           "some-tenant/signatures/sig.png",
		"signature_image_hash": testSHA256,
	})
	w := serveHTTP(
		http.MethodPost,
		"/users/not-a-uuid/signature/confirm",
		"/users/:id/signature/confirm",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_user")},
		h.ConfirmSignature,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestConfirmSignature_HashMismatch_422(t *testing.T) {
	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	store.computeHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	body, _ := json.Marshal(map[string]any{
		"object_key":           tenantID.String() + "/signatures/sig.png",
		"signature_image_hash": testSHA256, // does not match store.computeHash
	})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/confirm", userID),
		"/users/:id/signature/confirm",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.ConfirmSignature,
		body, "application/json",
	)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "hash_mismatch", resp["code"])
}

// ── SignatureHandler.DeleteSignature ──────────────────────────────────────────

func TestDeleteSignature_Success_204(t *testing.T) {
	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = tenantID.String() + "/signatures/sig.png"
	userRepo.users[userID] = u
	store.deleteErr = nil

	w := serveHTTP(
		http.MethodDelete,
		fmt.Sprintf("/users/%s/signature", userID),
		"/users/:id/signature",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.DeleteSignature,
		nil, "",
	)
	assert.Equal(t, http.StatusNoContent, w.Code)
}

func TestDeleteSignature_InvalidUUID_400(t *testing.T) {
	_, _, _, _, _, h := newSignatureHandlerTestHarness(t)

	w := serveHTTP(
		http.MethodDelete,
		"/users/bad-uuid/signature",
		"/users/:id/signature",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_user")},
		h.DeleteSignature,
		nil, "",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestDeleteSignature_NoSignatureKey_204 verifies 204 when user has no stored signature.
func TestDeleteSignature_NoSignatureKey_204(t *testing.T) {
	tenantID, userID, userRepo, _, _, h := newSignatureHandlerTestHarness(t)
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = "" // no object to delete from S3
	userRepo.users[userID] = u

	w := serveHTTP(
		http.MethodDelete,
		fmt.Sprintf("/users/%s/signature", userID),
		"/users/:id/signature",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.DeleteSignature,
		nil, "",
	)
	assert.Equal(t, http.StatusNoContent, w.Code)
}

// ── SignatureHandler.GetSignatureURL ──────────────────────────────────────────

func TestGetSignatureURL_IamSystem_Success_200(t *testing.T) {
	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = tenantID.String() + "/signatures/sig.png"
	u.SignatureImageHash = testSHA256
	userRepo.users[userID] = u
	store.presignGetURL = "https://s3.example.com/download?signed=1"

	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/internal/users/%s/signature-url", userID),
		"/internal/users/:id/signature-url",
		[]gin.HandlerFunc{withRC(uuid.New(), tenantID, "iam-system")},
		h.GetSignatureURL,
		nil, "",
	)
	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.NotEmpty(t, resp["url"])
	assert.NotEmpty(t, resp["expires_in_seconds"])
}

func TestGetSignatureURL_NonSystem_Forbidden_403(t *testing.T) {
	tenantID, userID, _, _, _, h := newSignatureHandlerTestHarness(t)

	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/internal/users/%s/signature-url", userID),
		"/internal/users/:id/signature-url",
		[]gin.HandlerFunc{withRC(uuid.New(), tenantID, "tenant_user")},
		h.GetSignatureURL,
		nil, "",
	)
	assert.Equal(t, http.StatusForbidden, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "insufficient_permissions", resp["code"])
}

func TestGetSignatureURL_InvalidUUID_400(t *testing.T) {
	_, _, _, _, _, h := newSignatureHandlerTestHarness(t)

	w := serveHTTP(
		http.MethodGet,
		"/internal/users/not-a-uuid/signature-url",
		"/internal/users/:id/signature-url",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "iam-system")},
		h.GetSignatureURL,
		nil, "",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestGetSignatureURL_NoSignature_404 verifies 404 when the user has no signature key.
func TestGetSignatureURL_NoSignature_404(t *testing.T) {
	tenantID, userID, userRepo, _, _, h := newSignatureHandlerTestHarness(t)
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = "" // no signature stored
	userRepo.users[userID] = u

	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/internal/users/%s/signature-url", userID),
		"/internal/users/:id/signature-url",
		[]gin.HandlerFunc{withRC(uuid.New(), tenantID, "iam-system")},
		h.GetSignatureURL,
		nil, "",
	)
	assert.Equal(t, http.StatusNotFound, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "signature_not_found", resp["code"])
}

// ── RC injection sanity check ─────────────────────────────────────────────────

// TestWithRC_SetsRequestContext verifies the withRC helper (declared in
// http_middleware_test.go) correctly sets the typed RequestContext.
func TestWithRC_SetsRequestContext(t *testing.T) {
	tenantID := uuid.New()
	userID := uuid.New()

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/check", func(c *gin.Context) {
		rc, ok := requestctx.FromContext(c.Request.Context())
		require.True(t, ok)
		assert.Equal(t, userID, rc.UserID)
		assert.Equal(t, tenantID, rc.TenantID)
		c.Status(http.StatusOK)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/check", nil)
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

// compile-time guard: ensure time import is used.
var _ = time.Second
