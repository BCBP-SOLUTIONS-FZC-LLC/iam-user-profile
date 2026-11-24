package provisioning_service_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
)

// Enriching a lazily self-provisioned (provisional) user must keep what the
// user set since — OOO with a delegate, LLM preferences — and announce the
// real identity as UserUpdated: the stub already emitted UserProvisioned, and
// a second one reads as "new user" downstream.
func TestProvision_EnrichProvisionalStub_KeepsSettings_EmitsUserUpdated(t *testing.T) {
	tenantID, userID, delegate := uuid.New(), uuid.New(), uuid.New()
	users := newFakeUserRepo()
	placeholder := "provisional+" + userID.String() + "@invalid"
	users.users[userID] = &domain.User{
		ID: userID, TenantID: tenantID, Email: &placeholder, Status: domain.UserStatusActive,
		Provisional: true, RecordVersion: 1, Credentials: map[string]string{},
	}
	avail := fixtures.NewFakeAvailabilityRepo()
	until := time.Now().UTC().Add(48 * time.Hour)
	avail.Avails[userID] = &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityOOO, OOOUntil: &until, DelegateUserID: &delegate}
	prefs := fixtures.NewFakePreferencesRepo()
	prefs.LLMPrefs[userID] = &domain.LLMPreferences{UserID: userID, TenantID: tenantID, WritingTone: "formal"}
	pub := fixtures.NewMockEventPublisher()

	svc := service.NewProvisioningService(users, avail, prefs, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})
	_, err := svc.Provision(context.Background(), service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "real@example.com", DisplayName: "Real Name",
	})
	require.NoError(t, err)

	assert.Equal(t, domain.AvailabilityOOO, avail.Avails[userID].Status, "OOO must not be reset")
	require.NotNil(t, avail.Avails[userID].DelegateUserID)
	assert.Equal(t, delegate, *avail.Avails[userID].DelegateUserID)
	assert.Equal(t, "formal", prefs.LLMPrefs[userID].WritingTone, "LLM preferences must not be reset")

	evts := pub.Events()
	require.Len(t, evts, 1)
	assert.Equal(t, domain.EventUserUpdated, evts[0].Type, "enrichment is an update, not a second UserProvisioned")
}
