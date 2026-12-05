package handler_test

// The notification-system principal (Notification's router and dispatcher) is
// admitted to POST /api/v1/internal/users:notification-context and to nothing
// else. These tests drive the real router with the headers Notification sends.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
)

const notifCtxRoute = `/api/v1/internal/users\:notification-context`

// Every registered /api/v1 route except notification-context answers
// notification-system with 403, including internal routes when it also claims
// iam-system and user-facing routes when it also claims tenant_admin.
func TestNotificationSystem_EveryOtherRoute_Returns403(t *testing.T) {
	t.Parallel()
	h := inboundhttp.NewRouter(minimalRouterCfg()).Handler()
	engine, ok := h.(*gin.Engine)
	require.True(t, ok)

	checked := 0
	for _, rt := range engine.Routes() {
		if !strings.HasPrefix(rt.Path, "/api/v1/") {
			continue
		}
		if rt.Method == http.MethodPost && rt.Path == notifCtxRoute {
			continue
		}
		path := strings.ReplaceAll(rt.Path, `\:`, ":")
		path = strings.ReplaceAll(path, "/:id", "/"+uuid.NewString())
		for _, roles := range []string{"notification-system", "notification-system,iam-system", "notification-system,tenant_admin"} {
			for _, uid := range []string{"notification-system", uuid.NewString()} {
				req := httptest.NewRequestWithContext(context.Background(), rt.Method, path, strings.NewReader("{}"))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("x-user-id", uid)
				req.Header.Set("x-tenant-id", uuid.NewString())
				req.Header.Set("x-tenant-roles", roles)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				assert.Equal(t, http.StatusForbidden, w.Code, "%s %s uid %s roles %q", rt.Method, rt.Path, uid, roles)
			}
		}
		checked++
	}
	assert.GreaterOrEqual(t, checked, 18, "every other /api/v1 route must be covered")
}

// llm-system stays refused on the notification route, and notification-system
// stays refused on llm-context.
func TestNotificationSystem_LLMSystemSeparation(t *testing.T) {
	t.Parallel()
	tenant := uuid.NewString()
	body := `{"tenant_id":"` + tenant + `","user_ids":["` + uuid.NewString() + `"]}`
	w := postNotifCtx(t, "llm-system", tenant, "llm-system,notification-system", body)
	assert.Equal(t, http.StatusForbidden, w.Code, "llm-system principal must stay refused on notification-context")

	h := inboundhttp.NewRouter(minimalRouterCfg()).Handler()
	w = serveIdentity(h, http.MethodGet, llmContextPath(uuid.NewString()), "notification-system", tenant, "notification-system")
	assert.Equal(t, http.StatusForbidden, w.Code)
}
