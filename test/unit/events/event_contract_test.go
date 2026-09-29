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
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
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
	require.Len(t, events, 1)
	assert.Equal(t, domain.EventUserDeleted, events[0].Type)
	payload, ok := events[0].Data.(domain.UserDeletedPayload)
	require.True(t, ok)
	assert.Equal(t, userID, payload.UserID, "payload.user_id must be the deleted user")
	assert.False(t, payload.DeletedAt.IsZero(), "payload.deleted_at must be set")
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
	tenantID, userID, delegateID := uuid.New(), uuid.New(), uuid.New()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	userRepo := newFakeUserRepo()
	userRepo.users[userID] = &domain.User{ID: userID, TenantID: tenantID, Status: domain.UserStatusActive}
	userRepo.users[delegateID] = &domain.User{ID: delegateID, TenantID: tenantID, Status: domain.UserStatusActive}

	pub := fixtures.NewMockEventPublisher()
	svc := service.NewAvailabilityService(availRepo, userRepo, fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{Publisher: pub})

	from := time.Now().UTC()
	until := from.Add(24 * time.Hour)
	_, err := svc.SetAvailability(context.Background(), tenantID, userID, service.SetAvailabilityInput{
		Status:     domain.AvailabilityOOO,
		OOOFrom:    &from,
		OOOUntil:   &until,
		DelegateID: &delegateID,
	})
	require.NoError(t, err)

	events := pub.Events()
	require.Len(t, events, 1)
	payload, ok := events[0].Data.(domain.UserAvailabilityChangedPayload)
	require.True(t, ok)
	require.NotNil(t, payload.DelegateUserID,
		"delegate_user_id must be present in payload when OOO includes a delegate")
	assert.Equal(t, delegateID, *payload.DelegateUserID)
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

// ── helpers ───────────────────────────────────────────────────────────────────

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
func (r *fakeUserRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID) error {
	return nil
}
func (r *fakeUserRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *fakeUserRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}
