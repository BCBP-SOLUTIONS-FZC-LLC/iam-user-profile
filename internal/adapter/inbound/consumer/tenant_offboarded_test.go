package consumer

// GAP-02: TenantOffboarded -> ScrubTenant dispatch. Whitebox (package
// consumer) so it can call handleTenantOffboarded directly without standing
// up a full events.NewSQSConsumerWithClient.

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── test doubles ──────────────────────────────────────────────────────────

// testLogger is a minimal Logger that discards output.
type testLogger struct{}

func (testLogger) Debug(string, map[string]interface{}) {}
func (testLogger) Info(string, map[string]interface{})  {}
func (testLogger) Warn(string, map[string]interface{})  {}
func (testLogger) Error(string, map[string]interface{}) {}

// fakeUserRepo is a minimal port.UserRepository — only the methods
// ProvisioningService.SoftDelete actually calls need real behavior.
type fakeUserRepo struct {
	users map[uuid.UUID]*domain.User
}

func newFakeUserRepo() *fakeUserRepo { return &fakeUserRepo{users: map[uuid.UUID]*domain.User{}} }

func (r *fakeUserRepo) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	u, ok := r.users[userID]
	if !ok {
		return nil, domain.NewError(domain.ErrUserNotFound, "not found")
	}
	return u, nil
}
func (r *fakeUserRepo) FindManyByIDs(context.Context, uuid.UUID, []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *fakeUserRepo) Upsert(context.Context, *domain.User) error { return nil }
func (r *fakeUserRepo) Update(_ context.Context, u *domain.User, _ *int64) error {
	r.users[u.ID] = u
	return nil
}
func (r *fakeUserRepo) UpsertPrimaryEmail(context.Context, uuid.UUID, uuid.UUID, string) error {
	return nil
}
func (r *fakeUserRepo) SoftDelete(_ context.Context, _, userID uuid.UUID) error {
	u, ok := r.users[userID]
	if !ok {
		return domain.NewError(domain.ErrUserNotFound, "not found")
	}
	u.Status = domain.UserStatusDeleted
	return nil
}
func (r *fakeUserRepo) TouchLastIdpSync(context.Context, uuid.UUID, uuid.UUID, time.Time) error {
	return nil
}
func (r *fakeUserRepo) ListSignatureErasurePending(context.Context, int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *fakeUserRepo) ClearSignatureErasurePending(context.Context, uuid.UUID, uuid.UUID) error {
	return nil
}
func (r *fakeUserRepo) CountSignatureErasurePending(context.Context) (int64, error) { return 0, nil }
func (r *fakeUserRepo) CountSignatureErasurePendingStale(context.Context, time.Duration) (int64, error) {
	return 0, nil
}

// fakeTenantUserLister satisfies port.TenantUserLister.
type fakeTenantUserLister struct {
	ids []uuid.UUID
	err error
}

func (f *fakeTenantUserLister) ListActiveUserIDs(context.Context, uuid.UUID) ([]uuid.UUID, error) {
	return f.ids, f.err
}

func newTestProvSvc(repo *fakeUserRepo, lister port.TenantUserLister) *service.ProvisioningService {
	svc := service.NewProvisioningService(
		repo, nil, nil,
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{},
	)
	if lister != nil {
		svc = svc.WithTenantScrubbing(lister)
	}
	return svc
}

func newUser(tenantID, userID uuid.UUID) *domain.User {
	return &domain.User{
		ID: userID, TenantID: tenantID,
		DisplayName: "Test User", Status: domain.UserStatusActive,
		Source: domain.UserSourceLocal, RecordVersion: 1,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
}

// ── tests ─────────────────────────────────────────────────────────────────

func TestHandleTenantOffboarded_InvalidTenantID_AcksWithoutError(t *testing.T) {
	env := events.Envelope[json.RawMessage]{ID: uuid.New().String(), Type: tenantOffboardedEventType, TenantID: "not-a-uuid"}
	scrubber := newTestProvSvc(newFakeUserRepo(), &fakeTenantUserLister{})

	err := handleTenantOffboarded(context.Background(), env, testLogger{}, scrubber)

	require.NoError(t, err, "a malformed tenant_id can never be fixed by redelivery — must ack, not retry")
}

func TestHandleTenantOffboarded_MissingTenantID_AcksWithoutError(t *testing.T) {
	env := events.Envelope[json.RawMessage]{ID: uuid.New().String(), Type: tenantOffboardedEventType, TenantID: ""}
	scrubber := newTestProvSvc(newFakeUserRepo(), &fakeTenantUserLister{})

	err := handleTenantOffboarded(context.Background(), env, testLogger{}, scrubber)

	require.NoError(t, err)
}

func TestHandleTenantOffboarded_ScrubSucceeds_ReturnsNil(t *testing.T) {
	tenantID := uuid.New()
	repo := newFakeUserRepo()
	var ids []uuid.UUID
	for i := 0; i < 3; i++ {
		u := newUser(tenantID, uuid.New())
		repo.users[u.ID] = u
		ids = append(ids, u.ID)
	}
	scrubber := newTestProvSvc(repo, &fakeTenantUserLister{ids: ids})
	env := events.Envelope[json.RawMessage]{ID: uuid.New().String(), Type: tenantOffboardedEventType, TenantID: tenantID.String()}

	err := handleTenantOffboarded(context.Background(), env, testLogger{}, scrubber)

	require.NoError(t, err)
	for _, id := range ids {
		assert.Equal(t, domain.UserStatusDeleted, repo.users[id].Status)
	}
}

func TestHandleTenantOffboarded_ScrubFails_ReturnsError(t *testing.T) {
	tenantID := uuid.New()
	listErr := errors.New("db unreachable")
	scrubber := newTestProvSvc(newFakeUserRepo(), &fakeTenantUserLister{err: listErr})
	env := events.Envelope[json.RawMessage]{ID: uuid.New().String(), Type: tenantOffboardedEventType, TenantID: tenantID.String()}

	err := handleTenantOffboarded(context.Background(), env, testLogger{}, scrubber)

	require.Error(t, err, "a failed scrub must leave the message on the queue for retry")
	assert.ErrorIs(t, err, listErr)
}
