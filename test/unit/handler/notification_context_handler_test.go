package handler_test

// POST /api/v1/internal/users:notification-context (C-UP-2): admitted for
// the notification-system principal (notification-router,
// notification-dispatcher; the NetworkPolicy names them) and iam-system,
// refused for ordinary users and llm-system.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
)

const notifCtxPath = "/api/v1/internal/users:notification-context"

func postNotifCtx(t *testing.T, userID, tenantID, roles, body string) *httptest.ResponseRecorder {
	t.Helper()
	h := inboundhttp.NewRouter(minimalRouterCfg()).Handler()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, notifCtxPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-user-id", userID)
	req.Header.Set("x-tenant-id", tenantID)
	req.Header.Set("x-tenant-roles", roles)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestNotificationContext_IamSystem_UnknownIDsOmitted(t *testing.T) {
	t.Parallel()
	tenant := uuid.NewString()
	body := `{"tenant_id":"` + tenant + `","user_ids":["` + uuid.NewString() + `"]}`
	w := postNotifCtx(t, "iam-system", tenant, "iam-system", body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, []any{}, resp["users"])
}

func TestNotificationContext_NotificationSystem_Allowed(t *testing.T) {
	t.Parallel()
	tenant := uuid.NewString()
	body := `{"tenant_id":"` + tenant + `","user_ids":["` + uuid.NewString() + `"]}`
	// Exact headers Notification sends, and the role-only form.
	for _, uid := range []string{"notification-system", uuid.NewString()} {
		w := postNotifCtx(t, uid, tenant, "notification-system", body)
		require.Equal(t, http.StatusOK, w.Code, "uid %s: %s", uid, w.Body.String())
	}
}

func TestNotificationContext_TenantMismatch_400(t *testing.T) {
	t.Parallel()
	body := `{"tenant_id":"` + uuid.NewString() + `","user_ids":["` + uuid.NewString() + `"]}`
	w := postNotifCtx(t, "iam-system", uuid.NewString(), "iam-system", body)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

func TestNotificationContext_Over100IDs_400(t *testing.T) {
	t.Parallel()
	tenant := uuid.NewString()
	ids := make([]string, 101)
	for i := range ids {
		ids[i] = `"` + uuid.NewString() + `"`
	}
	body := `{"tenant_id":"` + tenant + `","user_ids":[` + strings.Join(ids, ",") + `]}`
	w := postNotifCtx(t, "iam-system", tenant, "iam-system", body)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

func TestNotificationContext_EmptyIDs_400(t *testing.T) {
	t.Parallel()
	tenant := uuid.NewString()
	w := postNotifCtx(t, "iam-system", tenant, "iam-system", `{"tenant_id":"`+tenant+`","user_ids":[]}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

func TestNotificationContext_NonSystemCallers_403(t *testing.T) {
	t.Parallel()
	tenant, user := uuid.NewString(), uuid.NewString()
	body := `{"tenant_id":"` + tenant + `","user_ids":["` + uuid.NewString() + `"]}`
	for _, c := range []struct{ uid, roles string }{
		{user, "tenant_admin"},
		{"llm-system", "llm-system"},
		{"llm-system", "llm-system,iam-system"},
	} {
		w := postNotifCtx(t, c.uid, tenant, c.roles, body)
		assert.Equal(t, http.StatusForbidden, w.Code, "caller %v", c)
	}
}
