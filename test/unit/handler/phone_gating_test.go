package handler_test

// LLD v10 §5.2 / §16 C11 (L1) — phone field-level minimization.
//
// GET /users/:id returns `phone` only when the caller is self or holds
// `tenant_admin` / `tenant_owner`. Every other same-tenant reader gets a
// projection with an empty `phone` field. Batch reads follow the same rule
// per-user, so a caller may see their own phone but not their peers'.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
)

// ── LLD-v10 T-14: self read includes phone ───────────────────────────────────

func TestGetUser_Self_ReturnsPhone(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	u := fixtures.NewUser(tenantID, userID)
	u.Phone = "+12125550100"

	repo := newFakeUserRepo()
	repo.users[userID] = u

	r, h := makeUserRouter(repo)
	r.Use(withRC(userID, tenantID, "tenant_user")) // caller == target
	r.GET("/users/:id", h.GetUser)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+userID.String(), nil)
	w := doRequest(r, req)

	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "+12125550100", body["phone"], "self must see own phone")
}

// ── LLD-v10 T-15: cross-user read omits phone ────────────────────────────────

func TestGetUser_CrossUser_TenantMember_OmitsPhone(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	target := fixtures.NewUser(tenantID, targetID)
	target.Phone = "+12125550100"

	repo := newFakeUserRepo()
	repo.users[targetID] = target

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_user"))
	r.GET("/users/:id", h.GetUser)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+targetID.String(), nil)
	w := doRequest(r, req)

	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	// The `omitempty` tag on Phone means an empty value drops the key entirely.
	// Either "phone" absent or "" is acceptable — both signal minimization.
	if v, ok := body["phone"]; ok {
		assert.Equal(t, "", v, "cross-user read must not disclose phone")
	}
}

// ── LLD-v10 T-16: tenant_admin cross-user read includes phone ────────────────

func TestGetUser_TenantAdmin_ReturnsPhone(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	target := fixtures.NewUser(tenantID, targetID)
	target.Phone = "+12125550100"

	repo := newFakeUserRepo()
	repo.users[targetID] = target

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_admin"))
	r.GET("/users/:id", h.GetUser)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+targetID.String(), nil)
	w := doRequest(r, req)

	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "+12125550100", body["phone"], "tenant_admin must see peer phone")
}

// ── LLD-v10 T-17: tenant_owner cross-user read includes phone ────────────────

func TestGetUser_TenantOwner_ReturnsPhone(t *testing.T) {
	t.Parallel()
	tenantID, callerID, targetID := uuid.New(), uuid.New(), uuid.New()
	target := fixtures.NewUser(tenantID, targetID)
	target.Phone = "+12125550100"

	repo := newFakeUserRepo()
	repo.users[targetID] = target

	r, h := makeUserRouter(repo)
	r.Use(withRC(callerID, tenantID, "tenant_owner"))
	r.GET("/users/:id", h.GetUser)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/users/"+targetID.String(), nil)
	w := doRequest(r, req)

	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "+12125550100", body["phone"], "tenant_owner must see peer phone")
}
