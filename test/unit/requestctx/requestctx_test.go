package requestctx_test

import (
	"context"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFromContext_AbsentReturnsNotOK(t *testing.T) {
	_, ok := requestctx.FromContext(context.Background())
	assert.False(t, ok)
}

func TestWithContext_RoundTrip(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	rc := &requestctx.RequestContext{
		UserID:   userID,
		TenantID: tenantID,
		Roles:    []string{"admin"},
	}
	ctx := requestctx.WithContext(context.Background(), rc)
	got, ok := requestctx.FromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, userID, got.UserID)
	assert.Equal(t, tenantID, got.TenantID)
	assert.Equal(t, []string{"admin"}, got.Roles)
}

func TestWithContext_ChildContextInherits(t *testing.T) {
	rc := &requestctx.RequestContext{UserID: uuid.New(), TenantID: uuid.New()}
	parent := requestctx.WithContext(context.Background(), rc)
	child, cancel := context.WithCancel(parent)
	defer cancel()

	got, ok := requestctx.FromContext(child)
	require.True(t, ok)
	assert.Equal(t, rc.UserID, got.UserID)
}

func TestHasRole_True(t *testing.T) {
	rc := &requestctx.RequestContext{Roles: []string{"admin", "viewer"}}
	assert.True(t, rc.HasRole("admin"))
	assert.True(t, rc.HasRole("viewer"))
}

func TestHasRole_False(t *testing.T) {
	rc := &requestctx.RequestContext{Roles: []string{"viewer"}}
	assert.False(t, rc.HasRole("admin"))
}

func TestHasRole_EmptyRoles(t *testing.T) {
	rc := &requestctx.RequestContext{}
	assert.False(t, rc.HasRole("admin"))
}

func TestIsAdmin_TenantAdmin(t *testing.T) {
	rc := &requestctx.RequestContext{Roles: []string{"tenant_admin"}}
	assert.True(t, rc.IsAdmin())
}

func TestIsAdmin_TenantOwner(t *testing.T) {
	rc := &requestctx.RequestContext{Roles: []string{"tenant_owner"}}
	assert.True(t, rc.IsAdmin())
}

func TestIsAdmin_RegularUser(t *testing.T) {
	rc := &requestctx.RequestContext{Roles: []string{"viewer", "editor"}}
	assert.False(t, rc.IsAdmin())
}

func TestIsAdmin_NoRoles(t *testing.T) {
	rc := &requestctx.RequestContext{}
	assert.False(t, rc.IsAdmin())
}

// Table-driven: verify IsAdmin for all known roles.
func TestIsAdmin_TableDriven(t *testing.T) {
	cases := []struct {
		roles   []string
		isAdmin bool
	}{
		{[]string{"tenant_admin"}, true},
		{[]string{"tenant_owner"}, true},
		{[]string{"tenant_admin", "viewer"}, true},
		{[]string{"viewer"}, false},
		{[]string{}, false},
		{nil, false},
	}
	for _, tc := range cases {
		rc := &requestctx.RequestContext{Roles: tc.roles}
		assert.Equal(t, tc.isAdmin, rc.IsAdmin(), "roles=%v", tc.roles)
	}
}

// llm-system is recognised by its sentinel user ID or by its role; a real
// user or an iam-system caller is not llm-system.
func TestIsLLMSystem(t *testing.T) {
	assert.Equal(t, "00000000-0000-0000-0000-0000000000d1", requestctx.LLMSystemUUID.String())
	cases := map[string]struct {
		rc   requestctx.RequestContext
		want bool
	}{
		"sentinel user id":         {requestctx.RequestContext{UserID: requestctx.LLMSystemUUID}, true},
		"role only":                {requestctx.RequestContext{UserID: uuid.New(), Roles: []string{"llm-system"}}, true},
		"with iam-system role too": {requestctx.RequestContext{UserID: requestctx.LLMSystemUUID, Roles: []string{"iam-system", "llm-system"}}, true},
		"iam-system":               {requestctx.RequestContext{UserID: uuid.Nil, Roles: []string{"iam-system"}}, false},
		"real user":                {requestctx.RequestContext{UserID: uuid.New(), Roles: []string{"tenant_admin"}}, false},
	}
	for name, tc := range cases {
		assert.Equal(t, tc.want, tc.rc.IsLLMSystem(), name)
	}
}

// notification-system is recognised by its sentinel user ID or by its role,
// and is distinct from llm-system and iam-system.
func TestIsNotificationSystem(t *testing.T) {
	assert.Equal(t, "00000000-0000-0000-0000-0000000000e1", requestctx.NotificationSystemUUID.String())
	cases := map[string]struct {
		rc   requestctx.RequestContext
		want bool
	}{
		"sentinel user id":         {requestctx.RequestContext{UserID: requestctx.NotificationSystemUUID}, true},
		"role only":                {requestctx.RequestContext{UserID: uuid.New(), Roles: []string{"notification-system"}}, true},
		"with iam-system role too": {requestctx.RequestContext{UserID: requestctx.NotificationSystemUUID, Roles: []string{"iam-system", "notification-system"}}, true},
		"real user":                {requestctx.RequestContext{UserID: uuid.New(), Roles: []string{"tenant_admin"}}, false},
		"iam-system":               {requestctx.RequestContext{UserID: uuid.Nil, Roles: []string{"iam-system"}}, false},
		"llm-system":               {requestctx.RequestContext{UserID: requestctx.LLMSystemUUID, Roles: []string{"llm-system"}}, false},
	}
	for name, tc := range cases {
		assert.Equal(t, tc.want, tc.rc.IsNotificationSystem(), name)
	}
}
