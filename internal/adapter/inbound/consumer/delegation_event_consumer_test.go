package consumer

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeProcessedEventsStore implements port.ProcessedEventsStore in memory.
type fakeProcessedEventsStore struct {
	processed map[string]bool
}

func newFakeProcessedEventsStore() *fakeProcessedEventsStore {
	return &fakeProcessedEventsStore{processed: make(map[string]bool)}
}

func (s *fakeProcessedEventsStore) IsProcessed(_ context.Context, consumer domain.ProcessedEventsConsumer, eventID string) (bool, error) {
	key := string(consumer) + ":" + eventID
	return s.processed[key], nil
}

func (s *fakeProcessedEventsStore) MarkProcessed(_ context.Context, consumer domain.ProcessedEventsConsumer, eventID string) error {
	key := string(consumer) + ":" + eventID
	s.processed[key] = true
	return nil
}

func setupConsumerTest() (*DelegationEventConsumer, *fixtures.FakeAvailabilityRepo, *fakeUserRepo, *fakeProcessedEventsStore) {
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := newFakeUserRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	dedup := newFakeProcessedEventsStore()

	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, nil, txRunner)
	c := NewDelegationEventConsumer(availSvc, dedup, txRunner, testLogger{})
	return c, availRepo, userRepo, dedup
}

// TC-DEL-15: DelegationEnded → delegate pointer cleared
func TestDelegationEventConsumer_TC_DEL_15_PointerCleared(t *testing.T) {
	c, availRepo, userRepo, _ := setupConsumerTest()

	tenantID := uuid.New()
	delegatorID := uuid.New()
	delegateID := uuid.New()

	// Seed delegator user and availability
	userRepo.users[delegatorID] = newUser(tenantID, delegatorID)
	availRepo.Avails[delegatorID] = &domain.Availability{
		UserID:     delegatorID,
		TenantID:   tenantID,
		Status:     domain.AvailabilityOOO,
		DelegateID: &delegateID,
	}

	payload, _ := json.Marshal(map[string]string{
		"delegator_id": delegatorID.String(),
	})
	env := events.Envelope[json.RawMessage]{
		ID:       uuid.New().String(),
		Type:     "DelegationEnded",
		TenantID: tenantID.String(),
		Payload:  payload,
	}

	err := c.Handle(context.Background(), env)
	require.NoError(t, err)

	avail := availRepo.Avails[delegatorID]
	assert.Nil(t, avail.DelegateID, "delegate_id should be cleared to null")
}

// TC-DEL-16: Status preserved after DelegationEnded
func TestDelegationEventConsumer_TC_DEL_16_StatusPreserved(t *testing.T) {
	c, availRepo, userRepo, _ := setupConsumerTest()

	tenantID := uuid.New()
	delegatorID := uuid.New()
	delegateID := uuid.New()
	from := time.Now().UTC()
	until := from.Add(7 * 24 * time.Hour)
	note := "Preserve this note"

	userRepo.users[delegatorID] = newUser(tenantID, delegatorID)
	availRepo.Avails[delegatorID] = &domain.Availability{
		UserID:     delegatorID,
		TenantID:   tenantID,
		Status:     domain.AvailabilityOOO,
		OOOFrom:    &from,
		OOOUntil:   &until,
		Note:       note,
		DelegateID: &delegateID,
	}

	payload, _ := json.Marshal(map[string]string{
		"delegator_id": delegatorID.String(),
	})
	env := events.Envelope[json.RawMessage]{
		ID:       uuid.New().String(),
		Type:     "DelegationEnded",
		TenantID: tenantID.String(),
		Payload:  payload,
	}

	err := c.Handle(context.Background(), env)
	require.NoError(t, err)

	avail := availRepo.Avails[delegatorID]
	assert.Equal(t, domain.AvailabilityOOO, avail.Status, "status must remain ooo")
	assert.Equal(t, &from, avail.OOOFrom, "ooo_from must remain unchanged")
	assert.Equal(t, &until, avail.OOOUntil, "ooo_until must remain unchanged")
	assert.Equal(t, note, avail.Note, "note must remain unchanged")
	assert.Nil(t, avail.DelegateID, "delegate_id must be cleared")
}

// TC-DEL-17: Duplicate delivery — idempotent
func TestDelegationEventConsumer_TC_DEL_17_DuplicateDelivery(t *testing.T) {
	c, availRepo, userRepo, dedup := setupConsumerTest()

	tenantID := uuid.New()
	delegatorID := uuid.New()
	delegateID := uuid.New()

	userRepo.users[delegatorID] = newUser(tenantID, delegatorID)
	availRepo.Avails[delegatorID] = &domain.Availability{
		UserID:     delegatorID,
		TenantID:   tenantID,
		Status:     domain.AvailabilityOOO,
		DelegateID: &delegateID,
	}

	eventID := uuid.New().String()
	payload, _ := json.Marshal(map[string]string{
		"delegator_id": delegatorID.String(),
	})
	env := events.Envelope[json.RawMessage]{
		ID:       eventID,
		Type:     "DelegationEnded",
		TenantID: tenantID.String(),
		Payload:  payload,
	}

	// 1st delivery
	err := c.Handle(context.Background(), env)
	require.NoError(t, err)
	assert.Nil(t, availRepo.Avails[delegatorID].DelegateID)

	// Check that dedup marked it
	isProcessed, _ := dedup.IsProcessed(context.Background(), domain.ConsumerDelegationEvents, eventID)
	assert.True(t, isProcessed)

	// 2nd delivery (duplicate)
	err = c.Handle(context.Background(), env)
	require.NoError(t, err, "duplicate delivery must be safe no-op returning nil")
}

// TC-DEL-18: Unknown event type — ackUnknown
func TestDelegationEventConsumer_TC_DEL_18_UnknownEventType(t *testing.T) {
	c, _, _, dedup := setupConsumerTest()

	eventID := uuid.New().String()
	env := events.Envelope[json.RawMessage]{
		ID:       eventID,
		Type:     "DelegationCreated", // unknown type to this consumer
		TenantID: uuid.New().String(),
		Payload:  []byte(`{}`),
	}

	err := c.Handle(context.Background(), env)
	require.NoError(t, err, "unknown event must be acked silently without error")

	isProcessed, _ := dedup.IsProcessed(context.Background(), domain.ConsumerDelegationEvents, eventID)
	assert.True(t, isProcessed, "unknown event must be marked processed to prevent redelivery")
}

// TC-DEL-19: Delegator not found — safe no-op
func TestDelegationEventConsumer_TC_DEL_19_DelegatorNotFound(t *testing.T) {
	c, _, _, dedup := setupConsumerTest()

	eventID := uuid.New().String()
	nonExistentDelegatorID := uuid.New()
	tenantID := uuid.New()

	payload, _ := json.Marshal(map[string]string{
		"delegator_id": nonExistentDelegatorID.String(),
	})
	env := events.Envelope[json.RawMessage]{
		ID:       eventID,
		Type:     "DelegationEnded",
		TenantID: tenantID.String(),
		Payload:  payload,
	}

	err := c.Handle(context.Background(), env)
	require.NoError(t, err, "missing delegator must be safely acknowledged without retry")

	isProcessed, _ := dedup.IsProcessed(context.Background(), domain.ConsumerDelegationEvents, eventID)
	assert.True(t, isProcessed, "event must be marked processed")
}

// TC-DEL-20: Invalid delegator_id UUID — acked without retry
func TestDelegationEventConsumer_TC_DEL_20_InvalidDelegatorUUID(t *testing.T) {
	c, _, _, _ := setupConsumerTest()

	eventID := uuid.New().String()
	tenantID := uuid.New()

	payload, _ := json.Marshal(map[string]string{
		"delegator_id": "not-a-valid-uuid",
	})
	env := events.Envelope[json.RawMessage]{
		ID:       eventID,
		Type:     "DelegationEnded",
		TenantID: tenantID.String(),
		Payload:  payload,
	}

	err := c.Handle(context.Background(), env)
	require.NoError(t, err, "malformed delegator_id must be acked to prevent redelivery loop")
}
