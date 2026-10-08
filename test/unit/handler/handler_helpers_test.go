// Package handler_test — shared types, helpers, and setup for all handler tests.
// Every non-Test* declaration used across multiple test files lives here.
package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/google/uuid"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
)

// init sets test mode and registers custom validators once for the whole package.
func init() {
	gin.SetMode(gin.TestMode)
	inboundhttp.RegisterValidators()
}

// TestMain changes the working directory to the repo root before any test runs.
// AsyncAPIHandler calls os.ReadFile("api/asyncapi.yaml") with a path relative
// to the process working directory. Go sets that to the package directory
// (test/unit/handler/) which does not contain the api/ tree, so we walk up to
// the nearest ancestor that owns a go.mod.
//
// It also initialises Prometheus metrics so that handler branches guarded by
// "if metrics.X != nil { X.Inc() }" are reachable without nil-pointer panics.
func TestMain(m *testing.M) {
	// Initialise metrics so the metrics.X != nil guards in handlers are covered,
	// with the one gincommon identity this test binary uses.
	fixtures.InitMetrics()

	repoRoot := findRepoRoot()
	if repoRoot != "" {
		_ = os.Chdir(repoRoot)
	}

	// Pre-warm go-playground/validator's internal struct cache for all request
	// types used in handler tests. The validator lazily populates a sync.Map-based
	// cache on first use; if multiple parallel tests trigger first use concurrently
	// for the same struct type, a data race occurs in the library's map write.
	// Warming the cache here (single-threaded, before m.Run()) makes all subsequent
	// concurrent reads safe.
	warmValidatorCache()

	os.Exit(m.Run())
}

// warmValidatorCache validates a zero-value of every request struct and every
// nested struct used in handler tests. The validator lazily builds a per-struct
// tag cache on first use; concurrent first-access from parallel tests causes a
// data race in go-playground/validator's internal sync.Map writes.
// Calling this once (single-threaded) in TestMain makes all subsequent concurrent
// reads safe.
func warmValidatorCache() {
	v := binding.Validator
	// Top-level request structs
	_ = v.ValidateStruct(inboundhttp.PutAvailabilityRequest{})
	_ = v.ValidateStruct(inboundhttp.PatchUserRequest{})
	_ = v.ValidateStruct(inboundhttp.PutLLMPrefsRequest{})
	_ = v.ValidateStruct(inboundhttp.PresignRequest{})
	_ = v.ValidateStruct(inboundhttp.ConfirmSignatureRequest{})
	_ = v.ValidateStruct(inboundhttp.BatchRequest{})
	_ = v.ValidateStruct(inboundhttp.ProvisionRequest{})
	_ = v.ValidateStruct(inboundhttp.PatchIdentityRequest{})
	// PutNotifPrefsRequest uses dive → also warm NotifPrefItem nested struct
	_ = v.ValidateStruct(inboundhttp.PutNotifPrefsRequest{
		Preferences: []inboundhttp.NotifPrefItem{{}},
	})
	_ = v.ValidateStruct(inboundhttp.NotifPrefItem{})
}

// findRepoRoot walks upward from the current directory until it finds go.mod.
func findRepoRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "" // reached filesystem root without finding go.mod
		}
		dir = parent
	}
}

// ── nopLogger ─────────────────────────────────────────────────────────────────

type nopLogger struct{}

func (nopLogger) Debug(msg string, fields map[string]any) {}
func (nopLogger) Info(msg string, fields map[string]any)  {}
func (nopLogger) Warn(msg string, fields map[string]any)  {}
func (nopLogger) Error(msg string, fields map[string]any) {}

// ── fakeUserRepo ──────────────────────────────────────────────────────────────

type fakeUserRepo struct {
	users   map[uuid.UUID]*domain.User
	findErr error
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
}

func (r *fakeUserRepo) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	if r.findErr != nil {
		return nil, r.findErr
	}
	if u, ok := r.users[userID]; ok {
		return u, nil
	}
	return nil, domain.NewError(domain.ErrUserNotFound, "not found")
}

func (r *fakeUserRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, ids []uuid.UUID) ([]*domain.User, error) {
	if r.findErr != nil {
		return nil, r.findErr
	}
	out := make([]*domain.User, 0, len(ids))
	for _, id := range ids {
		if u, ok := r.users[id]; ok {
			out = append(out, u)
		}
	}
	return out, nil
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
	delete(r.users, userID)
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

// ── alwaysErrUserRepo always returns the configured error ─────────────────────

type alwaysErrUserRepo struct {
	err    error
	users  map[uuid.UUID]*domain.User
	upsert error
}

func newAlwaysErrRepo(err error) *alwaysErrUserRepo {
	return &alwaysErrUserRepo{err: err, users: make(map[uuid.UUID]*domain.User)}
}

func (r *alwaysErrUserRepo) FindByID(_ context.Context, _, _ uuid.UUID) (*domain.User, error) {
	return nil, r.err
}
func (r *alwaysErrUserRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, r.err
}
func (r *alwaysErrUserRepo) Upsert(_ context.Context, u *domain.User) error {
	if r.upsert != nil {
		return r.upsert
	}
	r.users[u.ID] = u
	return nil
}
func (r *alwaysErrUserRepo) Update(_ context.Context, _ *domain.User, _ *int64) error {
	return r.err
}
func (r *alwaysErrUserRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return r.err
}
func (r *alwaysErrUserRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error {
	return r.err
}
func (r *alwaysErrUserRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *alwaysErrUserRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *alwaysErrUserRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *alwaysErrUserRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *alwaysErrUserRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

// ── oneErrUserRepo succeeds for FindByID but fails for Update ─────────────────

type oneErrUserRepo struct {
	users     map[uuid.UUID]*domain.User
	updateErr error
}

func newOneErrUserRepo(updateErr error) *oneErrUserRepo {
	return &oneErrUserRepo{users: make(map[uuid.UUID]*domain.User), updateErr: updateErr}
}

func (r *oneErrUserRepo) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	if u, ok := r.users[userID]; ok {
		return u, nil
	}
	return nil, domain.NewError(domain.ErrUserNotFound, "not found")
}
func (r *oneErrUserRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, ids []uuid.UUID) ([]*domain.User, error) {
	var out []*domain.User
	for _, id := range ids {
		if u, ok := r.users[id]; ok {
			out = append(out, u)
		}
	}
	return out, nil
}
func (r *oneErrUserRepo) Upsert(_ context.Context, u *domain.User) error {
	r.users[u.ID] = u
	return nil
}
func (r *oneErrUserRepo) Update(_ context.Context, _ *domain.User, _ *int64) error {
	return r.updateErr
}
func (r *oneErrUserRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *oneErrUserRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error { return nil }
func (r *oneErrUserRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *oneErrUserRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *oneErrUserRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *oneErrUserRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *oneErrUserRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

// ── alwaysErrProvRepo returns the same error for every call ───────────────────

type alwaysErrProvRepo struct {
	err error
}

func (r *alwaysErrProvRepo) FindByID(_ context.Context, _, _ uuid.UUID) (*domain.User, error) {
	return nil, r.err
}
func (r *alwaysErrProvRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, r.err
}
func (r *alwaysErrProvRepo) Upsert(_ context.Context, _ *domain.User) error           { return r.err }
func (r *alwaysErrProvRepo) Update(_ context.Context, _ *domain.User, _ *int64) error { return r.err }
func (r *alwaysErrProvRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return r.err
}
func (r *alwaysErrProvRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error { return r.err }
func (r *alwaysErrProvRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *alwaysErrProvRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *alwaysErrProvRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *alwaysErrProvRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *alwaysErrProvRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

// ── upsertConflictRepo wraps fakeUserRepo and returns ErrVersionConflict on Upsert ──

type upsertConflictRepo struct{ base *fakeUserRepo }

func (r *upsertConflictRepo) FindByID(ctx context.Context, t, u uuid.UUID) (*domain.User, error) {
	return r.base.FindByID(ctx, t, u)
}
func (r *upsertConflictRepo) FindManyByIDs(ctx context.Context, t uuid.UUID, ids []uuid.UUID) ([]*domain.User, error) {
	return r.base.FindManyByIDs(ctx, t, ids)
}
func (r *upsertConflictRepo) Upsert(_ context.Context, _ *domain.User) error {
	return domain.NewError(domain.ErrVersionConflict, "concurrent write")
}
func (r *upsertConflictRepo) Update(ctx context.Context, u *domain.User, v *int64) error {
	return r.base.Update(ctx, u, v)
}
func (r *upsertConflictRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *upsertConflictRepo) SoftDelete(ctx context.Context, t, u uuid.UUID) error {
	return r.base.SoftDelete(ctx, t, u)
}
func (r *upsertConflictRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *upsertConflictRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *upsertConflictRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *upsertConflictRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *upsertConflictRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

// ── spyUserRepo records UpsertPrimaryEmail calls ─────────────────────────────

type spyUserRepo struct {
	base              *fakeUserRepo
	upsertEmailCalled bool
	lastEmailUpserted string
}

func (r *spyUserRepo) FindByID(ctx context.Context, t, u uuid.UUID) (*domain.User, error) {
	return r.base.FindByID(ctx, t, u)
}
func (r *spyUserRepo) FindManyByIDs(ctx context.Context, t uuid.UUID, ids []uuid.UUID) ([]*domain.User, error) {
	return r.base.FindManyByIDs(ctx, t, ids)
}
func (r *spyUserRepo) Upsert(ctx context.Context, u *domain.User) error {
	return r.base.Upsert(ctx, u)
}
func (r *spyUserRepo) Update(ctx context.Context, u *domain.User, v *int64) error {
	return r.base.Update(ctx, u, v)
}
func (r *spyUserRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, email string) error {
	r.upsertEmailCalled = true
	r.lastEmailUpserted = email
	return nil
}
func (r *spyUserRepo) SoftDelete(ctx context.Context, t, u uuid.UUID) error {
	return r.base.SoftDelete(ctx, t, u)
}
func (r *spyUserRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *spyUserRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *spyUserRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *spyUserRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *spyUserRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

// ── duplicateEmailRepo returns ErrVersionConflict on UpsertPrimaryEmail ───────

type duplicateEmailRepo struct{ base *fakeUserRepo }

func (r *duplicateEmailRepo) FindByID(ctx context.Context, t, u uuid.UUID) (*domain.User, error) {
	return r.base.FindByID(ctx, t, u)
}
func (r *duplicateEmailRepo) FindManyByIDs(ctx context.Context, t uuid.UUID, ids []uuid.UUID) ([]*domain.User, error) {
	return r.base.FindManyByIDs(ctx, t, ids)
}
func (r *duplicateEmailRepo) Upsert(ctx context.Context, u *domain.User) error {
	return r.base.Upsert(ctx, u)
}
func (r *duplicateEmailRepo) Update(ctx context.Context, u *domain.User, v *int64) error {
	return r.base.Update(ctx, u, v)
}
func (r *duplicateEmailRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	// What UserRepository.UpsertPrimaryEmail returns on a unique violation.
	return domain.NewError(domain.ErrUserAlreadyExists, "duplicate email in same tenant")
}
func (r *duplicateEmailRepo) SoftDelete(ctx context.Context, t, u uuid.UUID) error {
	return r.base.SoftDelete(ctx, t, u)
}
func (r *duplicateEmailRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *duplicateEmailRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *duplicateEmailRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *duplicateEmailRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *duplicateEmailRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

// ── piiCheckRepo records SoftDelete calls ─────────────────────────────────────

type piiCheckRepo struct {
	base             *fakeUserRepo
	softDeleteCalled bool
	deletedUserID    uuid.UUID
}

func (r *piiCheckRepo) FindByID(ctx context.Context, t, u uuid.UUID) (*domain.User, error) {
	return r.base.FindByID(ctx, t, u)
}
func (r *piiCheckRepo) FindManyByIDs(ctx context.Context, t uuid.UUID, ids []uuid.UUID) ([]*domain.User, error) {
	return r.base.FindManyByIDs(ctx, t, ids)
}
func (r *piiCheckRepo) Upsert(ctx context.Context, u *domain.User) error {
	return r.base.Upsert(ctx, u)
}
func (r *piiCheckRepo) Update(ctx context.Context, u *domain.User, v *int64) error {
	return r.base.Update(ctx, u, v)
}
func (r *piiCheckRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *piiCheckRepo) SoftDelete(_ context.Context, _, userID uuid.UUID) error {
	r.softDeleteCalled = true
	r.deletedUserID = userID
	return nil
}
func (r *piiCheckRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *piiCheckRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *piiCheckRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *piiCheckRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *piiCheckRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

// ── errFindAvailRepo returns error on FindByUserID ────────────────────────────

type errFindAvailRepo struct {
	err error
}

func (r *errFindAvailRepo) FindByUserID(_ context.Context, _, _ uuid.UUID) (*domain.Availability, error) {
	return nil, r.err
}
func (r *errFindAvailRepo) Upsert(_ context.Context, _ *domain.Availability, _ *int64) error {
	return nil
}
func (r *errFindAvailRepo) ResetExpiredOOO(_ context.Context) ([]*domain.Availability, error) {
	return nil, nil
}
func (r *errFindAvailRepo) ResetExpiredOOOAtomic(_ context.Context, _ func(context.Context, *domain.Availability) error) (int, error) {
	return 0, nil
}
func (r *errFindAvailRepo) ClearInboundDelegates(_ context.Context, _, _ uuid.UUID) ([]*domain.Availability, error) {
	return nil, nil
}

// ── failingAvailRepo returns errors on Upsert ─────────────────────────────────

type failingAvailRepo struct {
	err error
}

func (r *failingAvailRepo) FindByUserID(_ context.Context, tenantID, userID uuid.UUID) (*domain.Availability, error) {
	return &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityAvailable}, nil
}
func (r *failingAvailRepo) Upsert(_ context.Context, _ *domain.Availability, _ *int64) error {
	return r.err
}
func (r *failingAvailRepo) ResetExpiredOOO(_ context.Context) ([]*domain.Availability, error) {
	return nil, nil
}
func (r *failingAvailRepo) ResetExpiredOOOAtomic(_ context.Context, _ func(context.Context, *domain.Availability) error) (int, error) {
	return 0, nil
}
func (r *failingAvailRepo) ClearInboundDelegates(_ context.Context, _, _ uuid.UUID) ([]*domain.Availability, error) {
	return nil, nil
}

// ── errNotifPrefsRepo returns errors on all calls ─────────────────────────────

type errNotifPrefsRepo struct {
	err error
}

func (r *errNotifPrefsRepo) FindLLMPrefs(_ context.Context, _, _ uuid.UUID) (*domain.LLMPreferences, error) {
	return nil, r.err
}
func (r *errNotifPrefsRepo) UpsertLLMPrefs(_ context.Context, _ *domain.LLMPreferences, _ *int64) error {
	return r.err
}
func (r *errNotifPrefsRepo) FindNotifPrefs(_ context.Context, _, _ uuid.UUID) ([]*domain.NotificationPreference, error) {
	return nil, r.err
}
func (r *errNotifPrefsRepo) ReplaceNotifPrefs(_ context.Context, _, _ uuid.UUID, _ []*domain.NotificationPreference) error {
	return r.err
}

// ── errUpsertLLMPrefsRepo fails on UpsertLLMPrefs ────────────────────────────

type errUpsertLLMPrefsRepo struct {
	*fixtures.FakePreferencesRepo
	err error
}

func (r *errUpsertLLMPrefsRepo) UpsertLLMPrefs(_ context.Context, _ *domain.LLMPreferences, _ *int64) error {
	return r.err
}

// ── errFindNotifPrefsRepo fails on FindNotifPrefs ─────────────────────────────

type errFindNotifPrefsRepo struct {
	*fixtures.FakePreferencesRepo
	err error
}

func (r *errFindNotifPrefsRepo) FindNotifPrefs(_ context.Context, _, _ uuid.UUID) ([]*domain.NotificationPreference, error) {
	return nil, r.err
}

// ── errNotifFindRepo fails on FindNotifPrefs ──────────────────────────────────

type errNotifFindRepo struct {
	*fixtures.FakePreferencesRepo
	err error
}

func (r *errNotifFindRepo) FindNotifPrefs(_ context.Context, _, _ uuid.UUID) ([]*domain.NotificationPreference, error) {
	return nil, r.err
}

// ── errReplaceNotifRepo fails on ReplaceNotifPrefs ────────────────────────────

type errReplaceNotifRepo struct {
	*fixtures.FakePreferencesRepo
	err error
}

func (r *errReplaceNotifRepo) ReplaceNotifPrefs(_ context.Context, _, _ uuid.UUID, _ []*domain.NotificationPreference) error {
	return r.err
}

// ── errLLMFindRepo fails on FindLLMPrefs ──────────────────────────────────────

type errLLMFindRepo struct {
	*fixtures.FakePreferencesRepo
	err error
}

func (r *errLLMFindRepo) FindLLMPrefs(_ context.Context, _, _ uuid.UUID) (*domain.LLMPreferences, error) {
	return nil, r.err
}

// ── oneErrSignatureRepo ───────────────────────────────────────────────────────

type oneErrSignatureRepo struct {
	users map[uuid.UUID]*domain.User
}

func newOneErrSignatureRepo() *oneErrSignatureRepo {
	return &oneErrSignatureRepo{users: make(map[uuid.UUID]*domain.User)}
}
func (r *oneErrSignatureRepo) FindByID(_ context.Context, _, userID uuid.UUID) (*domain.User, error) {
	if u, ok := r.users[userID]; ok {
		return u, nil
	}
	return nil, domain.NewError(domain.ErrUserNotFound, "not found")
}
func (r *oneErrSignatureRepo) FindManyByIDs(_ context.Context, _ uuid.UUID, _ []uuid.UUID) ([]*domain.User, error) {
	return nil, nil
}
func (r *oneErrSignatureRepo) Upsert(_ context.Context, u *domain.User) error {
	r.users[u.ID] = u
	return nil
}
func (r *oneErrSignatureRepo) Update(_ context.Context, _ *domain.User, expectedVersion *int64) error {
	if expectedVersion == nil {
		return nil // ClearSignature (no expected version) succeeds
	}
	return domain.NewError(domain.ErrVersionConflict, "conflict") // GetUserForSignatureUpdate update fails
}
func (r *oneErrSignatureRepo) UpsertPrimaryEmail(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *oneErrSignatureRepo) SoftDelete(_ context.Context, _, _ uuid.UUID) error { return nil }
func (r *oneErrSignatureRepo) TouchLastIdpSync(_ context.Context, _, _ uuid.UUID, _ time.Time) error {
	return nil
}
func (r *oneErrSignatureRepo) ListSignatureErasurePending(_ context.Context, _ int) ([]port.PendingErasure, error) {
	return nil, nil
}
func (r *oneErrSignatureRepo) ClearSignatureErasurePending(_ context.Context, _, _ uuid.UUID, _ string) error {
	return nil
}
func (r *oneErrSignatureRepo) CountSignatureErasurePending(_ context.Context) (int64, error) {
	return 0, nil
}

func (r *oneErrSignatureRepo) CountSignatureErasurePendingStale(_ context.Context, _ time.Duration) (int64, error) {
	return 0, nil
}

// ── mockObjectStore ───────────────────────────────────────────────────────────

// mockObjectStore satisfies port.ObjectStore for signature handler tests.
type mockObjectStore struct {
	presignResult   *port.PresignResult
	presignErr      error
	presignGetURL   string
	presignGetErr   error
	deleteErr       error
	computeHash     string
	computeVersion  string
	computeErr      error
	lastPresignGetV string // records the versionID PresignGet was called with, for pinning assertions
}

func (m *mockObjectStore) PresignPut(_ context.Context, _, _ uuid.UUID, _ string, _ int64) (*port.PresignResult, error) {
	return m.presignResult, m.presignErr
}

func (m *mockObjectStore) PresignGet(_ context.Context, _, versionID string) (string, error) {
	m.lastPresignGetV = versionID
	return m.presignGetURL, m.presignGetErr
}

func (m *mockObjectStore) Delete(_ context.Context, _ string) error            { return m.deleteErr }
func (m *mockObjectStore) DeleteAllVersions(_ context.Context, _ string) error { return m.deleteErr }

func (m *mockObjectStore) ComputeHash(_ context.Context, _ string) (string, string, error) {
	return m.computeHash, m.computeVersion, m.computeErr
}

// ── firstMissCache ────────────────────────────────────────────────────────────

type firstMissCache struct {
	*fixtures.MockCache
	getCallCount map[string]int
	secondHit    map[string][]byte
}

func newFirstMissCache(responseKey string, responseVal []byte) *firstMissCache {
	c := &firstMissCache{
		MockCache:    fixtures.NewMockCache(),
		getCallCount: make(map[string]int),
		secondHit:    make(map[string][]byte),
	}
	c.secondHit[responseKey] = responseVal
	return c
}

func (c *firstMissCache) Get(ctx context.Context, key string) ([]byte, error) {
	c.getCallCount[key]++
	if c.getCallCount[key] > 1 {
		if v, ok := c.secondHit[key]; ok {
			return v, nil
		}
	}
	return c.MockCache.Get(ctx, key)
}

func (c *firstMissCache) Set(ctx context.Context, key string, val []byte, ttl time.Duration) error {
	return c.MockCache.Set(ctx, key, val, ttl)
}

func (c *firstMissCache) SetNX(ctx context.Context, key string, val []byte, ttl time.Duration) (bool, error) {
	return c.MockCache.SetNX(ctx, key, val, ttl)
}

func (c *firstMissCache) Delete(ctx context.Context, keys ...string) error {
	return c.MockCache.Delete(ctx, keys...)
}

// ── service factory helpers ───────────────────────────────────────────────────

func newTestUserSvc(userRepo *fakeUserRepo) *service.UserService {
	return service.NewUserService(
		userRepo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(),
		&fixtures.FakeTxRunner{},
	)
}

func newTestAvailSvc(userRepo *fakeUserRepo) *service.AvailabilityService {
	return service.NewAvailabilityService(
		fixtures.NewFakeAvailabilityRepo(),
		userRepo,
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{})
}

func newTestLLMCtxSvc(userRepo *fakeUserRepo) *service.LLMContextService {
	return service.NewLLMContextService(
		userRepo,
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(),
	)
}

// ── router factory helpers ────────────────────────────────────────────────────

// makeRouter returns a test gin engine with the same body-limit middleware
// used in production, plus the supplied handler function on GET /test.
func makeRouter(handler gin.HandlerFunc) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		c.Next()
	})
	r.GET("/test", handler)
	r.POST("/test", handler)
	return r
}

// makeUserRouter wires a UserHandler onto a test router using the provided repo.
func makeUserRouter(userRepo *fakeUserRepo) (*gin.Engine, *inboundhttp.UserHandler) {
	userSvc := newTestUserSvc(userRepo)
	availSvc := newTestAvailSvc(userRepo)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})
	r := gin.New()
	return r, h
}

// makeAvailRouter wires an AvailabilityHandler onto a test router.
func makeAvailRouter(userRepo *fakeUserRepo) (*gin.Engine, *inboundhttp.AvailabilityHandler) {
	availSvc := newTestAvailSvc(userRepo)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})
	r := gin.New()
	return r, h
}

// makeLLMCtxRouter wires an LLMContextHandler onto a test router.
func makeLLMCtxRouter(userRepo *fakeUserRepo) (*gin.Engine, *inboundhttp.LLMContextHandler) {
	llmSvc := newTestLLMCtxSvc(userRepo)
	h := inboundhttp.NewLLMContextHandler(llmSvc, nopLogger{})
	r := gin.New()
	return r, h
}

// makeErrRouter builds a router with a UserHandler wired to an error-returning repo.
//
//nolint:unparam
func makeErrRouter(domainErr error) (*gin.Engine, uuid.UUID, uuid.UUID) {
	tenantID, userID := uuid.New(), uuid.New()
	errRepo := newAlwaysErrRepo(domainErr)

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	userSvc := service.NewUserService(errRepo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, errRepo, cache, nil, txRunner)
	h := inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/users/:id", h.GetUser)
	r.POST("/users/batch", h.BatchGetUsers)
	r.PATCH("/users/:id", h.PatchUser)
	return r, tenantID, userID
}

// ── test harness builders ─────────────────────────────────────────────────────
//nolint:unparam

//nolint:unparam
func newPrefsHandlerTestHarness(t *testing.T) (
	tenantID uuid.UUID,
	userID uuid.UUID,
	userRepo *fakeUserRepo,
	prefsRepo *fixtures.FakePreferencesRepo,
	cache *fixtures.MockCache,
	txRunner *fixtures.FakeTxRunner,
	handler *inboundhttp.PreferencesHandler,
) {
	t.Helper()
	tenantID = uuid.New()
	userID = uuid.New()
	userRepo = newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo = fixtures.NewFakePreferencesRepo()
	cache = fixtures.NewMockCache()
	txRunner = &fixtures.FakeTxRunner{}

	prefsSvc := service.NewPreferencesService(
		prefsRepo,
		cache,
		txRunner,
		func() []string { return []string{"claude-sonnet-4-6"} },
	)
	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner)
	handler = inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})
	return
}

//nolint:unparam
func newInternalHandlerTestHarness(t *testing.T) (
	tenantID uuid.UUID,
	userRepo *fakeUserRepo,
	cache *fixtures.MockCache,
	txRunner *fixtures.FakeTxRunner,
	handler *inboundhttp.InternalHandler,
) {
	t.Helper()
	tenantID = uuid.New()
	userRepo = newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache = fixtures.NewMockCache()
	txRunner = &fixtures.FakeTxRunner{}

	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, nil, txRunner)
	handler = inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})
	return
}

//nolint:unparam
func newSignatureHandlerTestHarness(t *testing.T) (
	tenantID uuid.UUID,
	userID uuid.UUID,
	userRepo *fakeUserRepo,
	store *mockObjectStore,
	cache *fixtures.MockCache,
	handler *inboundhttp.SignatureHandler,
) {
	t.Helper()
	tenantID = uuid.New()
	userID = uuid.New()
	userRepo = newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache = fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner)
	store = &mockObjectStore{}
	handler = inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})
	return
}

// buildProvisionHandler creates a fresh InternalHandler wired to a new
// in-memory repo/cache so each test is completely isolated.
//
//nolint:unparam
func buildProvisionHandler(t *testing.T) (*inboundhttp.InternalHandler, *fixtures.MockCache, *fakeUserRepo) {
	t.Helper()
	userRepo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})
	return h, cache, userRepo
}

// fireProvision fires POST /internal/users with the given body and optional
// Idempotency-Key and Content-Type. Returns the recorder.
func fireProvision(
	t *testing.T,
	h *inboundhttp.InternalHandler,
	callerID, tenantID uuid.UUID,
	body []byte,
	idempotencyKey string,
	contentType string,
) *httptest.ResponseRecorder {
	t.Helper()
	r := gin.New()
	r.Use(withRC(callerID, tenantID, "iam-system"))
	// Mirror the production /api/v1 chain — Content-Type enforcement lives in
	// a middleware in cmd/server/main.go, not in the handler itself.
	r.Use(inboundhttp.RequireJSONContentType())
	r.POST("/internal/users", h.ProvisionUser)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users", bytes.NewReader(body))
	if contentType == "" {
		contentType = "application/json"
	}
	req.Header.Set("Content-Type", contentType)
	// Idempotency-Key is required since M-2 fix; generate a UUID when the caller
	// doesn't care about the specific key so the handler proceeds normally.
	if idempotencyKey == "" {
		idempotencyKey = uuid.New().String()
	}
	req.Header.Set("Idempotency-Key", idempotencyKey)
	r.ServeHTTP(w, req)
	return w
}

// minimalProvisionBody returns a minimal valid JSON body for ProvisionUser.
func minimalProvisionBody(t *testing.T, userID, tenantID uuid.UUID, email string) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"user_id":   userID,
		"tenant_id": tenantID,
		"email":     email,
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// postProvisionUser helper: POST /internal/users and return status + body.
func postProvisionUser(t *testing.T, tenantID uuid.UUID, bodyJSON string) *httptest.ResponseRecorder {
	t.Helper()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}
	provSvc := service.NewProvisioningService(repo, availRepo, prefsRepo, cache, nil, txRunner)
	h := inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.POST("/internal/users", h.ProvisionUser)

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/users",
		bytes.NewBufferString(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.New().String()) // required since M-2 fix
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// ── HTTP request helpers ──────────────────────────────────────────────────────

// injectRC puts a RequestContext into the Gin context using the same mechanism
// as GUCBridgeMiddleware.
func injectRC(rc *requestctx.RequestContext) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := requestctx.WithContext(c.Request.Context(), rc)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// withRC injects a RequestContext into the Gin context.
func withRC(userID, tenantID uuid.UUID, roles ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		rc := &requestctx.RequestContext{
			UserID:   userID,
			TenantID: tenantID,
			Roles:    roles,
		}
		ctx := requestctx.WithContext(c.Request.Context(), rc)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// serveWith fires a single HTTP request against the given router and returns the recorder.
func serveWith(r *gin.Engine, method, path string, body ...string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	var req *http.Request
	if len(body) > 0 {
		req, _ = http.NewRequestWithContext(context.Background(), method, path, bytes.NewBufferString(body[0]))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req, _ = http.NewRequestWithContext(context.Background(), method, path, nil)
	}
	r.ServeHTTP(w, req)
	return w
}

// serveHTTP builds a minimal gin engine, registers one route, fires the
// request, and returns the response recorder.
func serveHTTP(
	method, path, routePattern string,
	middleware []gin.HandlerFunc,
	handlerFn gin.HandlerFunc,
	body []byte,
	contentType string,
	extraHeaders ...map[string]string,
) *httptest.ResponseRecorder {
	r := gin.New()
	for _, m := range middleware {
		r.Use(m)
	}
	switch method {
	case http.MethodGet:
		r.GET(routePattern, handlerFn)
	case http.MethodPut:
		r.PUT(routePattern, handlerFn)
	case http.MethodPost:
		r.POST(routePattern, handlerFn)
	case http.MethodDelete:
		r.DELETE(routePattern, handlerFn)
	case http.MethodPatch:
		r.PATCH(routePattern, handlerFn)
	}
	w := httptest.NewRecorder()
	var req *http.Request
	if body != nil {
		req = httptest.NewRequestWithContext(context.Background(), method, path, bytes.NewReader(body))
	} else {
		req = httptest.NewRequestWithContext(context.Background(), method, path, nil)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for _, hdrs := range extraHeaders {
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
	}
	r.ServeHTTP(w, req)
	return w
}

// doRequest fires req against the router and returns the recorder.
func doRequest(r *gin.Engine, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// jsonBody encodes v as a JSON body reader (panics on marshal error — test helper only).
func jsonBody(v any) *bytes.Buffer {
	b, err := json.Marshal(v)
	if err != nil {
		panic("jsonBody: " + err.Error())
	}
	return bytes.NewBuffer(b)
}

// decodeJSON is a small helper to decode the response body.
func decodeJSON(w *httptest.ResponseRecorder, v any) error {
	return json.NewDecoder(w.Body).Decode(v)
}

// presignResult is a helper for constructing PresignResult values.
func presignResult(url, key string) *port.PresignResult {
	return &port.PresignResult{URL: url, ObjectKey: key}
}

// Ensure port import is used.
var _ = presignResult

// ── middleware test helpers ───────────────────────────────────────────────────

// handlerWithDomainError builds a router that always returns the given domain error
// through handleError, testing domainErrorStatus mapping.
func handlerWithDomainError(sentinel error, _ string, msg string) *gin.Engine {
	r := gin.New()
	r.Use(withRC(uuid.New(), uuid.New(), "tenant_user"))
	r.GET("/test", func(c *gin.Context) {
		domainErr := domain.NewError(sentinel, msg)
		c.JSON(domainErrorStatusCode(domainErr.Code), gin.H{
			"code":    domainErr.Code,
			"message": domainErr.Message,
		})
	})
	return r
}

// domainErrorStatusCode maps error codes to HTTP status — mirrors middleware.domainErrorStatus.
func domainErrorStatusCode(code string) int {
	switch code {
	case "user_not_found", "signature_not_found":
		return http.StatusNotFound
	case "user_already_exists", "version_conflict":
		return http.StatusConflict
	case "insufficient_permissions":
		return http.StatusForbidden
	case "rate_limited":
		return http.StatusTooManyRequests
	case "invalid_size":
		return http.StatusRequestEntityTooLarge
	case "invalid_version", "invalid_delegate", "invalid_timezone", "invalid_locale",
		"unknown_model", "invalid_channel", "invalid_urgency_threshold",
		"invalid_content_type", "hash_mismatch", "invalid_ooo_window",
		"ooo_window_invalid":
		return http.StatusUnprocessableEntity
	default:
		return http.StatusInternalServerError
	}
}

// jsonDecoderStrict returns a strict JSON decoder (DisallowUnknownFields).
func jsonDecoderStrict(c *gin.Context) *json.Decoder {
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	return dec
}

// ── compile-time guard: ensure time import is used ────────────────────────────
var _ = time.Second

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

func (r *alwaysErrUserRepo) Insert(_ context.Context, u *domain.User) (bool, error) {
	if r.upsert != nil {
		return false, r.upsert
	}
	if _, ok := r.users[u.ID]; ok {
		return false, nil
	}
	r.users[u.ID] = u
	return true, nil
}

func (r *alwaysErrUserRepo) LockLive(_ context.Context, _, userID uuid.UUID, _ bool) (domain.UserStatus, error) {
	u, ok := r.users[userID]
	if !ok || u.Status == domain.UserStatusDeleted {
		return "", domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	return u.Status, nil
}

func (r *oneErrUserRepo) Insert(_ context.Context, u *domain.User) (bool, error) {
	if _, ok := r.users[u.ID]; ok {
		return false, nil
	}
	r.users[u.ID] = u
	return true, nil
}

func (r *oneErrUserRepo) LockLive(_ context.Context, _, userID uuid.UUID, _ bool) (domain.UserStatus, error) {
	u, ok := r.users[userID]
	if !ok || u.Status == domain.UserStatusDeleted {
		return "", domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	return u.Status, nil
}

func (r *alwaysErrProvRepo) Insert(_ context.Context, _ *domain.User) (bool, error) {
	return false, r.err
}

func (r *alwaysErrProvRepo) LockLive(_ context.Context, _, _ uuid.UUID, _ bool) (domain.UserStatus, error) {
	return domain.UserStatusActive, nil
}

func (r *upsertConflictRepo) Insert(_ context.Context, _ *domain.User) (bool, error) {
	return false, domain.NewError(domain.ErrVersionConflict, "concurrent write")
}

func (r *upsertConflictRepo) LockLive(ctx context.Context, t, u uuid.UUID, forUpdate bool) (domain.UserStatus, error) {
	return r.base.LockLive(ctx, t, u, forUpdate)
}

func (r *spyUserRepo) Insert(ctx context.Context, u *domain.User) (bool, error) {
	return r.base.Insert(ctx, u)
}

func (r *spyUserRepo) LockLive(ctx context.Context, t, u uuid.UUID, forUpdate bool) (domain.UserStatus, error) {
	return r.base.LockLive(ctx, t, u, forUpdate)
}

func (r *duplicateEmailRepo) Insert(ctx context.Context, u *domain.User) (bool, error) {
	return r.base.Insert(ctx, u)
}

func (r *duplicateEmailRepo) LockLive(ctx context.Context, t, u uuid.UUID, forUpdate bool) (domain.UserStatus, error) {
	return r.base.LockLive(ctx, t, u, forUpdate)
}

func (r *piiCheckRepo) Insert(ctx context.Context, u *domain.User) (bool, error) {
	return r.base.Insert(ctx, u)
}

func (r *piiCheckRepo) LockLive(ctx context.Context, t, u uuid.UUID, forUpdate bool) (domain.UserStatus, error) {
	return r.base.LockLive(ctx, t, u, forUpdate)
}

func (r *oneErrSignatureRepo) Insert(_ context.Context, u *domain.User) (bool, error) {
	if _, ok := r.users[u.ID]; ok {
		return false, nil
	}
	r.users[u.ID] = u
	return true, nil
}

func (r *oneErrSignatureRepo) LockLive(_ context.Context, _, userID uuid.UUID, _ bool) (domain.UserStatus, error) {
	u, ok := r.users[userID]
	if !ok || u.Status == domain.UserStatusDeleted {
		return "", domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	return u.Status, nil
}
