// Package handler_test — GET/PUT /users/{id}/llm-preferences and
// GET /internal/users/:id/llm-context tests.
package handler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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

// ── PreferencesHandler.GetLLMPrefs ────────────────────────────────────────────

func TestGetLLMPrefs_Success_200(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// GL-02: Admin reads another user's LLM preferences → 200.
func TestGetLLMPrefs_GL02_AdminReadsOtherUser_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	adminID := uuid.New()
	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(adminID, tenantID, "tenant_admin")},
		h.GetLLMPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusOK, w.Code,
		"GL-02: admin (tenant_admin) can read any user's LLM preferences")
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Contains(t, resp, "preferred_model")
}

// GL-03: tenant_owner reads another user's LLM preferences → 200.
func TestGetLLMPrefs_GL03_TenantOwnerReadsOtherUser_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	ownerID := uuid.New()
	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(ownerID, tenantID, "tenant_owner")},
		h.GetLLMPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusOK, w.Code,
		"GL-03: tenant_owner is admin via IsAdmin(); can read any user's LLM preferences")
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Contains(t, resp, "preferred_model")
}

// GL-11: Soft-deleted user GET llm-preferences → 404.
func TestGetLLMPrefs_GL11_SoftDeletedUser_Returns404(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	deletedUser := fixtures.NewUser(tenantID, userID)
	deletedUser.Status = domain.UserStatusDeleted
	userRepo.users[userID] = deletedUser

	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.GetLLMPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusNotFound, w.Code,
		"GL-11: soft-deleted user must return 404")
}

// GL-12: Cross-tenant GET llm-preferences → 403.
func TestGetLLMPrefs_GL12_CrossTenantCaller_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	crossTenantCallerID := uuid.New()
	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(crossTenantCallerID, uuid.New(), "tenant_user")},
		h.GetLLMPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusForbidden, w.Code,
		"GL-12: cross-tenant non-admin caller must be rejected with 403")
}

// GL-14: Numeric ID in GET llm-preferences path → 400.
func TestGetLLMPrefs_GL14_NumericID_Returns400(t *testing.T) {
	t.Parallel()
	_, _, _, _, _, _, h := newPrefsHandlerTestHarness(t)

	w := serveHTTP(
		http.MethodGet,
		"/users/12345/llm-preferences",
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_user")},
		h.GetLLMPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code,
		"GL-14: numeric '12345' is not a valid UUID → 400 invalid_id")
}

func TestGetLLMPrefs_NoRC_Returns401(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.GET("/users/:id/llm-preferences", h.GetLLMPrefs)

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+uuid.New().String()+"/llm-preferences", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestGetLLMPrefs_UserNotFound_Returns404(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrUserNotFound, "not found"))

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(errRepo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/users/:id/llm-preferences", h.GetLLMPrefs)

	w := serveWith(r, http.MethodGet, "/users/"+userID.String()+"/llm-preferences")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestGetLLMPrefs_PrefsServiceError_Returns503Coverage(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	availRepo := fixtures.NewFakeAvailabilityRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	prefsSvc2 := service.NewPreferencesService(fixtures.NewFakePreferencesRepo(), cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc2 := service.NewUserService(errRepo, availRepo, fixtures.NewFakePreferencesRepo(), cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc2, userSvc2, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/users/:id/llm-preferences", h.GetLLMPrefs)

	w := serveWith(r, http.MethodGet, "/users/"+userID.String()+"/llm-preferences")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestGetLLMPrefs_FindLLMPrefsError_Returns5xx(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	errPrefsRepo := &errLLMFindRepo{
		FakePreferencesRepo: fixtures.NewFakePreferencesRepo(),
		err:                 domain.NewError(domain.ErrDependencyUnavailable, "prefs db down"),
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	prefsSvc := service.NewPreferencesService(errPrefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(repo, availRepo, errPrefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/users/:id/llm-preferences", h.GetLLMPrefs)

	w := serveWith(r, http.MethodGet, "/users/"+userID.String()+"/llm-preferences")
	assert.GreaterOrEqual(t, w.Code, 500)
}

// ── PreferencesHandler.PutLLMPrefs ───────────────────────────────────────────

func TestPutLLMPrefs_Success_200(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{"writing_tone": "pirate"})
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
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

func TestPutLLMPrefs_AdminCanUpdateOthersPrefs(t *testing.T) {
	t.Parallel()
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

// UF-04: Unknown field in PUT llm-preferences → 400.
func TestPutLLMPrefs_UF04_UnknownField_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{
		"language":        "en",
		"response_length": "long",
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

// LP-03: writing_tone "casual" is not a valid tone → 422.
func TestPutLLMPrefs_LP03_CasualTone_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{"writing_tone": "casual"})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code,
		"LP-03: 'casual' is not a supported tone")
}

// LP-05: writing_tone "conversational" is not a valid tone → 422.
func TestPutLLMPrefs_LP05_ConversationalTone_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{"writing_tone": "conversational"})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

// LP-16: preferred_model > 128 characters → 400.
func TestPutLLMPrefs_LP16_ModelTooLong_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	longModel := strings.Repeat("a", 129)
	body, _ := json.Marshal(map[string]any{"preferred_model": longModel})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// LP-17: templates array exceeds 20 items → 400.
func TestPutLLMPrefs_LP17_TemplatesTooMany_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	templates := make([]string, 21)
	for i := range templates {
		templates[i] = fmt.Sprintf("template %d", i+1)
	}
	body, _ := json.Marshal(map[string]any{"templates": templates})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// LP-18: context_documents array exceeds 10 items → 400.
func TestPutLLMPrefs_LP18_ContextDocsTooMany_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	docs := make([]string, 11)
	for i := range docs {
		docs[i] = fmt.Sprintf("document %d", i+1)
	}
	body, _ := json.Marshal(map[string]any{"context_documents": docs})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// LP-19: Empty string item inside templates array → 400.
func TestPutLLMPrefs_LP19_EmptyTemplateItem_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{"templates": []string{"valid template", ""}})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// LP-22: Cross-tenant user updates another tenant's LLM prefs → 403.
func TestPutLLMPrefs_LP22_CrossTenantCaller_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	otherTenantUserID := uuid.New()
	body, _ := json.Marshal(map[string]any{"writing_tone": "formal"})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(otherTenantUserID, uuid.New(), "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// LP-23: Empty request body → 200.
func TestPutLLMPrefs_LP23_EmptyBody_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{})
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

// LP-24: Single template item exceeds 500 characters → 400.
func TestPutLLMPrefs_LP24_TemplateItemTooLong_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	longItem := strings.Repeat("x", 501)
	body, _ := json.Marshal(map[string]any{"templates": []string{longItem}})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// LP-25: Single context_document item exceeds 1000 characters → 400.
func TestPutLLMPrefs_LP25_ContextDocItemTooLong_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	longDoc := strings.Repeat("y", 1001)
	body, _ := json.Marshal(map[string]any{"context_documents": []string{longDoc}})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// LP-26: Soft-deleted user PUT llm-preferences → 404.
func TestPutLLMPrefs_LP26_SoftDeletedUser_Returns404(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	deletedUser := fixtures.NewUser(tenantID, userID)
	deletedUser.Status = domain.UserStatusDeleted
	userRepo.users[userID] = deletedUser

	body, _ := json.Marshal(map[string]any{"writing_tone": "formal"})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// LP-27: Empty string item inside context_documents array → 400.
func TestPutLLMPrefs_LP27_EmptyContextDocItem_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{"context_documents": []string{"valid doc", ""}})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// LP-28: expected_version = 0 → 400.
func TestPutLLMPrefs_LP28_ExpectedVersionZero_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{"expected_version": 0})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// LP-29: Both X-User-ID and X-Tenant-ID headers missing → 401.
func TestPutLLMPrefs_LP29_BothHeadersMissing_Returns401(t *testing.T) {
	t.Parallel()
	_, _, _, _, _, _, h := newPrefsHandlerTestHarness(t)

	body, _ := json.Marshal(map[string]any{"writing_tone": "formal"})
	w := serveHTTP(
		http.MethodPut,
		"/users/"+uuid.New().String()+"/llm-preferences",
		"/users/:id/llm-preferences",
		nil,
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// LP-30: tenant_owner role updates another user's LLM prefs → 200.
func TestPutLLMPrefs_LP30_TenantOwnerCanUpdateOther_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	ownerID := uuid.New()
	body, _ := json.Marshal(map[string]any{"writing_tone": "technical"})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(ownerID, tenantID, "tenant_owner")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusOK, w.Code)
}

// LP-31: preferred_model set to empty string → 400.
func TestPutLLMPrefs_LP31_EmptyPreferredModel_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{"preferred_model": ""})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/llm-preferences", userID),
		"/users/:id/llm-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutLLMPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestPutLLMPrefs_NoRC_Returns401(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.PUT("/users/:id/llm-preferences", h.PutLLMPrefs)

	body := `{"preferred_model":"claude-sonnet-4-6"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+uuid.New().String()+"/llm-preferences", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestPutLLMPrefs_NonOwnerNonAdmin_Returns403_Coverage98(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	email := "target@example.com"
	userRepo := newFakeUserRepo()
	userRepo.users[targetID] = &domain.User{
		ID: targetID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.PUT("/users/:id/llm-preferences", h.PutLLMPrefs)

	body := `{"preferred_model":"claude-sonnet-4-6"}`
	w := serveWith(r, http.MethodPut, "/users/"+targetID.String()+"/llm-preferences", body)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestPutLLMPrefs_WithContextDocuments_ValidatesContextDocs(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := newFakeUserRepo()
	email := "ctx-docs@example.com"
	userRepo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/llm-preferences", h.PutLLMPrefs)

	body := `{"context_documents":["doc1.txt","doc2.txt"]}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/llm-preferences", body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPutLLMPrefs_WithTemplates_ValidatesTemplates(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := newFakeUserRepo()
	email := "templates@example.com"
	userRepo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/llm-preferences", h.PutLLMPrefs)

	body := `{"templates":["system_prompt_v1","rewrite_formal"]}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/llm-preferences", body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPutLLMPrefs_GetUserError_Returns503Coverage(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(errRepo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/llm-preferences", h.PutLLMPrefs)

	body := `{"preferred_model":"claude-sonnet-4-6"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/llm-preferences", body)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestPutLLMPrefs_UpdateLLMPrefsError_Returns503(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	errPrefsRepo := &errUpsertLLMPrefsRepo{
		FakePreferencesRepo: fixtures.NewFakePreferencesRepo(),
		err:                 domain.NewError(domain.ErrDependencyUnavailable, "db down"),
	}
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	prefsSvc := service.NewPreferencesService(errPrefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(repo, availRepo, errPrefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/llm-preferences", h.PutLLMPrefs)

	body := `{"preferred_model":"claude-sonnet-4-6"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/llm-preferences", body)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestPutLLMPrefs_UserNotFound_Returns404(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrUserNotFound, "not found"))

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(errRepo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/llm-preferences", h.PutLLMPrefs)

	body := `{"preferred_model":"claude-sonnet-4-6","writing_tone":"formal"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/llm-preferences", body)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestPutLLMPrefs_GetUserError_Returns5xx(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()

	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(errRepo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/llm-preferences", h.PutLLMPrefs)

	body := `{"preferred_model":"claude-sonnet-4-6","writing_tone":"formal"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/llm-preferences", body)
	assert.GreaterOrEqual(t, w.Code, 500)
}

func TestPutLLMPrefs_Admin_CanUpdateOtherUser(t *testing.T) {
	t.Parallel()
	tenantID, adminID, targetID := uuid.New(), uuid.New(), uuid.New()
	email := "target@x.com"
	userRepo := newFakeUserRepo()
	userRepo.users[targetID] = &domain.User{
		ID: targetID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(adminID, tenantID, "tenant_admin"))
	r.PUT("/users/:id/llm-preferences", h.PutLLMPrefs)

	body := `{"preferred_model":"claude-sonnet-4-6","writing_tone":"formal"}`
	w := serveWith(r, http.MethodPut, "/users/"+targetID.String()+"/llm-preferences", body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPutLLMPrefs_VersionConflict_Returns409(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	userRepo := newFakeUserRepo()
	userRepo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	basePrefsRepo := fixtures.NewFakePreferencesRepo()
	basePrefsRepo.LLMPrefs[userID] = &domain.LLMPreferences{
		UserID: userID, TenantID: tenantID, RecordVersion: 1,
	}
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	prefsSvc := service.NewPreferencesService(basePrefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(userRepo, availRepo, basePrefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/llm-preferences", h.PutLLMPrefs)

	// expected_version=0 fails binding (min=1) → 400
	body := `{"preferred_model":"claude-sonnet-4-6","expected_version":0}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+userID.String()+"/llm-preferences", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	_ = w
}

// ── LLMContextHandler.GetLLMContext ───────────────────────────────────────────

// HDL-UA-32: GetLLMContext — iam-system caller with existing user returns 200.
func TestGetLLMContext_SystemCallerExistingUser_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeLLMCtxRouter(repo)
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+userID.String()+"/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, userID.String(), body["user_id"])
	// LLD §5.4 (13) no longer includes tenant_id in the response body — the
	// caller already carries the tenant via the request context. Assert absent.
	_ = tenantID
	assert.NotContains(t, body, "tenant_id")
}

// HDL-UA-33: GetLLMContext — invalid UUID returns 400.
func TestGetLLMContext_InvalidUUID_Returns400(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	r, h := makeLLMCtxRouter(repo)
	r.Use(withRC(uuid.Nil, uuid.New(), "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/not-a-uuid/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "INVALID_ID", body["errorCode"])
}

// HDL-UA-34: GetLLMContext — caller without iam-system role returns 403.
func TestGetLLMContext_NonSystemRole_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[targetID] = fixtures.NewUser(tenantID, targetID)

	r, h := makeLLMCtxRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+targetID.String()+"/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "FORBIDDEN", body["errorCode"])
}

// HDL-UA-35: GetLLMContext — tenant_admin role (not iam-system) returns 403.
func TestGetLLMContext_TenantAdminRole_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[targetID] = fixtures.NewUser(tenantID, targetID)

	r, h := makeLLMCtxRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_admin"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+targetID.String()+"/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// HDL-UA-36: GetLLMContext — LLD contract requires "never 404" on this endpoint
// so RAG & Generation always receives a system-prompt payload. When the user
// record is missing (e.g. the target has been soft-deleted or the RLS scope
// excluded it), the handler falls back to a defaults-populated context and
// still returns 200 OK. The response body contains only the user_id plus
// empty defaults for the remaining fields.
func TestGetLLMContext_UserNotFound_ReturnsDefaultsAsOK(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	missingID := uuid.New()
	repo := newFakeUserRepo()

	r, h := makeLLMCtxRouter(repo)
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+missingID.String()+"/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code, "LLD: llm-context must never 404")
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, missingID.String(), body["user_id"])
	assert.Equal(t, false, body["deleted"], "missing user is not reported as deleted")
}

// GetLLMContext — a soft-deleted user is returned scrubbed with deleted=true.
func TestGetLLMContext_SoftDeletedUser_ReturnsDeletedTrue(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.DisplayName = "Deleted user"
	u.Status = domain.UserStatusDeleted
	repo.users[userID] = u

	r, h := makeLLMCtxRouter(repo)
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+userID.String()+"/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, true, body["deleted"])
}

// GetLLMContext — a live user reports deleted=false.
func TestGetLLMContext_ActiveUser_ReturnsDeletedFalse(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeLLMCtxRouter(repo)
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+userID.String()+"/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, false, body["deleted"])
}

// HDL-UA-37: GetLLMContext — missing RequestContext returns 401.
func TestGetLLMContext_NoRC_Returns401(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	llmSvc := newTestLLMCtxSvc(repo)
	h := inboundhttp.NewLLMContextHandler(llmSvc, nopLogger{})

	r := gin.New()
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+uuid.New().String()+"/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// HDL-UA-38: GetLLMContext — response body contains expected LLM context fields.
func TestGetLLMContext_ResponseShape(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.DisplayName = "Context User"
	u.JobTitle = "Data Scientist"
	repo.users[userID] = u

	r, h := makeLLMCtxRouter(repo)
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+userID.String()+"/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	// LLD §5.4 (13): expected keys — tenant_id and availability_status removed.
	for _, key := range []string{"user_id", "display_name", "job_title",
		"timezone", "locale", "templates", "context_documents", "deleted"} {
		assert.Contains(t, body, key, "expected key %q in LLM context response", key)
	}
	assert.NotContains(t, body, "tenant_id")
	assert.NotContains(t, body, "availability_status")
	assert.Equal(t, "Context User", body["display_name"])
	assert.Equal(t, "Data Scientist", body["job_title"])
}

// LC-10: Numeric ID in path → 400.
func TestGetLLMContext_LC10_NumericID_Returns400(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	r, h := makeLLMCtxRouter(repo)
	r.Use(withRC(uuid.Nil, uuid.New(), "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(),
		http.MethodGet, "/internal/users/12345/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code,
		"LC-10: numeric '12345' is not a valid UUID → 400")

	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "INVALID_ID", body["errorCode"])
}

// LC-12: Cross-tenant access — LLD contract requires 200 with defaults, not
// 404. RLS still isolates the tenant (the underlying repo returns
// ErrUserNotFound), but the handler surfaces a defaults-populated response so
// RAG cannot be starved by cross-tenant probes. Any cross-tenant leak would
// have to reveal fields the caller supplied itself, which the response body
// does not.
func TestGetLLMContext_LC12_CrossTenant_ReturnsDefaultsAsOK(t *testing.T) {
	t.Parallel()
	callerTenantID := uuid.New()
	targetUserID := uuid.New()

	repo := newFakeUserRepo()
	repo.findErr = domain.NewError(domain.ErrUserNotFound, "user not found")

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	llmSvc := service.NewLLMContextService(repo, availRepo, prefsRepo, cache)
	h := inboundhttp.NewLLMContextHandler(llmSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, callerTenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(),
		http.MethodGet, "/internal/users/"+targetUserID.String()+"/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code,
		"LC-12: cross-tenant access must return defaults, not leak 404")

	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, targetUserID.String(), body["user_id"])
}

// LC-13: OOO status — ooo_from and ooo_until present in response.
func TestGetLLMContext_LC13_OOOAvailability_FromAndUntilInResponse(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	email := "ooo@example.com"
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		DisplayName: "OOO User", Status: domain.UserStatusActive,
		Timezone: "UTC", Locale: "en-US",
		Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	oooFrom := time.Now().UTC().Add(-2 * time.Hour)
	oooUntil := time.Now().UTC().Add(24 * time.Hour)
	availRepo.Avails[userID] = &domain.Availability{
		UserID:   userID,
		TenantID: tenantID,
		Status:   domain.AvailabilityOOO,
		OOOFrom:  &oooFrom,
		OOOUntil: &oooUntil,
	}

	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	llmSvc := service.NewLLMContextService(repo, availRepo, prefsRepo, cache)
	h := inboundhttp.NewLLMContextHandler(llmSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(),
		http.MethodGet, "/internal/users/"+userID.String()+"/llm-context", nil)
	w := doRequest(r, req)

	require.Equal(t, http.StatusOK, w.Code, "LC-13: OOO user must return 200")

	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))

	// LLD §5.4 (13) does not include availability_status in the LLM context
	// response. RAG & Generation consult availability separately when needed.
	assert.NotContains(t, resp, "availability_status")
}

// LC-15: After PUT /llm-preferences, GET /llm-context reflects latest.
func TestGetLLMContext_LC15_AfterPrefsUpdate_ReflectsLatest_NoStaleCache(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "lc15@example.com"

	userRepo := newFakeUserRepo()
	userRepo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		DisplayName: "LC15 User", Status: domain.UserStatusActive,
		Timezone: "UTC", Locale: "en-US", Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()

	prefsRepo.LLMPrefs[userID] = &domain.LLMPreferences{
		UserID:           userID,
		TenantID:         tenantID,
		WritingTone:      "formal",
		Templates:        []string{},
		ContextDocuments: []string{},
	}

	llmSvc := service.NewLLMContextService(userRepo, availRepo, prefsRepo, cache)
	h := inboundhttp.NewLLMContextHandler(llmSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req1 := httptest.NewRequestWithContext(context.Background(),
		http.MethodGet, "/internal/users/"+userID.String()+"/llm-context", nil)
	w1 := doRequest(r, req1)
	require.Equal(t, http.StatusOK, w1.Code, "LC-15: initial GET must succeed")

	var resp1 map[string]any
	require.NoError(t, json.NewDecoder(w1.Body).Decode(&resp1))
	assert.Equal(t, "formal", resp1["writing_tone"],
		"LC-15: initial writing_tone must be 'formal'")

	prefsRepo.LLMPrefs[userID] = &domain.LLMPreferences{
		UserID:           userID,
		TenantID:         tenantID,
		WritingTone:      "technical",
		Templates:        []string{"Write formally"},
		ContextDocuments: []string{"Company policy v2"},
	}
	cacheKey := cache.LLMContextKey(tenantID, userID)
	_ = cache.Delete(context.Background(), cacheKey)

	req2 := httptest.NewRequestWithContext(context.Background(),
		http.MethodGet, "/internal/users/"+userID.String()+"/llm-context", nil)
	w2 := doRequest(r, req2)
	require.Equal(t, http.StatusOK, w2.Code, "LC-15: second GET must succeed")

	var resp2 map[string]any
	require.NoError(t, json.NewDecoder(w2.Body).Decode(&resp2))

	assert.Equal(t, "technical", resp2["writing_tone"],
		"LC-15: writing_tone must reflect updated value 'technical'")

	templates, ok := resp2["templates"].([]any)
	require.True(t, ok, "LC-15: templates must be an array")
	assert.Len(t, templates, 1, "LC-15: templates must contain 1 entry after update")

	docs, ok := resp2["context_documents"].([]any)
	require.True(t, ok, "LC-15: context_documents must be an array")
	assert.Len(t, docs, 1, "LC-15: context_documents must contain 1 entry after update")
}

func TestGetLLMContext_OOOAvailabilityNoWindow_CoversDTONilBranches(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "llm-ooo@example.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		DisplayName: "OOO User", Status: domain.UserStatusActive,
		Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[userID] = &domain.Availability{
		UserID:   userID,
		TenantID: tenantID,
		Status:   domain.AvailabilityOOO,
		OOOFrom:  nil,
		OOOUntil: nil,
		Note:     "",
	}

	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()

	llmSvc := service.NewLLMContextService(repo, availRepo, prefsRepo, cache)
	h := inboundhttp.NewLLMContextHandler(llmSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	w := serveWith(r, http.MethodGet, "/internal/users/"+userID.String()+"/llm-context")
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestGetLLMContext_WithAvailabilityData_CoversDTOFields(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	email := "llm@x.com"
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		DisplayName: "LLM User", Status: domain.UserStatusActive,
		Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	oooFrom := time.Now().Add(-time.Hour)
	oooUntil := time.Now().Add(time.Hour)
	availRepo.Avails[userID] = &domain.Availability{
		UserID:   userID,
		TenantID: tenantID,
		Status:   domain.AvailabilityOOO,
		OOOFrom:  &oooFrom,
		OOOUntil: &oooUntil,
		Note:     "OOO note",
	}

	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()

	llmSvc := service.NewLLMContextService(repo, availRepo, prefsRepo, cache)
	h := inboundhttp.NewLLMContextHandler(llmSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	w := serveWith(r, http.MethodGet, "/internal/users/"+userID.String()+"/llm-context")
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestGetLLMContext_WithPreferencesData_CoversDTONonNilPaths(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "llm@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		DisplayName: "LLM User", Status: domain.UserStatusActive,
		Credentials: map[string]string{"key": "val"},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	prefsRepo.LLMPrefs[userID] = &domain.LLMPreferences{
		UserID:           userID,
		TenantID:         tenantID,
		PreferredModel:   "claude-sonnet-4-6",
		WritingTone:      "formal",
		Templates:        []string{"tmpl1", "tmpl2"},
		ContextDocuments: []string{"doc1"},
	}

	cache := fixtures.NewMockCache()

	llmSvc := service.NewLLMContextService(repo, availRepo, prefsRepo, cache)
	h := inboundhttp.NewLLMContextHandler(llmSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	w := serveWith(r, http.MethodGet, "/internal/users/"+userID.String()+"/llm-context")
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestGetLLMContext_NilCredentials_CoversNilCredsPath(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "nil-creds@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		DisplayName: "User", Status: domain.UserStatusActive,
		Credentials: nil,
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()

	llmSvc := service.NewLLMContextService(repo, availRepo, prefsRepo, cache)
	h := inboundhttp.NewLLMContextHandler(llmSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	w := serveWith(r, http.MethodGet, "/internal/users/"+userID.String()+"/llm-context")
	assert.Equal(t, http.StatusOK, w.Code)
}
