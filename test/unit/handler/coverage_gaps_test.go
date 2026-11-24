package handler_test

// Gaps found by coverage in the handlers changed by the second review.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ?delegate_user_id= makes the clear conditional: a late clear for an ended
// delegation must not wipe the pointer a newer delegation set.
func TestInternalDeleteDelegatePointer_ConditionalOnDelegateID(t *testing.T) {
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	tenantID, userID, current, ended := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	until := time.Now().UTC().Add(24 * time.Hour)
	availRepo.Avails[userID] = &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityOOO, OOOUntil: &until, DelegateUserID: &current}
	h := inboundhttp.NewAvailabilityHandler(
		service.NewAvailabilityService(availRepo, repo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{}), nopLogger{})
	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.DELETE("/internal/users/:id/availability/delegate", h.InternalDeleteDelegatePointer)
	path := "/internal/users/" + userID.String() + "/availability/delegate"

	w := serveWith(r, http.MethodDelete, path+"?delegate_user_id=not-a-uuid")
	assert.Equal(t, http.StatusBadRequest, w.Code)

	w = serveWith(r, http.MethodDelete, path+"?delegate_user_id="+ended.String())
	require.Equal(t, http.StatusNoContent, w.Code)
	require.NotNil(t, availRepo.Avails[userID].DelegateUserID)
	assert.Equal(t, current, *availRepo.Avails[userID].DelegateUserID, "a stale clear leaves the newer delegate")

	w = serveWith(r, http.MethodDelete, path+"?delegate_user_id="+current.String())
	require.Equal(t, http.StatusNoContent, w.Code)
	assert.Nil(t, availRepo.Avails[userID].DelegateUserID, "the matching delegate is cleared")
}

// expires_in reports the store's real lifetime (it was a hard-coded 300).
func TestPresignSignature_ExpiresInReportsStoreLifetime(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)
	store.presignResult = &port.PresignResult{
		URL: "https://s3.example.com/upload", ObjectKey: domain.SignatureObjectKey(tenantID, userID), ExpiresIn: 10 * time.Minute,
	}
	body, _ := json.Marshal(map[string]any{"content_type": "image/png", "byte_size": 1024})
	w := serveHTTP(http.MethodPost, fmt.Sprintf("/users/%s/signature/presign", userID), "/users/:id/signature/presign",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")}, h.PresignSignature, body, "application/json")
	require.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.EqualValues(t, 600, resp["expires_in"])
}

// A new upload is refused while the previous signature is being erased, and
// a deleted user cannot upload at all.
func TestPresignSignature_NotWritable(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		mutate func(*domain.User)
		code   int
	}{
		"erasure pending": {func(u *domain.User) { u.SignatureErasurePending = true }, http.StatusConflict},
		"deleted user":    {func(u *domain.User) { u.Status = domain.UserStatusDeleted }, http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			tenantID, userID, userRepo, store, _, h := newSignatureHandlerTestHarness(t)
			u := fixtures.NewUser(tenantID, userID)
			tc.mutate(u)
			userRepo.users[userID] = u
			store.presignResult = &port.PresignResult{URL: "https://s3.example.com/upload", ObjectKey: domain.SignatureObjectKey(tenantID, userID)}
			body, _ := json.Marshal(map[string]any{"content_type": "image/png", "byte_size": 1024})
			w := serveHTTP(http.MethodPost, fmt.Sprintf("/users/%s/signature/presign", userID), "/users/:id/signature/presign",
				[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")}, h.PresignSignature, body, "application/json")
			assert.Equal(t, tc.code, w.Code)
		})
	}
}
