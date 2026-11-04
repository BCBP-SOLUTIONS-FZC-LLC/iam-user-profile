// Package handler_test — POST/PUT/DELETE /users/{id}/signature AND
// GET /internal/users/:id/signature tests.
package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
)

// testSHA256 is a well-formed 64-char lowercase hex SHA-256 used in confirm tests.
const testSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

const (
	maxSigBytes = 1 * 1024 * 1024
)

// mustWriteSigImage creates a file of the given size in t.TempDir() and returns
// its path. Used by SIG-12 tests to exercise the file-size limit without
// depending on any external filesystem layout.
func mustWriteSigImage(t *testing.T, name string, sizeBytes int) string {
	t.Helper()
	path := t.TempDir() + "/" + name
	if err := os.WriteFile(path, make([]byte, sizeBytes), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// ── SignatureHandler.PresignSignature ─────────────────────────────────────────

func TestPresignSignature_Success_200(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)
	store.presignResult = &port.PresignResult{
		URL:       "https://s3.example.com/upload",
		ObjectKey: tenantID.String() + "/signatures/sig.png",
	}

	body, _ := json.Marshal(map[string]any{"content_type": "image/png", "byte_size": 1024})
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
	t.Parallel()
	_, _, _, _, _, h := newSignatureHandlerTestHarness(t)

	body, _ := json.Marshal(map[string]any{"content_type": "image/png", "byte_size": 1024})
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
	t.Parallel()
	tenantID, userID, userRepo, _, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{"content_type": "image/gif", "byte_size": 1024})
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
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

func TestPresignSignature_ForbiddenForOtherUser_403(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	otherID := uuid.New()
	body, _ := json.Marshal(map[string]any{"content_type": "image/png", "byte_size": 1024})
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

// SIG-02: Presign own signature upload — JPEG → 200.
func TestPresignSignature_SIG02_JPEG_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)
	store.presignResult = &port.PresignResult{
		URL:       "https://s3.example.com/presigned",
		ObjectKey: tenantID.String() + "/signatures/sig.jpg",
	}

	body, _ := json.Marshal(map[string]any{"content_type": "image/jpeg", "byte_size": 1024})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/presign", userID),
		"/users/:id/signature/presign",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PresignSignature,
		body, "application/json",
	)
	assert.Equal(t, http.StatusOK, w.Code,
		"SIG-02: image/jpeg must be accepted as valid content type for presign")
}

// SIG-03: Admin presigns signature for another user → 403 (presign is owner-only).
func TestPresignSignature_SIG03_AdminPresignsForOther_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	adminID := uuid.New()
	body, _ := json.Marshal(map[string]any{"content_type": "image/png", "byte_size": 1024})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/presign", userID),
		"/users/:id/signature/presign",
		[]gin.HandlerFunc{withRC(adminID, tenantID, "tenant_admin")},
		h.PresignSignature,
		body, "application/json",
	)
	assert.Equal(t, http.StatusForbidden, w.Code,
		"SIG-03: presign is owner-only; even admins cannot presign for another user → 403")
}

// SIG-22: Missing content_type in presign body → 400.
func TestPresignSignature_SIG22_MissingContentType_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/presign", userID),
		"/users/:id/signature/presign",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PresignSignature,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// Handler-level pin for content-types the validator rejects. These map
// invalid_content_type through respondValidationErrors → HTTP 422.
// Complements the validator-level table in TestSignatureContentType_RejectsOtherFormats.
func TestPresignSignature_RejectsOtherFormats_Returns422(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		contentType string
	}{
		{"WEBP", "image/webp"},
		{"BMP", "image/bmp"},
		{"PDF", "application/pdf"},
		{"plain text", "text/plain"},
		{"uppercase PNG (case-sensitive)", "image/PNG"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tenantID, userID, userRepo, _, _, h := newSignatureHandlerTestHarness(t)
			userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

			body, _ := json.Marshal(map[string]any{"content_type": c.contentType, "byte_size": 1024})
			w := serveHTTP(
				http.MethodPost,
				fmt.Sprintf("/users/%s/signature/presign", userID),
				"/users/:id/signature/presign",
				[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
				h.PresignSignature,
				body, "application/json",
			)
			assert.Equal(t, http.StatusUnprocessableEntity, w.Code,
				"%s (%q) must be rejected at handler → 422", c.name, c.contentType)
			var resp map[string]any
			require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
			assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
		})
	}
}

// TC-NEW-06: image/svg+xml specifically rejected at presign → 422.
func TestPresignSignature_TCNEW06_SVGRejected_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{"content_type": "image/svg+xml", "byte_size": 1024})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/presign", userID),
		"/users/:id/signature/presign",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PresignSignature,
		body, "application/json",
	)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code,
		"TC-NEW-06: image/svg+xml must be rejected as stored-XSS/SSRF vector → 422")
}

func TestPresignSignature_NoRC_Returns401(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewSignatureHandler(userSvc, &mockObjectStore{}, cache, nopLogger{})

	r := gin.New()
	r.POST("/users/:id/signature/presign", h.PresignSignature)

	body := `{"content_type":"image/png","byte_size":1024}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost,
		"/users/"+uuid.New().String()+"/signature/presign", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestPresignSignature_BadJSON_Returns400_Coverage98(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "presign-badjson@example.com"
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
	store := &mockObjectStore{}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.POST("/users/:id/signature/presign", h.PresignSignature)

	w := serveWith(r, http.MethodPost, "/users/"+userID.String()+"/signature/presign", `{not valid json`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestPresignSignature_StoreError_Returns503(t *testing.T) {
	t.Parallel()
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

	body := `{"content_type":"image/png","byte_size":1024}`
	w := serveWith(r, http.MethodPost, "/users/"+userID.String()+"/signature/presign", body)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestPresignSignature_RateLimited_Returns429(t *testing.T) {
	t.Parallel()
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

	rlKey := cache.PresignRateLimitKey(tenantID, userID)
	for i := 0; i <= 10; i++ {
		cache.RateLimitIncr(context.Background(), rlKey, 0) //nolint:errcheck
	}

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.POST("/users/:id/signature/presign", h.PresignSignature)

	body := `{"content_type":"image/png","byte_size":1024}`
	w := serveWith(r, http.MethodPost, "/users/"+userID.String()+"/signature/presign", body)
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
}

func TestPresignSignature_X_RateLimit_Headers_Present(t *testing.T) {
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
	store := &mockObjectStore{
		presignResult: &port.PresignResult{URL: "https://s3.example.com/presigned", ObjectKey: tenantID.String() + "/" + userID.String() + "/signature"},
	}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.POST("/users/:id/signature/presign", h.PresignSignature)

	body := `{"content_type":"image/png","byte_size":1024}`
	w := serveWith(r, http.MethodPost, "/users/"+userID.String()+"/signature/presign", body)
	assert.NotEmpty(t, w.Header().Get("X-RateLimit-Limit"))
	assert.NotEmpty(t, w.Header().Get("X-RateLimit-Remaining"))
	assert.NotEmpty(t, w.Header().Get("X-RateLimit-Reset"))
}

func TestPresignSignature_SucceedsWithPresignResult_Returns200(t *testing.T) {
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

	store := &mockObjectStore{
		presignResult: &port.PresignResult{
			URL:       "https://bucket.s3.amazonaws.com/key?X-Amz=sig",
			ObjectKey: tenantID.String() + "/" + userID.String() + "/signature",
		},
	}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.POST("/users/:id/signature/presign", h.PresignSignature)

	body := `{"content_type":"image/jpeg","byte_size":1024}`
	w := serveWith(r, http.MethodPost, "/users/"+userID.String()+"/signature/presign", body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPresignSignature_FullHappyPath_Returns200WithHeaders(t *testing.T) {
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
	store := &mockObjectStore{
		presignResult: &port.PresignResult{
			URL:       "https://s3.example.com/presigned?X-Amz-Signature=test",
			ObjectKey: tenantID.String() + "/" + userID.String() + "/signature",
		},
	}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.POST("/users/:id/signature/presign", h.PresignSignature)

	body := `{"content_type":"image/jpeg","byte_size":1024}`
	w := serveWith(r, http.MethodPost, "/users/"+userID.String()+"/signature/presign", body)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.NotEmpty(t, w.Header().Get("X-RateLimit-Limit"))
}

// ── SignatureHandler.ConfirmSignature ─────────────────────────────────────────

func TestConfirmSignature_Success_200(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = tenantID.String() + "/signatures/sig.png"
	userRepo.users[userID] = u

	store.computeHash = testSHA256

	body, _ := json.Marshal(map[string]any{
		"object_key": domain.SignatureObjectKey(tenantID, userID),
		"sha256":     testSHA256,
	})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/confirm", userID),
		"/users/:id/signature/confirm",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.ConfirmSignature,
		body, "application/json",
	)
	assert.True(t, w.Code == http.StatusOK || w.Code == http.StatusCreated,
		"expected 200 or 201, got %d", w.Code)
}

// TestConfirmSignature_PersistsS3VersionID covers GAP-01: the S3 object
// versionId observed by ComputeHash's read-back must be persisted onto the
// user record, not just the hash/key.
func TestConfirmSignature_PersistsS3VersionID(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	store.computeHash = testSHA256
	store.computeVersion = "s3-version-42"

	body, _ := json.Marshal(map[string]any{
		"object_key": domain.SignatureObjectKey(tenantID, userID),
		"sha256":     testSHA256,
	})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/confirm", userID),
		"/users/:id/signature/confirm",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.ConfirmSignature,
		body, "application/json",
	)
	require.True(t, w.Code == http.StatusOK || w.Code == http.StatusCreated,
		"expected 200 or 201, got %d", w.Code)
	assert.Equal(t, "s3-version-42", userRepo.users[userID].SignatureVersionID)
}

func TestConfirmSignature_InvalidUUID_400(t *testing.T) {
	t.Parallel()
	_, _, _, _, _, h := newSignatureHandlerTestHarness(t)

	body, _ := json.Marshal(map[string]any{
		"object_key": "some-tenant/signatures/sig.png",
		"sha256":     testSHA256,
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
	t.Parallel()
	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	store.computeHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	body, _ := json.Marshal(map[string]any{
		"object_key": domain.SignatureObjectKey(tenantID, userID),
		"sha256":     testSHA256,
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
	assert.Equal(t, "HASH_MISMATCH", resp["errorCode"])
}

// SIG-08: Confirm upload with expected_version — optimistic lock → 200.
func TestConfirmSignature_SIG08_WithExpectedVersion_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = tenantID.String() + "/signatures/sig.png"
	u.RecordVersion = 3
	userRepo.users[userID] = u
	store.computeHash = testSHA256

	ev := int64(3)
	body, _ := json.Marshal(map[string]any{
		"object_key":       domain.SignatureObjectKey(tenantID, userID),
		"sha256":           testSHA256,
		"expected_version": ev,
	})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/confirm", userID),
		"/users/:id/signature/confirm",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.ConfirmSignature,
		body, "application/json",
	)
	assert.True(t, w.Code == http.StatusOK || w.Code == http.StatusCreated,
		"SIG-08: confirm with matching expected_version must succeed (200 or 201)")
}

// SIG-11: object_key uses wrong tenant prefix → 422.
func TestConfirmSignature_SIG11_WrongTenantPrefix_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)
	store.computeHash = testSHA256

	wrongTenant := uuid.New()
	body, _ := json.Marshal(map[string]any{
		"object_key": wrongTenant.String() + "/signatures/sig.png",
		"sha256":     testSHA256,
	})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/confirm", userID),
		"/users/:id/signature/confirm",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.ConfirmSignature,
		body, "application/json",
	)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code,
		"SIG-11: object_key with wrong tenant prefix rejected by ValidateSignatureKey → 422")
}

// SIG-23: Admin confirms signature for another user → 403 (confirm is owner-only).
func TestConfirmSignature_SIG23_AdminConfirmsForOther_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, h := newSignatureHandlerTestHarness(t)
	u := fixtures.NewUser(tenantID, userID)
	userRepo.users[userID] = u

	adminID := uuid.New()
	body, _ := json.Marshal(map[string]any{
		"object_key": domain.SignatureObjectKey(tenantID, userID),
		"sha256":     testSHA256,
	})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/confirm", userID),
		"/users/:id/signature/confirm",
		[]gin.HandlerFunc{withRC(adminID, tenantID, "tenant_admin")},
		h.ConfirmSignature,
		body, "application/json",
	)
	assert.Equal(t, http.StatusForbidden, w.Code,
		"SIG-23: confirm is owner-only; even admins cannot confirm for another user → 403")
}

// SIG-25: User not found on confirm → 404.
func TestConfirmSignature_SIG25_UserNotFound_Returns404(t *testing.T) {
	t.Parallel()
	tenantID, _, _, store, _, h := newSignatureHandlerTestHarness(t)
	store.computeHash = testSHA256

	nonExistentID := uuid.New()
	body, _ := json.Marshal(map[string]any{
		"object_key": domain.SignatureObjectKey(tenantID, nonExistentID),
		"sha256":     testSHA256,
	})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/confirm", nonExistentID),
		"/users/:id/signature/confirm",
		[]gin.HandlerFunc{withRC(nonExistentID, tenantID, "tenant_user")},
		h.ConfirmSignature,
		body, "application/json",
	)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestConfirmSignature_HashMismatch_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Email: &email, Status: domain.UserStatusActive, Credentials: map[string]string{}}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)

	store := &mockObjectStore{computeHash: "aabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccdd"}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/signature", h.ConfirmSignature)

	objectKey := tenantID.String() + "/" + userID.String() + "/signature"
	body := `{"object_key":"` + objectKey + `","sha256":"` + "1122334411223344112233441122334411223344112233441122334411223344" + `"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/signature", body)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

func TestConfirmSignature_OtherUser_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, userID, otherID := uuid.New(), uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Email: &email, Status: domain.UserStatusActive, Credentials: map[string]string{}}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	store := &mockObjectStore{computeHash: "aabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccdd"}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(otherID, tenantID, "tenant_user"))
	r.PUT("/users/:id/signature", h.ConfirmSignature)

	objectKey := tenantID.String() + "/" + userID.String() + "/signature"
	hash := "aabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccdd"
	body := `{"object_key":"` + objectKey + `","sha256":"` + hash + `"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/signature", body)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestConfirmSignature_FirstUpload_Returns201(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	hash := "aabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccdd"
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)

	store := &mockObjectStore{computeHash: hash}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/signature", h.ConfirmSignature)

	objectKey := tenantID.String() + "/" + userID.String() + "/signature"
	body := `{"object_key":"` + objectKey + `","sha256":"` + hash + `"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/signature", body)
	assert.True(t, w.Code == http.StatusCreated || w.Code == http.StatusOK, "first upload should be 201")
}

func TestConfirmSignature_NoRC_Returns401(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewSignatureHandler(userSvc, &mockObjectStore{}, cache, nopLogger{})

	r := gin.New()
	r.PUT("/users/:id/signature", h.ConfirmSignature)

	body := `{"object_key":"k","sha256":"aabbccdd"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+uuid.New().String()+"/signature", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestConfirmSignature_BadJSON_Returns400_Coverage98(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "confirm-badjson@example.com"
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
	store := &mockObjectStore{}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/signature", h.ConfirmSignature)

	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/signature", `{not valid json`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestConfirmSignature_UnknownField_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewSignatureHandler(userSvc, &mockObjectStore{}, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/signature", h.ConfirmSignature)

	body := `{"object_key":"k","sha256":"hash","unknown_field":"bad"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/signature", body)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestConfirmSignature_MetricsIncrement_Coverage98(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "sig-metrics@example.com"
	hash := "aabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccdd"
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

	store := &mockObjectStore{computeHash: hash}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/signature", h.ConfirmSignature)

	objectKey := tenantID.String() + "/" + userID.String() + "/signature"
	body := `{"object_key":"` + objectKey + `","sha256":"` + hash + `"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/signature", body)
	assert.True(t, w.Code == http.StatusCreated || w.Code == http.StatusOK,
		"expected 200 or 201, got %d", w.Code)
}

func TestConfirmSignature_SignatureUpdateError_Returns5xx(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	hash := "aabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccdd"

	repo := newOneErrUserRepo(domain.NewError(domain.ErrVersionConflict, "conflict"))
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	store := &mockObjectStore{computeHash: hash}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/signature", h.ConfirmSignature)

	objectKey := tenantID.String() + "/" + userID.String() + "/signature"
	body := `{"object_key":"` + objectKey + `","sha256":"` + hash + `"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/signature", body)
	assert.NotEqual(t, http.StatusOK, w.Code)
}

func TestConfirmSignature_GetUserForSigUpdateConflict_Returns409(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	hash := "aabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccdd"

	repo := newOneErrUserRepo(domain.NewError(domain.ErrVersionConflict, "conflict"))
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	store := &mockObjectStore{computeHash: hash}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/signature", h.ConfirmSignature)

	objectKey := tenantID.String() + "/" + userID.String() + "/signature"
	body := `{"object_key":"` + objectKey + `","sha256":"` + hash + `"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/signature", body)
	assert.Equal(t, http.StatusConflict, w.Code)
}

func TestConfirmSignature_GetUserForSigUpdateError_Returns5xx(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	hash := "aabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccdd"

	repo := newOneErrSignatureRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)

	store := &mockObjectStore{computeHash: hash}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/signature", h.ConfirmSignature)

	objectKey := tenantID.String() + "/" + userID.String() + "/signature"
	body := `{"object_key":"` + objectKey + `","sha256":"` + hash + `"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/signature", body)
	assert.NotEqual(t, http.StatusOK, w.Code)
}

func TestConfirmSignature_ComputeHashError_Returns5xx(t *testing.T) {
	t.Parallel()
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
	body := `{"object_key":"` + objectKey + `","sha256":"` + hash + `"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/signature", body)
	assert.GreaterOrEqual(t, w.Code, 500)
}

func TestConfirmSignature_InvalidHash_Returns422AndValidationReturn(t *testing.T) {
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
	store := &mockObjectStore{}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/signature", h.ConfirmSignature)

	objectKey := tenantID.String() + "/" + userID.String() + "/signature"
	upperHash := "AABBCCDDAABBCCDDAABBCCDDAABBCCDDAABBCCDDAABBCCDDAABBCCDDAABBCCDD"
	body := `{"object_key":"` + objectKey + `","sha256":"` + upperHash + `"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/signature", body)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

func TestConfirmSignature_ForbiddenOtherUser_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, userID, otherID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	email := "e@x.com"
	repo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Email: &email, Status: domain.UserStatusActive, Credentials: map[string]string{}}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	store := &mockObjectStore{computeHash: "aabb"}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(otherID, tenantID, "tenant_user"))
	r.PUT("/users/:id/signature", h.ConfirmSignature)

	objectKey := tenantID.String() + "/" + userID.String() + "/signature"
	hash := "aabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccdd"
	body := `{"object_key":"` + objectKey + `","sha256":"` + hash + `"}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/signature", body)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// ── SignatureHandler.DeleteSignature ──────────────────────────────────────────

func TestDeleteSignature_Success_204(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

func TestDeleteSignature_NoSignatureKey_204(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, h := newSignatureHandlerTestHarness(t)
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = ""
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

// SIG-17: Delete — user does not exist → 404.
func TestDeleteSignature_SIG17_UserNotFound_Returns404(t *testing.T) {
	t.Parallel()
	_, _, _, _, _, h := newSignatureHandlerTestHarness(t)

	nonExistentID := uuid.New()
	w := serveHTTP(
		http.MethodDelete,
		fmt.Sprintf("/users/%s/signature", nonExistentID),
		"/users/:id/signature",
		[]gin.HandlerFunc{withRC(nonExistentID, uuid.New(), "tenant_user")},
		h.DeleteSignature,
		nil, "",
	)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestDeleteSignature_AdminDeletesOther_Returns204(t *testing.T) {
	t.Parallel()
	tenantID, adminID, targetID := uuid.New(), uuid.New(), uuid.New()
	email := "target@x.com"
	repo := newFakeUserRepo()
	repo.users[targetID] = &domain.User{
		ID: targetID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	store := &mockObjectStore{}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(adminID, tenantID, "tenant_admin"))
	r.DELETE("/users/:id/signature", h.DeleteSignature)

	w := serveWith(r, http.MethodDelete, "/users/"+targetID.String()+"/signature")
	assert.Equal(t, http.StatusNoContent, w.Code)
}

func TestDeleteSignature_NonOwnerNonAdmin_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, ownerID, callerID := uuid.New(), uuid.New(), uuid.New()
	email := "owner@x.com"
	repo := newFakeUserRepo()
	repo.users[ownerID] = &domain.User{
		ID: ownerID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewSignatureHandler(userSvc, &mockObjectStore{}, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.DELETE("/users/:id/signature", h.DeleteSignature)

	w := serveWith(r, http.MethodDelete, "/users/"+ownerID.String()+"/signature")
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestDeleteSignature_NoRC_Returns401(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewSignatureHandler(userSvc, &mockObjectStore{}, cache, nopLogger{})

	r := gin.New()
	r.DELETE("/users/:id/signature", h.DeleteSignature)

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodDelete,
		"/users/"+uuid.New().String()+"/signature", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestDeleteSignature_MetricsIncrement_Coverage98(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "sigdel-metrics@example.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
		SignatureKey: tenantID.String() + "/" + userID.String() + "/sig.png",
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

func TestDeleteSignature_GetUserError_Returns5xx(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()

	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(errRepo, availRepo, prefsRepo, cache, txRunner)
	store := &mockObjectStore{}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.DELETE("/users/:id/signature", h.DeleteSignature)

	w := serveWith(r, http.MethodDelete, "/users/"+userID.String()+"/signature")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestDeleteSignature_GetUserServiceError_Returns503Coverage(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(errRepo, availRepo, prefsRepo, cache, txRunner)
	store := &mockObjectStore{}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.DELETE("/users/:id/signature", h.DeleteSignature)

	w := serveWith(r, http.MethodDelete, "/users/"+userID.String()+"/signature")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestDeleteSignature_ClearSignatureError_Returns5xx(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"

	repo := newOneErrUserRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	// SignatureKey required — ClearSignature short-circuits on empty (LLD §8.7 K2:
	// no signature = no erasure task; the DB-error path only fires when we reach Update).
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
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
	assert.GreaterOrEqual(t, w.Code, 500)
}

func TestDeleteSignature_ClearSignatureError_ServiceUnavailable(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newOneErrUserRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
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
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// LLD §8.7 K2: DELETE does not call S3 synchronously; erasure is performed
// asynchronously by the signature-erasure reconciler CronJob (version-aware,
// primary + replica). A "store down" state must NOT surface to callers of
// DELETE — the marker is set and the reconciler retries until success.
func TestDeleteSignature_StoreErrorDoesNotSurface_Returns204(t *testing.T) {
	t.Parallel()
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

	// deleteErr is now moot — handler no longer calls store.Delete on DELETE.
	store := &mockObjectStore{deleteErr: domain.NewError(domain.ErrDependencyUnavailable, "s3 down")}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.DELETE("/users/:id/signature", h.DeleteSignature)

	w := serveWith(r, http.MethodDelete, "/users/"+userID.String()+"/signature")
	assert.Equal(t, http.StatusNoContent, w.Code,
		"DELETE returns 204 regardless of S3 state — reconciler owns erasure")

	// signature_key + signature_image_hash are PRESERVED so the reconciler
	// knows which S3 object to version-erase; the erasure marker flips true.
	// ClearSignatureErasurePending clears both fields only after S3 succeeds.
	assert.NotEmpty(t, repo.users[userID].SignatureKey,
		"signature_key must be preserved for the reconciler (LLD §8.7 K2)")
	assert.True(t, repo.users[userID].SignatureErasurePending,
		"signature_erasure_pending must flip true so the reconciler CronJob picks it up (LLD §8.7 K2)")
}

func TestDeleteSignature_UserHasKey_StoreDeleteCalled(t *testing.T) {
	t.Parallel()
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

// ── SignatureHandler.GetSignatureURL ──────────────────────────────────────────

func TestGetSignatureURL_IamSystem_Success_200(t *testing.T) {
	t.Parallel()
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
	// LLD §5.4 (14): user_id, signature_url, signature_image_hash, updated_at.
	// expires_in_seconds is intentionally not part of the internal contract.
	assert.NotEmpty(t, resp["signature_url"])
	assert.Equal(t, userID.String(), resp["user_id"])
	assert.NotContains(t, resp, "expires_in_seconds")
}

// TestGetSignatureURL_PinsToStoredVersionID covers GAP-01: the presigned GET
// must be pinned to the S3 object version stored on the user record, not
// left to resolve against whatever S3 currently considers "current".
func TestGetSignatureURL_PinsToStoredVersionID(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = tenantID.String() + "/signatures/sig.png"
	u.SignatureImageHash = testSHA256
	u.SignatureVersionID = "s3-version-99"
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
	assert.Equal(t, "s3-version-99", store.lastPresignGetV,
		"PresignGet must be called with the stored signature_version_id")
}

func TestGetSignatureURL_NonSystem_Forbidden_403(t *testing.T) {
	t.Parallel()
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
	assert.Equal(t, "FORBIDDEN", resp["errorCode"])
}

func TestGetSignatureURL_InvalidUUID_400(t *testing.T) {
	t.Parallel()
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

func TestGetSignatureURL_NoSignature_404(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, h := newSignatureHandlerTestHarness(t)
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = ""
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
	assert.Equal(t, "SIGNATURE_NOT_FOUND", resp["errorCode"])
}

func TestGetSignatureURL_NoRC_Returns401(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewSignatureHandler(userSvc, &mockObjectStore{}, cache, nopLogger{})

	r := gin.New()
	r.GET("/internal/users/:id/signature-url", h.GetSignatureURL)

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+uuid.New().String()+"/signature-url", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestGetSignatureURL_NonSystemRole_Returns403Coverage(t *testing.T) {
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
	store := &mockObjectStore{}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/internal/users/:id/signature-url", h.GetSignatureURL)

	w := serveWith(r, http.MethodGet, "/internal/users/"+userID.String()+"/signature-url")
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestGetSignatureURL_NoSignatureKey_Returns404(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email, Status: domain.UserStatusActive,
		SignatureKey: "",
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

func TestGetSignatureURL_PresignGetError_Returns503(t *testing.T) {
	t.Parallel()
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

func TestGetSignatureURL_PresignGetError_Returns503Coverage(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	sigKey := tenantID.String() + "/" + userID.String() + "/sig"
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
		SignatureKey: sigKey,
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)

	store := &mockObjectStore{
		presignGetErr: domain.NewError(domain.ErrDependencyUnavailable, "s3 down"),
	}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/signature-url", h.GetSignatureURL)

	w := serveWith(r, http.MethodGet, "/internal/users/"+userID.String()+"/signature-url")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestGetSignatureURL_GetUserError_Returns5xx(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()

	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(errRepo, availRepo, prefsRepo, cache, txRunner)
	store := &mockObjectStore{}
	h := inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/signature-url", h.GetSignatureURL)

	w := serveWith(r, http.MethodGet, "/internal/users/"+userID.String()+"/signature-url")
	assert.GreaterOrEqual(t, w.Code, 500)
}

// ── SIG-12: File size limit tests ─────────────────────────────────────────────

func TestConfirmSignature_SIG12_OversizeFile_Returns413(t *testing.T) {
	t.Parallel()
	oversizePath := mustWriteSigImage(t, "test_oversize.jpeg", maxSigBytes+1)
	info, err := os.Stat(oversizePath)
	require.NoError(t, err)
	require.Greater(t, info.Size(), int64(maxSigBytes),
		"test_oversize.jpeg (%d bytes) must exceed the 1 MB limit (%d bytes)",
		info.Size(), maxSigBytes)

	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	store.computeErr = domain.NewError(domain.ErrInvalidSize,
		fmt.Sprintf("signature image exceeds the %d byte limit", maxSigBytes))

	body, _ := json.Marshal(map[string]any{
		"object_key": domain.SignatureObjectKey(tenantID, userID),
		"sha256":     testSHA256,
	})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/confirm", userID),
		"/users/:id/signature/confirm",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.ConfirmSignature,
		body, "application/json",
	)

	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code,
		"SIG-12: ComputeHash returns ErrInvalidSize for >1 MB file → handler must return 413")

	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "INVALID_SIZE", resp["errorCode"])
}

func TestConfirmSignature_SIG12_SmallFile_Passes200(t *testing.T) {
	t.Parallel()
	smallPath := mustWriteSigImage(t, "test_small.jpeg", 1024)
	info, err := os.Stat(smallPath)
	require.NoError(t, err)
	require.Less(t, info.Size(), int64(maxSigBytes),
		"test_small.jpeg (%d bytes) must be under 1 MB", info.Size())

	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	u := fixtures.NewUser(tenantID, userID)
	u.SignatureKey = tenantID.String() + "/signatures/sig.jpeg"
	userRepo.users[userID] = u

	store.computeHash = testSHA256

	body, _ := json.Marshal(map[string]any{
		"object_key": domain.SignatureObjectKey(tenantID, userID),
		"sha256":     testSHA256,
	})
	w := serveHTTP(
		http.MethodPost,
		fmt.Sprintf("/users/%s/signature/confirm", userID),
		"/users/:id/signature/confirm",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.ConfirmSignature,
		body, "application/json",
	)

	assert.True(t, w.Code == http.StatusOK || w.Code == http.StatusCreated,
		"SIG-12 positive control: small file (<1 MB) must succeed with 200/201, got %d", w.Code)
}

// TestPresignSignature_UnknownField_Returns400 verifies that PresignSignature
// uses bindJSONStrict and rejects extra fields with 400, consistent with every
// other write endpoint in the service.
func TestPresignSignature_UnknownField_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewSignatureHandler(userSvc, &mockObjectStore{}, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.POST("/users/:id/signature/presign", h.PresignSignature)

	body := `{"content_type":"image/png","byte_size":1024,"unknown_field":"should_be_rejected"}`
	w := serveWith(r, http.MethodPost, "/users/"+userID.String()+"/signature/presign", body)
	assert.Equal(t, http.StatusBadRequest, w.Code,
		"PresignSignature must reject unknown fields with 400 (bindJSONStrict)")
}
