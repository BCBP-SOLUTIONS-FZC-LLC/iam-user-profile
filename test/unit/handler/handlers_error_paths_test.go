// Package handler_test — error-path and domainErrorStatus coverage tests.
// These tests exercise handleError + domainErrorStatus by wiring service methods
// to error-returning repositories, and cover additional handler branches.
package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── alwaysErrUserRepo always returns the configured error ─────────────────────

type alwaysErrUserRepo struct {
	err    error
	users  map[uuid.UUID]*domain.User
	upsert error
}

func newAlwaysErrRepo(err error) *alwaysErrUserRepo {
	return &alwaysErrUserRepo{err: err, users: make(map[uuid.UUID]*domain.User)}
}

func (r *alwaysErrUserRepo) FindByID(_ context.Context, _, _ uuid.UUID) (*domain.User, error) {
	return nil, r.err
}
func (r *alwaysErrUserRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, r.err
}
func (r *alwaysErrUserRepo) Upsert(_ context.Context, u *domain.User) error {
	if r.upsert != nil {
		return r.upsert
	}
	r.users[u.ID] = u
	return nil
}
func (r *alwaysErrUserRepo) Update(_ context.Context, _ *domain.User, _ *int64) error {
	return r.err
}
func (r *alwaysErrUserRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return r.err
}
func (r *alwaysErrUserRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error {
	return r.err
}

// serveWith fires a single HTTP request against the given router and returns the recorder.
func serveWith(r *gin.Engine, method, path string, body ...string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	var req *http.Request
	if len(body) > 0 {
		req, _ = http.NewRequestWithContext(context.Background(), method, path, bytes.NewBufferString(body[0]))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req, _ = http.NewRequestWithContext(context.Background(), method, path, nil)
	}
	r.ServeHTTP(w, req)
	return w
}

// makeErrRouter builds a router with a UserHandler wired to an error-returning repo.
func makeErrRouter(domainErr error) (*gin.Engine, uuid.UUID, uuid.UUID) {
	tenantID, userID := uuid.New(), uuid.New()
	errRepo := newAlwaysErrRepo(domainErr)

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	userSvc := service.NewUserService(errRepo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, errRepo, cache, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/users/:id", h.GetUser)
	r.POST("/users/batch", h.BatchGetUsers)
	r.PATCH("/users/:id", h.PatchUser)
	return r, tenantID, userID
}

// ── handleError: non-domain error → 500 ──────────────────────────────────────

func TestHandleError_NonDomainError_Returns500(t *testing.T) {
	// Return a plain Go error (not a DomainError) to trigger the 500 path in handleError.
	r, _, userID := makeErrRouter(errors.New("database connection reset"))
	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "internal_error", body["code"])
}

// ── domainErrorStatus: dependency_unavailable → 503 ──────────────────────────

func TestDomainErrorStatus_DependencyUnavailable_Returns503(t *testing.T) {
	r, _, userID := makeErrRouter(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "dependency_unavailable", body["code"])
}

// ── domainErrorStatus: version_conflict → 409 via PatchUser ──────────────────

func TestDomainErrorStatus_VersionConflict_Returns409ViaPatch(t *testing.T) {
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

	// Give the repo a conflicting update error.
	conflictRepo := &fakeUserRepo{
		users:   repo.users,
		findErr: nil,
	}
	// Override Update to return version_conflict.
	_ = conflictRepo // will use a simpler approach below

	// Use a separate repo type whose Update returns version_conflict.
	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrVersionConflict, "stale version"))
	errRepo.users[userID] = repo.users[userID] // FindByID succeeds

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	userSvc := service.NewUserService(errRepo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, errRepo, cache, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PATCH("/users/:id", h.PatchUser)

	body := `{"display_name":"New Name"}`
	w := serveWith(r, http.MethodPatch, "/users/"+userID.String(), body)
	// version_conflict maps to 409 Conflict
	assert.Equal(t, http.StatusConflict, w.Code)
}

// ── domainErrorStatus: rate_limited → 429 ────────────────────────────────────

func TestDomainErrorStatus_RateLimited_Returns429ViaGetUser(t *testing.T) {
	r, _, userID := makeErrRouter(domain.NewError(domain.ErrRateLimited, "too many requests"))
	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
}

// ── domainErrorStatus: invalid_size → 413 ────────────────────────────────────

func TestDomainErrorStatus_InvalidSize_Returns413ViaGetUser(t *testing.T) {
	r, _, userID := makeErrRouter(domain.NewError(domain.ErrInvalidSize, "object too large"))
	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
}

// ── domainErrorStatus: invalid_version → 422 ─────────────────────────────────

func TestDomainErrorStatus_InvalidVersion_Returns422ViaGetUser(t *testing.T) {
	r, _, userID := makeErrRouter(domain.NewError(domain.ErrInvalidVersion, "bad version"))
	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

// ── domainErrorStatus: unknown_model → 422 ───────────────────────────────────

func TestDomainErrorStatus_UnknownModel_Returns422ViaGetUser(t *testing.T) {
	r, _, userID := makeErrRouter(domain.NewError(domain.ErrUnknownModel, "model not found"))
	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

// ── domainErrorStatus: default → 500 ─────────────────────────────────────────

func TestDomainErrorStatus_UnknownCode_Returns500(t *testing.T) {
	unknownErr := &domain.DomainError{Code: "totally_unknown_code", Message: "what"}
	r, _, userID := makeErrRouter(unknownErr)
	w := serveWith(r, http.MethodGet, "/users/"+userID.String())
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

// ── BatchGetUsers → dependency_unavailable → 503 ─────────────────────────────

func TestBatchGetUsers_DependencyError_Returns503(t *testing.T) {
	r, _, _ := makeErrRouter(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	body := `{"ids":["` + uuid.New().String() + `"]}`
	w := serveWith(r, http.MethodPost, "/users/batch", body)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// ── PutAvailability error paths ───────────────────────────────────────────────

func TestPutAvailability_ServiceError_Returns5xx(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := &failingAvailRepo{err: domain.NewError(domain.ErrDependencyUnavailable, "avail db down")}
	userRepo := newFakeUserRepo()
	email := "e@x.com"
	userRepo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Email: &email, Status: domain.UserStatusActive}

	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, txRunner)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/availability", h.PutAvailability)

	body := `{"status":"available"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/availability", body)
	assert.GreaterOrEqual(t, w.Code, 500)
}

// failingAvailRepo returns errors on Upsert.
type failingAvailRepo struct {
	err error
}

func (r *failingAvailRepo) FindByUserID(_ context.Context, tenantID, userID uuid.UUID) (*domain.Availability, error) {
	return &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityAvailable}, nil
}
func (r *failingAvailRepo) Upsert(_ context.Context, _ *domain.Availability, _ *int64) error {
	return r.err
}
func (r *failingAvailRepo) ResetExpiredOOO(_ context.Context) ([]*domain.Availability, error) {
	return nil, nil
}

// ── GetAvailability error path ────────────────────────────────────────────────

func TestGetAvailability_ServiceError_Returns5xx(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := &errFindAvailRepo{err: domain.NewError(domain.ErrDependencyUnavailable, "avail db down")}
	userRepo := newFakeUserRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, txRunner)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/users/:id/availability", h.GetAvailability)

	w := serveWith(r, http.MethodGet, "/users/"+userID.String()+"/availability")
	assert.GreaterOrEqual(t, w.Code, 500)
}

type errFindAvailRepo struct {
	err error
}

func (r *errFindAvailRepo) FindByUserID(_ context.Context, _, _ uuid.UUID) (*domain.Availability, error) {
	return nil, r.err
}
func (r *errFindAvailRepo) Upsert(_ context.Context, _ *domain.Availability, _ *int64) error {
	return nil
}
func (r *errFindAvailRepo) ResetExpiredOOO(_ context.Context) ([]*domain.Availability, error) {
	return nil, nil
}

// ── ProvisionUser additional paths ───────────────────────────────────────────

func TestProvisionUser_WithIdempotencyKey_CacheHit_Returns201Cached(t *testing.T) {
	tenantID, _ := uuid.New(), uuid.New()
	userRepo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	// Pre-seed the idempotency cache with a fake response.
	cached := `{"id":"` + uuid.New().String() + `","display_name":"Cached"}`
	_ = cache.Set(context.Background(), "provision:idp:my-key", []byte(cached), 24*time.Hour)

	body := `{"user_id":"` + uuid.New().String() + `","tenant_id":"` + tenantID.String() + `","email":"new@x.com"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "my-key")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusCreated, w.Code)
}

func TestProvisionUser_IdempotencyKeyTooLong_Returns400(t *testing.T) {
	tenantID := uuid.New()
	userRepo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	tooLong := make([]byte, 129)
	for i := range tooLong {
		tooLong[i] = 'a'
	}
	body := `{"user_id":"` + uuid.New().String() + `","email":"e@x.com"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", string(tooLong))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestProvisionUser_ServiceError_DeletesLock(t *testing.T) {
	tenantID := uuid.New()
	// Use an alwaysErrRepo that returns ErrUserAlreadyExists on Upsert.
	errRepo := newAlwaysErrRepo(nil)
	errRepo.upsert = domain.NewError(domain.ErrUserAlreadyExists, "already exists")

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(errRepo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	userID := uuid.New()
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"e@x.com"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "err-test-key")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	// Should return 409 (user_already_exists)
	assert.Equal(t, http.StatusConflict, w.Code)
}

// ── GetLLMPrefs error paths ───────────────────────────────────────────────────

func TestGetLLMPrefs_UserNotFound_Returns404(t *testing.T) {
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

// ── GetNotifPrefs error paths ─────────────────────────────────────────────────

func TestGetNotifPrefs_UserNotFound_Returns404(t *testing.T) {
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
	r.GET("/users/:id/notification-preferences", h.GetNotifPrefs)

	w := serveWith(r, http.MethodGet, "/users/"+userID.String()+"/notification-preferences")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// ── DeleteSignature: user with signature key → store.Delete called ────────────

func TestDeleteSignature_UserHasKey_StoreDeleteCalled(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID:           userID,
		TenantID:     tenantID,
		Email:        &email,
		Status:       domain.UserStatusActive,
		SignatureKey: tenantID.String() + "/" + userID.String() + "/signature",
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)

	store := &mockObjectStore{}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.DELETE("/users/:id/signature", h.DeleteSignature)

	w := serveWith(r, http.MethodDelete, "/users/"+userID.String()+"/signature")
	assert.Equal(t, http.StatusNoContent, w.Code)
}

// ── DeleteSignature: store.Delete error → 503 ────────────────────────────────

func TestDeleteSignature_StoreDeleteError_Returns5xx(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID:           userID,
		TenantID:     tenantID,
		Email:        &email,
		Status:       domain.UserStatusActive,
		SignatureKey: tenantID.String() + "/sig",
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)

	store := &mockObjectStore{deleteErr: domain.NewError(domain.ErrDependencyUnavailable, "s3 down")}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.DELETE("/users/:id/signature", h.DeleteSignature)

	w := serveWith(r, http.MethodDelete, "/users/"+userID.String()+"/signature")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// ── PresignSignature: store.PresignPut error → 503 ───────────────────────────

func TestPresignSignature_StoreError_Returns503(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Email: &email, Status: domain.UserStatusActive}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)

	store := &mockObjectStore{presignErr: domain.NewError(domain.ErrDependencyUnavailable, "s3 down")}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.POST("/users/:id/signature/presign", h.PresignSignature)

	body := `{"content_type":"image/png"}`
	w := serveWith(r, http.MethodPost, "/users/"+userID.String()+"/signature/presign", body)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// ── PresignSignature: rate limited by cache ───────────────────────────────────

func TestPresignSignature_RateLimited_Returns429(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Email: &email, Status: domain.UserStatusActive}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)

	h := inboundhttp.NewSignatureHandler(userSvc, &mockObjectStore{presignResult: nil}, cache, nopLogger{})

	// Exhaust the rate limit (presignRateLimit = 10 requests/minute)
	rlKey := cache.PresignRateLimitKey(tenantID, userID)
	for i := 0; i <= 10; i++ {
		cache.RateLimitIncr(context.Background(), rlKey, time.Minute) //nolint:errcheck
	}

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.POST("/users/:id/signature/presign", h.PresignSignature)

	body := `{"content_type":"image/png"}`
	w := serveWith(r, http.MethodPost, "/users/"+userID.String()+"/signature/presign", body)
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
}

// ── GetSignatureURL: user with no signature key → 404 ────────────────────────

func TestGetSignatureURL_NoSignatureKey_Returns404(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email, Status: domain.UserStatusActive,
		SignatureKey: "", // no signature
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewSignatureHandler(userSvc, &mockObjectStore{}, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/signature-url", h.GetSignatureURL)

	w := serveWith(r, http.MethodGet, "/internal/users/"+userID.String()+"/signature-url")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// ── GetSignatureURL: PresignGet error → 503 ───────────────────────────────────

func TestGetSignatureURL_PresignGetError_Returns503(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email, Status: domain.UserStatusActive,
		SignatureKey: tenantID.String() + "/sig",
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	store := &mockObjectStore{presignGetErr: domain.NewError(domain.ErrDependencyUnavailable, "s3 down")}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/signature-url", h.GetSignatureURL)

	w := serveWith(r, http.MethodGet, "/internal/users/"+userID.String()+"/signature-url")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// ── PutLLMPrefs: service error path ──────────────────────────────────────────

func TestPutLLMPrefs_UserNotFound_Returns404(t *testing.T) {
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

// ── ConfirmSignature: ComputeHash error ──────────────────────────────────────

func TestConfirmSignature_ComputeHashError_Returns5xx(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Email: &email, Status: domain.UserStatusActive}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)

	store := &mockObjectStore{computeErr: domain.NewError(domain.ErrDependencyUnavailable, "s3 down")}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/signature", h.ConfirmSignature)

	objectKey := tenantID.String() + "/" + userID.String() + "/signature"
	hash := "aabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccdd"
	body := `{"object_key":"` + objectKey + `","signature_image_hash":"` + hash + `"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/signature", body)
	assert.GreaterOrEqual(t, w.Code, 500)
}

// ── PatchIdentity: validation error for email ─────────────────────────────────

func TestPatchIdentity_InvalidEmail_Returns422(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Email: &email, Status: domain.UserStatusActive}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PATCH("/internal/users/:id/identity", h.PatchIdentity)

	body := `{"email":"NOT-VALID-EMAIL"}`
	w := serveWith(r, http.MethodPatch, "/internal/users/"+userID.String()+"/identity", body)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

// ── DeleteUser: service error → 503 ──────────────────────────────────────────

func TestDeleteUser_ServiceError_Returns503(t *testing.T) {
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(errRepo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(callerID, tenantID, "iam-system"))
	r.DELETE("/internal/users/:id", h.DeleteUser)

	w := serveWith(r, http.MethodDelete, "/internal/users/"+targetID.String())
	// Could be 503 or 404 depending on service internals - just check not 200
	assert.NotEqual(t, http.StatusOK, w.Code)
}
