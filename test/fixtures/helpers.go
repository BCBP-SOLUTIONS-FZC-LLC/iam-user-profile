package fixtures

import (
	"context"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/google/uuid"
)

// NewUser returns a minimal active user for testing.
func NewUser(tenantID, userID uuid.UUID) *domain.User {
	now := time.Now().UTC()
	return &domain.User{
		ID:            userID,
		TenantID:      tenantID,
		Email:         "test+" + userID.String()[:8] + "@example.com",
		Username:      "testuser",
		DisplayName:   "Test User",
		JobTitle:      "Engineer",
		Timezone:      "UTC",
		Locale:        "en-US",
		Credentials:   map[string]string{},
		Status:        domain.UserStatusActive,
		RecordVersion: 1,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
}

// NewRequestContext returns a request context for the given user and tenant.
func NewRequestContext(tenantID, userID uuid.UUID, roles ...string) *requestctx.RequestContext {
	return &requestctx.RequestContext{
		UserID:   userID,
		TenantID: tenantID,
		Roles:    roles,
	}
}

// CtxWithRC returns a context carrying rc.
func CtxWithRC(t *testing.T, tenantID, userID uuid.UUID, roles ...string) context.Context {
	t.Helper()
	rc := NewRequestContext(tenantID, userID, roles...)
	return requestctx.WithContext(context.Background(), rc)
}

// MustParseUUID parses a UUID string or panics in tests.
func MustParseUUID(s string) uuid.UUID {
	id, err := uuid.Parse(s)
	if err != nil {
		panic("invalid UUID in fixture: " + s)
	}
	return id
}

// ── Fake AvailabilityRepository ──────────────────────────────────────────────

type FakeAvailabilityRepo struct {
	Avails map[uuid.UUID]*domain.Availability
}

func NewFakeAvailabilityRepo() *FakeAvailabilityRepo {
	return &FakeAvailabilityRepo{Avails: make(map[uuid.UUID]*domain.Availability)}
}

func (r *FakeAvailabilityRepo) FindByUserID(_ context.Context, tenantID, userID uuid.UUID) (*domain.Availability, error) {
	if a, ok := r.Avails[userID]; ok {
		return a, nil
	}
	return &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityAvailable}, nil
}

func (r *FakeAvailabilityRepo) Upsert(_ context.Context, a *domain.Availability, expectedVersion *int64) error {
	if expectedVersion != nil {
		if existing, ok := r.Avails[a.UserID]; ok && existing.RecordVersion != *expectedVersion {
			return domain.NewError(domain.ErrVersionConflict, "version mismatch")
		}
	}
	r.Avails[a.UserID] = a
	return nil
}

func (r *FakeAvailabilityRepo) ResetExpiredOOO(_ context.Context) (int64, error) { return 0, nil }

// ── Fake PreferencesRepository ────────────────────────────────────────────────

type FakePreferencesRepo struct {
	LLMPrefs   map[uuid.UUID]*domain.LLMPreferences
	NotifPrefs map[uuid.UUID][]*domain.NotificationPreference
}

func NewFakePreferencesRepo() *FakePreferencesRepo {
	return &FakePreferencesRepo{
		LLMPrefs:   make(map[uuid.UUID]*domain.LLMPreferences),
		NotifPrefs: make(map[uuid.UUID][]*domain.NotificationPreference),
	}
}

func (r *FakePreferencesRepo) FindLLMPrefs(_ context.Context, tenantID, userID uuid.UUID) (*domain.LLMPreferences, error) {
	if p, ok := r.LLMPrefs[userID]; ok {
		return p, nil
	}
	return &domain.LLMPreferences{UserID: userID, TenantID: tenantID}, nil
}

func (r *FakePreferencesRepo) UpsertLLMPrefs(_ context.Context, p *domain.LLMPreferences, expectedVersion *int64) error {
	if expectedVersion != nil {
		if existing, ok := r.LLMPrefs[p.UserID]; ok && existing.RecordVersion != *expectedVersion {
			return domain.NewError(domain.ErrVersionConflict, "version mismatch")
		}
	}
	r.LLMPrefs[p.UserID] = p
	return nil
}

func (r *FakePreferencesRepo) FindNotifPrefs(_ context.Context, _, userID uuid.UUID) ([]*domain.NotificationPreference, error) {
	return r.NotifPrefs[userID], nil
}

func (r *FakePreferencesRepo) ReplaceNotifPrefs(_ context.Context, _, userID uuid.UUID, prefs []*domain.NotificationPreference) error {
	r.NotifPrefs[userID] = prefs
	return nil
}

// ── Fake TxRunner ─────────────────────────────────────────────────────────────

type FakeTxRunner struct{}

func (f *FakeTxRunner) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

// ── Mock EventPublisher ───────────────────────────────────────────────────────

type MockEventPublisher struct {
	Events []*domain.DomainEvent
}

func (m *MockEventPublisher) Enqueue(_ context.Context, _ interface{}, event *domain.DomainEvent) error {
	m.Events = append(m.Events, event)
	return nil
}

// ── Mock Cache ───────────────────────────────────────────────────────────────

type MockCache struct {
	store map[string][]byte
}

func NewMockCache() *MockCache {
	return &MockCache{store: make(map[string][]byte)}
}

func (c *MockCache) Get(_ context.Context, key string) ([]byte, error) {
	return c.store[key], nil
}

func (c *MockCache) MGet(_ context.Context, keys []string) ([][]byte, error) {
	out := make([][]byte, len(keys))
	for i, k := range keys {
		out[i] = c.store[k]
	}
	return out, nil
}

func (c *MockCache) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	c.store[key] = value
	return nil
}

func (c *MockCache) Delete(_ context.Context, keys ...string) error {
	for _, k := range keys {
		delete(c.store, k)
	}
	return nil
}

func (c *MockCache) UserKey(tenantID, userID uuid.UUID) string {
	return "up:user:" + tenantID.String() + ":" + userID.String()
}

func (c *MockCache) LLMContextKey(tenantID, userID uuid.UUID) string {
	return "up:llmctx:" + tenantID.String() + ":" + userID.String()
}

func (c *MockCache) SignatureKey(tenantID, userID uuid.UUID) string {
	return "up:sig:" + tenantID.String() + ":" + userID.String()
}

func (c *MockCache) NotifPrefsKey(tenantID, userID uuid.UUID) string {
	return "up:notif:" + tenantID.String() + ":" + userID.String()
}
