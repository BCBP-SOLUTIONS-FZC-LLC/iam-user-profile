package postgres_test

import (
	"context"
	"testing"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestOutboxPublisher_Enqueue_UnmarshalablePayload covers the json.Marshal
// error path. A channel value cannot be marshaled to JSON.
func TestOutboxPublisher_Enqueue_UnmarshalablePayload(t *testing.T) {
	pub := fixtures.NewOutboxPublisher("iam-user-profile")
	evt := &domain.DomainEvent{
		ID:   uuid.New().String(),
		Type: domain.EventUserProvisioned,
		Data: make(chan struct{}), // chan cannot be JSON-marshaled
	}
	// Attach a (nil) tx so we get past TxFromContext and hit json.Marshal.
	err := pub.Enqueue(pgadapter.WithTx(context.Background(), nil), evt)
	require.Error(t, err, "unmarshalable payload must return a json.Marshal error")
}
