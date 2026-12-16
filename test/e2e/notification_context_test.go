//go:build e2e

package e2e_test

// Acceptance tests for POST /api/v1/internal/users:notification-context
// (C-UP-2). These run against a real Postgres container to verify the full
// HTTP + DB stack with the notification-system principal that notification-api
// sends (U-9 / T-12 flows, LLD rev 0.77).

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	httpadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type notifCtxEnv struct {
	srv *httptest.Server
	// provision inserts a user into the same DB the HTTP server reads from.
	provision func(tenantID, userID uuid.UUID, email string)
	// softDelete soft-deletes a user in the same DB.
	softDelete func(tenantID, userID uuid.UUID)
}

// newNotifCtxEnv builds a minimal httptest.Server wired with real Postgres
// and the NotificationContextHandler. All helpers operate against the same DB
// pool so state written via provision/softDelete is visible to the HTTP handler.
func newNotifCtxEnv(t *testing.T) *notifCtxEnv {
	t.Helper()
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	t.Cleanup(cleanup)

	userRepo := pgadapter.NewUserRepository(pool)
	availRepo := pgadapter.NewAvailabilityRepository(pool)
	prefsRepo := pgadapter.NewPreferencesRepository(pool)
	cache := fixtures.NewMockCache()
	txRunner := pgadapter.NewTxRunner(pool, nil)

	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, nil, txRunner)
	notifCtxSvc := service.NewNotificationContextService(userRepo, prefsRepo)

	logger := &tLogger{t}

	router := httpadapter.NewRouter(httpadapter.RouterConfig{
		GinConfig: gincommon.Config{
			Domain: "iam", Environment: "test",
			ServiceName: "iam-user-profile",
		},
		NotificationContextHandler: httpadapter.NewNotificationContextHandler(notifCtxSvc, logger),
		Postgres:                   mockPinger{},
		Cache:                      mockPinger{},
		Outbox:                     mockPinger{},
	})

	srv := httptest.NewServer(router.Handler())
	t.Cleanup(srv.Close)

	return &notifCtxEnv{
		srv: srv,
		provision: func(tenantID, userID uuid.UUID, email string) {
			t.Helper()
			appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
			_, err := provSvc.Provision(appCtx, service.ProvisionInput{
				UserID:      userID,
				TenantID:    tenantID,
				Email:       email,
				DisplayName: "Notif E2E User",
			})
			require.NoError(t, err, "provision user")
		},
		softDelete: func(tenantID, userID uuid.UUID) {
			t.Helper()
			appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
			require.NoError(t, provSvc.SoftDelete(appCtx, tenantID, userID), "soft-delete user")
		},
	}
}

// postNotifCtxHTTP sends the request to a live httptest.Server.
func postNotifCtxHTTP(t *testing.T, srv *httptest.Server, callerUID, tenantID, roles, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(),
		http.MethodPost, srv.URL+"/api/v1/internal/users:notification-context",
		bytes.NewBufferString(body),
	)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-user-id", callerUID)
	req.Header.Set("x-tenant-id", tenantID)
	req.Header.Set("x-tenant-roles", roles)
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	return resp
}

// TestE2E_NotificationContext_NotificationSystemPrincipal verifies the full
// HTTP + DB path when notification-api calls the endpoint (notification-system
// principal, NA-OQ-1 fix, LLD rev 0.77).
func TestE2E_NotificationContext_NotificationSystemPrincipal(t *testing.T) {
	env := newNotifCtxEnv(t)

	tenantID := uuid.New()
	userID := uuid.New()
	env.provision(tenantID, userID, "notif-e2e@example.com")

	body := `{"tenant_id":"` + tenantID.String() + `","user_ids":["` + userID.String() + `"]}`
	resp := postNotifCtxHTTP(t, env.srv, "notification-system", tenantID.String(), "notification-system", body)
	defer func() { _ = resp.Body.Close() }()

	require.Equal(t, http.StatusOK, resp.StatusCode)

	var got struct {
		Users []struct {
			UserID        string  `json:"user_id"`
			Email         *string `json:"email"`
			EmailVerified bool    `json:"email_verified"`
			DisplayName   string  `json:"display_name"`
			Locale        string  `json:"locale"`
			Status        string  `json:"status"`
			Preferences   []any   `json:"preferences"`
		} `json:"users"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&got))

	require.Len(t, got.Users, 1)
	u := got.Users[0]
	assert.Equal(t, userID.String(), u.UserID)
	require.NotNil(t, u.Email, "email must be present (string), not null, for a provisioned user with an address")
	assert.Equal(t, "notif-e2e@example.com", *u.Email)
	assert.True(t, u.EmailVerified, "email_verified must be true when email is non-null")
	assert.Equal(t, "Notif E2E User", u.DisplayName)
	assert.Equal(t, "active", u.Status)
	assert.NotNil(t, u.Preferences, "preferences must be an array (empty, not null) when no rows exist")
}

// TestE2E_NotificationContext_UnknownIDsOmitted verifies that IDs with no
// profile row are silently dropped — no 404.
func TestE2E_NotificationContext_UnknownIDsOmitted(t *testing.T) {
	env := newNotifCtxEnv(t)

	tenantID := uuid.New()
	userID := uuid.New()
	unknownID := uuid.New()
	env.provision(tenantID, userID, "notif-e2e-known@example.com")

	body := `{"tenant_id":"` + tenantID.String() + `","user_ids":["` + userID.String() + `","` + unknownID.String() + `"]}`
	resp := postNotifCtxHTTP(t, env.srv, "notification-system", tenantID.String(), "notification-system", body)
	defer func() { _ = resp.Body.Close() }()

	require.Equal(t, http.StatusOK, resp.StatusCode)

	var got struct {
		Users []struct {
			UserID string `json:"user_id"`
		} `json:"users"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&got))
	require.Len(t, got.Users, 1, "unknown ID must be silently omitted")
	assert.Equal(t, userID.String(), got.Users[0].UserID)
}

// TestE2E_NotificationContext_EmailNullForDeletedUser confirms that a
// soft-deleted user is included in the response (status=deleted) but with
// email: null and preferences: [].
func TestE2E_NotificationContext_EmailNullForDeletedUser(t *testing.T) {
	env := newNotifCtxEnv(t)

	tenantID := uuid.New()
	userID := uuid.New()
	env.provision(tenantID, userID, "notif-e2e-del@example.com")
	env.softDelete(tenantID, userID)

	body := `{"tenant_id":"` + tenantID.String() + `","user_ids":["` + userID.String() + `"]}`
	resp := postNotifCtxHTTP(t, env.srv, "notification-system", tenantID.String(), "notification-system", body)
	defer func() { _ = resp.Body.Close() }()

	require.Equal(t, http.StatusOK, resp.StatusCode)

	var raw map[string]json.RawMessage
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&raw))

	var users []map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw["users"], &users))
	require.Len(t, users, 1, "soft-deleted user must appear (status=deleted)")

	assert.Equal(t, `"deleted"`, string(users[0]["status"]))
	assert.Equal(t, `null`, string(users[0]["email"]), "email must be JSON null (not absent) for a deleted user")
	assert.Equal(t, `false`, string(users[0]["email_verified"]))
	assert.Equal(t, `[]`, string(users[0]["preferences"]))
}
