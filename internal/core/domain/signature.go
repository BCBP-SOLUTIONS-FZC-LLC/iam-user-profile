package domain

import (
	"fmt"

	"github.com/google/uuid"
)

// SignatureObjectKey is the one S3 object key a user's signature may live
// at: <tenant>/<user>/signature. The presigned PUT is issued for exactly this
// key, and confirm accepts only this key, so a user can never bind (and later
// trigger erasure of) another user's object.
func SignatureObjectKey(tenantID, userID uuid.UUID) string {
	return fmt.Sprintf("%s/%s/signature", tenantID, userID)
}
