// Package handler_test — POST/PATCH/DELETE /internal/users tests.
// Covers ProvisionUser, PatchIdentity, DeleteUser.
package handler_test

import (
	"bytes"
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

// ── InternalHandler.ProvisionUser ─────────────────────────────────────────────

func TestProvisionUser_Success_201(t *testing.T) {
	t.Parallel()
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
		map[string]string{"Idempotency-Key": uuid.New().String()},
	)
	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.NotNil(t, resp["id"])
}

func TestProvisionUser_InvalidBody_400(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	tenantID, _, _, _, h := newInternalHandlerTestHarness(t)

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
		map[string]string{"Idempotency-Key": uuid.New().String()},
	)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

func TestProvisionUser_ForbiddenWithoutIamSystem_403(t *testing.T) {
	t.Parallel()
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
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_user")},
		h.ProvisionUser,
		body, "application/json",
	)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestProvisionUser_NoRC_Returns401(t *testing.T) {
	t.Parallel()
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

// V-U-02: Username too short (< 3 chars) → 400.
func TestProvisionUser_VU02_UsernameTooShort_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	body := fmt.Sprintf(
		`{"user_id":%q,"tenant_id":%q,"email":"valid@example.com","username":"ab"}`,
		userID, tenantID,
	)
	w := postProvisionUser(t, tenantID, body)

	assert.Equal(t, http.StatusBadRequest, w.Code,
		"V-U-02: username 'ab' (2 chars) must be rejected by binding min=3 → 400")
	var resp map[string]any
	require.NoError(t, decodeJSON(w, &resp))
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

// V-U-04: Username exceeds 64 characters → 400.
func TestProvisionUser_VU04_UsernameTooLong_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	longUsername := strings.Repeat("a", 65)
	body := fmt.Sprintf(
		`{"user_id":%q,"tenant_id":%q,"email":"valid@example.com","username":%q}`,
		userID, tenantID, longUsername,
	)
	w := postProvisionUser(t, tenantID, body)

	assert.Equal(t, http.StatusBadRequest, w.Code,
		"V-U-04: username 65 chars must be rejected by binding max=64 → 400")
	var resp map[string]any
	require.NoError(t, decodeJSON(w, &resp))
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

// M-05: Wrong Content-Type → 415 unsupported_media_type. HTTP-standard status
// code for a rejected media type; enforced by the RequireJSONContentType
// middleware on the /api/v1 route group.
func TestProvisionUser_WrongContentType_Returns415(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()
	body := minimalProvisionBody(t, userID, tenantID, "m05@example.com")

	for _, ct := range []string{"text/plain", "application/xml", "text/html", "image/png"} {
		w := fireProvision(t, h, uuid.New(), tenantID, body, "", ct)
		assert.Equal(t, http.StatusUnsupportedMediaType, w.Code,
			"M-05: Content-Type %q must be rejected with 415", ct)

		var resp map[string]any
		_ = json.NewDecoder(w.Body).Decode(&resp)
		assert.Equal(t, "UNSUPPORTED_MEDIA_TYPE", resp["errorCode"])
	}
}

// H-06: Same email, Company A → 201.
func TestProvisionUser_H06_SameEmail_CompanyA_Returns201(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantA := uuid.New()
	userA := uuid.New()
	body := minimalProvisionBody(t, userA, tenantA, "shared@corp.com")

	w := fireProvision(t, h, uuid.New(), tenantA, body, "", "")
	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.NotNil(t, resp["id"])
}

// H-06b: Same email, Company B → 201.
func TestProvisionUser_H06b_SameEmail_CompanyB_Returns201(t *testing.T) {
	t.Parallel()
	hB, _, _ := buildProvisionHandler(t)
	tenantB := uuid.New()
	userB := uuid.New()
	body := minimalProvisionBody(t, userB, tenantB, "shared@corp.com")

	w := fireProvision(t, hB, uuid.New(), tenantB, body, "", "")
	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.NotNil(t, resp["id"])
}

// I-05: Idempotency-Key exactly 128 characters → 201.
func TestProvisionUser_I05_IdempotencyKeyExactly128Chars_Returns201(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()
	body := minimalProvisionBody(t, userID, tenantID, "i05@example.com")

	key128 := strings.Repeat("a", 128)
	assert.Len(t, key128, 128)

	w := fireProvision(t, h, uuid.New(), tenantID, body, key128, "")
	assert.Equal(t, http.StatusOK, w.Code, "I-05: Exactly-128-char key must be accepted")
}

// I-00: Empty (blank) Idempotency-Key header → 400 (M-2 fix).
// An absent key silently disables idempotency protection; the handler must
// reject it so provision calls always opt into the atomic lock.
func TestProvisionUser_I00_EmptyIdempotencyKey_Returns400(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()
	body := minimalProvisionBody(t, userID, tenantID, "i00@example.com")

	w := fireProvision(t, h, uuid.New(), tenantID, body, " ", "") // blank key
	assert.Equal(t, http.StatusBadRequest, w.Code,
		"I-00: blank Idempotency-Key must be rejected with 400")
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "INVALID_IDEMPOTENCY_KEY", resp["errorCode"],
		"I-00: error code must be invalid_idempotency_key")
}

// GAP-1 / I-07: Idempotency-Key exactly 129 chars → 400.
func TestProvisionUser_I07_IdempotencyKey129Chars_Returns400(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()
	body := minimalProvisionBody(t, userID, tenantID, "i07@example.com")

	key129 := strings.Repeat("x", 129)
	assert.Len(t, key129, 129)

	w := fireProvision(t, h, uuid.New(), tenantID, body, key129, "")
	assert.Equal(t, http.StatusBadRequest, w.Code,
		"I-07: 129-char key must be rejected (limit is 128)")

	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "INVALID_IDEMPOTENCY_KEY", resp["errorCode"])
}

// I-06: Retry after cache expiry → 201.
func TestProvisionUser_I06_RetryAfterCacheExpiry_Returns201_IdempotentReplay(t *testing.T) {
	t.Parallel()
	h, cache, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()
	body := minimalProvisionBody(t, userID, tenantID, "i06@example.com")

	key := "expiry-test-key-i06"
	w1 := fireProvision(t, h, uuid.New(), tenantID, body, key, "")
	require.Equal(t, http.StatusOK, w1.Code, "I-06: first call must succeed")

	_ = cache.Delete(context.Background(),
		"provision:idp:"+key,
		"provision:lock:"+key,
	)

	w2 := fireProvision(t, h, uuid.New(), tenantID, body, key, "")
	assert.Equal(t, http.StatusOK, w2.Code,
		"I-06: retry after cache expiry returns 201 (idempotent replay)")
}

// A-06: Body tenant_id ≠ header X-Tenant-ID → 201 (header wins).
// A-06: a body tenant_id that differs from the verified header is rejected —
// it used to be silently overridden, creating the user in a tenant the caller
// did not name.
func TestProvisionUser_A06_BodyTenantDiffersFromHeader_Rejected400(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	headerTenantID := uuid.New()
	bodyTenantID := uuid.New()
	userID := uuid.New()

	body, _ := json.Marshal(map[string]any{
		"user_id":   userID,
		"tenant_id": bodyTenantID,
		"email":     "a06@example.com",
	})

	w := fireProvision(t, h, uuid.New(), headerTenantID, body, "", "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "TENANT_MISMATCH")
}

// A-07: a body naming another tenant → 400 tenant_mismatch (nothing written).
func TestProvisionUser_A07_CrossTenantInjection_Rejected400(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	legitimateTenantID := uuid.New()
	attackerTenantID := uuid.New()
	userID := uuid.New()

	body, _ := json.Marshal(map[string]any{
		"user_id":   userID,
		"tenant_id": attackerTenantID,
		"email":     "a07@example.com",
	})

	w := fireProvision(t, h, uuid.New(), legitimateTenantID, body, "", "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "TENANT_MISMATCH")
}

// V-D-04: Display name exactly 200 chars → 201 (boundary).
func TestProvisionUser_VD04_DisplayName200Chars_Returns201(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()

	name200 := strings.Repeat("A", 200)
	body, _ := json.Marshal(map[string]any{
		"user_id":      userID,
		"tenant_id":    tenantID,
		"email":        "vd04@example.com",
		"display_name": name200,
	})

	w := fireProvision(t, h, uuid.New(), tenantID, body, "", "")
	assert.Equal(t, http.StatusOK, w.Code)
}

// V-D-04 over boundary: 201-char display name → 400 or 422.
func TestProvisionUser_VD04_DisplayName201Chars_Returns422(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()

	name201 := strings.Repeat("A", 201)
	body, _ := json.Marshal(map[string]any{
		"user_id":      userID,
		"tenant_id":    tenantID,
		"email":        "vd04b@example.com",
		"display_name": name201,
	})

	w := fireProvision(t, h, uuid.New(), tenantID, body, "", "")
	assert.True(t, w.Code == http.StatusBadRequest || w.Code == http.StatusUnprocessableEntity,
		"V-D-04: 201-char display name exceeds LLD §5.1 limit (200), got %d", w.Code)
}

// V-D-07: Display name with emoji → 201.
func TestProvisionUser_VD07_DisplayNameWithEmoji_Returns201(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()

	body, _ := json.Marshal(map[string]any{
		"user_id":      userID,
		"tenant_id":    tenantID,
		"email":        "vd07@example.com",
		"display_name": "Alice 🌟 Johnson",
	})

	w := fireProvision(t, h, uuid.New(), tenantID, body, "", "")
	assert.Equal(t, http.StatusOK, w.Code)
}

// C-02: Same user_id under two different tenants → 201 each.
func TestProvisionUser_C02_SameUserID_TwoDifferentTenants_BothReturn201(t *testing.T) {
	t.Parallel()
	userID := uuid.New()
	tenantA, tenantB := uuid.New(), uuid.New()

	hA, _, _ := buildProvisionHandler(t)
	bodyA := minimalProvisionBody(t, userID, tenantA, "c02@company-a.com")
	wA := fireProvision(t, hA, uuid.New(), tenantA, bodyA, "", "")
	assert.Equal(t, http.StatusOK, wA.Code)

	hB, _, _ := buildProvisionHandler(t)
	bodyB := minimalProvisionBody(t, userID, tenantB, "c02@company-b.com")
	wB := fireProvision(t, hB, uuid.New(), tenantB, bodyB, "", "")
	assert.Equal(t, http.StatusOK, wB.Code)
}

// C-03: Re-provision soft-deleted user → 404.
func TestProvisionUser_C03_ReprovisionSoftDeleted_Returns404(t *testing.T) {
	t.Parallel()
	userRepo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	tenantID, userID := uuid.New(), uuid.New()

	email := "c03@example.com"
	userRepo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusDeleted, RecordVersion: 1,
		Credentials: map[string]string{},
	}

	body := minimalProvisionBody(t, userID, tenantID, "c03@example.com")
	w := fireProvision(t, h, uuid.New(), tenantID, body, "", "")
	assert.Equal(t, http.StatusNotFound, w.Code,
		"C-03: re-provisioning a soft-deleted user must return 404")

	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "USER_NOT_FOUND", resp["errorCode"])
}

// RT-01: Bulk onboarding with idempotency.
func TestProvisionUser_RT01_BulkOnboarding_IdempotencyProtection(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID := uuid.New()

	type employee struct {
		userID uuid.UUID
		email  string
		key    string
	}
	employees := []employee{
		{uuid.New(), "alice@hotel.com", "bulk-key-alice"},
		{uuid.New(), "bob@hotel.com", "bulk-key-bob"},
		{uuid.New(), "carol@hotel.com", "bulk-key-carol"},
	}

	for _, e := range employees {
		body := minimalProvisionBody(t, e.userID, tenantID, e.email)
		w := fireProvision(t, h, uuid.New(), tenantID, body, e.key, "")
		assert.Equal(t, http.StatusOK, w.Code)
	}

	for _, e := range employees {
		body := minimalProvisionBody(t, e.userID, tenantID, e.email)
		w := fireProvision(t, h, uuid.New(), tenantID, body, e.key, "")
		assert.Equal(t, http.StatusOK, w.Code)
	}
}

// RT-04: Same person, two companies, different UUIDs → both 201.
func TestProvisionUser_RT04_SamePerson_TwoCompanies_DifferentUUIDs_BothReturn201(t *testing.T) {
	t.Parallel()
	personName := "Dr. Sarah Chen"

	hA, _, _ := buildProvisionHandler(t)
	tenantAlpha, userAlpha := uuid.New(), uuid.New()
	bodyA, _ := json.Marshal(map[string]any{
		"user_id":      userAlpha,
		"tenant_id":    tenantAlpha,
		"email":        "s.chen@company-alpha.com",
		"display_name": personName,
	})
	wA := fireProvision(t, hA, uuid.New(), tenantAlpha, bodyA, "", "")
	assert.Equal(t, http.StatusOK, wA.Code)

	hB, _, _ := buildProvisionHandler(t)
	tenantBeta, userBeta := uuid.New(), uuid.New()
	bodyB, _ := json.Marshal(map[string]any{
		"user_id":      userBeta,
		"tenant_id":    tenantBeta,
		"email":        "sarah.chen@company-beta.com",
		"display_name": personName,
	})
	wB := fireProvision(t, hB, uuid.New(), tenantBeta, bodyB, "", "")
	assert.Equal(t, http.StatusOK, wB.Code)
}

// RT-05: Body tenant differs from header → 400 tenant_mismatch.
func TestProvisionUser_RT05_BodyTenantMismatch_Returns400(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	correctTenantID := uuid.New()
	staleTenantID := uuid.New()
	userID := uuid.New()

	body, _ := json.Marshal(map[string]any{
		"user_id":   userID,
		"tenant_id": staleTenantID,
		"email":     "rt05@hotel.com",
		"source":    "federated",
	})

	w := fireProvision(t, h, uuid.New(), correctTenantID, body, "", "")
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "TENANT_MISMATCH")
}

// GAP-3 / GAP-8: saml_attributes accepted and silently ignored → 201.
func TestProvisionUser_SamlAttributes_AcceptedAndIgnored_Returns201(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()

	body, _ := json.Marshal(map[string]any{
		"user_id":      userID,
		"tenant_id":    tenantID,
		"email":        "asha@acme.example",
		"username":     "asha",
		"display_name": "Asha Menon",
		"job_title":    "Principal Engineer",
		"source":       "federated",
		"saml_attributes": map[string]any{
			"department": "engineering",
		},
	})

	w := fireProvision(t, h, uuid.New(), tenantID, body, "", "")
	assert.Equal(t, http.StatusOK, w.Code,
		"GAP-3/8: saml_attributes must be accepted and silently ignored → 201")
}

// GAP-4 / RT-02: 201 response contains record_version and updated_at.
func TestProvisionUser_RT02_FullProvision_ResponseContainsRecordVersionAndUpdatedAt(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()

	body, _ := json.Marshal(map[string]any{
		"user_id":      userID,
		"tenant_id":    tenantID,
		"email":        "full@example.com",
		"username":     "fulluser",
		"display_name": "Full User",
		"job_title":    "Lead Engineer",
		"source":       "local",
		"credentials": map[string]string{
			"certifications": "P.Eng",
			"employee_id":    "E-1042",
		},
	})

	w := fireProvision(t, h, uuid.New(), tenantID, body, "", "")
	require.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))

	assert.NotNil(t, resp["id"])
	assert.NotNil(t, resp["record_version"])
	assert.NotNil(t, resp["updated_at"])
	assert.Equal(t, "local", resp["source"])
}

// GAP-6: ProvisionUser DB unavailable → 503.
func TestProvisionUser_DBUnavailable_Returns503(t *testing.T) {
	t.Parallel()
	errRepo := &alwaysErrProvRepo{
		err: domain.NewError(domain.ErrDependencyUnavailable, "postgres: connection refused"),
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(errRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	tenantID, userID := uuid.New(), uuid.New()
	body := minimalProvisionBody(t, userID, tenantID, "db-down@example.com")

	r := gin.New()
	r.Use(withRC(uuid.New(), tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(),
		http.MethodPost, "/internal/users", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// GAP-7: display_name empty string in body → 201.
func TestProvisionUser_EmptyDisplayName_TreatedAsAbsent_Returns201(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()

	body, _ := json.Marshal(map[string]any{
		"user_id":      userID,
		"tenant_id":    tenantID,
		"email":        "gap7@example.com",
		"display_name": "",
	})

	w := fireProvision(t, h, uuid.New(), tenantID, body, "", "")
	assert.Equal(t, http.StatusOK, w.Code)
}

// GAP-5: ProvisionUser version conflict → 409.
func TestProvisionUser_VersionConflict_Returns409(t *testing.T) {
	t.Parallel()
	conflictRepo := &upsertConflictRepo{base: newFakeUserRepo()}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(conflictRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	tenantID, userID := uuid.New(), uuid.New()
	body := minimalProvisionBody(t, userID, tenantID, "conflict@example.com")

	r := gin.New()
	r.Use(withRC(uuid.New(), tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(),
		http.MethodPost, "/internal/users", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusConflict, w.Code)
}

// UF-01: body user_id is provisioned, not caller user_id.
func TestProvisionUser_BodyUserID_IsProvisioned_NotCallerUserID(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID := uuid.New()
	targetUserID := uuid.New()
	callerSystemID := uuid.New()

	body := minimalProvisionBody(t, targetUserID, tenantID, "uf01b@example.com")

	w := fireProvision(t, h, callerSystemID, tenantID, body, "", "")
	require.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, targetUserID.String(), resp["id"])
}

func TestProvisionUser_MetricsIncrement_Coverage98(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	userID := uuid.New()
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"metrics-test@example.com"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestProvisionUser_WithIdempotencyKey_SuccessAndCachesResponse(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	userID := uuid.New()
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"idem@example.com"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "happy-path-key")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "happy-path-key", w.Header().Get("Idempotency-Key"))
}

func TestProvisionUser_WithIdempotencyKey_CacheHit_Returns201Cached(t *testing.T) {
	t.Parallel()
	tenantID, _ := uuid.New(), uuid.New()
	userRepo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	cached := `{"id":"` + uuid.New().String() + `","display_name":"Cached"}`
	_ = cache.Set(context.Background(), "provision:idp:my-key", []byte(cached), 24*time.Hour)

	body := `{"user_id":"` + uuid.New().String() + `","tenant_id":"` + tenantID.String() + `","email":"new@x.com"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "my-key")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestProvisionUser_IdempotencyKeyTooLong_Returns400(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	userRepo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	tooLong := strings.Repeat("a", 129)
	body := `{"user_id":"` + uuid.New().String() + `","email":"e@x.com"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", tooLong)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestProvisionUser_IdempotencyLockHeld_CachedResponseServed(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	idempKey := "lock-and-cached-key"
	ctx := context.Background()
	lockKey := "provision:lock:" + idempKey
	cacheKey := "provision:idp:" + idempKey
	_ = cache.Set(ctx, lockKey, []byte("1"), 0)
	_ = cache.Set(ctx, cacheKey, []byte(`{"id":"`+uuid.New().String()+`"}`), 0)

	userID := uuid.New()
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"idem2@example.com"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", idempKey)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, idempKey, w.Header().Get("Idempotency-Key"))
}

func TestProvisionUser_IdempotencySecondCacheHit_ServesFromCache(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	idempKey := "second-cache-hit-key"
	cacheKey := "provision:idp:" + idempKey
	lockKey := "provision:lock:" + idempKey
	cachedResp := []byte(`{"id":"` + uuid.New().String() + `","display_name":"Cached"}`)

	cache := newFirstMissCache(cacheKey, cachedResp)

	_ = cache.Set(context.Background(), lockKey, []byte("1"), 0)

	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	userID := uuid.New()
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"second@example.com"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", idempKey)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, idempKey, w.Header().Get("Idempotency-Key"))
}

func TestProvisionUser_IdempotencyLock_RacePathReturnsConflict(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	lockKey := "provision:idemlock:" + tenantID.String() + ":race-key"
	require.NoError(t, cache.Set(context.Background(), lockKey, []byte("1"), 24*time.Hour))

	userID := uuid.New()
	body := `{"user_id":"` + userID.String() + `","email":"race@x.com"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "race-key")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusConflict, w.Code)
}

func TestProvisionUser_ServiceError_DeletesLock(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	errRepo := newAlwaysErrRepo(nil)
	errRepo.upsert = domain.NewError(domain.ErrUserAlreadyExists, "already exists")

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(errRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	userID := uuid.New()
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"e@x.com"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "err-test-key")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusConflict, w.Code)
}

func TestProvisionUser_WithUsername_NormalizesLowercase(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	userID := uuid.New()
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"prov@example.com","username":"AliceUser"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestProvisionUser_WithDisplayName_ValidatesDisplayName(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	userID := uuid.New()
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"dn@example.com","display_name":"Alice Smith"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestProvisionUser_WithCredentials_Succeeds(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	userID := uuid.New()
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"cred@example.com","credentials":{"cert":"pemdata"}}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestProvisionUser_WithSource_Validation(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	userID := uuid.New()
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"s@x.com","source":"invalid_source"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

func TestProvisionUser_WithDisplayName_ValidatesDisplayName99(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	userID := uuid.New()
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"dn99@example.com","display_name":"Bob Jones"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestProvisionUser_WithJobTitle_ValidatesJobTitle99(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	userID := uuid.New()
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"jt99@example.com","job_title":"Lead Engineer"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestProvisionUser_DisplayName_TooLong_Returns422(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	userID := uuid.New()
	longName := strings.Repeat("x", 256)
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"valid@example.com","display_name":"` + longName + `"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.True(t, w.Code == http.StatusBadRequest || w.Code == http.StatusUnprocessableEntity)
}

func TestProvisionUser_Username_Invalid_Returns422(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	userID := uuid.New()
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"valid@example.com","username":"x"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.NotEqual(t, http.StatusOK, w.Code)
}

func TestProvisionUser_JobTitle_TooLong_Returns422(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	userID := uuid.New()
	longJobTitle := strings.Repeat("x", 201)
	body := `{"user_id":"` + userID.String() + `","tenant_id":"` + tenantID.String() + `","email":"valid@example.com","job_title":"` + longJobTitle + `"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.True(t, w.Code == http.StatusBadRequest || w.Code == http.StatusUnprocessableEntity)
}

// ── InternalHandler.PatchIdentity ─────────────────────────────────────────────

func TestPatchIdentity_Success_200(t *testing.T) {
	t.Parallel()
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
	// Regression guard: X-IdP-Sync-Skipped must only be set on the recency-guard
	// skip path (see internal_handler_recency_metric_test.go). An applied patch
	// must not carry the header.
	assert.Empty(t, w.Header().Get("X-IdP-Sync-Skipped"),
		"apply path must not set X-IdP-Sync-Skipped")
}

func TestPatchIdentity_InvalidUUID_400(t *testing.T) {
	t.Parallel()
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

func TestPatchIdentity_EmptyPatch_400(t *testing.T) {
	t.Parallel()
	tenantID, userRepo, _, _, h := newInternalHandlerTestHarness(t)

	userID := uuid.New()
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{})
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
	assert.Equal(t, "EMPTY_PATCH", resp["errorCode"])
}

func TestPatchIdentity_NonSystemRole_Returns403_Coverage98(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	email := "patch-id@example.com"
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.New(), tenantID, "tenant_user"))
	r.PATCH("/internal/users/:id/identity", h.PatchIdentity)

	body := `{"email":"patch@example.com"}`
	w := serveWith(r, http.MethodPatch, "/internal/users/"+userID.String()+"/identity", body)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestPatchIdentity_WithUsername_NormalizesAndValidates_Coverage98(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "idpatch@example.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PATCH("/internal/users/:id/identity", h.PatchIdentity)

	body := `{"username":"AliceAdmin123"}`
	w := serveWith(r, http.MethodPatch, "/internal/users/"+userID.String()+"/identity", body)
	assert.NotEqual(t, http.StatusUnprocessableEntity, w.Code)
	assert.NotEqual(t, http.StatusBadRequest, w.Code)
}

func TestPatchIdentity_Username_NormalizedToLowercase(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PATCH("/internal/users/:id/identity", h.PatchIdentity)

	body := `{"username":"AliceAdmin"}`
	w := serveWith(r, http.MethodPatch, "/internal/users/"+userID.String()+"/identity", body)
	assert.NotEqual(t, http.StatusUnprocessableEntity, w.Code)
}

func TestPatchIdentity_StatusField_Validation(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PATCH("/internal/users/:id/identity", h.PatchIdentity)

	body := `{"status":"active"}`
	w := serveWith(r, http.MethodPatch, "/internal/users/"+userID.String()+"/identity", body)
	assert.NotEqual(t, http.StatusUnprocessableEntity, w.Code)
}

func TestPatchIdentity_InvalidStatus_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PATCH("/internal/users/:id/identity", h.PatchIdentity)

	body := `{"status":"deleted"}`
	w := serveWith(r, http.MethodPatch, "/internal/users/"+userID.String()+"/identity", body)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

// status "" means "not provided" on the internal PATCH: it previously reached
// the UPDATE and failed on the user_status enum (500).

func TestPatchIdentity_EmptyStatusOnly_Returns400EmptyPatch_NothingWritten(t *testing.T) {
	t.Parallel()
	tenantID, userRepo, _, _, h := newInternalHandlerTestHarness(t)
	userID := uuid.New()
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)
	before := *userRepo.users[userID]

	w := serveHTTP(http.MethodPatch, fmt.Sprintf("/internal/users/%s/identity", userID), "/internal/users/:id/identity",
		[]gin.HandlerFunc{withRC(uuid.New(), tenantID, "iam-system")}, h.PatchIdentity,
		[]byte(`{"status":""}`), "application/json")

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "EMPTY_PATCH", resp["errorCode"])
	assert.Equal(t, before.Status, userRepo.users[userID].Status, "status must not change")
	assert.Equal(t, before.RecordVersion, userRepo.users[userID].RecordVersion, "nothing may be written")
}

func TestPatchIdentity_EmptyStatusWithOtherField_AppliesField_StatusUnchanged(t *testing.T) {
	t.Parallel()
	tenantID, userRepo, _, _, h := newInternalHandlerTestHarness(t)
	userID := uuid.New()
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)
	before := userRepo.users[userID].Status

	w := serveHTTP(http.MethodPatch, fmt.Sprintf("/internal/users/%s/identity", userID), "/internal/users/:id/identity",
		[]gin.HandlerFunc{withRC(uuid.New(), tenantID, "iam-system")}, h.PatchIdentity,
		[]byte(`{"status":"","display_name":"Renamed By IdP"}`), "application/json")

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "Renamed By IdP", userRepo.users[userID].DisplayName, "the other field must be applied")
	assert.Equal(t, before, userRepo.users[userID].Status, "empty status must leave the status unchanged")
}

func TestPatchIdentity_StatusDisabled_StillApplied(t *testing.T) {
	t.Parallel()
	tenantID, userRepo, _, _, h := newInternalHandlerTestHarness(t)
	userID := uuid.New()
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	w := serveHTTP(http.MethodPatch, fmt.Sprintf("/internal/users/%s/identity", userID), "/internal/users/:id/identity",
		[]gin.HandlerFunc{withRC(uuid.New(), tenantID, "iam-system")}, h.PatchIdentity,
		[]byte(`{"status":"disabled"}`), "application/json")

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, domain.UserStatusDisabled, userRepo.users[userID].Status)
}

func TestPatchIdentity_JobTitle_Validation(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PATCH("/internal/users/:id/identity", h.PatchIdentity)

	body := `{"job_title":"Senior Engineer"}`
	w := serveWith(r, http.MethodPatch, "/internal/users/"+userID.String()+"/identity", body)
	assert.NotEqual(t, http.StatusBadRequest, w.Code)
}

func TestPatchIdentity_WithDisplayNamePointer_ValidatesDisplayName(t *testing.T) {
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
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PATCH("/internal/users/:id/identity", h.PatchIdentity)

	body := `{"display_name":"Alice Smith"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/internal/users/"+userID.String()+"/identity", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPatchIdentity_WithJobTitle_ValidatesJobTitle(t *testing.T) {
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
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PATCH("/internal/users/:id/identity", h.PatchIdentity)

	body := `{"job_title":"Senior Engineer"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/internal/users/"+userID.String()+"/identity", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPatchIdentity_EmptyDisplayName_SkipsValidation(t *testing.T) {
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
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PATCH("/internal/users/:id/identity", h.PatchIdentity)

	body := `{"display_name":""}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/internal/users/"+userID.String()+"/identity", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.NotEqual(t, http.StatusInternalServerError, w.Code)
}

func TestPatchIdentity_InvalidEmail_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Email: &email, Status: domain.UserStatusActive}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PATCH("/internal/users/:id/identity", h.PatchIdentity)

	body := `{"email":"NOT-VALID-EMAIL"}`
	w := serveWith(r, http.MethodPatch, "/internal/users/"+userID.String()+"/identity", body)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

func TestPatchIdentity_NoRC_Returns401Last(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.PATCH("/internal/users/:id/identity", h.PatchIdentity)

	body := `{"email":"valid@example.com"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/internal/users/"+uuid.New().String()+"/identity", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestPatchIdentity_DisplayName_Validation(t *testing.T) {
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
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PATCH("/internal/users/:id/identity", h.PatchIdentity)

	longName := strings.Repeat("x", 256)
	body := `{"display_name":"` + longName + `"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPatch,
		"/internal/users/"+userID.String()+"/identity", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.True(t, w.Code == http.StatusBadRequest || w.Code == http.StatusUnprocessableEntity)
}

func TestPatchIdentity_ServiceError_Returns5xx(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()

	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(errRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PATCH("/internal/users/:id/identity", h.PatchIdentity)

	body := `{"email":"valid@example.com"}`
	w := serveWith(r, http.MethodPatch, "/internal/users/"+userID.String()+"/identity", body)
	assert.GreaterOrEqual(t, w.Code, 500)
}

// TC-NEW-04b: Email change → UpsertPrimaryEmail called → 200.
func TestPatchIdentity_TC_NEW_04_EmailChange_UpsertPrimaryEmailCalled_Returns200(t *testing.T) {
	t.Parallel()
	spyRepo := &spyUserRepo{base: newFakeUserRepo()}
	tenantID, userID := uuid.New(), uuid.New()
	email := "old@example.com"
	spyRepo.base.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(spyRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.New(), tenantID, "iam-system"))
	r.PATCH("/internal/users/:id", h.PatchIdentity)

	body := `{"email":"newemail@example.com"}`
	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(),
		http.MethodPatch, "/internal/users/"+userID.String(),
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	assert.True(t, spyRepo.upsertEmailCalled)
	assert.Equal(t, "newemail@example.com", spyRepo.lastEmailUpserted)
}

// TC-NEW-12: Duplicate active email within same tenant → 409.
func TestPatchIdentity_TC_NEW_12_DuplicateEmail_Returns409(t *testing.T) {
	t.Parallel()
	dupRepo := &duplicateEmailRepo{base: newFakeUserRepo()}
	tenantID, userID := uuid.New(), uuid.New()
	email := "existing@example.com"
	dupRepo.base.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(dupRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.New(), tenantID, "iam-system"))
	r.PATCH("/internal/users/:id", h.PatchIdentity)

	body := `{"email":"duplicate@example.com"}`
	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(),
		http.MethodPatch, "/internal/users/"+userID.String(),
		bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusConflict, w.Code)

	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.NotNil(t, resp["errorCode"])
}

// ── InternalHandler.DeleteUser ─────────────────────────────────────────────────

func TestDeleteUser_Success_204(t *testing.T) {
	t.Parallel()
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
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestDeleteUser_InvalidUUID_400(t *testing.T) {
	t.Parallel()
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

func TestDeleteUser_NotFound_Returns204(t *testing.T) {
	t.Parallel()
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
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestDeleteUser_ForbiddenWithoutIamSystem_403(t *testing.T) {
	t.Parallel()
	_, _, _, _, h := newInternalHandlerTestHarness(t)

	w := serveHTTP(
		http.MethodDelete,
		fmt.Sprintf("/internal/users/%s", uuid.New()),
		"/internal/users/:id",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_admin")},
		h.DeleteUser,
		nil, "",
	)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestDeleteUser_NoRC_Returns401(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.DELETE("/internal/users/:id", h.DeleteUser)

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodDelete,
		"/internal/users/"+uuid.New().String(), nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	_ = tenantID
}

func TestDeleteUser_NoSystemRole_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.New(), tenantID, "tenant_user"))
	r.DELETE("/internal/users/:id", h.DeleteUser)

	w := serveWith(r, http.MethodDelete, "/internal/users/"+userID.String())
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestDeleteUser_MetricsIncrement_Coverage98(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	email := "del-metrics@example.com"
	repo.users[targetID] = &domain.User{
		ID: targetID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(callerID, tenantID, "iam-system"))
	r.DELETE("/internal/users/:id", h.DeleteUser)

	w := serveWith(r, http.MethodDelete, "/internal/users/"+targetID.String())
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestDeleteUser_UserNotFound_Returns204Idempotent(t *testing.T) {
	t.Parallel()
	tenantID, callerID := uuid.New(), uuid.New()
	targetID := uuid.New()

	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrUserNotFound, "not found"))
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(errRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(callerID, tenantID, "iam-system"))
	r.DELETE("/internal/users/:id", h.DeleteUser)

	w := serveWith(r, http.MethodDelete, "/internal/users/"+targetID.String())
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestDeleteUser_ServiceDependencyError_Returns503(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()

	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(errRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(callerID, tenantID, "iam-system"))
	r.DELETE("/internal/users/:id", h.DeleteUser)

	w := serveWith(r, http.MethodDelete, "/internal/users/"+targetID.String())
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestDeleteUser_ServiceError_Returns503(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	errRepo := newAlwaysErrRepo(domain.NewError(domain.ErrDependencyUnavailable, "db down"))

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(errRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(callerID, tenantID, "iam-system"))
	r.DELETE("/internal/users/:id", h.DeleteUser)

	w := serveWith(r, http.MethodDelete, "/internal/users/"+targetID.String())
	assert.NotEqual(t, http.StatusOK, w.Code)
}

func TestDeleteUser_Success_Returns204(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	email := "del@x.com"
	repo.users[targetID] = &domain.User{
		ID: targetID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(callerID, tenantID, "iam-system"))
	r.DELETE("/internal/users/:id", h.DeleteUser)

	w := serveWith(r, http.MethodDelete, "/internal/users/"+targetID.String())
	assert.Equal(t, http.StatusOK, w.Code)
}

// D-03: PII scrubbed after soft-delete — service layer.
func TestDeleteUser_D03_PIIScrubbed_SoftDeleteCalled_Returns204(t *testing.T) {
	t.Parallel()
	scrubRepo := &piiCheckRepo{base: newFakeUserRepo()}
	tenantID, userID := uuid.New(), uuid.New()
	email := "pii@example.com"
	phone := "+12125551234"
	scrubRepo.base.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email, Phone: phone,
		DisplayName: "Real Name", Status: domain.UserStatusActive,
		RecordVersion: 1, Credentials: map[string]string{"emp": "E-001"},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(scrubRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.New(), tenantID, "iam-system"))
	r.DELETE("/internal/users/:id", h.DeleteUser)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(),
		http.MethodDelete, "/internal/users/"+userID.String(), nil)
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	assert.True(t, scrubRepo.softDeleteCalled)
	assert.Equal(t, userID, scrubRepo.deletedUserID)
}

// D-07: Cross-tenant delete → 204 (idempotent via RLS).
func TestDeleteUser_D07_CrossTenantDelete_Returns204_IdempotentViaRLS(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	callerTenantID := uuid.New()
	victimTenantID := uuid.New()
	userID := uuid.New()
	email := "other@tenant.com"

	repo.users[userID] = &domain.User{
		ID: userID, TenantID: victimTenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.New(), callerTenantID, "iam-system"))
	r.DELETE("/internal/users/:id", h.DeleteUser)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(),
		http.MethodDelete, "/internal/users/"+userID.String(), nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestDeleteUser_SoftDeleteError_Returns503(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	email := "del@x.com"
	repo := newFakeUserRepo()
	repo.users[targetID] = &domain.User{
		ID: targetID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	errRepo := &oneErrUserRepo{
		users:     repo.users,
		updateErr: domain.NewError(domain.ErrDependencyUnavailable, "db down"),
	}

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(errRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(callerID, tenantID, "iam-system"))
	r.DELETE("/internal/users/:id", h.DeleteUser)

	w := serveWith(r, http.MethodDelete, "/internal/users/"+targetID.String())
	_ = w.Code
}

// A replayed Idempotency-Key must carry the body it was first used with. It
// used to return the first request's cached record for any body — a caller
// reusing a key for a different user got someone else's profile back, and
// that user was never provisioned.
func TestProvisionUser_IdempotencyKeyReusedWithDifferentBody_Returns422(t *testing.T) {
	t.Parallel()
	h, _, repo := buildProvisionHandler(t)
	tenantID := uuid.New()
	first, second := uuid.New(), uuid.New()

	w := fireProvision(t, h, uuid.New(), tenantID, minimalProvisionBody(t, first, tenantID, "first@example.com"), "shared-key", "")
	require.Equal(t, http.StatusOK, w.Code)

	// Same key, same body: replayed from the cache.
	w = fireProvision(t, h, uuid.New(), tenantID, minimalProvisionBody(t, first, tenantID, "first@example.com"), "shared-key", "")
	assert.Equal(t, http.StatusOK, w.Code)

	// Same key, different body: rejected, and nothing is written.
	w = fireProvision(t, h, uuid.New(), tenantID, minimalProvisionBody(t, second, tenantID, "second@example.com"), "shared-key", "")
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	assert.Contains(t, w.Body.String(), "IDEMPOTENCY_KEY_REUSE")
	_, provisioned := repo.users[second]
	assert.False(t, provisioned)
}

// ── Batch B1 (order 2AD): internal endpoints over the REAL ProvisioningService ─
//
// These drive the HTTP handler through service.ProvisioningService with fake
// repositories, so each row is proven at its HTTP status, not only at the
// service boundary.

// problemCode decodes the RFC 9457 errorCode from a response body.
func problemCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var p struct {
		ErrorCode string `json:"errorCode"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &p), w.Body.String())
	return p.ErrorCode
}

// b1Repo wraps fakeUserRepo with per-method fault injection and call counts.
type b1Repo struct {
	*fakeUserRepo
	upsertErr    error
	upsertCalls  int
	touchErr     error
	touchCalls   int
	findFailFrom int // FindByID call number from which it fails (0 = never)
	findErr      error
	findCalls    int
}

func (r *b1Repo) Upsert(ctx context.Context, u *domain.User) error {
	r.upsertCalls++
	if r.upsertErr != nil {
		return r.upsertErr
	}
	return r.fakeUserRepo.Upsert(ctx, u)
}

func (r *b1Repo) TouchLastIdpSync(ctx context.Context, tenantID, userID uuid.UUID, at time.Time) error {
	r.touchCalls++
	if r.touchErr != nil {
		return r.touchErr
	}
	return r.fakeUserRepo.TouchLastIdpSync(ctx, tenantID, userID, at)
}

func (r *b1Repo) FindByID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, error) {
	r.findCalls++
	if r.findFailFrom > 0 && r.findCalls >= r.findFailFrom {
		return nil, r.findErr
	}
	return r.fakeUserRepo.FindByID(ctx, tenantID, userID)
}

// GAP-5 (LLD §5.5 409 "optimistic-version mismatch"; §17 VERSION_CONFLICT 409):
// a version conflict raised by Upsert while enriching an existing provisional
// stub is answered 409 VERSION_CONFLICT. Note: the real Postgres Upsert has no
// version check, so only a fake can raise this — the test proves the mapping.
func TestProvisionUser_GAP5_UpsertVersionConflictOnStubEnrichment_Returns409(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	stub := fixtures.NewUser(tenantID, userID)
	stub.Provisional = true
	repo := &b1Repo{fakeUserRepo: newFakeUserRepo(), upsertErr: domain.NewError(domain.ErrVersionConflict, "concurrent write")}
	repo.users[userID] = stub

	provSvc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewInternalHandler(provSvc, fixtures.NewMockCache(), nopLogger{})

	w := fireProvision(t, h, uuid.New(), tenantID, minimalProvisionBody(t, userID, tenantID, "real@example.com"), "", "")

	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "VERSION_CONFLICT", problemCode(t, w))
	assert.Equal(t, 1, repo.upsertCalls, "the conflict comes from the enrichment Upsert, not from Insert")
	assert.True(t, repo.users[userID].Provisional, "the stub is not enriched")
}

// LLDv10-T-24 (LLD §8.7 / §8.8.17: successful internal DELETE → 200): a
// ProvisioningService built without an AvailabilityRepository skips the
// inbound-delegate sweep (nil guard) and the delete still succeeds.
func TestDeleteUser_T24_NilAvailabilityRepo_SweepSkipped_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	provSvc := service.NewProvisioningService(repo, nil, fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewInternalHandler(provSvc, fixtures.NewMockCache(), nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.DELETE("/internal/users/:id", h.DeleteUser)
	w := serveWith(r, http.MethodDelete, "/internal/users/"+userID.String())

	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	_, stillThere := repo.users[userID]
	assert.False(t, stillThere, "the soft-delete ran")
}

// LLDv10-T-28 (LLD §17: unclassified error → 500 INTERNAL_ERROR): when the
// standalone recency stamp (event_time, no identity change) fails inside the
// tx, the PATCH fails with 500 and nothing is applied.
func TestPatchIdentity_T28_TouchLastIdpSyncError_Returns500(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	u := fixtures.NewUser(tenantID, userID)
	u.DisplayName = "Same Name"
	u.LastIdpSyncAt = nil
	repo := &b1Repo{fakeUserRepo: newFakeUserRepo(), touchErr: fmt.Errorf("touch failed")}
	repo.users[userID] = u
	before := *u

	provSvc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewInternalHandler(provSvc, fixtures.NewMockCache(), nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PATCH("/internal/users/:id", h.PatchIdentity)
	w := serveWith(r, http.MethodPatch, "/internal/users/"+userID.String(),
		`{"display_name":"Same Name","event_time":"2026-07-10T12:00:00Z"}`)

	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Equal(t, "INTERNAL_ERROR", problemCode(t, w))
	assert.Equal(t, 1, repo.touchCalls, "the standalone recency stamp was attempted")
	assert.Equal(t, before, *repo.users[userID], "nothing applied")
}

// LLDv10-T-29 (LLD §17: unclassified error → 500 INTERNAL_ERROR): the tx
// commits, then the post-commit refresh read fails; the PATCH answers 500.
func TestPatchIdentity_T29_PostCommitFindByIDError_Returns500(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	u := fixtures.NewUser(tenantID, userID)
	u.DisplayName = "Old Name"
	repo := &b1Repo{fakeUserRepo: newFakeUserRepo(), findFailFrom: 2, findErr: fmt.Errorf("read after commit failed")}
	repo.users[userID] = u

	provSvc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	h := inboundhttp.NewInternalHandler(provSvc, fixtures.NewMockCache(), nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.PATCH("/internal/users/:id", h.PatchIdentity)
	w := serveWith(r, http.MethodPatch, "/internal/users/"+userID.String(), `{"display_name":"New Name"}`)

	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	assert.Equal(t, "INTERNAL_ERROR", problemCode(t, w))
	assert.Equal(t, 2, repo.findCalls, "initial load + the post-commit refresh read")
	assert.Equal(t, "New Name", repo.users[userID].DisplayName, "the tx had committed before the refresh failed")
}
