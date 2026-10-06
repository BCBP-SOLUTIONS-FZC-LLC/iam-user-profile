package consumer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	eventsmock "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events/mock"
)

// An event type with no wired handler is acknowledged and recorded, so its
// redelivery is a duplicate rather than another unknown-type ack.
func TestUserEventConsumer_UnknownType_RecordedInLedger(t *testing.T) {
	ledger := newFakeLedger(domain.ConsumerTenantLifecycle)
	c := NewUserEventConsumer(newTestProvSvc(newFakeUserRepo(), nil), ledger, nil, testLogger{})

	eventID := uuid.New().String()
	env := events.Envelope[json.RawMessage]{ID: eventID, Type: "TenantSuspended", TenantID: uuid.New().String()}

	require.NoError(t, c.Handle(context.Background(), env))
	assert.True(t, ledger.isProcessed(eventID))
}

// A redelivery skips the handler and increments the Tier 3 duplicate counter
// (iam_user_profile_processed_events_duplicates_total{consumer}).
func TestWithDedup_Duplicate_SkipsHandlerAndCounts(t *testing.T) {
	fixtures.InitMetrics()
	require.NotNil(t, metrics.ProcessedEventsDuplicates)
	counter := metrics.ProcessedEventsDuplicates.WithLabelValues(string(domain.ConsumerTenantLifecycle))
	before := testutil.ToFloat64(counter)

	ledger := newFakeLedger(domain.ConsumerTenantLifecycle)
	calls := 0
	h := withDedup(ledger, func(context.Context, events.Envelope[json.RawMessage]) error {
		calls++
		return nil
	})
	env := events.Envelope[json.RawMessage]{ID: uuid.New().String(), Type: tenantOffboardedEventType}

	require.NoError(t, h(context.Background(), env))
	require.NoError(t, h(context.Background(), env))

	assert.Equal(t, 1, calls)
	assert.InDelta(t, before+1, testutil.ToFloat64(counter), 0.001)
}

func TestRequireDLQ(t *testing.T) {
	ctx := context.Background()
	const queue = "http://localhost:4566/000000000000/tenant-lifecycle-user-profile-q"

	t.Run("resolved", func(t *testing.T) {
		require.NoError(t, RequireDLQ(ctx, &eventsmock.DLQPublisher{}, queue, testLogger{}))
	})
	t.Run("idle consumer needs no DLQ", func(t *testing.T) {
		dlq := &eventsmock.DLQPublisher{}
		dlq.SetError(events.ErrDLQNotConfigured)
		require.NoError(t, RequireDLQ(ctx, dlq, "", testLogger{}))
	})
	for _, permanent := range []error{events.ErrDLQNotConfigured, events.ErrDLQInvalidRedrivePolicy} {
		t.Run("no usable RedrivePolicy aborts startup", func(t *testing.T) {
			dlq := &eventsmock.DLQPublisher{}
			dlq.SetError(permanent)
			require.ErrorIs(t, RequireDLQ(ctx, dlq, queue, testLogger{}), permanent)
		})
	}
	t.Run("transient failure does not abort startup", func(t *testing.T) {
		dlq := &eventsmock.DLQPublisher{}
		dlq.SetError(errors.New("throttled"))
		require.NoError(t, RequireDLQ(ctx, dlq, queue, testLogger{}))
	})
}

// The event_type label comes from the message; it must stay bounded.
func TestUnknownTypeLabel_IsBounded(t *testing.T) {
	assert.Equal(t, "other", unknownTypeLabel("bad type with spaces"))
	assert.Equal(t, "other", unknownTypeLabel(strings.Repeat("A", 65)))
	seen := map[string]bool{}
	for i := range 3 * maxUnknownTypeLabels {
		seen[unknownTypeLabel(fmt.Sprintf("FutureEvent%d", i))] = true
	}
	assert.LessOrEqual(t, len(seen), maxUnknownTypeLabels+1, "at most the cap plus \"other\"")
	assert.True(t, seen["other"])
}
