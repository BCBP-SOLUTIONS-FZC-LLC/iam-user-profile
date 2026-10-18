// Package handler_test — GET/PATCH /users/{id} and POST /users/batch tests.
package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
)

// ── UserHandler.GetUser ───────────────────────────────────────────────────────

// HDL-UA-01: GetUser — existing user returns 200 with profile fields.
func TestGetUser_ExistingUser_Returns200(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	repo := newFakeUserRepo()
	r, h := makeUserRouter(repo)
	r.Use(withRC(uuid.New(), uuid.New(), "tenant_user"))
	r.GET("/users/:id", h.GetUser)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/not-a-uuid", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "INVALID_ID", body["errorCode"])
}

// HDL-UA-03: GetUser — user not found returns 404.
func TestGetUser_NotFound_Returns404(t *testing.T) {
	t.Parallel()
	tenantID, callerID := uuid.New(), uuid.New()
	targetID := uuid.New()
	repo := newFakeUserRepo()

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.GET("/users/:id", h.GetUser)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+targetID.String(), nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "USER_NOT_FOUND", body["errorCode"])
}

// HDL-UA-04: GetUser — self-provision path.
func TestGetUser_SelfProvision_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()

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
	assert.Equal(t, true, body["provisional"])
}

// HDL-UA-05: GetUser — caller requests another user's existing profile — returns 200.
func TestGetUser_OtherUser_Returns200(t *testing.T) {
	t.Parallel()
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

// HDL-UA-06: GetUser — missing RequestContext returns 401.
func TestGetUser_NoRC_Returns401(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	userSvc := newTestUserSvc(repo)
	availSvc := newTestAvailSvc(repo)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.GET("/users/:id", h.GetUser)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+uuid.New().String(), nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "UNAUTHORIZED", body["errorCode"])
}

// HDL-UA-46: GetUser — soft-deleted user is RETURNED with status:deleted per LLD §5.4.
// Dashboards and audit views reference historical assignees; omitting deleted rows
// would break "Approved by <deleted user>" surfaces. The row comes back with its
// scrubbed fields (display_name="Deleted user", email="deleted+<id>@invalid",
// job_title/credentials/phone null) and status="deleted".
func TestGetUser_DeletedUser_ReturnsScrubbedRow(t *testing.T) {
	t.Parallel()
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

	assert.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "deleted", body["status"])
	assert.Equal(t, targetID.String(), body["id"])
	// Availability is nil for deleted users — user_availability is hard-deleted (LLD §8.7).
	assert.Nil(t, body["availability"])
}

func TestGetUser_NilAvailService_ReturnsUserWithoutAvail(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	email := "avail-nil@example.com"
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)

	h := inboundhttp.NewUserHandler(userSvc, nil, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/users/:id", h.GetUser)

	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestGetUser_NonSelf_AvailServiceError_CoverGetAvailabilityErrPath(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	email := "target@x.com"

	repo := newFakeUserRepo()
	repo.users[targetID] = &domain.User{
		ID: targetID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	errAvail := &errFindAvailRepo{err: domain.NewError(domain.ErrDependencyUnavailable, "avail down")}
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	userSvc := service.NewUserService(repo, errAvail, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(errAvail, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.GET("/users/:id", h.GetUser)

	w := serveWith(r, http.MethodGet, "/users/"+targetID.String())
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestGetUser_NilEmail_CoversDereferenceNilPath(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: nil,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	callerID := uuid.New()
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.GET("/users/:id", h.GetUser)

	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestGetUser_NonSelf_AvailabilityError_Returns5xx(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	email := "target@x.com"

	repo := newFakeUserRepo()
	repo.users[targetID] = &domain.User{
		ID: targetID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	failAvail := &errFindAvailRepo{err: domain.NewError(domain.ErrDependencyUnavailable, "avail down")}
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	userSvc := service.NewUserService(repo, failAvail, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(failAvail, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.GET("/users/:id", h.GetUser)

	w := serveWith(r, http.MethodGet, "/users/"+targetID.String())
	assert.GreaterOrEqual(t, w.Code, 500)
}

// ── UserHandler.BatchGetUsers ─────────────────────────────────────────────────

// HDL-UA-07: BatchGetUsers — all IDs found returns 200 with users array.
func TestBatchGetUsers_AllFound_Returns200(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

// HDL-UA-08b: LLD §5.4(2) — batch response MUST preserve request order so
// positional (index-zip) callers get the correct user per slot.
func TestBatchGetUsers_ResponseOrder_MatchesRequestOrder(t *testing.T) {
	t.Parallel()
	tenantID, callerID := uuid.New(), uuid.New()
	// Seed 4 users, request them in a scrambled order + insert a hole.
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	repo := newFakeUserRepo()
	for i, id := range ids {
		u := fixtures.NewUser(tenantID, id)
		u.DisplayName = fmt.Sprintf("User-%d", i)
		repo.users[id] = u
	}
	missingID := uuid.New()
	// Request in order: [ids[2], missing, ids[0], ids[3], ids[1]]
	requestOrder := []uuid.UUID{ids[2], missingID, ids[0], ids[3], ids[1]}
	strIDs := make([]string, len(requestOrder))
	for i, id := range requestOrder {
		strIDs[i] = id.String()
	}

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.POST("/users:batch", h.BatchGetUsers)

	body := jsonBody(map[string]any{"ids": strIDs})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/users:batch", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	returned := resp["users"].([]any)
	require.Len(t, returned, 4)

	// Expected order (skipping the missingID hole):
	// [User-2, User-0, User-3, User-1]
	expectedDisplay := []string{"User-2", "User-0", "User-3", "User-1"}
	for i, want := range expectedDisplay {
		gotObj := returned[i].(map[string]any)
		assert.Equal(t, want, gotObj["display_name"],
			"slot %d: want %s got %v", i, want, gotObj["display_name"])
	}
	// Missing surfaces the one absent id.
	missingArr := resp["missing"].([]any)
	assert.Len(t, missingArr, 1)
	assert.Equal(t, missingID.String(), missingArr[0])
}

// HDL-UA-09: BatchGetUsers — invalid (non-JSON) request body returns 400.
func TestBatchGetUsers_InvalidBody_Returns400(t *testing.T) {
	t.Parallel()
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
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "VALIDATION_FAILED", body["errorCode"])
}

// HDL-UA-10: BatchGetUsers — empty IDs array returns 400.
func TestBatchGetUsers_EmptyIDs_Returns400(t *testing.T) {
	t.Parallel()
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
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

// HDL-UA-11: BatchGetUsers — more than 200 IDs returns 400.
func TestBatchGetUsers_TooManyIDs_Returns400(t *testing.T) {
	t.Parallel()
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
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

// HDL-UA-12: BatchGetUsers — rate-limit headers are present on a successful response.
func TestBatchGetUsers_RateLimitHeadersPresent(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	tenantID, callerID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	body := bytes.NewBufferString(`{"ids":["` + uuid.New().String() + `"],"unknown_key":"value"}`)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost,
		"/users/batch", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

// HDL-UA-41: Repeated batch requests from the same user exhaust the burst bucket.
func TestBatchGetUsers_BurstExhausted_Returns429(t *testing.T) {
	t.Parallel()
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

	got429 := false
	for i := 0; i < 50; i++ {
		w := reqFn()
		if w.Code == http.StatusTooManyRequests {
			got429 = true
			var resp map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
			assert.Equal(t, "RATE_LIMITED", resp["errorCode"])
			break
		}
	}
	assert.True(t, got429, "expected at least one 429 after exhausting burst allowance")
}

func TestBatchGetUsers_NoRC_Returns401(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.POST("/users/batch", h.BatchGetUsers)

	body := `{"ids":["` + uuid.New().String() + `"]}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/users/batch",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestBatchGetUsers_MalformedJSON_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	w := serveWith(r, http.MethodPost, "/users/batch", `{not valid json`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestBatchGetUsers_ServiceError_Returns503Coverage(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(errRepo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, errRepo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	body := `{"ids":["` + uuid.New().String() + `"]}`
	w := serveWith(r, http.MethodPost, "/users/batch", body)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestBatchGetUsers_ServiceError_Returns503Full(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(errRepo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, errRepo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	targetID := uuid.New()
	body := `{"ids":["` + targetID.String() + `","` + uuid.New().String() + `"]}`
	w := serveWith(r, http.MethodPost, "/users/batch", body)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestBatchGetUsers_DependencyError_Returns503(t *testing.T) {
	t.Parallel()
	r, _, _ := makeErrRouter(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	body := `{"ids":["` + uuid.New().String() + `"]}`
	w := serveWith(r, http.MethodPost, "/users/batch", body)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestBatchGetUsers_SomeFound_ReturnsMissingList(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	missingID := uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	body := `{"ids":["` + userID.String() + `","` + missingID.String() + `"]}`
	w := serveWith(r, http.MethodPost, "/users/batch", body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestBatchGetUsers_ReturnsKnownAndMissingUsers(t *testing.T) {
	t.Parallel()
	tenantID, callerID := uuid.New(), uuid.New()
	knownID := uuid.New()
	email := "k@x.com"
	repo := newFakeUserRepo()
	repo.users[knownID] = &domain.User{
		ID: knownID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	missingID := uuid.New()
	body := `{"ids":["` + knownID.String() + `","` + missingID.String() + `"]}`
	w := serveWith(r, http.MethodPost, "/users/batch", body)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), knownID.String())
	assert.Contains(t, w.Body.String(), missingID.String())
}

// ── UserHandler.PatchUser ─────────────────────────────────────────────────────

// HDL-UA-14: PatchUser — valid display_name update returns 200.
func TestPatchUser_ValidUpdate_Returns200(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "INVALID_ID", resp["errorCode"])
}

// HDL-UA-16: PatchUser — display_name with control characters returns 422.
func TestPatchUser_InvalidDisplayName_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeUserRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	invalidName := "Name\x01WithControl"
	body := jsonBody(map[string]any{"display_name": invalidName})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/users/"+userID.String(), body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

// HDL-UA-17: PatchUser — updating another user's profile without admin role returns 403.
func TestPatchUser_OtherUserWithoutAdmin_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[targetID] = fixtures.NewUser(tenantID, targetID)

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := jsonBody(map[string]any{"display_name": "Hacked"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/users/"+targetID.String(), body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "FORBIDDEN", resp["errorCode"])
}

// HDL-UA-18: PatchUser — updating another user's profile WITH admin role succeeds.
func TestPatchUser_OtherUserWithAdmin_Returns200(t *testing.T) {
	t.Parallel()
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

// HDL-UA-19: PatchUser — empty patch body returns 400 with empty_patch.
func TestPatchUser_EmptyBody_Returns400(t *testing.T) {
	t.Parallel()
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
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "EMPTY_PATCH", resp["errorCode"])
}

// HDL-UA-19b: PatchUser — body containing only expected_version returns 400
// with empty_patch. expected_version is a concurrency-control token, not a
// mutating field, so a request with no other fields set has nothing to write.
func TestPatchUser_OnlyExpectedVersion_Returns400EmptyPatch(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeUserRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := jsonBody(map[string]any{"expected_version": 2})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/users/"+userID.String(), body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	require.Equal(t, http.StatusBadRequest, w.Code,
		"expected_version alone is not a mutating field — must be rejected as empty_patch")
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "EMPTY_PATCH", resp["errorCode"])
}

// HDL-UA-20: PatchUser — invalid timezone returns 422.
func TestPatchUser_InvalidTimezone_Returns422(t *testing.T) {
	t.Parallel()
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
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
	details, ok := resp["validationErrors"].([]any)
	require.True(t, ok, "expected details array")
	assert.NotEmpty(t, details)
}

// HDL-UA-21: PatchUser — invalid locale returns 422 with details.
func TestPatchUser_InvalidLocale_Returns422(t *testing.T) {
	t.Parallel()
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
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

// TC UF-02: PATCH with unknown fields returns 400.
func TestPatchUser_UF02_UnknownField_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	r, h := makeUserRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := `{"display_name":"Alice","employee_join_date":"2024-01-01","department":"Engineering"}`
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/users/"+userID.String(), strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code,
		"UF-02: unknown fields employee_join_date/department must be rejected → 400")
}

func TestPatchUser_NoRC_Returns401Last(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.PATCH("/users/:id", h.PatchUser)

	body := `{"display_name":"Test"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPatch, "/users/"+uuid.New().String(),
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestPatchUser_WithCredentials_ValidatesCredentials_Coverage98(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "creds@example.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := `{"credentials":{"cert_id":"abc123"}}`
	w := serveWith(r, http.MethodPatch, "/users/"+userID.String(), body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPatchUser_EmptyCredentials_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := `{"delete_credentials":["old_key"]}`
	w := serveWith(r, http.MethodPatch, "/users/"+userID.String(), body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPatchUser_DeleteCredentials_ValidatesPath(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{"old_key": "val"},
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := `{"delete_credentials":["old_key"]}`
	w := serveWith(r, http.MethodPatch, "/users/"+userID.String(), body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPatchUser_WithJobTitle_ValidatesJobTitle99(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := `{"job_title":"Senior Engineer"}`
	w := serveWith(r, http.MethodPatch, "/users/"+userID.String(), body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPatchUser_ValidPhone_Passes200(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	email := "e@x.com"
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := `{"phone":"+12125551234"}`
	w := serveWith(r, http.MethodPatch, "/users/"+userID.String(), body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPatchUser_InvalidPhone_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	email := "e@x.com"
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := `{"phone":"abc"}`
	w := serveWith(r, http.MethodPatch, "/users/"+userID.String(), body)
	assert.NotEqual(t, http.StatusOK, w.Code)
}

func TestPatchUser_EmptyPhone_Passes200(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	email := "e@x.com"
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := `{"phone":""}`
	w := serveWith(r, http.MethodPatch, "/users/"+userID.String(), body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPatchUser_WithLocale_ValidatesLocale(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := `{"locale":"fr-FR"}`
	w := serveWith(r, http.MethodPatch, "/users/"+userID.String(), body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPatchUser_WithTimezone_ValidatesTimezone(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := `{"timezone":"America/New_York"}`
	w := serveWith(r, http.MethodPatch, "/users/"+userID.String(), body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPatchUser_DisplayNameOverridden_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := `{"display_name_overridden":true}`
	w := serveWith(r, http.MethodPatch, "/users/"+userID.String(), body)
	assert.Equal(t, http.StatusOK, w.Code)
}

// ── handleError / domainErrorStatus paths via PatchUser/GetUser ───────────────

func TestHandleError_NonDomainError_Returns500(t *testing.T) {
	t.Parallel()
	// A plain Go error (not a domain error) must reach the non-domain branch of
	// handleError → log.Error → 500 internal_error. This covers the else branch
	// that was previously only reachable via raw infrastructure errors.
	r, _, userID := makeErrRouter(errors.New("raw database connection refused"))
	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusInternalServerError, w.Code,
		"plain non-domain errors must return 500 internal_error")
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "INTERNAL_ERROR", body["errorCode"])
}

func TestDomainErrorStatus_DependencyUnavailable_Returns503(t *testing.T) {
	t.Parallel()
	r, _, userID := makeErrRouter(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "DEPENDENCY_UNAVAILABLE", body["errorCode"])
}

func TestDomainErrorStatus_VersionConflict_Returns409ViaPatch(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	email := "u@example.com"
	repo.users[userID] = &domain.User{
		ID:          userID,
		TenantID:    tenantID,
		Email:       &email,
		DisplayName: "Old Name",
		Status:      domain.UserStatusActive,
	}

	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrVersionConflict, "stale version"))
	errRepo.users[userID] = repo.users[userID]

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	userSvc := service.NewUserService(errRepo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, errRepo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := `{"display_name":"New Name"}`
	w := serveWith(r, http.MethodPatch, "/users/"+userID.String(), body)
	assert.Equal(t, http.StatusConflict, w.Code)
}

func TestDomainErrorStatus_RateLimited_Returns429ViaGetUser(t *testing.T) {
	t.Parallel()
	r, _, userID := makeErrRouter(domain.NewError(domain.ErrRateLimited, "too many requests"))
	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
}

func TestDomainErrorStatus_InvalidSize_Returns413ViaGetUser(t *testing.T) {
	t.Parallel()
	r, _, userID := makeErrRouter(domain.NewError(domain.ErrInvalidSize, "object too large"))
	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
}

func TestDomainErrorStatus_InvalidVersion_Returns422ViaGetUser(t *testing.T) {
	t.Parallel()
	r, _, userID := makeErrRouter(domain.NewError(domain.ErrInvalidVersion, "bad version"))
	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

func TestDomainErrorStatus_UnknownModel_Returns422ViaGetUser(t *testing.T) {
	t.Parallel()
	r, _, userID := makeErrRouter(domain.NewError(domain.ErrUnknownModel, "model not found"))
	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

func TestDomainErrorStatus_UnknownCode_Returns500(t *testing.T) {
	t.Parallel()
	unknownErr := &domain.DomainError{Code: "totally_unknown_code", Message: "what"}
	r, _, userID := makeErrRouter(unknownErr)
	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

// ── StartRateLimiterSweep ─────────────────────────────────────────────────────

// HDL-UA-42: StartRateLimiterSweep starts without panic; cancelling the context stops it.
func TestUserHandler_StartRateLimiterSweep_NoError(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	userSvc := newTestUserSvc(repo)
	availSvc := newTestAvailSvc(repo)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	ctx, cancel := context.WithCancel(context.Background())
	stopped := h.StartRateLimiterSweep(ctx)
	cancel()
	<-stopped // wait for goroutine to exit (exercises ctx.Done() branch)
}

// ── BatchGetUsers: rate limit exceeded ───────────────────────────────────────

func TestBatchGetUsers_RateLimit_Exceeded_Returns429(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	email := "e@x.com"
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, repo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.POST("/users/batch", h.BatchGetUsers)

	body := `{"ids":["` + userID.String() + `"]}`
	var lastCode int
	for i := 0; i < 20; i++ {
		w := serveWith(r, http.MethodPost, "/users/batch", body)
		lastCode = w.Code
		if lastCode == http.StatusTooManyRequests {
			break
		}
	}
	assert.Equal(t, http.StatusTooManyRequests, lastCode, "must hit rate limit after burst exhausted")
}
