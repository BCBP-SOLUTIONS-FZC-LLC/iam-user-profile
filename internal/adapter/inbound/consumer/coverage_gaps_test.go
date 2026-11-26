package consumer

// Gaps found by coverage: consumer constructors and the idle consumer, the
// rejectPermanent edge cases, TenantOffboarded payload validation, and the
// DelegationEnded failure paths.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	eventcfg "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	eventsmock "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events/mock"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubSQS never returns messages; enough to construct a real consumer.
type stubSQS struct{}

func (stubSQS) ReceiveMessage(context.Context, *awssqs.ReceiveMessageInput, ...func(*awssqs.Options)) (*awssqs.ReceiveMessageOutput, error) {
	return &awssqs.ReceiveMessageOutput{}, nil
}
func (stubSQS) DeleteMessage(context.Context, *awssqs.DeleteMessageInput, ...func(*awssqs.Options)) (*awssqs.DeleteMessageOutput, error) {
	return &awssqs.DeleteMessageOutput{}, nil
}
func (stubSQS) ChangeMessageVisibility(context.Context, *awssqs.ChangeMessageVisibilityInput, ...func(*awssqs.Options)) (*awssqs.ChangeMessageVisibilityOutput, error) {
	return &awssqs.ChangeMessageVisibilityOutput{}, nil
}

func testScrubber() *service.ProvisioningService {
	return newTestProvSvc(newFakeUserRepo(), &fakeTenantUserLister{})
}

func testAvailSvc() *service.AvailabilityService {
	return service.NewAvailabilityService(fixtures.NewFakeAvailabilityRepo(), newFakeUserRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
}

// No queue URL (dev/MVP): both constructors return a consumer that idles
// until its context is cancelled and stops cleanly.
func TestConstructors_EmptyQueueURL_ReturnIdleConsumer(t *testing.T) {
	ledgerT := newFakeLedger(domain.ConsumerTenantLifecycle)
	ledgerD := newFakeLedger(domain.ConsumerDelegationEvents)
	userC, err := New(stubSQS{}, eventcfg.SQSConfigEnv{}, testLogger{}, nil, ledgerT, testScrubber())
	require.NoError(t, err)
	delegC, err := NewDelegationConsumer(stubSQS{}, eventcfg.SQSConfigEnv{}, testLogger{}, nil, ledgerD, testAvailSvc())
	require.NoError(t, err)

	for _, c := range []events.Consumer{userC, delegC} {
		require.IsType(t, &idleConsumer{}, c)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- c.Start(ctx) }()
		cancel()
		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(2 * time.Second):
			t.Fatal("idle consumer did not return after cancel")
		}
		assert.NoError(t, c.Stop())
	}
}

// With a queue URL both constructors build a real platform-events consumer
// (codec, DLQ forwarding and the env-driven options, retry backoff included).
func TestConstructors_WithQueueURL_BuildSQSConsumer(t *testing.T) {
	env := eventcfg.SQSConfigEnv{
		QueueURL: "http://localhost:4566/000000000000/q", Region: "ap-south-1",
		Concurrency: 1, MaxReceiveCount: 4, RetryBackoff: time.Minute, MaxRetryBackoff: 15 * time.Minute,
	}
	dlq := &eventsmock.DLQPublisher{DLQURL: "http://localhost:4566/000000000000/q-dlq"}
	userC, err := New(stubSQS{}, env, testLogger{}, dlq, newFakeLedger(domain.ConsumerTenantLifecycle), testScrubber())
	require.NoError(t, err)
	_, idle := userC.(*idleConsumer)
	assert.False(t, idle)

	delegC, err := NewDelegationConsumer(stubSQS{}, env, testLogger{}, nil, newFakeLedger(domain.ConsumerDelegationEvents), testAvailSvc())
	require.NoError(t, err)
	_, idle = delegC.(*idleConsumer)
	assert.False(t, idle)
}

func invalidTenantEnv() events.Envelope[json.RawMessage] {
	return events.Envelope[json.RawMessage]{ID: uuid.New().String(), Type: tenantOffboardedEventType, TenantID: "nope", Source: "test"}
}

// Without a source message in the context (direct calls, dev) the message is
// logged and acked — there is nothing to forward.
func TestRejectPermanent_NoSourceMessage_Acks(t *testing.T) {
	dlq := &eventsmock.DLQPublisher{}
	err := rejectPermanent(context.Background(), dlq, testLogger{}, invalidTenantEnv(), "invalid_tenant_id", "x")
	require.NoError(t, err)
	assert.Empty(t, dlq.Sent())
}

// A failed DLQ send must not ack: the message stays on the queue, and the
// consumer's own max-receive forwarding remains the backstop.
func TestRejectPermanent_DLQSendFails_ReturnsError(t *testing.T) {
	dlq := &eventsmock.DLQPublisher{}
	dlq.SetError(errors.New("sqs throttled"))
	mc := &eventsmock.Consumer{}
	mc.SetHandler(func(ctx context.Context, env events.Envelope[json.RawMessage]) error {
		return rejectPermanent(ctx, dlq, testLogger{}, env, "invalid_tenant_id", "x")
	})
	err := mc.Inject(invalidTenantEnv())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sqs throttled")
}

func TestValidateTenantOffboarded_MalformedPayloads(t *testing.T) {
	tenantID := uuid.New()
	notJSON := offboardedEnv(tenantID)
	notJSON.Payload = json.RawMessage(`"just a string"`)
	badTime := offboardedEnv(tenantID)
	badTime.Payload = json.RawMessage(`{"tenant_id":"` + tenantID.String() + `","realm":"r","export_s3_key":"k","offboarded_at":"yesterday"}`)

	for name, env := range map[string]events.Envelope[json.RawMessage]{"not an object": notJSON, "offboarded_at not RFC 3339": badTime} {
		t.Run(name, func(t *testing.T) {
			_, reason, detail := validateTenantOffboarded(env)
			assert.Equal(t, "consumed_schema_violation", reason)
			assert.NotEmpty(t, detail)
		})
	}
}

// The consumer's Handle routes TenantOffboarded through the inbox to the
// scrub and records the message as processed.
func TestUserEventConsumer_Handle_TenantOffboarded_ScrubsAndRecords(t *testing.T) {
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	u := newUser(tenantID, uuid.New())
	repo.users[u.ID] = u
	ledger := newFakeLedger(domain.ConsumerTenantLifecycle)
	c := NewUserEventConsumer(newTestProvSvc(repo, &fakeTenantUserLister{ids: []uuid.UUID{u.ID}}), ledger, nil, testLogger{})

	env := offboardedEnv(tenantID)
	require.NoError(t, c.Handle(context.Background(), env))
	assert.Equal(t, domain.UserStatusDeleted, repo.users[u.ID].Status)
	assert.True(t, ledger.isProcessed(env.ID))
}

func delegationEndedEnv(tenantID string, payload string) events.Envelope[json.RawMessage] {
	return events.Envelope[json.RawMessage]{ID: uuid.New().String(), Type: delegationEndedEventType, TenantID: tenantID, Payload: json.RawMessage(payload)}
}

// Permanently invalid DelegationEnded messages are rejected (acked without a
// DLQ wired), never retried.
func TestDelegationEnded_InvalidMessages_Rejected(t *testing.T) {
	c, _, _, _ := setupConsumerTest()
	tenant := uuid.New().String()
	for name, env := range map[string]events.Envelope[json.RawMessage]{
		"invalid tenant":       delegationEndedEnv("nope", `{"delegator_id":"`+uuid.NewString()+`"}`),
		"not an object":        delegationEndedEnv(tenant, `[1,2]`),
		"bad delegate_user_id": delegationEndedEnv(tenant, `{"delegator_id":"`+uuid.NewString()+`","delegate_user_id":"x"}`),
	} {
		t.Run(name, func(t *testing.T) {
			assert.NoError(t, c.handleDelegationEnded(context.Background(), env))
		})
	}
}

// A transient failure clearing the pointer is returned so SQS redelivers.
func TestDelegationEnded_ClearFails_ReturnsError(t *testing.T) {
	userRepo := newFakeUserRepo()
	tenantID, delegator, delegate := uuid.New(), uuid.New(), uuid.New()
	userRepo.users[delegator] = newUser(tenantID, delegator)
	availRepo := fixtures.NewFakeAvailabilityRepo()
	availRepo.Avails[delegator] = &domain.Availability{UserID: delegator, TenantID: tenantID, Status: domain.AvailabilityOOO, DelegateUserID: &delegate}
	failing := failingAvailRepo{FakeAvailabilityRepo: availRepo}
	svc := service.NewAvailabilityService(failing, userRepo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{})
	c := NewDelegationEventConsumer(svc, newFakeLedger(domain.ConsumerDelegationEvents), nil, testLogger{})

	env := delegationEndedEnv(tenantID.String(), `{"delegator_id":"`+delegator.String()+`","delegate_user_id":"`+delegate.String()+`"}`)
	require.Error(t, c.handleDelegationEnded(context.Background(), env))
}
