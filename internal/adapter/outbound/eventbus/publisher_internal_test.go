// White-box test for insertEnvelope's marshal-error defense. This must be in
// package eventbus (not eventbus_test) to call the unexported insertEnvelope
// function directly.
package eventbus

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// internalMockTx embeds pgx.Tx so only Exec needs to be implemented. Any call
// to an un-overridden method will panic — intentional, since this test must
// never reach Exec.
type internalMockTx struct {
	pgx.Tx
	execCalled bool
}

func (m *internalMockTx) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	m.execCalled = true
	return pgconn.CommandTag{}, nil
}

// TestInsertEnvelope_NonJSONPayload_ReturnsMarshalError simulates what would
// happen if a Glue-header-shaped byte sequence ever reached insertEnvelope
// despite the new architecture (validation-only outbox, wire-format encoding
// deferred to SNS-publish time) preventing that through the public Enqueue
// API. It preserves regression coverage for the discarded-error fix at the
// function level, independent of whether the public API can still trigger it.
func TestInsertEnvelope_NonJSONPayload_ReturnsMarshalError(t *testing.T) {
	nonJSONPayload := json.RawMessage(append([]byte{0x03, 0x00}, make([]byte, 16)...))
	env := events.Envelope[json.RawMessage]{
		ID:        "00000000-0000-0000-0000-000000000001",
		Type:      "user.provisioned",
		Source:    "iam-user-profile",
		Timestamp: time.Now(),
		Payload:   nonJSONPayload,
	}

	tx := &internalMockTx{}
	err := insertEnvelope(context.Background(), tx, env)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "marshal envelope")
	assert.False(t, tx.execCalled, "Exec must not be called when envelope marshaling fails")
}
