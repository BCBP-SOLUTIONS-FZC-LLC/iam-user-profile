package preferences_service_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
)

// PUT /llm-preferences with {} (or only expected_version) changes nothing:
// no write and no UserUpdated — whose schema requires at least one changed
// field, so enqueueing it used to fail the request with 500.
func TestUpdateLLMPrefs_NothingChanged_NoWriteNoEvent(t *testing.T) {
	tenantID, userID := uuid.New(), uuid.New()
	prefs := fixtures.NewFakePreferencesRepo()
	prefs.LLMPrefs[userID] = &domain.LLMPreferences{UserID: userID, TenantID: tenantID, WritingTone: "formal", RecordVersion: 2}
	pub := fixtures.NewMockEventPublisher()
	svc := service.NewPreferencesService(prefs, fixtures.NewMockCache(), &fixtures.FakeTxRunner{Publisher: pub},
		func() []string { return allowedModels })

	got, err := svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{})
	require.NoError(t, err)
	assert.Equal(t, "formal", got.WritingTone)
	assert.Empty(t, pub.Events())

	current := int64(2)
	_, err = svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{ExpectedVersion: &current})
	require.NoError(t, err)

	stale := int64(1)
	_, err = svc.UpdateLLMPrefs(context.Background(), tenantID, userID, service.UpdateLLMPrefsInput{ExpectedVersion: &stale})
	require.ErrorIs(t, err, domain.ErrVersionConflict)
}
