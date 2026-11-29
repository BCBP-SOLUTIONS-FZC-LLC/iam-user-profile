package handler_test

// The llm-system principal (llm-workers Temporal workers, LLD rev 0.76) is
// admitted to GET /api/v1/internal/users/:id/llm-context and to nothing else.
// These tests drive the real router (GUCBridge → RejectLLMSystemPrincipal /
// RequireInternalCaller → handler) with the headers the workers send.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
)

const llmContextRoute = "/api/v1/internal/users/:id/llm-context"

func serveIdentity(h http.Handler, method, path, userID, tenantID, roles string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, path, nil)
	req.Header.Set("x-user-id", userID)
	req.Header.Set("x-tenant-id", tenantID)
	if roles != "" {
		req.Header.Set("x-tenant-roles", roles)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func llmContextPath(id string) string {
	return strings.Replace(llmContextRoute, ":id", id, 1)
}

// The workers' exact headers reach llm-context; the subject is the path :id,
// not the llm-system caller.
func TestLLMSystem_LLMContext_Allowed_SubjectIsPathID(t *testing.T) {
	t.Parallel()
	h := inboundhttp.NewRouter(minimalRouterCfg()).Handler()
	subject := uuid.New()

	w := serveIdentity(h, http.MethodGet, llmContextPath(subject.String()), "llm-system", uuid.NewString(), "llm-system")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, subject.String(), body["user_id"], "subject must come from the path, not x-user-id")
	assert.NotEqual(t, requestctx.LLMSystemSentinelUUID, body["user_id"])
}

func TestLLMSystem_LLMContext_InvalidPathID_Returns400(t *testing.T) {
	t.Parallel()
	h := inboundhttp.NewRouter(minimalRouterCfg()).Handler()
	w := serveIdentity(h, http.MethodGet, llmContextPath("not-a-uuid"), "llm-system", uuid.NewString(), "llm-system")
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

// A role-only claim (x-tenant-roles: llm-system with a real user id) is the
// same principal: allowed on llm-context, refused as a user elsewhere.
func TestLLMSystem_RoleOnly_HeldToAllowList(t *testing.T) {
	t.Parallel()
	h := inboundhttp.NewRouter(minimalRouterCfg()).Handler()
	tenant, caller := uuid.NewString(), uuid.New()

	w := serveIdentity(h, http.MethodGet, llmContextPath(uuid.NewString()), caller.String(), tenant, "llm-system")
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = serveIdentity(h, http.MethodGet, "/api/v1/users/"+caller.String(), caller.String(), tenant, "llm-system,tenant_admin")
	assert.Equal(t, http.StatusForbidden, w.Code, "llm-system must not read a profile as self or admin")
}

// Every registered /api/v1 route except llm-context answers llm-system with
// 403 — including internal routes when it also claims iam-system, and
// user-facing routes when it also claims tenant_admin.
func TestLLMSystem_EveryOtherRoute_Returns403(t *testing.T) {
	t.Parallel()
	h := inboundhttp.NewRouter(minimalRouterCfg()).Handler()
	engine, ok := h.(*gin.Engine)
	require.True(t, ok)

	checked := 0
	for _, rt := range engine.Routes() {
		if !strings.HasPrefix(rt.Path, "/api/v1/") {
			continue
		}
		if rt.Method == http.MethodGet && rt.Path == llmContextRoute {
			continue
		}
		path := strings.ReplaceAll(rt.Path, `\:`, ":")
		path = strings.ReplaceAll(path, "/:id", "/"+uuid.NewString())
		for _, roles := range []string{"llm-system", "llm-system,iam-system", "llm-system,tenant_admin"} {
			w := serveIdentity(h, rt.Method, path, "llm-system", uuid.NewString(), roles)
			assert.Equal(t, http.StatusForbidden, w.Code, "%s %s with roles %q", rt.Method, rt.Path, roles)
		}
		checked++
	}
	assert.GreaterOrEqual(t, checked, 18, "every other /api/v1 route must be covered")
}

// The existing callers are unchanged: iam-system reaches llm-context and the
// other internal routes; an ordinary user is refused on internal routes and
// not refused on their own profile.
func TestLLMSystem_ExistingCallersUnchanged(t *testing.T) {
	t.Parallel()
	h := inboundhttp.NewRouter(minimalRouterCfg()).Handler()
	tenant, user := uuid.NewString(), uuid.NewString()

	w := serveIdentity(h, http.MethodGet, llmContextPath(user), "iam-system", tenant, "iam-system")
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = serveIdentity(h, http.MethodGet, llmContextPath(user), user, tenant, "iam-system")
	assert.Equal(t, http.StatusOK, w.Code, "a UUID caller holding iam-system (RAG & Generation) still passes")

	w = serveIdentity(h, http.MethodGet, llmContextPath(user), user, tenant, "tenant_admin")
	assert.Equal(t, http.StatusForbidden, w.Code)

	w = serveIdentity(h, http.MethodGet, "/api/v1/users/"+user, user, tenant, "tenant_member")
	assert.NotEqual(t, http.StatusForbidden, w.Code, "a real user on their own profile is not refused")
}

// Any other non-UUID x-user-id is still a 401.
func TestGUCBridge_UnknownNonUUIDPrincipal_Returns401(t *testing.T) {
	t.Parallel()
	h := inboundhttp.NewRouter(minimalRouterCfg()).Handler()
	w := serveIdentity(h, http.MethodGet, llmContextPath(uuid.NewString()), "llm-admin", uuid.NewString(), "llm-system")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// The handler re-checks its role (defence in depth if mounted without the
// group gate): llm-system passes, a plain user does not.
func TestLLMContextHandler_RoleRecheck(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	svc := service.NewLLMContextService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache())
	h := inboundhttp.NewLLMContextHandler(svc, nopLogger{})

	for roles, want := range map[string]int{"llm-system": http.StatusOK, "tenant_admin": http.StatusForbidden} {
		r := gin.New()
		r.Use(withRC(requestctx.LLMSystemUUID, uuid.New(), roles))
		if roles != "llm-system" {
			r = gin.New()
			r.Use(withRC(uuid.New(), uuid.New(), roles))
		}
		r.GET("/internal/users/:id/llm-context", h.GetLLMContext)
		w := serveWith(r, http.MethodGet, "/internal/users/"+uuid.NewString()+"/llm-context")
		assert.Equal(t, want, w.Code, roles)
	}
}
