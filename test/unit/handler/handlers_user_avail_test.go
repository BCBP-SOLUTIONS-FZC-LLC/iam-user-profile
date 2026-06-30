// Package handler_test — comprehensive HTTP handler tests for UserHandler,
// AvailabilityHandler, LLMContextHandler, and standalone Swagger handlers.
// Tests exercise real service instances wired with fake in-memory repositories.
//
// NOTE: nopLogger, fakeUserRepo, newFakeUserRepo, and their methods are declared
// in handlers_prefs_sig_internal_test.go (same package). Do not redeclare them
// here. SwaggerInitializerHandler_NoCacheHeader and SwaggerThemeHandler_NoCacheHeader
// are declared in handlers_asyncapi_test.go and are also omitted from this file.
package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// init calls RegisterValidators so the custom "phone" binding tag is wired up
// before any test drives PatchUser through bindJSONStrict.
func init() {
	inboundhttp.RegisterValidators()
}

// ── nopLogger ─────────────────────────────────────────────────────────────────

type nopLogger struct{}

func (nopLogger) Warn(msg string, fields map[string]any)  {}
func (nopLogger) Error(msg string, fields map[string]any) {}

// ── fakeUserRepo ──────────────────────────────────────────────────────────────

type fakeUserRepo struct {
	users   map[uuid.UUID]*domain.User
	findErr error
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
}

func (r *fakeUserRepo) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	if r.findErr != nil {
		return nil, r.findErr
	}
	if u, ok := r.users[userID]; ok {
		return u, nil
	}
	return nil, domain.NewError(domain.ErrUserNotFound, "not found")
}

func (r *fakeUserRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, ids []uuid.UUID) ([]*domain.User, error) {
	if r.findErr != nil {
		return nil, r.findErr
	}
	out := make([]*domain.User, 0, len(ids))
	for _, id := range ids {
		if u, ok := r.users[id]; ok {
			out = append(out, u)
		}
	}
	return out, nil
}

func (r *fakeUserRepo) Upsert(_ context.Context, u *domain.User) error {
	r.users[u.ID] = u
	return nil
}

func (r *fakeUserRepo) Update(_ context.Context, u *domain.User, _ *int64) error {
	r.users[u.ID] = u
	return nil
}

func (r *fakeUserRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}

func (r *fakeUserRepo) SoftDelete(_ context.Context, _, userID uuid.UUID) error {
	delete(r.users, userID)
	return nil
}

// ── service factories ─────────────────────────────────────────────────────────

func newTestUserSvc(userRepo *fakeUserRepo) *service.UserService {
	return service.NewUserService(
		userRepo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(),
		&fixtures.FakeTxRunner{},
	)
}

func newTestAvailSvc(userRepo *fakeUserRepo) *service.AvailabilityService {
	return service.NewAvailabilityService(
		fixtures.NewFakeAvailabilityRepo(),
		userRepo,
		fixtures.NewMockCache(),
		&fixtures.FakeTxRunner{},
	)
}

func newTestLLMCtxSvc(userRepo *fakeUserRepo) *service.LLMContextService {
	return service.NewLLMContextService(
		userRepo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(),
	)
}

// ── router helpers ────────────────────────────────────────────────────────────

// makeUserRouter wires a UserHandler onto a test router using the provided repo.
func makeUserRouter(userRepo *fakeUserRepo) (*gin.Engine, *inboundhttp.UserHandler) {
	userSvc := newTestUserSvc(userRepo)
	availSvc := newTestAvailSvc(userRepo)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})
	r := gin.New()
	return r, h
}

// makeAvailRouter wires an AvailabilityHandler onto a test router.
func makeAvailRouter(userRepo *fakeUserRepo) (*gin.Engine, *inboundhttp.AvailabilityHandler) {
	availSvc := newTestAvailSvc(userRepo)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})
	r := gin.New()
	return r, h
}

// makeLLMCtxRouter wires an LLMContextHandler onto a test router.
func makeLLMCtxRouter(userRepo *fakeUserRepo) (*gin.Engine, *inboundhttp.LLMContextHandler) {
	llmSvc := newTestLLMCtxSvc(userRepo)
	h := inboundhttp.NewLLMContextHandler(llmSvc, nopLogger{})
	r := gin.New()
	return r, h
}

// jsonBody encodes v as a JSON body reader (panics on marshal error — test helper only).
func jsonBody(v any) *bytes.Buffer {
	b, err := json.Marshal(v)
	if err != nil {
		panic("jsonBody: " + err.Error())
	}
	return bytes.NewBuffer(b)
}

// doRequest fires req against the router and returns the recorder.
func doRequest(r *gin.Engine, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// ── UserHandler.GetUser ───────────────────────────────────────────────────────

// HDL-UA-01: GetUser — existing user returns 200 with profile fields.
func TestGetUser_ExistingUser_Returns200(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeUserRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/users/:id", h.GetUser)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+userID.String(), nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, userID.String(), body["id"])
	assert.Equal(t, tenantID.String(), body["tenant_id"])
}

// HDL-UA-02: GetUser — invalid UUID path param returns 400.
func TestGetUser_InvalidUUID_Returns400(t *testing.T) {
	repo := newFakeUserRepo()
	r, h := makeUserRouter(repo)
	r.Use(withRC(uuid.New(), uuid.New(), "tenant_user"))
	r.GET("/users/:id", h.GetUser)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/not-a-uuid", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "invalid_id", body["code"])
}

// HDL-UA-03: GetUser — user not found returns 404.
// Uses a caller ID different from targetID so the self-provision path is skipped.
func TestGetUser_NotFound_Returns404(t *testing.T) {
	tenantID, callerID := uuid.New(), uuid.New()
	targetID := uuid.New() // different from caller — skips self-provision
	repo := newFakeUserRepo()

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.GET("/users/:id", h.GetUser)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+targetID.String(), nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "user_not_found", body["code"])
}

// HDL-UA-04: GetUser — self-provision path: caller requests their own profile
// which doesn't exist yet. EnsureSelfProvisioned creates it; handler returns 200.
func TestGetUser_SelfProvision_Returns200(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	// No entry for userID — triggers self-provision.

	r, h := makeUserRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/users/:id", h.GetUser)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+userID.String(), nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, userID.String(), body["id"])
	// Provisioned user is marked provisional.
	assert.Equal(t, true, body["provisional"])
}

// HDL-UA-05: GetUser — caller requests another user's existing profile — returns 200.
func TestGetUser_OtherUser_Returns200(t *testing.T) {
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[targetID] = fixtures.NewUser(tenantID, targetID)

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.GET("/users/:id", h.GetUser)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+targetID.String(), nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, targetID.String(), body["id"])
}

// HDL-UA-06: GetUser — missing RequestContext (no middleware) returns 401.
func TestGetUser_NoRC_Returns401(t *testing.T) {
	repo := newFakeUserRepo()
	userSvc := newTestUserSvc(repo)
	availSvc := newTestAvailSvc(repo)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	// Intentionally no withRC middleware.
	r.GET("/users/:id", h.GetUser)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+uuid.New().String(), nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "missing_context", body["code"])
}

// ── UserHandler.BatchGetUsers ─────────────────────────────────────────────────

// HDL-UA-07: BatchGetUsers — all IDs found returns 200 with users array.
func TestBatchGetUsers_AllFound_Returns200(t *testing.T) {
	tenantID, callerID := uuid.New(), uuid.New()
	id1, id2 := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[id1] = fixtures.NewUser(tenantID, id1)
	repo.users[id2] = fixtures.NewUser(tenantID, id2)

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	body := jsonBody(map[string]any{"ids": []string{id1.String(), id2.String()}})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/users/batch", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	users, ok := resp["users"].([]any)
	require.True(t, ok, "expected users array")
	assert.Len(t, users, 2)
	assert.Equal(t, float64(2), resp["pagination"].(map[string]any)["total"])
}

// HDL-UA-08: BatchGetUsers — some IDs not found returns 200 with missing array.
func TestBatchGetUsers_SomeMissing_Returns200WithMissing(t *testing.T) {
	tenantID, callerID := uuid.New(), uuid.New()
	id1, missing := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[id1] = fixtures.NewUser(tenantID, id1)

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	body := jsonBody(map[string]any{"ids": []string{id1.String(), missing.String()}})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/users/batch", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	users := resp["users"].([]any)
	assert.Len(t, users, 1)
	missingArr := resp["missing"].([]any)
	assert.Len(t, missingArr, 1)
}

// HDL-UA-09: BatchGetUsers — invalid (non-JSON) request body returns 400.
func TestBatchGetUsers_InvalidBody_Returns400(t *testing.T) {
	tenantID, callerID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/users/batch", bytes.NewBufferString(`{broken`))
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "invalid_request", body["code"])
}

// HDL-UA-10: BatchGetUsers — empty IDs array returns 400.
// The binding tag `required,min=1` on BatchRequest.IDs causes bindJSONStrict to
// reject the request before the handler's own empty-check runs, so the response
// code is "invalid_request" (from the binding layer), not "empty_batch".
func TestBatchGetUsers_EmptyIDs_Returns400(t *testing.T) {
	tenantID, callerID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	body := jsonBody(map[string]any{"ids": []string{}})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/users/batch", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	// Binding tag min=1 fires before handler code, so code is "invalid_request".
	assert.Equal(t, "invalid_request", resp["code"])
}

// HDL-UA-11: BatchGetUsers — more than 200 IDs returns 400.
// The binding tag `max=200` on BatchRequest.IDs causes bindJSONStrict to reject
// before the handler's own size-check, so code is "invalid_request".
func TestBatchGetUsers_TooManyIDs_Returns400(t *testing.T) {
	tenantID, callerID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	ids := make([]string, 201)
	for i := range ids {
		ids[i] = uuid.New().String()
	}
	body := jsonBody(map[string]any{"ids": ids})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/users/batch", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	// Binding tag max=200 fires before handler code.
	assert.Equal(t, "invalid_request", resp["code"])
}

// HDL-UA-12: BatchGetUsers — rate-limit headers are present on a successful response.
func TestBatchGetUsers_RateLimitHeadersPresent(t *testing.T) {
	tenantID, callerID := uuid.New(), uuid.New()
	id1 := uuid.New()
	repo := newFakeUserRepo()
	repo.users[id1] = fixtures.NewUser(tenantID, id1)

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	body := jsonBody(map[string]any{"ids": []string{id1.String()}})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/users/batch", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.NotEmpty(t, w.Header().Get("X-RateLimit-Limit"))
	assert.NotEmpty(t, w.Header().Get("X-RateLimit-Remaining"))
	assert.NotEmpty(t, w.Header().Get("X-RateLimit-Reset"))
}

// HDL-UA-13: BatchGetUsers — unknown JSON field returns 400 (strict decoder).
func TestBatchGetUsers_UnknownField_Returns400(t *testing.T) {
	tenantID, callerID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	// bindJSONStrict rejects unknown fields.
	body := bytes.NewBufferString(`{"ids":["` + uuid.New().String() + `"],"unknown_key":"value"}`)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/users/batch", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "invalid_request", resp["code"])
}

// ── UserHandler.PatchUser ─────────────────────────────────────────────────────

// HDL-UA-14: PatchUser — valid display_name update returns 200 with updated user.
func TestPatchUser_ValidUpdate_Returns200(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeUserRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	newName := "Updated Name"
	body := jsonBody(map[string]any{"display_name": newName})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/users/"+userID.String(), body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, newName, resp["display_name"])
}

// HDL-UA-15: PatchUser — invalid UUID path param returns 400.
func TestPatchUser_InvalidUUID_Returns400(t *testing.T) {
	repo := newFakeUserRepo()
	r, h := makeUserRouter(repo)
	r.Use(withRC(uuid.New(), uuid.New(), "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := jsonBody(map[string]any{"display_name": "Alice"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/users/not-a-uuid", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "invalid_id", resp["code"])
}

// HDL-UA-16: PatchUser — display_name with control characters returns 422.
func TestPatchUser_InvalidDisplayName_Returns422(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeUserRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	// Control character in name — fails ValidateDisplayName.
	invalidName := "Name\x01WithControl"
	body := jsonBody(map[string]any{"display_name": invalidName})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/users/"+userID.String(), body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "validation_failed", resp["code"])
}

// HDL-UA-17: PatchUser — updating another user's profile without admin role returns 403.
func TestPatchUser_OtherUserWithoutAdmin_Returns403(t *testing.T) {
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[targetID] = fixtures.NewUser(tenantID, targetID)

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user")) // not admin, not iam-system
	r.PATCH("/users/:id", h.PatchUser)

	body := jsonBody(map[string]any{"display_name": "Hacked"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/users/"+targetID.String(), body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
	var resp map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "insufficient_permissions", resp["code"])
}

// HDL-UA-18: PatchUser — updating another user's profile WITH admin role succeeds.
func TestPatchUser_OtherUserWithAdmin_Returns200(t *testing.T) {
	tenantID, adminID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[targetID] = fixtures.NewUser(tenantID, targetID)

	r, h := makeUserRouter(repo)
	r.Use(withRC(adminID, tenantID, "tenant_admin"))
	r.PATCH("/users/:id", h.PatchUser)

	body := jsonBody(map[string]any{"display_name": "Admin Update"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/users/"+targetID.String(), body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "Admin Update", resp["display_name"])
}

// HDL-UA-19: PatchUser — empty patch body (no fields) returns 400 with empty_patch.
func TestPatchUser_EmptyBody_Returns400(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeUserRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := jsonBody(map[string]any{})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/users/"+userID.String(), body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "empty_patch", resp["code"])
}

// HDL-UA-20: PatchUser — invalid timezone returns 422 with validation_failed code.
func TestPatchUser_InvalidTimezone_Returns422(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeUserRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := jsonBody(map[string]any{"timezone": "Not/A/Timezone"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/users/"+userID.String(), body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "validation_failed", resp["code"])
	details, ok := resp["details"].([]any)
	require.True(t, ok, "expected details array")
	assert.NotEmpty(t, details)
}

// HDL-UA-21: PatchUser — invalid locale returns 422 with details.
func TestPatchUser_InvalidLocale_Returns422(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeUserRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := jsonBody(map[string]any{"locale": "!!"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/users/"+userID.String(), body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "validation_failed", resp["code"])
}

// ── AvailabilityHandler.GetAvailability ───────────────────────────────────────

// HDL-UA-22: GetAvailability — existing user returns 200 with availability fields.
func TestGetAvailability_ExistingUser_Returns200(t *testing.T) {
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
	// FakeAvailabilityRepo returns "available" by default.
	assert.Equal(t, "available", body["status"])
}

// HDL-UA-23: GetAvailability — invalid UUID returns 400.
func TestGetAvailability_InvalidUUID_Returns400(t *testing.T) {
	repo := newFakeUserRepo()
	r, h := makeAvailRouter(repo)
	r.Use(withRC(uuid.New(), uuid.New(), "tenant_user"))
	r.GET("/users/:id/availability", h.GetAvailability)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/bad-uuid/availability", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "invalid_id", body["code"])
}

// HDL-UA-24: GetAvailability — missing RequestContext returns 401.
func TestGetAvailability_NoRC_Returns401(t *testing.T) {
	repo := newFakeUserRepo()
	availSvc := newTestAvailSvc(repo)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	// No withRC middleware.
	r.GET("/users/:id/availability", h.GetAvailability)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+uuid.New().String()+"/availability", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// ── AvailabilityHandler.PutAvailability ───────────────────────────────────────

// HDL-UA-25: PutAvailability — set status "available" returns 200.
func TestPutAvailability_Available_Returns200(t *testing.T) {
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

// HDL-UA-26: PutAvailability — set status "ooo" with valid window returns 200.
func TestPutAvailability_OOO_Returns200(t *testing.T) {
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
	assert.Equal(t, "ooo", resp["status"])
}

// HDL-UA-27: PutAvailability — invalid UUID returns 400.
func TestPutAvailability_InvalidUUID_Returns400(t *testing.T) {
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
	var resp map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "invalid_id", resp["code"])
}

// HDL-UA-28: PutAvailability — invalid status value returns 422 validation error.
func TestPutAvailability_InvalidStatus_Returns422(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeAvailRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := jsonBody(map[string]any{"status": "holiday"}) // not a valid status
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+userID.String()+"/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "validation_failed", resp["code"])
}

// HDL-UA-29: PutAvailability — ooo without ooo_from/ooo_until returns 422.
func TestPutAvailability_OOOMissingWindow_Returns422(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeAvailRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	// status is ooo but no ooo_from / ooo_until
	body := jsonBody(map[string]any{"status": "ooo"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+userID.String()+"/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "validation_failed", resp["code"])
}

// HDL-UA-30: PutAvailability — ooo_until before ooo_from returns 422.
func TestPutAvailability_OOOUntilBeforeFrom_Returns422(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeAvailRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	from := time.Now().UTC().Add(7 * 24 * time.Hour)
	until := from.Add(-1 * time.Hour) // until is BEFORE from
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
	assert.Equal(t, "validation_failed", resp["code"])
}

// HDL-UA-31: PutAvailability — non-owner without admin role returns 403.
func TestPutAvailability_NonOwnerWithoutAdmin_Returns403(t *testing.T) {
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[targetID] = fixtures.NewUser(tenantID, targetID)

	r, h := makeAvailRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user")) // not admin, not iam-system
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := jsonBody(map[string]any{"status": "available"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+targetID.String()+"/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
	var resp map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "insufficient_permissions", resp["code"])
}

// ── LLMContextHandler.GetLLMContext ───────────────────────────────────────────

// HDL-UA-32: GetLLMContext — iam-system caller with existing user returns 200.
func TestGetLLMContext_SystemCallerExistingUser_Returns200(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeLLMCtxRouter(repo)
	// The caller must have iam-system role; callerID can be uuid.Nil for system principals.
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+userID.String()+"/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, userID.String(), body["user_id"])
	assert.Equal(t, tenantID.String(), body["tenant_id"])
}

// HDL-UA-33: GetLLMContext — invalid UUID returns 400.
func TestGetLLMContext_InvalidUUID_Returns400(t *testing.T) {
	repo := newFakeUserRepo()
	r, h := makeLLMCtxRouter(repo)
	r.Use(withRC(uuid.Nil, uuid.New(), "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/not-a-uuid/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "invalid_id", body["code"])
}

// HDL-UA-34: GetLLMContext — caller without iam-system role returns 403.
func TestGetLLMContext_NonSystemRole_Returns403(t *testing.T) {
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[targetID] = fixtures.NewUser(tenantID, targetID)

	r, h := makeLLMCtxRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user")) // NOT iam-system
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+targetID.String()+"/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "insufficient_permissions", body["code"])
}

// HDL-UA-35: GetLLMContext — tenant_admin role (not iam-system) returns 403.
func TestGetLLMContext_TenantAdminRole_Returns403(t *testing.T) {
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[targetID] = fixtures.NewUser(tenantID, targetID)

	r, h := makeLLMCtxRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_admin")) // admin but NOT iam-system
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+targetID.String()+"/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// HDL-UA-36: GetLLMContext — user not found returns 404.
func TestGetLLMContext_UserNotFound_Returns404(t *testing.T) {
	tenantID := uuid.New()
	missingID := uuid.New()
	repo := newFakeUserRepo()

	r, h := makeLLMCtxRouter(repo)
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+missingID.String()+"/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "user_not_found", body["code"])
}

// HDL-UA-37: GetLLMContext — missing RequestContext returns 401.
func TestGetLLMContext_NoRC_Returns401(t *testing.T) {
	repo := newFakeUserRepo()
	llmSvc := newTestLLMCtxSvc(repo)
	h := inboundhttp.NewLLMContextHandler(llmSvc, nopLogger{})

	r := gin.New()
	// No withRC middleware.
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+uuid.New().String()+"/llm-context", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// HDL-UA-38: GetLLMContext — response body contains expected LLM context fields.
func TestGetLLMContext_ResponseShape(t *testing.T) {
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
	// Verify shape — all expected top-level keys must be present.
	for _, key := range []string{"user_id", "tenant_id", "display_name", "job_title",
		"timezone", "locale", "availability_status", "templates", "context_documents"} {
		assert.Contains(t, body, key, "expected key %q in LLM context response", key)
	}
	assert.Equal(t, "Context User", body["display_name"])
	assert.Equal(t, "Data Scientist", body["job_title"])
}

// ── SwaggerInitializerHandler ─────────────────────────────────────────────────

// HDL-UA-39: SwaggerInitializerHandler — returns 200 with JavaScript content-type
// and the KeepModelTogglePlugin body.
func TestSwaggerInitializerHandler_Returns200WithJS(t *testing.T) {
	r := gin.New()
	r.GET("/swagger-initializer.js", inboundhttp.SwaggerInitializerHandler)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/swagger-initializer.js", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	ct := w.Header().Get("Content-Type")
	assert.True(t, strings.HasPrefix(ct, "application/javascript"),
		"expected application/javascript content-type, got %q", ct)
	body := w.Body.String()
	assert.Contains(t, body, "SwaggerUIBundle", "response body should contain SwaggerUIBundle call")
	assert.Contains(t, body, "window.onload", "response body should contain window.onload")
}

// ── SwaggerThemeHandler ───────────────────────────────────────────────────────

// HDL-UA-40: SwaggerThemeHandler — returns 200 with CSS content-type and brand colours.
func TestSwaggerThemeHandler_Returns200WithCSS(t *testing.T) {
	r := gin.New()
	r.GET("/swagger-theme.css", inboundhttp.SwaggerThemeHandler)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/swagger-theme.css", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	ct := w.Header().Get("Content-Type")
	assert.True(t, strings.HasPrefix(ct, "text/css"),
		"expected text/css content-type, got %q", ct)
	body := w.Body.String()
	assert.Contains(t, body, "swagger-ui", "response body should contain swagger-ui CSS rules")
}

// ── perUserLimiter / rate-limit tests ─────────────────────────────────────────

// HDL-UA-41: Repeated batch requests from the same user exhaust the burst bucket
// and eventually trigger a 429. Drives the real perUserLimiter inside UserHandler.
func TestBatchGetUsers_BurstExhausted_Returns429(t *testing.T) {
	tenantID, callerID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	id1 := uuid.New()
	repo.users[id1] = fixtures.NewUser(tenantID, id1)

	userSvc := newTestUserSvc(repo)
	availSvc := newTestAvailSvc(repo)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	bodyBytes, _ := json.Marshal(map[string]any{"ids": []string{id1.String()}})
	reqFn := func() *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
			"/users/batch", bytes.NewReader(bodyBytes))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// batchRateBurst is 5. Fire well beyond burst+rate to exhaust tokens.
	// The first few succeed; eventually we must see a 429.
	got429 := false
	for i := 0; i < 50; i++ {
		w := reqFn()
		if w.Code == http.StatusTooManyRequests {
			got429 = true
			var resp map[string]string
			require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
			assert.Equal(t, "rate_limited", resp["code"])
			break
		}
	}
	assert.True(t, got429, "expected at least one 429 after exhausting burst allowance")
}

// HDL-UA-42: StartRateLimiterSweep starts without panic; cancelling the context stops it.
func TestUserHandler_StartRateLimiterSweep_NoError(t *testing.T) {
	repo := newFakeUserRepo()
	userSvc := newTestUserSvc(repo)
	availSvc := newTestAvailSvc(repo)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	ctx, cancel := context.WithCancel(context.Background())
	// Must not panic.
	h.StartRateLimiterSweep(ctx)
	// Cancel the context to stop the background goroutine.
	cancel()
	// Give the goroutine a moment to notice cancellation; test does not block.
	time.Sleep(10 * time.Millisecond)
}

// ── requestctx role helper coverage ──────────────────────────────────────────

// HDL-UA-43: HasRole is case-sensitive — "IAM-SYSTEM" does not match "iam-system".
func TestRequestContext_HasRole_CaseSensitive(t *testing.T) {
	rc := &requestctx.RequestContext{Roles: []string{"IAM-SYSTEM"}}
	assert.False(t, rc.HasRole("iam-system"), "HasRole must be case-sensitive")
	assert.True(t, rc.HasRole("IAM-SYSTEM"), "HasRole must match exact case")
}

// HDL-UA-44: Multiple roles — first match wins; non-matching roles don't interfere.
func TestRequestContext_HasRole_MultipleRoles(t *testing.T) {
	rc := &requestctx.RequestContext{Roles: []string{"tenant_user", "iam-system", "tenant_admin"}}
	assert.True(t, rc.HasRole("iam-system"))
	assert.True(t, rc.HasRole("tenant_admin"))
	assert.False(t, rc.HasRole("super_admin"))
}

// HDL-UA-45: PutAvailability — iam-system caller can update another user's availability.
func TestPutAvailability_IamSystemCallerCanUpdateOther(t *testing.T) {
	tenantID, targetID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[targetID] = fixtures.NewUser(tenantID, targetID)

	r, h := makeAvailRouter(repo)
	// iam-system principal (UserID = uuid.Nil) setting availability for targetID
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

// HDL-UA-46: GetUser — deleted user is not found (service layer converts to ErrUserNotFound).
func TestGetUser_DeletedUser_Returns404(t *testing.T) {
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	deleted := fixtures.NewUser(tenantID, targetID)
	deleted.Status = domain.UserStatusDeleted
	repo.users[targetID] = deleted

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.GET("/users/:id", h.GetUser)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+targetID.String(), nil)
	w := doRequest(r, req)

	// GetUser in service layer converts deleted status to ErrUserNotFound.
	assert.Equal(t, http.StatusNotFound, w.Code)
	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "user_not_found", body["code"])
}
