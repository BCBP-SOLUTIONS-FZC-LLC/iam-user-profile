package consumer

import (
	"context"

	"github.com/google/uuid"

	pgdomain "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
)

// systemPrincipal is the non-UUID identity GUCBridgeMiddleware and internal
// HTTP callers use for iam-system-originated writes (see middleware.go).
const systemPrincipal = "iam-system"

// withTenantGUC binds app.tenant_id (and app.user_id as systemPrincipal) into
// ctx via pgcommon's GUCSet so the next pool checkout issues transaction-local
// SET LOCAL for RLS-scoped repository calls.
func withTenantGUC(ctx context.Context, tenantID uuid.UUID) context.Context {
	return pgcommon.WithGUCSet(ctx, pgdomain.GUCSet{
		UserID:      systemPrincipal,
		TenantID:    tenantID.String(),
		TenantRoles: []string{systemPrincipal},
	})
}
