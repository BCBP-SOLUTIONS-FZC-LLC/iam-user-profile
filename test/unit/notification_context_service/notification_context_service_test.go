package notification_context_service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
)

// usersStub implements only what the service calls; the embedded interface
// panics on any other method, which keeps the test honest.
type usersStub struct {
	port.UserRepository
	users map[uuid.UUID]*domain.User
	err   error
}

func (s *usersStub) FindManyByIDs(_ context.Context, _ uuid.UUID, ids []uuid.UUID) ([]*domain.User, error) {
	if s.err != nil {
		return nil, s.err
	}
	var out []*domain.User
	for _, id := range ids {
		if u, ok := s.users[id]; ok {
			out = append(out, u)
		}
	}
	return out, nil
}

func newSvc(users map[uuid.UUID]*domain.User, prefs *fixtures.FakePreferencesRepo) *service.NotificationContextService {
	return service.NewNotificationContextService(&usersStub{users: users}, prefs)
}

func TestGetNotificationContext_FullShape_UnknownOmitted(t *testing.T) {
	t.Parallel()
	tenant, active, disabled, unknown := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	users := map[uuid.UUID]*domain.User{
		active:   fixtures.NewUser(tenant, active),
		disabled: fixtures.NewUser(tenant, disabled),
	}
	users[disabled].Status = domain.UserStatusDisabled
	users[active].Locale = "de-DE"
	prefs := fixtures.NewFakePreferencesRepo()
	prefs.NotifPrefs[active] = []*domain.NotificationPreference{
		{EventType: "task.assigned", Channels: []domain.NotificationChannel{domain.ChannelEmail, domain.ChannelSlack}, UrgencyThreshold: domain.UrgencyHigh},
	}

	got, err := newSvc(users, prefs).GetNotificationContext(context.Background(), tenant, []uuid.UUID{disabled, unknown, active})
	require.NoError(t, err)
	require.Len(t, got, 2, "unknown IDs are omitted, not an error")
	assert.Equal(t, disabled, got[0].UserID, "request order is preserved")
	assert.Equal(t, domain.UserStatusDisabled, got[0].Status)
	assert.Empty(t, got[0].Preferences)

	a := got[1]
	require.NotNil(t, a.Email)
	assert.True(t, a.EmailVerified, "email_verified is true whenever a primary email is returned")
	assert.Equal(t, "de-DE", a.Locale)
	assert.Equal(t, "Test User", a.DisplayName)
	require.Len(t, a.Preferences, 1)
	assert.Equal(t, "task.assigned", a.Preferences[0].EventType)
}

func TestGetNotificationContext_NoEmail_Null_NotVerified(t *testing.T) {
	t.Parallel()
	tenant, id := uuid.New(), uuid.New()
	u := fixtures.NewUser(tenant, id)
	u.Email = nil
	got, err := newSvc(map[uuid.UUID]*domain.User{id: u}, fixtures.NewFakePreferencesRepo()).
		GetNotificationContext(context.Background(), tenant, []uuid.UUID{id})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Nil(t, got[0].Email)
	assert.False(t, got[0].EmailVerified)
}

func TestGetNotificationContext_ProvisionalPlaceholderEmail_Null(t *testing.T) {
	t.Parallel()
	tenant, id := uuid.New(), uuid.New()
	u := fixtures.NewUser(tenant, id)
	u.Provisional = true
	u.Email = fixtures.StrPtr("provisional+" + id.String() + "@invalid")
	got, err := newSvc(map[uuid.UUID]*domain.User{id: u}, fixtures.NewFakePreferencesRepo()).
		GetNotificationContext(context.Background(), tenant, []uuid.UUID{id})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Nil(t, got[0].Email, "the first-login placeholder is not a deliverable address")
	assert.False(t, got[0].EmailVerified)
}

func TestGetNotificationContext_Deleted_NoEmailNoPrefs(t *testing.T) {
	t.Parallel()
	tenant, id := uuid.New(), uuid.New()
	u := fixtures.NewUser(tenant, id)
	u.Status = domain.UserStatusDeleted
	prefs := fixtures.NewFakePreferencesRepo()
	prefs.NotifPrefs[id] = []*domain.NotificationPreference{{EventType: "x"}}
	got, err := newSvc(map[uuid.UUID]*domain.User{id: u}, prefs).
		GetNotificationContext(context.Background(), tenant, []uuid.UUID{id})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, domain.UserStatusDeleted, got[0].Status)
	assert.Nil(t, got[0].Email)
	assert.Empty(t, got[0].Preferences)
}

func TestGetNotificationContext_DuplicateIDsCollapsed(t *testing.T) {
	t.Parallel()
	tenant, id := uuid.New(), uuid.New()
	got, err := newSvc(map[uuid.UUID]*domain.User{id: fixtures.NewUser(tenant, id)}, fixtures.NewFakePreferencesRepo()).
		GetNotificationContext(context.Background(), tenant, []uuid.UUID{id, id})
	require.NoError(t, err)
	assert.Len(t, got, 1)
}

func TestGetNotificationContext_RepoError_Propagates(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	svc := service.NewNotificationContextService(&usersStub{err: boom}, fixtures.NewFakePreferencesRepo())
	_, err := svc.GetNotificationContext(context.Background(), uuid.New(), []uuid.UUID{uuid.New()})
	assert.ErrorIs(t, err, boom)
}
