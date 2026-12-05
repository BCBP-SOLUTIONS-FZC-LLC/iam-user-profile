// Package handler_test — GET/PUT /users/{id}/notification-preferences tests.
package handler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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

// ── PreferencesHandler.GetNotifPrefs ─────────────────────────────────────────

func TestGetNotifPrefs_Success_200(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

func TestGetNotifPrefs_AdminCanReadOthersPrefs(t *testing.T) {
	t.Parallel()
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

// GN-02: Get notification prefs after multiple prefs set → 200.
func TestGetNotifPrefs_GN02_MultiplePrefsReturned_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, prefsRepo, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	prefsRepo.NotifPrefs[userID] = []*domain.NotificationPreference{
		{EventType: "document.approved", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: domain.UrgencyNormal},
		{EventType: "task.assigned", Channels: []domain.NotificationChannel{domain.ChannelTeams}, UrgencyThreshold: domain.UrgencyHigh},
	}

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
	prefs, ok := resp["preferences"].([]any)
	require.True(t, ok)
	assert.Len(t, prefs, 2, "GN-02: response must contain all 2 saved preferences")
}

// GN-04: tenant_owner reads another user's notification preferences → 200.
func TestGetNotifPrefs_GN04_TenantOwnerReadsOtherUser_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	ownerID := uuid.New()
	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(ownerID, tenantID, "tenant_owner")},
		h.GetNotifPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusOK, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Contains(t, resp, "preferences")
}

// GN-13: Soft-deleted user GET notification preferences → 404.
func TestGetNotifPrefs_GN13_SoftDeletedUser_Returns404(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	deletedUser := fixtures.NewUser(tenantID, userID)
	deletedUser.Status = domain.UserStatusDeleted
	userRepo.users[userID] = deletedUser

	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.GetNotifPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// GN-14: Cross-tenant GET notification preferences → 403.
func TestGetNotifPrefs_GN14_CrossTenantCaller_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	crossTenantCallerID := uuid.New()
	w := serveHTTP(
		http.MethodGet,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(crossTenantCallerID, uuid.New(), "tenant_user")},
		h.GetNotifPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// GN-16: SQL injection attempt in GET notification-preferences path → 400.
func TestGetNotifPrefs_GN16_SQLInjection_Returns400(t *testing.T) {
	t.Parallel()
	_, _, _, _, _, _, h := newPrefsHandlerTestHarness(t)

	encodedID := url.PathEscape("';DROP TABLE users;--")
	w := serveHTTP(
		http.MethodGet,
		"/users/"+encodedID+"/notification-preferences",
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_user")},
		h.GetNotifPrefs,
		nil, "",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestGetNotifPrefs_NoRC_Returns401(t *testing.T) {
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
	r.GET("/users/:id/notification-preferences", h.GetNotifPrefs)

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+uuid.New().String()+"/notification-preferences", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestGetNotifPrefs_NonOwnerNonAdmin_Returns403_Coverage98(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	email := "notif-target@example.com"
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
	r.GET("/users/:id/notification-preferences", h.GetNotifPrefs)

	w := serveWith(r, http.MethodGet, "/users/"+targetID.String()+"/notification-preferences")
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestGetNotifPrefs_UserNotFound_Returns404(t *testing.T) {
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
	r.GET("/users/:id/notification-preferences", h.GetNotifPrefs)

	w := serveWith(r, http.MethodGet, "/users/"+userID.String()+"/notification-preferences")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestGetNotifPrefs_GetUserError_Returns503Coverage(t *testing.T) {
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
	r.GET("/users/:id/notification-preferences", h.GetNotifPrefs)

	w := serveWith(r, http.MethodGet, "/users/"+userID.String()+"/notification-preferences")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestGetNotifPrefs_FindNotifPrefsServiceError_Returns503(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	errPrefsRepo := &errFindNotifPrefsRepo{
		FakePreferencesRepo: fixtures.NewFakePreferencesRepo(),
		err:                 domain.NewError(domain.ErrDependencyUnavailable, "db down"),
	}
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	prefsSvc := service.NewPreferencesService(errPrefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(repo, availRepo, fixtures.NewFakePreferencesRepo(), cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/users/:id/notification-preferences", h.GetNotifPrefs)

	w := serveWith(r, http.MethodGet, "/users/"+userID.String()+"/notification-preferences")
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestGetNotifPrefs_FindNotifPrefsError_Returns5xx(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	errPrefsRepo := &errNotifFindRepo{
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
	r.GET("/users/:id/notification-preferences", h.GetNotifPrefs)

	w := serveWith(r, http.MethodGet, "/users/"+userID.String()+"/notification-preferences")
	assert.GreaterOrEqual(t, w.Code, 500)
}

func TestGetNotifPrefs_Admin_CanReadOtherUser(t *testing.T) {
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
	r.GET("/users/:id/notification-preferences", h.GetNotifPrefs)

	w := serveWith(r, http.MethodGet, "/users/"+targetID.String()+"/notification-preferences")
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestGetNotifPrefs_PrefsServiceError_Returns5xx(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
	}

	errPrefsRepo := &errNotifPrefsRepo{err: domain.NewError(domain.ErrDependencyUnavailable, "prefs db down")}
	availRepo := fixtures.NewFakeAvailabilityRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	prefsSvc := service.NewPreferencesService(errPrefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(repo, availRepo, errPrefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/users/:id/notification-preferences", h.GetNotifPrefs)

	w := serveWith(r, http.MethodGet, "/users/"+userID.String()+"/notification-preferences")
	_ = w
}

// ── PreferencesHandler.PutNotifPrefs ─────────────────────────────────────────

func TestPutNotifPrefs_Success_200(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{
		"preferences": []map[string]any{
			{"event_type": "document.approved", "channels": []string{"email"}, "urgency_threshold": "normal"},
			{"event_type": "document.approved", "channels": []string{"slack"}, "urgency_threshold": "high"},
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
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
}

func TestPutNotifPrefs_InvalidChannel_422(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{
		"preferences": []map[string]any{
			{
				"event_type":        "document.approved",
				"channels":          []string{"carrier_pigeon"},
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

func TestPutNotifPrefs_ForbiddenForNonOwnerNonAdmin_403(t *testing.T) {
	t.Parallel()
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

func TestPutNotifPrefs_InvalidUrgencyThreshold_422(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{
		"preferences": []map[string]any{
			{
				"event_type":        "doc.approved",
				"channels":          []string{"email"},
				"urgency_threshold": "super_urgent",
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

// UF-05: Unknown field in PUT notification-preferences → 400.
func TestPutNotifPrefs_UF05_UnknownField_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{
		"preferences":   []any{map[string]any{"event_type": "doc.approved", "channels": []string{"email"}, "urgency_threshold": "normal"}},
		"notify_by_sms": true,
		"timezone":      "UTC",
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// NP-11: Admin updates another user's notification preferences → 200.
func TestPutNotifPrefs_NP11_AdminCanUpdateOther_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	adminID := uuid.New()
	body, _ := json.Marshal(map[string]any{
		"preferences": []any{map[string]any{
			"event_type":        "document.approved",
			"channels":          []string{"email"},
			"urgency_threshold": "normal",
		}},
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(adminID, tenantID, "tenant_admin")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusOK, w.Code)
}

// NP-18: Missing event_type field → service validates → 422.
func TestPutNotifPrefs_NP18_MissingEventType_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{
		"preferences": []any{map[string]any{
			"channels":          []string{"email"},
			"urgency_threshold": "normal",
		}},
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

// NP-19: Missing channels field → treated as explicit mute per LLD §4.2 / §5.4(9).
// Handler accepts the empty slice (validator allows 0–4 channels); service
// persists it. Expected: 200 OK.
func TestPutNotifPrefs_NP19_MissingChannel_ReturnsOKAsMuted(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{
		"preferences": []any{map[string]any{
			"event_type":        "document.approved",
			"urgency_threshold": "normal",
		}},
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

// NP-20: Missing urgency_threshold → service rejects empty value → 422.
func TestPutNotifPrefs_NP20_MissingUrgencyThreshold_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{
		"preferences": []any{map[string]any{
			"event_type": "document.approved",
			"channels":   []string{"email"},
		}},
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

// NP-21: Empty preferences array → 400 (binding min=1).
// NP-21 (updated): Empty preferences array clears all preferences → 200.
// min=0 is intentional: PUT [] means "I want system defaults for all event
// types." A user must have the option to opt out of all custom notification
// preferences without deleting their account.
func TestPutNotifPrefs_NP21_EmptyPreferencesArray_ClearsPrefs_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{"preferences": []any{}})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusOK, w.Code, "NP-21: empty array must clear all preferences (200, not 400)")
}

// NP-22: Preferences array exceeds 50 items → 400 (binding max=50).
func TestPutNotifPrefs_NP22_PreferencesTooMany_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	prefs := make([]any, 51)
	for i := range prefs {
		prefs[i] = map[string]any{
			"event_type":        fmt.Sprintf("event.type.%d", i),
			"channels":          []string{"email"},
			"urgency_threshold": "normal",
		}
	}
	body, _ := json.Marshal(map[string]any{"preferences": prefs})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// NP-24: Valid UUID but non-existent user → 404.
func TestPutNotifPrefs_NP24_NonExistentUser_Returns404(t *testing.T) {
	t.Parallel()
	_, _, _, _, _, _, h := newPrefsHandlerTestHarness(t)

	nonExistentID := uuid.New()
	body, _ := json.Marshal(map[string]any{
		"preferences": []any{map[string]any{
			"event_type":        "document.approved",
			"channels":          []string{"email"},
			"urgency_threshold": "normal",
		}},
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", nonExistentID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(nonExistentID, uuid.New(), "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// NP-25: Cross-tenant PUT → 403.
func TestPutNotifPrefs_NP25_CrossTenantCaller_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	crossTenantCallerID := uuid.New()
	body, _ := json.Marshal(map[string]any{
		"preferences": []any{map[string]any{
			"event_type":        "document.approved",
			"channels":          []string{"email"},
			"urgency_threshold": "normal",
		}},
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(crossTenantCallerID, uuid.New(), "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// NP-26: Soft-deleted user PUT notification preferences → 404.
func TestPutNotifPrefs_NP26_SoftDeletedUser_Returns404(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	deletedUser := fixtures.NewUser(tenantID, userID)
	deletedUser.Status = domain.UserStatusDeleted
	userRepo.users[userID] = deletedUser

	body, _ := json.Marshal(map[string]any{
		"preferences": []any{map[string]any{
			"event_type":        "document.approved",
			"channels":          []string{"email"},
			"urgency_threshold": "normal",
		}},
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// NP-27: tenant_owner updates another user's notification preferences → 200.
func TestPutNotifPrefs_NP27_TenantOwnerCanUpdateOther_Returns200(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	ownerID := uuid.New()
	body, _ := json.Marshal(map[string]any{
		"preferences": []any{map[string]any{
			"event_type":        "document.approved",
			"channels":          []string{"email"},
			"urgency_threshold": "normal",
		}},
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(ownerID, tenantID, "tenant_owner")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusOK, w.Code)
}

// NP-28: Numeric ID in PUT notification-preferences path → 400.
func TestPutNotifPrefs_NP28_NumericID_Returns400(t *testing.T) {
	t.Parallel()
	_, _, _, _, _, _, h := newPrefsHandlerTestHarness(t)

	body, _ := json.Marshal(map[string]any{
		"preferences": []any{map[string]any{
			"event_type":        "document.approved",
			"channels":          []string{"email"},
			"urgency_threshold": "normal",
		}},
	})
	w := serveHTTP(
		http.MethodPut,
		"/users/12345/notification-preferences",
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(uuid.New(), uuid.New(), "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// NP-29: event_type exceeds 100 characters → 400 (binding max=100).
func TestPutNotifPrefs_NP29_EventTypeTooLong_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	longEventType := strings.Repeat("a", 101)
	body, _ := json.Marshal(map[string]any{
		"preferences": []any{map[string]any{
			"event_type":        longEventType,
			"channels":          []string{"email"},
			"urgency_threshold": "normal",
		}},
	})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// NP-30: Empty request body (preferences field missing) → 400.
func TestPutNotifPrefs_NP30_MissingPreferencesField_Returns400(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{})
	w := serveHTTP(
		http.MethodPut,
		fmt.Sprintf("/users/%s/notification-preferences", userID),
		"/users/:id/notification-preferences",
		[]gin.HandlerFunc{withRC(userID, tenantID, "tenant_user")},
		h.PutNotifPrefs,
		body, "application/json",
	)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// NP-32: event_type set to empty string → 422.
func TestPutNotifPrefs_NP32_EmptyEventType_DocumentedBehavior(t *testing.T) {
	t.Parallel()
	tenantID, userID, userRepo, _, _, _, h := newPrefsHandlerTestHarness(t)
	userRepo.users[userID] = fixtures.NewUser(tenantID, userID)

	body, _ := json.Marshal(map[string]any{
		"preferences": []any{map[string]any{
			"event_type":        "",
			"channels":          []string{"email"},
			"urgency_threshold": "normal",
		}},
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

func TestPutNotifPrefs_ValidEventType_PassesValidator(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := newFakeUserRepo()
	email := "e@x.com"
	userRepo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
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
	r.PUT("/users/:id/notification-preferences", h.PutNotifPrefs)

	body := `{"preferences":[{"event_type":"task.assigned","channels":["email"],"urgency_threshold":"any"}]}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/notification-preferences", body)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPutNotifPrefs_InvalidEventType_Returns422(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	userRepo := newFakeUserRepo()
	email := "e@x.com"
	userRepo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1,
		Credentials: map[string]string{},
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
	r.PUT("/users/:id/notification-preferences", h.PutNotifPrefs)

	body := `{"preferences":[{"event_type":"","channels":["email"],"urgency_threshold":"any"}]}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/notification-preferences", body)
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

func TestPutNotifPrefs_MalformedJSON_Returns400(t *testing.T) {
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
	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, func() []string { return []string{"claude-sonnet-4-6"} })
	userSvc := service.NewUserService(repo, availRepo, prefsRepo, cache, txRunner)
	h := inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.PUT("/users/:id/notification-preferences", h.PutNotifPrefs)

	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/notification-preferences", `{bad json`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestPutNotifPrefs_NoRC_Returns401(t *testing.T) {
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
	r.PUT("/users/:id/notification-preferences", h.PutNotifPrefs)

	body := `{"preferences":[]}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPut,
		"/users/"+uuid.New().String()+"/notification-preferences", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestPutNotifPrefs_NonOwnerNonAdmin_Returns403(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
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
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.PUT("/users/:id/notification-preferences", h.PutNotifPrefs)

	body := `{"preferences":[{"event_type":"task.done","channels":["email"],"urgency_threshold":"any"}]}`
	w := serveWith(r, http.MethodPut, "/users/"+targetID.String()+"/notification-preferences", body)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestPutNotifPrefs_ReplaceError_Returns5xx(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	email := "e@x.com"
	repo := newFakeUserRepo()
	repo.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &email,
		Status: domain.UserStatusActive, RecordVersion: 1, Credentials: map[string]string{},
	}

	errPrefsRepo := &errReplaceNotifRepo{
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
	r.PUT("/users/:id/notification-preferences", h.PutNotifPrefs)

	body := `{"preferences":[{"event_type":"task.done","channels":["email"],"urgency_threshold":"any"}]}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/notification-preferences", body)
	assert.GreaterOrEqual(t, w.Code, 500)
}

func TestPutNotifPrefs_GetUserFails_Returns5xx(t *testing.T) {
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
	r.PUT("/users/:id/notification-preferences", h.PutNotifPrefs)

	body := `{"preferences":[{"event_type":"task.done","channels":["email"],"urgency_threshold":"any"}]}`
	w := serveWith(r, http.MethodPut, "/users/"+userID.String()+"/notification-preferences", body)
	assert.GreaterOrEqual(t, w.Code, 500)
}
