package consumer

import (
	"context"
	"encoding/json"
	"errors"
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

// fakeLedger implements inbox.Ledger in memory for one consumer.
type fakeLedger struct {
	consumer  string
	processed map[uuid.UUID]bool
}

func newFakeLedger(consumer domain.ProcessedEventsConsumer) *fakeLedger {
	return &fakeLedger{consumer: string(consumer), processed: make(map[uuid.UUID]bool)}
}

func (l *fakeLedger) IsProcessed(_ context.Context, eventID uuid.UUID) (bool, error) {
	return l.processed[eventID], nil
}

func (l *fakeLedger) MarkProcessed(_ context.Context, eventID uuid.UUID) error {
	l.processed[eventID] = true
	return nil
}

func (l *fakeLedger) Consumer() string { return l.consumer }

func (l *fakeLedger) isProcessed(eventID string) bool {
	return l.processed[uuid.MustParse(eventID)]
}

func setupConsumerTest() (*DelegationEventConsumer, *fixtures.FakeAvailabilityRepo, *fakeUserRepo, *fakeLedger) {
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := newFakeUserRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	ledger := newFakeLedger(domain.ConsumerDelegationEvents)

	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, nil, txRunner)
	c := NewDelegationEventConsumer(availSvc, ledger, nil, testLogger{})
	return c, availRepo, userRepo, ledger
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
	assert.True(t, dedup.isProcessed(eventID))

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

	assert.True(t, dedup.isProcessed(eventID), "unknown event must be marked processed to prevent redelivery")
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

	assert.True(t, dedup.isProcessed(eventID), "event must be marked processed")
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

// A malformed envelope ID cannot be deduplicated: the inbox returns an error
// so the queue's RedrivePolicy dead-letters the message instead of it being
// processed unguarded.
func TestDelegationEventConsumer_InvalidEnvelopeID_ReturnsError(t *testing.T) {
	c, _, _, dedup := setupConsumerTest()

	env := events.Envelope[json.RawMessage]{
		ID:       "not-a-uuid",
		Type:     "DelegationEnded",
		TenantID: uuid.New().String(),
		Payload:  []byte(`{}`),
	}

	require.Error(t, c.Handle(context.Background(), env))
	assert.Empty(t, dedup.processed)
}

// failingAvailRepo fails every Upsert so ClearDelegatePointer returns an error.
type failingAvailRepo struct {
	*fixtures.FakeAvailabilityRepo
}

func (failingAvailRepo) Upsert(context.Context, *domain.Availability, *int64) error {
	return errors.New("db down")
}

// A failed handler must not be recorded, so the redelivery runs it again.
func TestDelegationEventConsumer_HandlerError_NotMarkedProcessed(t *testing.T) {
	availRepo := failingAvailRepo{fixtures.NewFakeAvailabilityRepo()}
	userRepo := newFakeUserRepo()
	ledger := newFakeLedger(domain.ConsumerDelegationEvents)
	availSvc := service.NewAvailabilityService(availRepo, userRepo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	c := NewDelegationEventConsumer(availSvc, ledger, nil, testLogger{})

	tenantID := uuid.New()
	delegatorID, delegateID := uuid.New(), uuid.New()
	userRepo.users[delegatorID] = newUser(tenantID, delegatorID)
	// A delegate is set, so the clear is attempted (and its Upsert fails).
	availRepo.Avails[delegatorID] = &domain.Availability{UserID: delegatorID, TenantID: tenantID, Status: domain.AvailabilityOOO, DelegateID: &delegateID}

	payload, _ := json.Marshal(map[string]string{"delegator_id": delegatorID.String()})
	eventID := uuid.New().String()
	env := events.Envelope[json.RawMessage]{ID: eventID, Type: "DelegationEnded", TenantID: tenantID.String(), Payload: payload}

	require.Error(t, c.Handle(context.Background(), env))
	assert.False(t, ledger.isProcessed(eventID))
}

// DelegationEnded carrying the same delegate_id as the current pointer must
// clear it — the normal (non-stale) conditional path.
func TestDelegationEventConsumer_ConditionalClear_MatchingDelegate(t *testing.T) {
	c, availRepo, userRepo, _ := setupConsumerTest()
	tenantID, delegatorID, delegateID := uuid.New(), uuid.New(), uuid.New()
	userRepo.users[delegatorID] = newUser(tenantID, delegatorID)
	availRepo.Avails[delegatorID] = &domain.Availability{
		UserID:     delegatorID,
		TenantID:   tenantID,
		Status:     domain.AvailabilityOOO,
		DelegateID: &delegateID,
	}

	payload, _ := json.Marshal(map[string]string{
		"delegator_id": delegatorID.String(),
		"delegate_id":  delegateID.String(),
	})
	env := events.Envelope[json.RawMessage]{
		ID:       uuid.New().String(),
		Type:     "DelegationEnded",
		TenantID: tenantID.String(),
		Payload:  payload,
	}

	require.NoError(t, c.Handle(context.Background(), env))
	assert.Nil(t, availRepo.Avails[delegatorID].DelegateID, "matching delegate_id must be cleared")
}

// DelegationEnded with a malformed (non-UUID) delegate_id must be acked without
// retry — it can never succeed, so retrying would spin the queue needlessly.
// (In production the DLQ path additionally dead-letters the raw SQS message;
// that requires a real source-message context not present in unit tests.)
func TestDelegationEventConsumer_InvalidDelegateUUID_AckedWithoutRetry(t *testing.T) {
	c, _, _, dedup := setupConsumerTest()

	eventID := uuid.New().String()
	payload, _ := json.Marshal(map[string]string{
		"delegator_id": uuid.New().String(),
		"delegate_id":  "not-a-uuid",
	})
	env := events.Envelope[json.RawMessage]{
		ID:       eventID,
		Type:     "DelegationEnded",
		TenantID: uuid.New().String(),
		Payload:  payload,
	}

	require.NoError(t, c.Handle(context.Background(), env), "malformed delegate_id must be acked to prevent redelivery loop")
	assert.True(t, dedup.isProcessed(eventID), "event must be marked processed so it is not redelivered")
}

// A DelegationEnded for an older delegation (delegate_id B) arriving after a
// newer delegation set delegate C must leave C in place.
func TestDelegationEventConsumer_StaleDelegationEnded_KeepsNewerDelegate(t *testing.T) {
	c, availRepo, userRepo, _ := setupConsumerTest()
	tenantID, delegatorID, oldDelegate, newDelegate := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	userRepo.users[delegatorID] = newUser(tenantID, delegatorID)
	availRepo.Avails[delegatorID] = &domain.Availability{UserID: delegatorID, TenantID: tenantID, Status: domain.AvailabilityOOO, DelegateID: &newDelegate}

	payload, _ := json.Marshal(map[string]string{"delegator_id": delegatorID.String(), "delegate_id": oldDelegate.String()})
	env := events.Envelope[json.RawMessage]{ID: uuid.New().String(), Type: "DelegationEnded", TenantID: tenantID.String(), Payload: payload}

	require.NoError(t, c.Handle(context.Background(), env))
	require.NotNil(t, availRepo.Avails[delegatorID].DelegateID)
	assert.Equal(t, newDelegate, *availRepo.Avails[delegatorID].DelegateID)
}
