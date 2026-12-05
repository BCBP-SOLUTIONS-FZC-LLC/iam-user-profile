// Package events_test verifies the AsyncAPI event contract:
// - Correct event type strings per api/asyncapi.yaml
// - Correct payload fields for each event type
// - Correct changed_fields routing in UserUpdated
// - Correct OOO payload presence/absence per availability status
// - Idempotency: no second event on repeated soft-delete
// - SNS filter routing constants match AsyncAPI fan-out table
package events_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/eventschema"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── EVT-01: event type constants match AsyncAPI spec ─────────────────────────
// Verifies that the domain event type strings are exactly what is defined in
// api/asyncapi.yaml (bindings.sns.messageAttributes.event_type).
func TestEventTypeConstants_MatchAsyncAPISpec(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "UserProvisioned", domain.EventUserProvisioned)
	assert.Equal(t, "UserUpdated", domain.EventUserUpdated)
	assert.Equal(t, "UserStatusChanged", domain.EventUserStatusChanged)
	assert.Equal(t, "UserAvailabilityChanged", domain.EventUserAvailabilityChanged)
	assert.Equal(t, "UserDeleted", domain.EventUserDeleted)
}

// ── EVT-02: SQS queue name constants match AsyncAPI fan-out table ─────────────
// Verifies queue names match the fan-out registry in api/asyncapi.yaml §channels.
func TestQueueNameConstants_MatchAsyncAPIFanOut(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "user-audit-q", domain.QueueAuditLog)
	assert.Equal(t, "user-authz-q", domain.QueueAuthZ)
	assert.Equal(t, "user-wf-q", domain.QueueWorkflow)
	assert.Equal(t, "delegation-cascade-q", domain.QueueDelegationCascade)
}

// Every published schema must be registered in the test Glue registry, or a
// new event type passes unit tests and only fails when GlueCodec meets it.
func TestGlueEventSchemas_CoverEveryPublishedSchema(t *testing.T) {
	t.Parallel()
	var published []string
	for name := range eventschema.ByEventType {
		published = append(published, name)
	}
	assert.ElementsMatch(t, published, fixtures.GlueEventSchemas)
}

// ── EVT-03: SNS filter routing — which queues receive each event type ──────────
// Encodes the routing table from api/asyncapi.yaml:
//
//	user-audit-q          : ALL five event types (no filter)
//	user-authz-q          : UserUpdated, UserAvailabilityChanged, UserDeleted
//	user-wf-q             : UserAvailabilityChanged, UserDeleted
//	delegation-cascade-q  : UserStatusChanged only
//
// This test documents the contract; actual SNS filter enforcement is validated
// by TestE2E_SNSFilterPolicies_QueueRouting (e2e build tag, requires Docker).
func TestSNSFilterRouting_AuditQueue_ReceivesAllEventTypes(t *testing.T) {
	t.Parallel()
	allEventTypes := []string{
		domain.EventUserProvisioned,
		domain.EventUserUpdated,
		domain.EventUserStatusChanged,
		domain.EventUserAvailabilityChanged,
		domain.EventUserDeleted,
	}
	// user-audit-q has NO filter — all five types must arrive
	for _, et := range allEventTypes {
		assert.NotEmpty(t, et, "all event type strings must be non-empty for audit queue routing")
	}
}

func TestSNSFilterRouting_AuthZQueue_ExcludesUserProvisioned(t *testing.T) {
	t.Parallel()
	// AuthZ filter: UserUpdated, UserAvailabilityChanged, UserDeleted
	authzFiltered := []string{
		domain.EventUserUpdated,
		domain.EventUserAvailabilityChanged,
		domain.EventUserDeleted,
	}
	for _, et := range authzFiltered {
		assert.NotEqual(t, domain.EventUserProvisioned, et,
			"UserProvisioned must not be in the AuthZ filter policy")
	}
}

func TestSNSFilterRouting_WorkflowQueue_ExcludesProvisionedAndUpdated(t *testing.T) {
	t.Parallel()
	// Workflow filter: UserAvailabilityChanged, UserDeleted ONLY
	wfFiltered := []string{
		domain.EventUserAvailabilityChanged,
		domain.EventUserDeleted,
	}
	for _, et := range wfFiltered {
		assert.NotEqual(t, domain.EventUserProvisioned, et,
			"UserProvisioned must not be in the Workflow filter policy")
		assert.NotEqual(t, domain.EventUserUpdated, et,
			"UserUpdated must not be in the Workflow filter policy")
	}
}

// ── EVT-04: Provision → publishes UserProvisioned with correct type ──────────
func TestProvision_PublishesUserProvisioned_CorrectType(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		newFakeUserRepo(), fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub})

	_, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "evt-test@example.com", Source: domain.UserSourceLocal,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserProvisioned, events[0].Type,
		"Provision must emit UserProvisioned (exact AsyncAPI type string)")
	assert.Equal(t, userID, events[0].UserID)
	assert.Equal(t, tenantID, events[0].TenantID)
}

// ── EVT-05: Provision → payload has required fields (user_id, email, source, created_at) ──
func TestProvision_UserProvisionedPayload_RequiredFields(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		newFakeUserRepo(), fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub})

	_, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID,
		Email: "required@example.com", Source: domain.UserSourceFederated,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	payload, ok := events[0].Data.(domain.UserProvisionedPayload)
	require.True(t, ok, "event Data must be domain.UserProvisionedPayload")
	assert.Equal(t, userID, payload.UserID, "payload.user_id must be the provisioned user")
	assert.Equal(t, "required@example.com", payload.Email, "payload.email must match provision input")
	assert.Equal(t, domain.UserSourceFederated, payload.Source, "payload.source must match provision input")
	assert.False(t, payload.CreatedAt.IsZero(), "payload.created_at must be set")
}

// ── EVT-06: UpdateUser display_name → UserUpdated with changed_fields=["display_name"] ──
func TestUpdateUser_PatchDisplayName_PublishesUserUpdated_WithDisplayNameField(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{Publisher: pub},
	)

	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName: strPtr("New Name"),
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserUpdated, events[0].Type)
	payload, ok := events[0].Data.(domain.UserUpdatedPayload)
	require.True(t, ok)
	assert.Contains(t, payload.ChangedFields, domain.FieldDisplayName,
		"changed_fields must contain display_name when display_name was updated")
	assert.Nil(t, payload.Email,
		"email must be absent from UserUpdated payload when email did not change")
}

// ── EVT-07: PatchIdentity email → UserUpdated with changed_fields=["email"] + email field ──
// AsyncAPI spec: email is only present in UserUpdated payload when email is in changed_fields.
// AuthZ Enrichment subscribes specifically to receive the email field on email change.
func TestPatchIdentity_Email_PublishesUserUpdated_WithEmailInPayload(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	newEmail := "newemail@example.com"
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Email: &newEmail,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserUpdated, events[0].Type)
	payload, ok := events[0].Data.(domain.UserUpdatedPayload)
	require.True(t, ok)
	assert.Contains(t, payload.ChangedFields, domain.FieldEmail,
		"changed_fields must contain email when email was updated")
	require.NotNil(t, payload.Email,
		"email field must be present in UserUpdated payload when email changed (AuthZ subscribes for this)")
	assert.Equal(t, "newemail@example.com", *payload.Email)
}

// ── EVT-08: UserUpdated without email change → email absent from payload ─────
// AsyncAPI: email is present ONLY when email is in changed_fields.
func TestUpdateUser_NonEmailChange_NoEmailInPayload(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{Publisher: pub},
	)

	// Update timezone — NOT email
	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		Timezone: strPtr("Asia/Dubai"),
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	payload, ok := events[0].Data.(domain.UserUpdatedPayload)
	require.True(t, ok)
	assert.NotContains(t, payload.ChangedFields, domain.FieldEmail,
		"email must NOT be in changed_fields when only timezone changed")
	assert.Nil(t, payload.Email,
		"email must be absent from payload when it was not changed")
}

// ── EVT-09: UpdateUser multiple fields → changed_fields contains all changed fields ──
func TestUpdateUser_MultipleFields_AllInChangedFields(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{Publisher: pub},
	)

	// Every value differs from fixtures.NewUser's defaults (DisplayName="Test
	// User", JobTitle="Engineer", Timezone="UTC", Phone=""). Value-equality
	// diff in UpdateUser only records changed_fields for actual changes, so
	// re-supplying identical defaults would drop the field silently — the
	// point of this test is that all *four* changes surface in one event.
	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName: strPtr("Multi"),
		JobTitle:    strPtr("Staff Engineer"),
		Timezone:    strPtr("Asia/Dubai"),
		Phone:       strPtr("+971501234567"),
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	payload, ok := events[0].Data.(domain.UserUpdatedPayload)
	require.True(t, ok)
	assert.Contains(t, payload.ChangedFields, domain.FieldDisplayName)
	assert.Contains(t, payload.ChangedFields, domain.FieldJobTitle)
	assert.Contains(t, payload.ChangedFields, domain.FieldTimezone)
	assert.Contains(t, payload.ChangedFields, domain.FieldPhone)
}

// ── EVT-09b: UpdateUser with identical values emits NO UserUpdated event ────
// Regression guard for the value-equality diff (memory: project-user-updated-
// diff-gap). A PATCH resending stored values must not fabricate false-change
// entries — downstream Audit Log + cache invalidation key off changed_fields.
func TestUpdateUser_IdenticalValues_NoEventEmitted(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{Publisher: pub},
	)

	// Every value is identical to fixtures.NewUser's defaults. With
	// value-equality diff, changedFields stays empty, no write happens, no
	// event is emitted.
	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		DisplayName: strPtr("Test User"),
		JobTitle:    strPtr("Engineer"),
		Timezone:    strPtr("UTC"),
		Locale:      strPtr("en-US"),
	})
	require.NoError(t, err)
	assert.Empty(t, pub.Events(),
		"identical-value PATCH must not emit UserUpdated (false-change guard)")
}

// ── EVT-10: SetAvailability → publishes UserAvailabilityChanged ─────────────
func TestSetAvailability_PublishesUserAvailabilityChanged(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := newFakeUserRepo()
	userRepo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Status: domain.UserStatusActive}

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewAvailabilityService(availRepo, userRepo, fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub})

	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityBusy,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserAvailabilityChanged, events[0].Type,
		"SetAvailability must emit UserAvailabilityChanged (exact AsyncAPI type string)")
	assert.Equal(t, userID, events[0].UserID)
}

// ── EVT-11: UserAvailabilityChanged payload with status=ooo includes OOO fields ──
// AsyncAPI: ooo_from, ooo_until, delegate_user_id present ONLY when status=ooo.
func TestSetAvailability_OOO_PayloadIncludesOOOFields(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := newFakeUserRepo()
	userRepo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Status: domain.UserStatusActive}

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewAvailabilityService(availRepo, userRepo, fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub})

	from := time.Now().UTC()
	until := from.Add(48 * time.Hour)
	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:   domain.AvailabilityOOO,
		OOOFrom:  &from,
		OOOUntil: &until,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	payload, ok := events[0].Data.(domain.UserAvailabilityChangedPayload)
	require.True(t, ok)
	assert.Equal(t, domain.AvailabilityOOO, payload.Status)
	assert.NotNil(t, payload.OooFrom, "ooo_from must be present in payload when status=ooo")
	assert.NotNil(t, payload.OooUntil, "ooo_until must be present in payload when status=ooo")
}

// ── EVT-12: UserAvailabilityChanged with status=available → no OOO fields ───
func TestSetAvailability_Available_PayloadHasNoOOOFields(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := newFakeUserRepo()
	userRepo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Status: domain.UserStatusActive}

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewAvailabilityService(availRepo, userRepo, fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub})

	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityAvailable,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	payload, ok := events[0].Data.(domain.UserAvailabilityChangedPayload)
	require.True(t, ok)
	assert.Equal(t, domain.AvailabilityAvailable, payload.Status)
	assert.Nil(t, payload.OooFrom, "ooo_from must be absent when status=available")
	assert.Nil(t, payload.OooUntil, "ooo_until must be absent when status=available")
	assert.Nil(t, payload.DelegateUserID, "delegate_user_id must be absent when status=available")
}

// ── EVT-13: SoftDelete → publishes UserDeleted with user_id + deleted_at ─────
func TestSoftDelete_PublishesUserDeleted_WithRequiredPayloadFields(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	err := svc.SoftDelete(context.Background(), tenantID, userID)
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 2, "UserDeleted + UserStatusChanged")
	assert.Equal(t, domain.EventUserDeleted, events[0].Type)
	payload, ok := events[0].Data.(domain.UserDeletedPayload)
	require.True(t, ok)
	assert.Equal(t, userID, payload.UserID, "payload.user_id must be the deleted user")
	assert.False(t, payload.DeletedAt.IsZero(), "payload.deleted_at must be set")
	assert.Equal(t, domain.EventUserStatusChanged, events[1].Type)
}

// ── EVT-14: SoftDelete twice → only ONE UserDeleted event (idempotency) ───────
// AsyncAPI: UserProvisioned is "emitted exactly once per user; never re-emitted on re-provision."
// Same semantics for UserDeleted — a second delete on an already-deleted user must be a no-op.
func TestSoftDelete_AlreadyDeleted_NoSecondUserDeletedEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Status = domain.UserStatusDeleted
	repo.users[userID] = u

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	err := svc.SoftDelete(context.Background(), tenantID, userID)
	require.NoError(t, err, "second soft-delete must be a silent no-op")
	assert.Empty(t, pub.Events(),
		"UserDeleted must NOT be emitted again for an already-deleted user (idempotency)")
}

// ── EVT-15: UpdateLLMPrefs → UserUpdated with preferred_model in changed_fields ──
func TestUpdateLLMPrefs_PublishesUserUpdated_WithPreferredModelField(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewPreferencesService(
		fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache(),
		&fixtures.FakeTxRunner{Publisher: pub},
		func() []string { return []string{"claude-sonnet-4-6", "claude-opus-4-7"} },
	)

	model := "claude-sonnet-4-6"
	_, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		PreferredModel: &model,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserUpdated, events[0].Type)
	payload, ok := events[0].Data.(domain.UserUpdatedPayload)
	require.True(t, ok)
	assert.Contains(t, payload.ChangedFields, domain.FieldPreferredModel,
		"changed_fields must contain preferred_model when LLM model was updated")
}

// ── EVT-16: ReplaceNotifPrefs → UserUpdated with notification_preferences in changed_fields ──
func TestReplaceNotifPrefs_PublishesUserUpdated_WithNotifPrefsField(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewPreferencesService(
		fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache(),
		&fixtures.FakeTxRunner{Publisher: pub},
		func() []string { return []string{"claude-sonnet-4-6"} },
	)

	prefs := []*domain.NotificationPreference{
		{EventType: "task.assigned", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: domain.UrgencyAny},
	}
	_, err := svc.ReplaceNotifPrefs(context.Background(), tenantID, userID, prefs)
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserUpdated, events[0].Type)
	payload, ok := events[0].Data.(domain.UserUpdatedPayload)
	require.True(t, ok)
	assert.Contains(t, payload.ChangedFields, domain.FieldNotificationPreferences,
		"changed_fields must contain notification_preferences when notification prefs were updated")
}

// ── EVT-17: UpdateLLMPrefs writing_tone → changed_fields contains writing_tone ──
func TestUpdateLLMPrefs_WritingTone_ChangedFieldsContainsTone(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewPreferencesService(
		fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache(),
		&fixtures.FakeTxRunner{Publisher: pub},
		func() []string { return []string{"claude-sonnet-4-6"} },
	)

	tone := "formal"
	_, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{
		WritingTone: &tone,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	payload, ok := events[0].Data.(domain.UserUpdatedPayload)
	require.True(t, ok)
	assert.Contains(t, payload.ChangedFields, domain.FieldWritingTone)
}

// ── EVT-18: UserUpdated event includes correct tenant_id and user_id ──────────
func TestUserUpdated_EnvelopeFields_CorrectTenantAndUser(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{Publisher: pub},
	)

	// Use a job_title value different from the fixture's default ("Engineer")
	// so the value-equality diff in UpdateUser actually flags a change and
	// emits an event to assert against.
	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{
		JobTitle: strPtr("Staff Engineer"),
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	assert.Equal(t, userID, events[0].UserID, "event.UserID must equal the target user")
	assert.Equal(t, tenantID, events[0].TenantID, "event.TenantID must equal the caller's tenant")
}

// ── EVT-19: SchemaValidator — UserProvisioned valid payload passes through ────
// Already covered in schema_validator_test.go but included here for completeness
// of the contract test suite.

// ── EVT-20: SchemaValidator — missing required field is rejected (fail-closed) ─
// AsyncAPI required fields: UserProvisioned needs user_id, email, source, created_at.
// SchemaValidator must reject before the payload is enqueued.

// ── EVT-21: UserAvailabilityChanged with delegate → delegate_user_id in payload ──
func TestSetAvailability_OOO_WithDelegate_PayloadIncludesDelegateID(t *testing.T) {
	t.Parallel()
	tenantID, userID, delegateUserID := uuid.New(), uuid.New(), uuid.New()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := newFakeUserRepo()
	userRepo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Status: domain.UserStatusActive}
	userRepo.users[delegateUserID] = &domain.User{ID: delegateUserID, TenantID: tenantID, Status: domain.UserStatusActive}

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewAvailabilityService(availRepo, userRepo, fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub})

	from := time.Now().UTC()
	until := from.Add(24 * time.Hour)
	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:         domain.AvailabilityOOO,
		OOOFrom:        &from,
		OOOUntil:       &until,
		DelegateUserID: &delegateUserID,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	payload, ok := events[0].Data.(domain.UserAvailabilityChangedPayload)
	require.True(t, ok)
	require.NotNil(t, payload.DelegateUserID,
		"delegate_user_id must be present in payload when OOO includes a delegate")
	assert.Equal(t, delegateUserID, *payload.DelegateUserID)
}

// ── EVT-22: No event published when UpdateUser called with no changes ──────────
func TestUpdateUser_NoChanges_NoEventPublished(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewUserService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), &fixtures.FakeTxRunner{Publisher: pub},
	)

	_, err := svc.UpdateUser(context.Background(), tenantID, userID, service.UpdateUserInput{})
	require.NoError(t, err)
	assert.Empty(t, pub.Events(),
		"no UserUpdated event must be published when no fields were changed")
}

// ── EVT-23: PatchIdentity username → changed_fields contains username ──────────
func TestPatchIdentity_Username_ChangedFieldsContainsUsername(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	newUsername := "newusername"
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Username: &newUsername,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	payload, ok := events[0].Data.(domain.UserUpdatedPayload)
	require.True(t, ok)
	assert.Contains(t, payload.ChangedFields, domain.FieldUsername)
}

// ── EVT-24: PatchIdentity status disabled → UserUpdated with changed_fields=["status"] ──
// AND co-emits UserStatusChanged (EVT-25). Status change produces exactly 2 events.
func TestPatchIdentity_StatusDisabled_ChangedFieldsContainsStatus(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	status := domain.UserStatusDisabled
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Status: &status,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 2, "status change must emit exactly 2 events: UserUpdated + UserStatusChanged")

	// First event: UserUpdated with status in changed_fields
	require.Equal(t, domain.EventUserUpdated, events[0].Type)
	payload, ok := events[0].Data.(domain.UserUpdatedPayload)
	require.True(t, ok)
	assert.Contains(t, payload.ChangedFields, domain.FieldStatus,
		"changed_fields must contain status when user was disabled via PatchIdentity")
	require.NotNil(t, payload.Status, "payload.Status must carry the new value when status is in changed_fields")
	assert.Equal(t, domain.UserStatusDisabled, *payload.Status)

	// Second event: UserStatusChanged (for delegation-cascade-q precise filter)
	require.Equal(t, domain.EventUserStatusChanged, events[1].Type)
}

// ── EVT-25: PatchIdentity status → UserStatusChanged payload has previous/new status ──
// UserStatusChanged is the precise event delegation-cascade-q subscribes to.
// Carries both previous_status and new_status so iam-delegation can react to
// the transition without a consumer-side changed_fields guard.
func TestPatchIdentity_StatusChange_UserStatusChangedPayload(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Status = domain.UserStatusActive
	repo.users[userID] = u

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	status := domain.UserStatusDisabled
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Status: &status,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 2)
	scPayload, ok := events[1].Data.(domain.UserStatusChangedPayload)
	require.True(t, ok, "second event Data must be UserStatusChangedPayload")
	assert.Equal(t, userID, scPayload.UserID)
	assert.Equal(t, domain.UserStatusActive, scPayload.PreviousStatus,
		"previous_status must be the status before the change")
	assert.Equal(t, domain.UserStatusDisabled, scPayload.NewStatus,
		"new_status must be the status after the change")
}

// ── EVT-26: Non-status PatchIdentity → no UserStatusChanged emitted ───────────
// Only status field changes produce UserStatusChanged; phone/display_name/etc. must not.
func TestPatchIdentity_NonStatusChange_NoUserStatusChangedEmitted(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	newUsername := "newusername2"
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Username: &newUsername,
	})
	require.NoError(t, err)

	for _, e := range pub.Events() {
		assert.NotEqual(t, domain.EventUserStatusChanged, e.Type,
			"UserStatusChanged must not be emitted when only non-status fields change")
	}
}

// ── EVT-27: soft-delete → UserStatusChanged{previous_status, deleted} ────────
// Every status transition emits UserStatusChanged, not only PatchIdentity's.
func TestSoftDelete_EmitsUserStatusChanged_FromPreviousStatus(t *testing.T) {
	t.Parallel()
	for _, prev := range []domain.UserStatus{domain.UserStatusActive, domain.UserStatusDisabled} {
		t.Run(string(prev), func(t *testing.T) {
			tenantID, userID := uuid.New(), uuid.New()
			repo := newFakeUserRepo()
			u := fixtures.NewUser(tenantID, userID)
			u.Status = prev
			repo.users[userID] = u

			pub := fixtures.NewMockEventPublisher()
			svc := service.NewProvisioningService(
				repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
				fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

			require.NoError(t, svc.SoftDelete(context.Background(), tenantID, userID))

			sc := statusChangedEvents(pub)
			require.Len(t, sc, 1)
			assert.Equal(t, tenantID, sc[0].TenantID)
			p := sc[0].Data.(domain.UserStatusChangedPayload)
			assert.Equal(t, userID, p.UserID)
			assert.Equal(t, prev, p.PreviousStatus, "previous_status is the status before the delete")
			assert.Equal(t, domain.UserStatusDeleted, p.NewStatus)
		})
	}
}

// ── EVT-28: already-deleted user → no UserStatusChanged ───────────────────────
func TestSoftDelete_AlreadyDeleted_NoUserStatusChanged(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Status = domain.UserStatusDeleted
	repo.users[userID] = u

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	require.NoError(t, svc.SoftDelete(context.Background(), tenantID, userID))
	assert.Empty(t, statusChangedEvents(pub))
}

// ── EVT-29: re-enable (disabled → active) also emits UserStatusChanged ────────
func TestPatchIdentity_Reenable_EmitsUserStatusChanged(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	u.Status = domain.UserStatusDisabled
	repo.users[userID] = u

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	active := domain.UserStatusActive
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Status: &active,
	})
	require.NoError(t, err)

	sc := statusChangedEvents(pub)
	require.Len(t, sc, 1)
	p := sc[0].Data.(domain.UserStatusChangedPayload)
	assert.Equal(t, domain.UserStatusDisabled, p.PreviousStatus)
	assert.Equal(t, domain.UserStatusActive, p.NewStatus)
}

// ── EVT-30: provisioning never changes status ─────────────────────────────────
// A Keycloak disable that overtakes the create webhook lands on the lazy
// provisional stub. The late Provision used to upsert status=active over it,
// silently re-enabling the user with no UserStatusChanged. Enrichment now
// keeps the stub's status.
func TestProvision_EnrichingDisabledStub_KeepsStatusAndEmitsNoStatusChange(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	stub := fixtures.NewUser(tenantID, userID)
	stub.Provisional = true
	stub.Status = domain.UserStatusDisabled
	repo.users[userID] = stub

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	got, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "late@example.com", Username: "late", DisplayName: "Late Create",
	})
	require.NoError(t, err)
	assert.Equal(t, domain.UserStatusDisabled, got.Status, "a late create must not re-enable a disabled user")
	assert.False(t, got.Provisional)
	assert.Empty(t, statusChangedEvents(pub))
}

// ── EVT-31: every emitted UserStatusChanged passes the published JSON Schema ──
// The outbox publisher validates against internal/eventschema (the same file
// iam-delegation validates its consumed copy against); a payload that drifted
// from it would roll back the delete/disable transaction in production.
func TestUserStatusChanged_PayloadMatchesPublishedSchema(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	disabled := domain.UserStatusDisabled
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Status: &disabled,
	})
	require.NoError(t, err)
	require.NoError(t, svc.SoftDelete(context.Background(), tenantID, userID))

	v, err := eventbus.NewSchemaValidator()
	require.NoError(t, err)
	sc := statusChangedEvents(pub)
	require.Len(t, sc, 2, "disable, then delete")
	for _, e := range sc {
		raw, err := json.Marshal(e.Data)
		require.NoError(t, err)
		_, _, err = v.Encode(context.Background(), e.Type, raw)
		assert.NoError(t, err, "payload %s", raw)
	}
}

// ── helpers ───────────────────────────────────────────────────────────────────

func statusChangedEvents(pub *fixtures.MockEventPublisher) []*domain.DomainEvent {
	var out []*domain.DomainEvent
	for _, e := range pub.Events() {
		if e.Type == domain.EventUserStatusChanged {
			out = append(out, e)
		}
	}
	return out
}

func strPtr(s string) *string { return &s }

// fakeUserRepo satisfies port.UserRepository for event contract tests.
type fakeUserRepo struct {
	users map[uuid.UUID]*domain.User
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
}

func (r *fakeUserRepo) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	u, ok := r.users[userID]
	if !ok {
		return nil, domain.NewError(domain.ErrUserNotFound, "not found")
	}
	return u, nil
}

func (r *fakeUserRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}

func (r *fakeUserRepo) Upsert(_ context.Context, u *domain.User) error {
	r.users[u.ID] = u
	return nil
}

func (r *fakeUserRepo) Update(_ context.Context, u *domain.User, _ *int64) error {
	r.users[u.ID] = u
	return nil
}

func (r *fakeUserRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}

func (r *fakeUserRepo) SoftDelete(_ context.Context, _, userID uuid.UUID) error {
	if u, ok := r.users[userID]; ok {
		u.Status = domain.UserStatusDeleted
	}
	return nil
}

func (r *fakeUserRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *fakeUserRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *fakeUserRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *fakeUserRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *fakeUserRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

func (r *fakeUserRepo) Insert(_ context.Context, u *domain.User) (bool, error) {
	if _, ok := r.users[u.ID]; ok {
		return false, nil
	}
	r.users[u.ID] = u
	return true, nil
}

func (r *fakeUserRepo) LockLive(_ context.Context, _, userID uuid.UUID, _ bool) (domain.UserStatus, error) {
	u, ok := r.users[userID]
	if !ok || u.Status == domain.UserStatusDeleted {
		return "", domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	return u.Status, nil
}

// staleReadRepo returns a pre-change copy from FindByID while the store
// already holds the committed change — a write landing between a service's
// snapshot read and its transaction.
type staleReadRepo struct {
	*fakeUserRepo
	stale *domain.User
}

func (r *staleReadRepo) FindByID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, error) {
	if r.stale != nil {
		s := r.stale
		r.stale = nil
		return s, nil
	}
	return r.fakeUserRepo.FindByID(ctx, tenantID, userID)
}

// ── EVT-32: soft-delete's previous_status comes from the locked row ───────────
// A disable committing between SoftDelete's snapshot and its tx produced
// active→deleted after active→disabled.
func TestSoftDelete_PreviousStatusFromLockedRow_NotSnapshot(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	base := newFakeUserRepo()
	current := fixtures.NewUser(tenantID, userID)
	current.Status = domain.UserStatusDisabled
	base.users[userID] = current
	snapshot := *current
	snapshot.Status = domain.UserStatusActive
	repo := &staleReadRepo{fakeUserRepo: base, stale: &snapshot}

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})
	require.NoError(t, svc.SoftDelete(context.Background(), tenantID, userID))

	sc := statusChangedEvents(pub)
	require.Len(t, sc, 1)
	assert.Equal(t, domain.UserStatusDisabled, sc[0].Data.(domain.UserStatusChangedPayload).PreviousStatus)
}

// ── EVT-33: a provision that loses the insert race announces nothing ─────────
// Two concurrent creates (no Idempotency-Key) both saw "no user" and both
// emitted UserProvisioned; the second also reset availability.
func TestProvision_LosesInsertRace_NoSecondUserProvisioned(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	base := newFakeUserRepo()
	winner := fixtures.NewUser(tenantID, userID) // fully provisioned by the other request
	base.users[userID] = winner
	pub := fixtures.NewMockEventPublisher()
	avail := fixtures.NewFakeAvailabilityRepo()
	avail.Avails[userID] = &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityBusy}
	svc := service.NewProvisioningService(&notFoundFirstRepo{fakeUserRepo: base}, avail, fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	_, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "late@example.com",
	})
	require.NoError(t, err)
	assert.Empty(t, pub.Events(), "the inserter already announced the user")
	assert.Equal(t, domain.AvailabilityBusy, avail.Avails[userID].Status, "availability not reseeded")
}

// notFoundFirstRepo misses the first FindByID (the pre-tx snapshot).
type notFoundFirstRepo struct {
	*fakeUserRepo
	missed bool
}

func (r *notFoundFirstRepo) FindByID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, error) {
	if !r.missed {
		r.missed = true
		return nil, domain.NewError(domain.ErrUserNotFound, "not found")
	}
	return r.fakeUserRepo.FindByID(ctx, tenantID, userID)
}

// touchRecordingRepo records TouchLastIdpSync and can fail the enrichment upsert.
type touchRecordingRepo struct {
	*fakeUserRepo
	touched   map[uuid.UUID]time.Time
	upsertErr error
}

func (r *touchRecordingRepo) TouchLastIdpSync(_ context.Context, _, userID uuid.UUID, at time.Time) error {
	r.touched[userID] = at
	return nil
}

func (r *touchRecordingRepo) Upsert(ctx context.Context, u *domain.User) error {
	if r.upsertErr != nil {
		return r.upsertErr
	}
	return r.fakeUserRepo.Upsert(ctx, u)
}

func provisionalStub(tenantID, userID uuid.UUID) *domain.User {
	u := fixtures.NewUser(tenantID, userID)
	u.Provisional = true
	placeholder := "provisional+" + userID.String() + "@invalid"
	u.Email = &placeholder
	return u
}

// ── EVT-34: enriching a stub seeds the recency guard from event_time ─────────
func TestProvision_EnrichStub_SeedsLastIdpSyncAndEmitsUserUpdated(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	base := newFakeUserRepo()
	base.users[userID] = provisionalStub(tenantID, userID)
	repo := &touchRecordingRepo{fakeUserRepo: base, touched: map[uuid.UUID]time.Time{}}
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	at := time.Now().UTC().Truncate(time.Second)
	got, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "real@example.com", DisplayName: "Real", EventTime: &at,
	})
	require.NoError(t, err)
	assert.False(t, got.Provisional)
	assert.Equal(t, at, repo.touched[userID], "event_time seeds the recency guard")
	require.Len(t, pub.Events(), 1)
	assert.Equal(t, domain.EventUserUpdated, pub.Events()[0].Type, "enrichment is an update, not a second UserProvisioned")
}

// ── EVT-35: a stub deleted before enrichment commits stays deleted ───────────
func TestProvision_EnrichStub_DeletedMeanwhile_NotFoundAndNoWrite(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	base := newFakeUserRepo()
	deleted := provisionalStub(tenantID, userID)
	deleted.Status = domain.UserStatusDeleted
	base.users[userID] = deleted
	snapshot := *provisionalStub(tenantID, userID) // what Provision read before the delete
	repo := &staleReadRepo{fakeUserRepo: base, stale: &snapshot}
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	_, err := svc.Provision(context.Background(), service.ProvisionInput{UserID: userID, TenantID: tenantID, Email: "real@example.com"})
	require.ErrorIs(t, err, domain.ErrUserNotFound)
	assert.Equal(t, domain.UserStatusDeleted, base.users[userID].Status)
	assert.Empty(t, pub.Events())
}

// ── EVT-36: an enrichment write failure rolls back with no event ─────────────
func TestProvision_EnrichStub_UpsertFails_NoEvent(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	base := newFakeUserRepo()
	base.users[userID] = provisionalStub(tenantID, userID)
	repo := &touchRecordingRepo{fakeUserRepo: base, touched: map[uuid.UUID]time.Time{}, upsertErr: errors.New("db down")}
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	_, err := svc.Provision(context.Background(), service.ProvisionInput{UserID: userID, TenantID: tenantID, Email: "real@example.com"})
	require.Error(t, err)
	assert.Empty(t, pub.Events())
}

// ── C-IAM-2: tenant_id + invited_by on UserProvisioned; previous_email on UserUpdated ──

func TestProvision_UserProvisionedPayload_TenantIDAndInvitedBy(t *testing.T) {
	t.Parallel()
	tenantID, userID, inviter := uuid.New(), uuid.New(), uuid.New()
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		newFakeUserRepo(), fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub})

	_, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "invitee@example.com", InvitedBy: &inviter,
	})
	require.NoError(t, err)
	events := pub.Events()
	require.Len(t, events, 1)
	payload := events[0].Data.(domain.UserProvisionedPayload)
	assert.Equal(t, tenantID, payload.TenantID)
	require.NotNil(t, payload.InvitedBy)
	assert.Equal(t, inviter, *payload.InvitedBy)
}

func TestProvision_UserProvisionedPayload_NoInviter_OmitsInvitedBy(t *testing.T) {
	t.Parallel()
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		newFakeUserRepo(), fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(), fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub})
	_, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: uuid.New(), TenantID: uuid.New(), Email: "self@example.com",
	})
	require.NoError(t, err)
	payload := pub.Events()[0].Data.(domain.UserProvisionedPayload)
	assert.Nil(t, payload.InvitedBy)
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "invited_by")
}

func TestPatchIdentity_EmailChange_CarriesPreviousEmail(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	u := fixtures.NewUser(tenantID, userID)
	oldEmail := *u.Email
	repo.users[userID] = u
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})

	newEmail := "changed@example.com"
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Email: &newEmail,
	})
	require.NoError(t, err)
	payload := pub.Events()[0].Data.(domain.UserUpdatedPayload)
	require.NotNil(t, payload.PreviousEmail)
	assert.Equal(t, oldEmail, *payload.PreviousEmail)
	require.NotNil(t, payload.Email)
	assert.Equal(t, newEmail, *payload.Email)
}

func TestPatchIdentity_NonEmailChange_NoPreviousEmail(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewProvisioningService(
		repo, fixtures.NewFakeAvailabilityRepo(), fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})
	name := "New Name"
	_, err := svc.PatchIdentity(context.Background(), service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, DisplayName: &name,
	})
	require.NoError(t, err)
	payload := pub.Events()[0].Data.(domain.UserUpdatedPayload)
	assert.Nil(t, payload.PreviousEmail, "previous_email only accompanies an email change")
}
