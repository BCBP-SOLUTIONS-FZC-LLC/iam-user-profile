package http

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"golang.org/x/time/rate"
)

const (
	batchRateLimit      = 20        // max batch requests per second per user
	batchRateBurst      = 5         // burst allowance per user
	batchLimiterIdleTTL = time.Hour // evict per-user entries idle longer than this
	batchLimiterMaxSize = 10_000    // trigger a sweep when the map exceeds this count
)

type limiterEntry struct {
	lim      *rate.Limiter
	lastSeen time.Time
}

// perUserLimiter maintains one token-bucket per user ID. Idle entries are
// evicted lazily when the map grows past batchLimiterMaxSize and periodically
// by a time-based background goroutine started via Start.
type perUserLimiter struct {
	mu        sync.Mutex
	entries   map[uuid.UUID]*limiterEntry
	rateLimit rate.Limit
	burst     int
	sweepTick time.Duration // zero → use batchLimiterIdleTTL (production default)
}

func newPerUserLimiter() *perUserLimiter {
	return &perUserLimiter{
		entries:   make(map[uuid.UUID]*limiterEntry),
		rateLimit: rate.Limit(batchRateLimit),
		burst:     batchRateBurst,
	}
}

// newLimiterWith creates a perUserLimiter with explicit rate and burst values,
// used when the caller needs different limits than the batch defaults.
func newLimiterWith(r rate.Limit, burst int) *perUserLimiter {
	return &perUserLimiter{
		entries:   make(map[uuid.UUID]*limiterEntry),
		rateLimit: r,
		burst:     burst,
	}
}

// Start runs a background goroutine that sweeps idle entries on every tick,
// preventing unbounded memory growth. The tick interval defaults to
// batchLimiterIdleTTL; set sweepTick > 0 to override (used in tests).
// The returned channel is closed when the goroutine exits (ctx cancelled).
func (p *perUserLimiter) Start(ctx context.Context) <-chan struct{} {
	interval := batchLimiterIdleTTL
	if p.sweepTick > 0 {
		interval = p.sweepTick
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				p.mu.Lock()
				p.sweep()
				p.mu.Unlock()
			}
		}
	}()
	return stopped
}

// get returns the rate.Limiter for userID, creating one on first access.
func (p *perUserLimiter) get(userID uuid.UUID) *rate.Limiter {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.entries[userID]
	if !ok {
		e = &limiterEntry{lim: rate.NewLimiter(p.rateLimit, p.burst)}
		p.entries[userID] = e
	}
	e.lastSeen = time.Now()
	if len(p.entries) > batchLimiterMaxSize {
		p.sweep()
	}
	return e.lim
}

// sweep removes entries idle longer than batchLimiterIdleTTL. Must be called with p.mu held.
func (p *perUserLimiter) sweep() {
	cutoff := time.Now().Add(-batchLimiterIdleTTL)
	for id, e := range p.entries {
		if e.lastSeen.Before(cutoff) {
			delete(p.entries, id)
		}
	}
}

type UserHandler struct {
	svc          *service.UserService
	avail        *service.AvailabilityService
	log          HandlerLogger
	batchLimiter *perUserLimiter
}

func NewUserHandler(svc *service.UserService, avail *service.AvailabilityService, log HandlerLogger) *UserHandler {
	return &UserHandler{
		svc:          svc,
		avail:        avail,
		log:          log,
		batchLimiter: newPerUserLimiter(),
	}
}

// StartRateLimiterSweep begins the time-based idle-entry sweep for the batch
// limiter. Call once from main after the application context is available.
// StartRateLimiterSweep begins the time-based idle-entry sweep for the batch
// limiter. The returned channel is closed when the sweep goroutine exits.
func (h *UserHandler) StartRateLimiterSweep(ctx context.Context) <-chan struct{} {
	return h.batchLimiter.Start(ctx)
}

// GetUser returns a user profile by ID.
//
// @Summary      Get user profile
// @Description  Returns the full user profile for any member of the same tenant (§5.3 — required for dashboards and assignee pickers). If the caller requests their own profile and it does not exist, it is provisioned lazily.
// @Tags         Users
// @Produce      json
// @Param        id   path      string        true  "User UUID"  format(uuid)
// @Success      200  {object}  UserResponse
// @Failure      400  {object}  ErrorResponse
// @Failure      404  {object}  ErrorResponse
// @Failure      500  {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Router       /users/{id} [get]
func (h *UserHandler) GetUser(c *gin.Context) {
	ctx := c.Request.Context()
	rc, ok := mustRC(c)
	if !ok {
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_id", "invalid user id", nil))
		return
	}

	// Lazy self-provision: only for self. iam-system callers carry the nil
	// UUID as their user ID; it is never a real user to create.
	if userID == rc.UserID && rc.UserID != uuid.Nil {
		user, err := h.svc.EnsureSelfProvisioned(ctx, rc)
		if err != nil {
			handleError(c, err, h.log)
			return
		}
		// LLD §5.4/§8.7: deleted users are returned with their scrubbed row;
		// their user_availability row is hard-deleted, so skip the lookup and
		// omit `availability` from the response.
		var avail *domain.Availability
		if user.Status != domain.UserStatusDeleted {
			avail, _, _ = h.getAvailability(c, rc.TenantID, userID)
		}
		resp := toUserResponse(user, avail, true) // self read — always show phone
		c.JSON(http.StatusOK, resp)
		return
	}

	// LLD §5.4: soft-deleted users are returned with their scrubbed row so
	// dashboards can render historical assignees. Use the directory variant
	// (not the "does the user exist?" GetUser used by child endpoints).
	user, avail, err := h.svc.GetUserForDirectory(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err, h.log)
		return
	}
	c.JSON(http.StatusOK, toUserResponse(user, avail, canSeePhone(rc, userID)))
}

// BatchGetUsers retrieves multiple user profiles in a single request.
//
// @Summary      Batch get user profiles
// @Description  Returns profiles for up to 200 user IDs for any member of the same tenant (§5.3 — required for dashboards and assignee pickers). IDs with no matching user are listed in the "missing" array. The response includes a cursor-based pagination envelope (limit = IDs requested, total = profiles found, next_cursor omitted for ID-based batch). Rate limiting: 20 req/s sustained per user per replica (burst: 5). X-RateLimit-Limit reports the per-replica steady-state rate; effective global limit scales with replica count (see HPA config). X-RateLimit-Limit, X-RateLimit-Remaining, and X-RateLimit-Reset headers are set on every response.
// @Tags         Users
// @Accept       json
// @Produce      json
// @Param        request  body      BatchRequest       true  "Array of user UUIDs (max 200)"
// @Success      200      {object}  BatchUsersResponse
// @Header       200      {integer} X-RateLimit-Limit     "Sustained requests per second per replica (not global)"
// @Header       200      {integer} X-RateLimit-Remaining "Remaining tokens in the current window"
// @Header       200      {integer} X-RateLimit-Reset     "Unix timestamp when the bucket is fully replenished"
// @Failure      400      {object}  ErrorResponse
// @Failure      415      {object}  ErrorResponse  "Content-Type must be application/json"
// @Failure      422      {object}  ErrorResponse
// @Failure      429      {object}  ErrorResponse  "rate limited"
// @Header       429      {integer} X-RateLimit-Limit     "Sustained requests per second per replica"
// @Header       429      {integer} X-RateLimit-Remaining "Remaining tokens (0 when rate-limited)"
// @Header       429      {integer} X-RateLimit-Reset     "Unix timestamp when the limit resets"
// @Failure      500      {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Router       /users:batch [post]
func (h *UserHandler) BatchGetUsers(c *gin.Context) {
	ctx := c.Request.Context()
	rc, ok := mustRC(c)
	if !ok {
		return
	}

	if !checkRateLimit(c, h.batchLimiter.get(batchLimiterKey(rc)), batchRateBurst, "too many batch requests") {
		return
	}

	var req BatchRequest
	if err := bindJSONStrict(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_request", safeBindErrMessage(err), nil))
		return
	}
	// Note: binding:"required,min=1,max=200" on BatchRequest.IDs already rejects
	// empty arrays and oversized arrays before this point. These checks are removed
	// as they are unreachable dead code after bindJSONStrict returns nil.

	users, err := h.svc.BatchGetUsers(ctx, rc.TenantID, req.IDs)
	if err != nil {
		handleError(c, err, h.log)
		return
	}

	// LLD §5.4(2): batch response MUST be in the same order as the request.
	// Build an id→user map, then walk req.IDs in order — dashboard grids that
	// zip request/response positionally rely on this contract.
	byID := make(map[uuid.UUID]*domain.User, len(users))
	for _, u := range users {
		byID[u.ID] = u
	}
	resp := make([]UserResponse, 0, len(users))
	missing := make([]uuid.UUID, 0)
	for _, id := range req.IDs {
		if u, ok := byID[id]; ok {
			resp = append(resp, toUserResponse(u, nil, canSeePhone(rc, u.ID)))
		} else {
			missing = append(missing, id)
		}
	}

	c.JSON(http.StatusOK, BatchUsersResponse{
		Users:   resp,
		Missing: missing,
		Pagination: PaginationMeta{
			Limit: len(req.IDs),
			Total: len(resp),
		},
	})
}

// PatchUser partially updates a user profile.
//
// @Summary      Update user profile
// @Description  Applies partial updates to a user profile. Users may only update their own profile unless they hold the admin role. Supports optimistic locking via expected_version. Validation: display_name (1-200 chars, no control chars), phone (E.164 or empty), timezone (IANA), locale (BCP-47), credentials values (alphanumeric + - / . ( ) space).
// @Tags         Users
// @Accept       json
// @Produce      json
// @Param        id       path      string           true  "User UUID"  format(uuid)
// @Param        request  body      PatchUserRequest  true  "Fields to update"
// @Success      200      {object}  UserResponse
// @Failure      400      {object}  ErrorResponse
// @Failure      403      {object}  ErrorResponse
// @Failure      409      {object}  ErrorResponse
// @Failure      415      {object}  ErrorResponse  "Content-Type must be application/json"
// @Failure      422      {object}  ErrorResponse  "input validation failed"
// @Failure      500      {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Router       /users/{id} [patch]
func (h *UserHandler) PatchUser(c *gin.Context) {
	ctx := c.Request.Context()
	rc, ok := mustRC(c)
	if !ok {
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_id", "invalid user id", nil))
		return
	}

	if userID != rc.UserID && !rc.IsAdmin() {
		c.JSON(http.StatusForbidden, newErrorResponse(c, "insufficient_permissions", "write requires admin role", nil))
		return
	}

	var req PatchUserRequest
	if err := bindJSONStrict(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_request", safeBindErrMessage(err), nil))
		return
	}

	// expected_version is an optimistic-concurrency token, not a mutating field
	// — treat a body containing only expected_version as empty_patch. Otherwise
	// the request would fall through to UpdateUser with no fields set, either
	// silently no-oping or spuriously bumping the record via touch_row on an
	// unrelated column write.
	if req.DisplayName == nil && req.DisplayNameOverridden == nil &&
		req.JobTitle == nil && req.JobTitleOverridden == nil &&
		req.Timezone == nil && req.Locale == nil && req.Phone == nil &&
		req.Credentials == nil && len(req.DeleteCredentials) == 0 {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "empty_patch", "request body must contain at least one field to update", nil))
		return
	}

	var errs []service.FieldError
	if req.DisplayName != nil {
		errs = append(errs, service.ValidateDisplayName("display_name", *req.DisplayName)...)
	}
	if req.JobTitle != nil {
		errs = append(errs, service.ValidateJobTitle("job_title", *req.JobTitle)...)
	}
	if req.Phone != nil {
		errs = append(errs, service.ValidatePhone("phone", *req.Phone)...)
	}
	if req.Timezone != nil {
		errs = append(errs, service.ValidateTimezone("timezone", *req.Timezone)...)
	}
	if req.Locale != nil {
		errs = append(errs, service.ValidateLocale("locale", *req.Locale)...)
	}
	if req.Credentials != nil {
		errs = append(errs, service.ValidateCredentials("credentials", req.Credentials)...)
	}
	if respondValidationErrors(c, h.log, errs, rc) {
		return
	}

	input := service.UpdateUserInput{
		DisplayName:           req.DisplayName,
		DisplayNameOverridden: req.DisplayNameOverridden,
		JobTitle:              req.JobTitle,
		JobTitleOverridden:    req.JobTitleOverridden,
		Timezone:              req.Timezone,
		Locale:                req.Locale,
		Phone:                 req.Phone,
		Credentials:           req.Credentials,
		DeleteCredentials:     req.DeleteCredentials,
		ExpectedVersion:       req.ExpectedVersion,
	}

	user, err := h.svc.UpdateUser(ctx, rc.TenantID, userID, input)
	if err != nil {
		handleError(c, err, h.log)
		return
	}
	// PatchUser only permits self or admin writes (gated above), so the
	// caller is already authorised to see phone.
	c.JSON(http.StatusOK, toUserResponse(user, nil, true))
}

// canSeePhone implements LLD §5.2: phone is returned only to the user
// themselves or to a tenant_admin / tenant_owner. All other callers get an
// empty phone field. Applied per-target so a batch response may include some
// phones (self, admin-observed) and omit others in the same payload.
func canSeePhone(rc *requestctx.RequestContext, targetUserID uuid.UUID) bool {
	if rc == nil {
		return false
	}
	return rc.UserID == targetUserID || rc.IsAdmin()
}

func (h *UserHandler) getAvailability(c *gin.Context, tenantID, userID uuid.UUID) (*domain.Availability, bool, error) {
	if h.avail == nil {
		return nil, false, nil
	}
	avail, err := h.avail.GetAvailability(c.Request.Context(), tenantID, userID)
	if err != nil {
		return nil, false, err
	}
	return avail, true, nil
}

// batchLimiterKey is the caller's user ID, except for iam-system callers,
// whose user ID is always uuid.Nil: keyed by that, every internal service
// shared one 20 rps bucket per replica and throttled the others. They are
// told apart by client address instead.
func batchLimiterKey(rc *requestctx.RequestContext) uuid.UUID {
	if rc.UserID != uuid.Nil {
		return rc.UserID
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte("iam-system:"+rc.ClientIP))
}
