package http

// LLD v10 internal (white-box) coverage tests. Every case here targets an
// unexported helper or a code path unreachable through the black-box handler
// tests, so it lives in the same package.

import (
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

// ── LLD-v10 T-36: canSeePhone with nil RC returns false ──────────────────────
//
// Reachable in production only via a defensive path (mustRC always aborts
// with 401 before toUserResponse runs), but the guard exists to keep the
// helper safe if it is ever reused from a handler that forgot the check.
func TestCanSeePhone_NilRC_ReturnsFalse(t *testing.T) {
	t.Parallel()
	assert.False(t, canSeePhone(nil, uuid.New()))
}

// ── LLD-v10 T-37: canSeePhone — self returns true ────────────────────────────

func TestCanSeePhone_Self_ReturnsTrue(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	rc := &requestctx.RequestContext{UserID: id, TenantID: uuid.New()}
	assert.True(t, canSeePhone(rc, id))
}

// ── LLD-v10 T-38: canSeePhone — cross-user non-admin returns false ───────────

func TestCanSeePhone_CrossUser_NonAdmin_ReturnsFalse(t *testing.T) {
	t.Parallel()
	rc := &requestctx.RequestContext{
		UserID:   uuid.New(),
		TenantID: uuid.New(),
		Roles:    []string{"tenant_user"},
	}
	assert.False(t, canSeePhone(rc, uuid.New()))
}

// ── LLD-v10 T-39: canSeePhone — cross-user tenant_admin returns true ─────────

func TestCanSeePhone_TenantAdmin_ReturnsTrue(t *testing.T) {
	t.Parallel()
	rc := &requestctx.RequestContext{
		UserID:   uuid.New(),
		TenantID: uuid.New(),
		Roles:    []string{"tenant_admin"},
	}
	assert.True(t, canSeePhone(rc, uuid.New()))
}

// ── LLD-v10 T-40: canSeePhone — cross-user tenant_owner returns true ─────────

func TestCanSeePhone_TenantOwner_ReturnsTrue(t *testing.T) {
	t.Parallel()
	rc := &requestctx.RequestContext{
		UserID:   uuid.New(),
		TenantID: uuid.New(),
		Roles:    []string{"tenant_owner"},
	}
	assert.True(t, canSeePhone(rc, uuid.New()))
}
