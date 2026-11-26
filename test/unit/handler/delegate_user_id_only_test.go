package handler_test

// The delegate is named delegate_user_id only. The old name delegate_id (an
// alias until iam-delegation #37 switched to delegate_user_id) is no longer
// accepted: in the PUT body it is an unknown field (strict decoding → 400);
// as a DELETE query parameter it is ignored like any unknown parameter.

import (
	"net/http"
	"testing"
	"time"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type delegateNameHarness struct {
	r         *gin.Engine
	availRepo *fixtures.FakeAvailabilityRepo
	pub       *fixtures.MockEventPublisher
	userID    uuid.UUID
	current   uuid.UUID
	other     uuid.UUID
}

func newDelegateNameHarness(t *testing.T) *delegateNameHarness {
	t.Helper()
	repo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	pub := fixtures.NewMockEventPublisher()
	tenantID, userID, current, other := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)
	repo.users[current] = fixtures.NewUser(tenantID, current)
	repo.users[other] = fixtures.NewUser(tenantID, other)
	until := time.Now().UTC().Add(24 * time.Hour)
	availRepo.Avails[userID] = &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityOOO, OOOUntil: &until, DelegateUserID: &current}
	svc := service.NewAvailabilityService(availRepo, repo, fixtures.NewMockCache(), nil, &fixtures.FakeTxRunner{Publisher: pub})
	h := inboundhttp.NewAvailabilityHandler(svc, nopLogger{})
	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.DELETE("/internal/users/:id/availability/delegate", h.InternalDeleteDelegatePointer)
	r.PUT("/internal/users/:id/availability", h.PutAvailability)
	return &delegateNameHarness{r: r, availRepo: availRepo, pub: pub, userID: userID, current: current, other: other}
}

func delegatePutBody(extra string) string {
	from := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	until := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	return `{"status":"ooo","ooo_from":"` + from + `","ooo_until":"` + until + `","note":"leave"` + extra + `}`
}

// PUT with the old body key delegate_id → 400 (unknown field); nothing written.
func TestPutAvailability_DelegateIDKey_Returns400UnknownField(t *testing.T) {
	hh := newDelegateNameHarness(t)
	before := *hh.availRepo.Avails[hh.userID]
	w := serveWith(hh.r, http.MethodPut, "/internal/users/"+hh.userID.String()+"/availability",
		delegatePutBody(`,"delegate_id":"`+hh.other.String()+`"`))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"errorCode":"VALIDATION_FAILED"`)
	assert.Contains(t, w.Body.String(), "The request could not be bound.", "rejected by strict binding (unknown field)")
	require.NotNil(t, hh.availRepo.Avails[hh.userID].DelegateUserID)
	assert.Equal(t, hh.current, *hh.availRepo.Avails[hh.userID].DelegateUserID, "pointer unchanged")
	assert.Equal(t, before.RecordVersion, hh.availRepo.Avails[hh.userID].RecordVersion, "nothing written")
	assert.Empty(t, hh.pub.Events(), "no event")
}

// Positive control: the same body with delegate_user_id sets the pointer.
func TestPutAvailability_DelegateUserIDKey_SetsPointer(t *testing.T) {
	hh := newDelegateNameHarness(t)
	w := serveWith(hh.r, http.MethodPut, "/internal/users/"+hh.userID.String()+"/availability",
		delegatePutBody(`,"delegate_user_id":"`+hh.other.String()+`"`))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, hh.availRepo.Avails[hh.userID].DelegateUserID)
	assert.Equal(t, hh.other, *hh.availRepo.Avails[hh.userID].DelegateUserID)
}

// DELETE with only ?delegate_id= (not matching the pointer): the parameter is
// not read, so the clear is unconditional — same as with no parameter.
func TestDeleteDelegatePointer_DelegateIDQuery_Ignored_UnconditionalClear(t *testing.T) {
	hh := newDelegateNameHarness(t)
	w := serveWith(hh.r, http.MethodDelete,
		"/internal/users/"+hh.userID.String()+"/availability/delegate?delegate_id="+hh.other.String())
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Nil(t, hh.availRepo.Avails[hh.userID].DelegateUserID, "delegate_id is ignored → unconditional clear")
	assert.Equal(t, domain.AvailabilityOOO, hh.availRepo.Avails[hh.userID].Status, "status is preserved")
	assert.Len(t, hh.pub.Events(), 1, "one UserAvailabilityChanged for the clear")
}
