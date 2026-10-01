package fixtures

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
)

// WithGUC builds a context carrying both a typed requestctx.RequestContext
// and a pgcommon GUCSet — mirrors the HTTP GUCBridgeMiddleware for tests.
func WithGUC(ctx context.Context, rc *requestctx.RequestContext) context.Context {
	ctx = requestctx.WithContext(ctx, rc)
	g, _ := pgcommon.GUCSetFromContext(ctx)
	g.UserID = rc.UserID.String()
	g.TenantID = rc.TenantID.String()
	g.TenantRoles = rc.Roles
	return pgcommon.WithGUCSet(ctx, g)
}

// NewRC creates a RequestContext with the given tenant and user IDs.
func NewRC(tenantID, userID uuid.UUID, roles ...string) *requestctx.RequestContext {
	return &requestctx.RequestContext{
		UserID:   userID,
		TenantID: tenantID,
		Roles:    roles,
	}
}
