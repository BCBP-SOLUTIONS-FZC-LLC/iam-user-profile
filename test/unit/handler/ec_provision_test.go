package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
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
)

// TC-EC-01: REGISTER webhook → UP provision (source=local)
func TestProvisionUser_TC_EC_01_RegisterWebhook_SourceLocal(t *testing.T) {
	t.Parallel()
	h, _, userRepo := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()

	body, _ := json.Marshal(map[string]any{
		"user_id":      userID,
		"tenant_id":    tenantID,
		"email":        "sharmila.local@example.com",
		"username":     "sharmila_local",
		"display_name": "Sharmila Dayalan",
		"source":       "local",
	})

	w := fireProvision(t, h, uuid.New(), tenantID, body, "", "")
	require.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, userID.String(), resp["id"])

	u := userRepo.users[userID]
	require.NotNil(t, u)
	assert.Equal(t, domain.UserSourceLocal, u.Source)
}

// TC-EC-02: IDENTITY_PROVIDER_FIRST_LOGIN → UP provision (source=federated)
func TestProvisionUser_TC_EC_02_IdpFirstLogin_SourceFederated(t *testing.T) {
	t.Parallel()
	h, _, userRepo := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()

	body, _ := json.Marshal(map[string]any{
		"user_id":         userID,
		"tenant_id":       tenantID,
		"email":           "pooja.fed@example.com",
		"username":        "pooja_fed",
		"display_name":    "Pooja Fed",
		"source":          "federated",
		"saml_attributes": map[string]string{"department": "Engineering"},
	})

	w := fireProvision(t, h, uuid.New(), tenantID, body, "", "")
	require.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, userID.String(), resp["id"])

	u := userRepo.users[userID]
	require.NotNil(t, u)
	assert.Equal(t, domain.UserSourceFederated, u.Source)
}

// TC-EC-03: Duplicate REGISTER — idempotent upsert
func TestProvisionUser_TC_EC_03_DuplicateRegister_IdempotentUpsert(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()

	body, _ := json.Marshal(map[string]any{
		"user_id":      userID,
		"tenant_id":    tenantID,
		"email":        "idem.user@example.com",
		"username":     "idem_user",
		"display_name": "Idempotent User",
		"source":       "local",
	})

	// 1st call
	w1 := fireProvision(t, h, uuid.New(), tenantID, body, "", "")
	require.Equal(t, http.StatusOK, w1.Code)

	// 2nd call (duplicate delivery)
	w2 := fireProvision(t, h, uuid.New(), tenantID, body, "", "")
	require.Equal(t, http.StatusOK, w2.Code, "duplicate provision must succeed with 200 OK (upsert)")
}

// TC-EC-04: Missing x-tenant-roles header → 403 (regression guard)
func TestProvisionUser_TC_EC_04_MissingTenantRoles_Forbidden403(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()

	body, _ := json.Marshal(map[string]any{
		"user_id":   userID,
		"tenant_id": tenantID,
		"email":     "noroles@example.com",
	})

	r := gin.New()
	// caller has NO iam-system role (e.g. member only or empty)
	r.Use(withRC(uuid.New(), tenantID, "member"))
	r.Use(inboundhttp.RequireJSONContentType())
	r.POST("/internal/users", h.ProvisionUser)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code, "caller lacking iam-system role must receive 403 Forbidden")
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "insufficient_permissions", resp["code"])
}

// TC-EC-05: user_id field name correct (not 'id')
func TestProvisionUser_TC_EC_05_UserIDFieldNameCorrect(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()

	// 1. Correct user_id field → 200 OK
	validBody, _ := json.Marshal(map[string]any{
		"user_id":   userID,
		"tenant_id": tenantID,
		"email":     "correct.field@example.com",
	})
	wValid := fireProvision(t, h, uuid.New(), tenantID, validBody, "", "")
	assert.Equal(t, http.StatusOK, wValid.Code)

	// 2. Old buggy 'id' field instead of 'user_id' → 400 invalid_request (Gin binding required user_id missing)
	invalidBody, _ := json.Marshal(map[string]any{
		"id":        uuid.New().String(),
		"tenant_id": tenantID,
		"email":     "wrong.field@example.com",
	})
	wInvalid := fireProvision(t, h, uuid.New(), tenantID, invalidBody, "", "")
	assert.Equal(t, http.StatusBadRequest, wInvalid.Code, "missing user_id must fail binding with 400")
	var errResp map[string]any
	require.NoError(t, json.NewDecoder(wInvalid.Body).Decode(&errResp))
	assert.Equal(t, "invalid_request", errResp["code"])
}

// TC-EC-06: event_time as RFC 3339 string
func TestProvisionUser_TC_EC_06_EventTimeFormatRFC3339(t *testing.T) {
	t.Parallel()
	h, _, _ := buildProvisionHandler(t)
	tenantID, userID := uuid.New(), uuid.New()

	// EC sends event_time as RFC 3339 string (e.g. 2026-09-18T12:00:00Z)
	rfc3339Time := time.Now().UTC().Format(time.RFC3339)
	body, _ := json.Marshal(map[string]any{
		"user_id":    userID,
		"tenant_id":  tenantID,
		"email":      "rfc3339@example.com",
		"event_time": rfc3339Time,
	})

	w := fireProvision(t, h, uuid.New(), tenantID, body, "", "")
	assert.Equal(t, http.StatusOK, w.Code, "UP must decode RFC 3339 without any JSON parsing error")
}
