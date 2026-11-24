package consumer

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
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
	delegateUserID := uuid.New()

	// Seed delegator user and availability
	userRepo.users[delegatorID] = newUser(tenantID, delegatorID)
	availRepo.Avails[delegatorID] = &domain.Availability{
		UserID:         delegatorID,
		TenantID:       tenantID,
		Status:         domain.AvailabilityOOO,
		DelegateUserID: &delegateUserID,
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
	assert.Nil(t, avail.DelegateUserID, "delegate_id should be cleared to null")
}

// TC-DEL-16: Status preserved after DelegationEnded
func TestDelegationEventConsumer_TC_DEL_16_StatusPreserved(t *testing.T) {
	c, availRepo, userRepo, _ := setupConsumerTest()

	tenantID := uuid.New()
	delegatorID := uuid.New()
	delegateUserID := uuid.New()
	from := time.Now().UTC()
	until := from.Add(7 * 24 * time.Hour)
	note := "Preserve this note"

	userRepo.users[delegatorID] = newUser(tenantID, delegatorID)
	availRepo.Avails[delegatorID] = &domain.Availability{
		UserID:         delegatorID,
		TenantID:       tenantID,
		Status:         domain.AvailabilityOOO,
		OOOFrom:        &from,
		OOOUntil:       &until,
		Note:           note,
		DelegateUserID: &delegateUserID,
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
	assert.Nil(t, avail.DelegateUserID, "delegate_id must be cleared")
}

// TC-DEL-17: Duplicate delivery — idempotent
func TestDelegationEventConsumer_TC_DEL_17_DuplicateDelivery(t *testing.T) {
	c, availRepo, userRepo, dedup := setupConsumerTest()

	tenantID := uuid.New()
	delegatorID := uuid.New()
	delegateUserID := uuid.New()

	userRepo.users[delegatorID] = newUser(tenantID, delegatorID)
	availRepo.Avails[delegatorID] = &domain.Availability{
		UserID:         delegatorID,
		TenantID:       tenantID,
		Status:         domain.AvailabilityOOO,
		DelegateUserID: &delegateUserID,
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
	assert.Nil(t, availRepo.Avails[delegatorID].DelegateUserID)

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
	delegatorID, delegateUserID := uuid.New(), uuid.New()
	userRepo.users[delegatorID] = newUser(tenantID, delegatorID)
	// A delegate is set, so the clear is attempted (and its Upsert fails).
	availRepo.Avails[delegatorID] = &domain.Availability{UserID: delegatorID, TenantID: tenantID, Status: domain.AvailabilityOOO, DelegateUserID: &delegateUserID}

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
	tenantID, delegatorID, delegateUserID := uuid.New(), uuid.New(), uuid.New()
	userRepo.users[delegatorID] = newUser(tenantID, delegatorID)
	availRepo.Avails[delegatorID] = &domain.Availability{
		UserID:         delegatorID,
		TenantID:       tenantID,
		Status:         domain.AvailabilityOOO,
		DelegateUserID: &delegateUserID,
	}

	payload, _ := json.Marshal(map[string]string{
		"delegator_id": delegatorID.String(),
		"delegate_id":  delegateUserID.String(),
	})
	env := events.Envelope[json.RawMessage]{
		ID:       uuid.New().String(),
		Type:     "DelegationEnded",
		TenantID: tenantID.String(),
		Payload:  payload,
	}

	require.NoError(t, c.Handle(context.Background(), env))
	assert.Nil(t, availRepo.Avails[delegatorID].DelegateUserID, "matching delegate_id must be cleared")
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
	availRepo.Avails[delegatorID] = &domain.Availability{UserID: delegatorID, TenantID: tenantID, Status: domain.AvailabilityOOO, DelegateUserID: &newDelegate}

	payload, _ := json.Marshal(map[string]string{"delegator_id": delegatorID.String(), "delegate_id": oldDelegate.String()})
	env := events.Envelope[json.RawMessage]{ID: uuid.New().String(), Type: "DelegationEnded", TenantID: tenantID.String(), Payload: payload}

	require.NoError(t, c.Handle(context.Background(), env))
	require.NotNil(t, availRepo.Avails[delegatorID].DelegateUserID)
	assert.Equal(t, newDelegate, *availRepo.Avails[delegatorID].DelegateUserID)
}

// ── delegate_user_id (preferred) and delegate_id (iam-delegation's current
// name) on DelegationEnded. Each case checks a MATCHING delegate (cleared) and
// a STALE one (newer delegate kept), so a name that is silently ignored — which
// would turn the conditional clear into an unconditional one — fails.

// warnCapture records Warn calls; the other levels are no-ops.
type warnCapture struct {
	testLogger
	mu    sync.Mutex
	warns []map[string]interface{}
	msgs  []string
}

func (w *warnCapture) Warn(msg string, f map[string]interface{}) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.msgs = append(w.msgs, msg)
	w.warns = append(w.warns, f)
}

type delegateNameCase struct {
	t                     *testing.T
	c                     *DelegationEventConsumer
	availRepo             *fixtures.FakeAvailabilityRepo
	ledger                *fakeLedger
	log                   *warnCapture
	tenantID, delegatorID uuid.UUID
}

func newDelegateNameCase(t *testing.T, current uuid.UUID) *delegateNameCase {
	t.Helper()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := newFakeUserRepo()
	ledger := newFakeLedger(domain.ConsumerDelegationEvents)
	log := &warnCapture{}
	availSvc := service.NewAvailabilityService(availRepo, userRepo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	tc := &delegateNameCase{t: t, c: NewDelegationEventConsumer(availSvc, ledger, nil, log),
		availRepo: availRepo, ledger: ledger, log: log, tenantID: uuid.New(), delegatorID: uuid.New()}
	userRepo.users[tc.delegatorID] = newUser(tc.tenantID, tc.delegatorID)
	availRepo.Avails[tc.delegatorID] = &domain.Availability{
		UserID: tc.delegatorID, TenantID: tc.tenantID, Status: domain.AvailabilityOOO, DelegateUserID: &current,
	}
	return tc
}

func (tc *delegateNameCase) deliver(fields map[string]string) string {
	tc.t.Helper()
	fields["delegator_id"] = tc.delegatorID.String()
	payload, err := json.Marshal(fields)
	require.NoError(tc.t, err)
	id := uuid.New().String()
	require.NoError(tc.t, tc.c.Handle(context.Background(), events.Envelope[json.RawMessage]{
		ID: id, Type: "DelegationEnded", TenantID: tc.tenantID.String(), Payload: payload,
	}))
	return id
}

func (tc *delegateNameCase) pointer() *uuid.UUID {
	return tc.availRepo.Avails[tc.delegatorID].DelegateUserID
}

func TestDelegationEnded_DelegateUserIDOnly_ConditionalClear(t *testing.T) {
	cur := uuid.New()
	match := newDelegateNameCase(t, cur)
	match.deliver(map[string]string{"delegate_user_id": cur.String()})
	assert.Nil(t, match.pointer(), "matching delegate_user_id clears the pointer")

	stale := newDelegateNameCase(t, cur)
	stale.deliver(map[string]string{"delegate_user_id": uuid.NewString()})
	require.NotNil(t, stale.pointer(), "a stale delegate_user_id must not clear the newer pointer")
	assert.Equal(t, cur, *stale.pointer())
}

func TestDelegationEnded_LegacyDelegateIDOnly_ConditionalClear(t *testing.T) {
	cur := uuid.New()
	match := newDelegateNameCase(t, cur)
	match.deliver(map[string]string{"delegate_id": cur.String()})
	assert.Nil(t, match.pointer(), "matching legacy delegate_id clears the pointer")

	stale := newDelegateNameCase(t, cur)
	stale.deliver(map[string]string{"delegate_id": uuid.NewString()})
	require.NotNil(t, stale.pointer(), "a stale legacy delegate_id must not clear the newer pointer")
	assert.Equal(t, cur, *stale.pointer())
}

func TestDelegationEnded_BothNamesEqual_ConditionalClear_NoWarning(t *testing.T) {
	cur := uuid.New()
	match := newDelegateNameCase(t, cur)
	match.deliver(map[string]string{"delegate_user_id": cur.String(), "delegate_id": cur.String()})
	assert.Nil(t, match.pointer())
	assert.Empty(t, match.log.msgs, "equal names are not a conflict")

	other := uuid.NewString()
	stale := newDelegateNameCase(t, cur)
	stale.deliver(map[string]string{"delegate_user_id": other, "delegate_id": other})
	require.NotNil(t, stale.pointer())
	assert.Equal(t, cur, *stale.pointer())
	assert.Empty(t, stale.log.msgs)
}

func TestDelegationEnded_BothNamesDifferent_DelegateUserIDWins_WithWarning(t *testing.T) {
	cur := uuid.New()
	// delegate_user_id matches, legacy delegate_id does not → cleared.
	win := newDelegateNameCase(t, cur)
	legacy := uuid.NewString()
	eventID := win.deliver(map[string]string{"delegate_user_id": cur.String(), "delegate_id": legacy})
	assert.Nil(t, win.pointer(), "delegate_user_id wins: it matches, so the pointer is cleared")
	require.Len(t, win.log.msgs, 1, "the conflict is logged once")
	assert.Contains(t, win.log.msgs[0], "delegate_user_id and delegate_id differ")
	assert.Equal(t, cur.String(), win.log.warns[0]["delegate_user_id"])
	assert.Equal(t, legacy, win.log.warns[0]["delegate_id"])
	assert.Equal(t, eventID, win.log.warns[0]["event_id"])

	// legacy delegate_id matches, delegate_user_id does not → kept (new name wins).
	keep := newDelegateNameCase(t, cur)
	keep.deliver(map[string]string{"delegate_user_id": uuid.NewString(), "delegate_id": cur.String()})
	require.NotNil(t, keep.pointer(), "delegate_user_id wins even when only the legacy name matches")
	assert.Equal(t, cur, *keep.pointer())
	assert.Len(t, keep.log.msgs, 1)
}

// Unchanged behaviour: with neither name the clear stays unconditional.
func TestDelegationEnded_NeitherName_UnconditionalClear(t *testing.T) {
	tc := newDelegateNameCase(t, uuid.New())
	tc.deliver(map[string]string{})
	assert.Nil(t, tc.pointer(), "no delegate in the event → unconditional clear (older producers)")
	assert.Empty(t, tc.log.msgs)
}

// A malformed delegate_user_id is rejected (acked, not retried), naming the field.
func TestDelegationEnded_InvalidDelegateUserID_AckedWithoutRetry(t *testing.T) {
	cur := uuid.New()
	tc := newDelegateNameCase(t, cur)
	id := tc.deliver(map[string]string{"delegate_user_id": "not-a-uuid"})
	assert.True(t, tc.ledger.isProcessed(id), "marked processed so it is not redelivered")
	require.NotNil(t, tc.pointer(), "nothing cleared")
	assert.Equal(t, cur, *tc.pointer())
}
