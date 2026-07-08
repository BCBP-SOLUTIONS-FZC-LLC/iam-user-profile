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
