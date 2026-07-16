package fixtures

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// StrPtr returns a pointer to the given string value. Convenience helper for
// constructing domain.User literals in tests (Email is *string).
func StrPtr(s string) *string { return &s }

// NewUser returns a minimal active user for testing.
func NewUser(tenantID, userID uuid.UUID) *domain.User {
	now := time.Now().UTC()
	return &domain.User{
		ID:            userID,
		TenantID:      tenantID,
		Email:         StrPtr("test+" + userID.String()[:8] + "@example.com"),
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

func (r *FakeAvailabilityRepo) ResetExpiredOOO(_ context.Context) ([]*domain.Availability, error) {
	return nil, nil
}

// ResetExpiredOOOAtomic mirrors the production repository's per-row transactional
// sweep. The fake has no real transactions; the tx argument passed to enqueueFn
// is nil, which is enough for services under test that only need the *Availability
// pointer. Tests that need to exercise the enqueue path can set r.Expired
// (a list to return) and provide an enqueueFn that inspects the callback args.
func (r *FakeAvailabilityRepo) ResetExpiredOOOAtomic(
	ctx context.Context,
	enqueueFn func(ctx context.Context, tx pgx.Tx, avail *domain.Availability) error,
) (int, error) {
	// The fake has no expired-row store; return 0. Concrete tests that need
	// non-empty behaviour can wrap this fake or extend it.
	return 0, nil
}

// ClearInboundDelegates clears any delegate pointer in the fake's in-memory
// store that points at targetUserID within tenantID, and returns the list of
// affected user IDs. Used by tests that exercise the GDPR / disable delegate
// sweep — most tests can rely on this stub returning nil, nil.
func (r *FakeAvailabilityRepo) ClearInboundDelegates(_ context.Context, tenantID, targetUserID uuid.UUID) ([]uuid.UUID, error) {
	var affected []uuid.UUID
	for uid, a := range r.Avails {
		if a.TenantID != tenantID || a.DelegateID == nil || *a.DelegateID != targetUserID {
			continue
		}
		a.DelegateID = nil
		affected = append(affected, uid)
	}
	return affected, nil
}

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

// FakeTxRunner simulates a transaction boundary. When Publisher is set it is
// injected into the transaction context so services can call
// port.EventPublisherFromContext — enabling unit tests to verify event publishing.
type FakeTxRunner struct {
	Publisher *MockContextEventPublisher
}

func (f *FakeTxRunner) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	if f.Publisher != nil {
		ctx = port.WithEventPublisher(ctx, f.Publisher)
	}
	return fn(ctx)
}

// ── Mock ContextEventPublisher ────────────────────────────────────────────────

// MockContextEventPublisher captures domain events published inside RunInTx.
// Inject it via FakeTxRunner.Publisher to verify event publishing in unit tests:
//
//	pub := fixtures.NewMockContextEventPublisher()
//	svc := service.NewUserService(repo, ..., &fixtures.FakeTxRunner{Publisher: pub})
//	// after svc.UpdateUser(...)
//	assert.Len(t, pub.Events(), 1)
type MockContextEventPublisher struct {
	mu     sync.Mutex
	events []*domain.DomainEvent
}

func NewMockContextEventPublisher() *MockContextEventPublisher {
	return &MockContextEventPublisher{}
}

func (m *MockContextEventPublisher) EnqueueCtx(_ context.Context, event *domain.DomainEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, event)
	return nil
}

// Events returns a snapshot of all captured events. Safe for concurrent use.
func (m *MockContextEventPublisher) Events() []*domain.DomainEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*domain.DomainEvent, len(m.events))
	copy(out, m.events)
	return out
}

// Reset clears all captured events.
func (m *MockContextEventPublisher) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = m.events[:0]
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

func (c *MockCache) SetNX(_ context.Context, key string, value []byte, _ time.Duration) (bool, error) {
	if _, exists := c.store[key]; exists {
		return false, nil
	}
	c.store[key] = value
	return true, nil
}

func (c *MockCache) Delete(_ context.Context, keys ...string) error {
	for _, k := range keys {
		delete(c.store, k)
	}
	return nil
}

func (c *MockCache) Health(_ context.Context) error { return nil }

func (c *MockCache) UserKey(tenantID, userID uuid.UUID) string {
	return "up:user:" + tenantID.String() + ":" + userID.String()
}

func (c *MockCache) LLMContextKey(tenantID, userID uuid.UUID) string {
	return "up:llmctx:" + tenantID.String() + ":" + userID.String()
}

func (c *MockCache) LLMPrefsKey(tenantID, userID uuid.UUID) string {
	return "up:llmprefs:" + tenantID.String() + ":" + userID.String()
}

func (c *MockCache) SignatureKey(tenantID, userID uuid.UUID) string {
	return "up:sig:" + tenantID.String() + ":" + userID.String()
}

func (c *MockCache) NotifPrefsKey(tenantID, userID uuid.UUID) string {
	return "up:notif:" + tenantID.String() + ":" + userID.String()
}

func (c *MockCache) PresignRateLimitKey(tenantID, userID uuid.UUID) string {
	return "up:rl:sig:" + tenantID.String() + ":" + userID.String()
}

func (c *MockCache) RateLimitIncr(_ context.Context, key string, window time.Duration) (int64, time.Time, error) {
	var count int64
	if v, ok := c.store[key]; ok {
		count, _ = strconv.ParseInt(string(v), 10, 64)
	}
	count++
	c.store[key] = []byte(strconv.FormatInt(count, 10))
	return count, time.Now().Add(window), nil
}

// ── Failing Mock Cache ────────────────────────────────────────────────────────

// FailingMockCache wraps MockCache but returns a caller-supplied error on Delete
// or Set so tests can exercise the slog.Warn / non-fatal cache-failure branches
// in service methods without requiring a real Valkey connection.
type FailingMockCache struct {
	*MockCache
	DeleteErr error
	SetErr    error
}

func NewFailingOnDeleteMockCache(err error) *FailingMockCache {
	return &FailingMockCache{MockCache: NewMockCache(), DeleteErr: err}
}

func NewFailingOnSetMockCache(err error) *FailingMockCache {
	return &FailingMockCache{MockCache: NewMockCache(), SetErr: err}
}

func (c *FailingMockCache) Delete(ctx context.Context, keys ...string) error {
	if c.DeleteErr != nil {
		return c.DeleteErr
	}
	return c.MockCache.Delete(ctx, keys...)
}

func (c *FailingMockCache) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if c.SetErr != nil {
		return c.SetErr
	}
	return c.MockCache.Set(ctx, key, value, ttl)
}

func (c *FailingMockCache) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	if c.SetErr != nil {
		return false, c.SetErr
	}
	return c.MockCache.SetNX(ctx, key, value, ttl)
}
