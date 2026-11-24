package handler_test

// ORDER 2T: iam-delegation sends the delegate as "delegate_id" (DELETE query
// and PUT body); this service accepts it as an alias of "delegate_user_id".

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

type delegateAliasHarness struct {
	r         *gin.Engine
	availRepo *fixtures.FakeAvailabilityRepo
	pub       *fixtures.MockEventPublisher
	userID    uuid.UUID
	current   uuid.UUID
	other     uuid.UUID
}

func newDelegateAliasHarness(t *testing.T) *delegateAliasHarness {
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
	return &delegateAliasHarness{r: r, availRepo: availRepo, pub: pub, userID: userID, current: current, other: other}
}

func (hh *delegateAliasHarness) deletePath(query string) string {
	return "/internal/users/" + hh.userID.String() + "/availability/delegate" + query
}

func TestDeleteDelegatePointer_DelegateIDMatches_Clears(t *testing.T) {
	hh := newDelegateAliasHarness(t)
	w := serveWith(hh.r, http.MethodDelete, hh.deletePath("?delegate_id="+hh.current.String()))
	require.Equal(t, http.StatusNoContent, w.Code)
	assert.Nil(t, hh.availRepo.Avails[hh.userID].DelegateUserID, "matching delegate_id clears the pointer")
	assert.Equal(t, domain.AvailabilityOOO, hh.availRepo.Avails[hh.userID].Status, "status is preserved")
	assert.Len(t, hh.pub.Events(), 1, "one UserAvailabilityChanged for the clear")
}

func TestDeleteDelegatePointer_DelegateIDMismatch_NoWriteNoEvent(t *testing.T) {
	hh := newDelegateAliasHarness(t)
	before := *hh.availRepo.Avails[hh.userID]
	w := serveWith(hh.r, http.MethodDelete, hh.deletePath("?delegate_id="+hh.other.String()))
	require.Equal(t, http.StatusNoContent, w.Code, "an already-replaced delegation ends with the same success status")
	require.NotNil(t, hh.availRepo.Avails[hh.userID].DelegateUserID)
	assert.Equal(t, hh.current, *hh.availRepo.Avails[hh.userID].DelegateUserID, "the newer pointer is kept")
	assert.Equal(t, before.RecordVersion, hh.availRepo.Avails[hh.userID].RecordVersion, "nothing written")
	assert.Empty(t, hh.pub.Events(), "no event on a mismatch")
}

func TestDeleteDelegatePointer_NeitherParam_ClearsAsToday(t *testing.T) {
	hh := newDelegateAliasHarness(t)
	w := serveWith(hh.r, http.MethodDelete, hh.deletePath(""))
	require.Equal(t, http.StatusNoContent, w.Code)
	assert.Nil(t, hh.availRepo.Avails[hh.userID].DelegateUserID)
	assert.Len(t, hh.pub.Events(), 1)
}

func TestDeleteDelegatePointer_BothParamsEqual_Clears(t *testing.T) {
	hh := newDelegateAliasHarness(t)
	id := hh.current.String()
	w := serveWith(hh.r, http.MethodDelete, hh.deletePath("?delegate_id="+id+"&delegate_user_id="+id))
	require.Equal(t, http.StatusNoContent, w.Code)
	assert.Nil(t, hh.availRepo.Avails[hh.userID].DelegateUserID)
}

func TestDeleteDelegatePointer_BothParamsDifferent_Returns400(t *testing.T) {
	hh := newDelegateAliasHarness(t)
	w := serveWith(hh.r, http.MethodDelete, hh.deletePath("?delegate_id="+hh.current.String()+"&delegate_user_id="+hh.other.String()))
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), `"errorCode":"VALIDATION_FAILED"`)
	assert.Equal(t, hh.current, *hh.availRepo.Avails[hh.userID].DelegateUserID, "nothing cleared")
	assert.Empty(t, hh.pub.Events())
}

func TestDeleteDelegatePointer_InvalidDelegateID_Returns400(t *testing.T) {
	hh := newDelegateAliasHarness(t)
	w := serveWith(hh.r, http.MethodDelete, hh.deletePath("?delegate_id=not-a-uuid"))
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "invalid delegate_id")
}

func putAvailBody(extra string) string {
	from := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	until := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	return `{"status":"ooo","ooo_from":"` + from + `","ooo_until":"` + until + `","note":"leave"` + extra + `}`
}

func TestPutAvailability_DelegateIDAlias_SetsPointer(t *testing.T) {
	hh := newDelegateAliasHarness(t)
	w := serveWith(hh.r, http.MethodPut, "/internal/users/"+hh.userID.String()+"/availability",
		putAvailBody(`,"delegate_id":"`+hh.other.String()+`"`))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, hh.availRepo.Avails[hh.userID].DelegateUserID)
	assert.Equal(t, hh.other, *hh.availRepo.Avails[hh.userID].DelegateUserID)
	assert.Contains(t, w.Body.String(), `"delegate_user_id":"`+hh.other.String()+`"`, "response keeps the delegate_user_id name")
}

func TestPutAvailability_BothDelegateNamesEqual_SetsPointer(t *testing.T) {
	hh := newDelegateAliasHarness(t)
	id := hh.other.String()
	w := serveWith(hh.r, http.MethodPut, "/internal/users/"+hh.userID.String()+"/availability",
		putAvailBody(`,"delegate_id":"`+id+`","delegate_user_id":"`+id+`"`))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, hh.other, *hh.availRepo.Avails[hh.userID].DelegateUserID)
}

func TestPutAvailability_BothDelegateNamesDifferent_Returns400(t *testing.T) {
	hh := newDelegateAliasHarness(t)
	w := serveWith(hh.r, http.MethodPut, "/internal/users/"+hh.userID.String()+"/availability",
		putAvailBody(`,"delegate_id":"`+hh.other.String()+`","delegate_user_id":"`+hh.current.String()+`"`))
	require.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), `"errorCode":"VALIDATION_FAILED"`)
	assert.Empty(t, hh.pub.Events(), "nothing written")
}

func TestPutAvailability_OtherUnknownKey_StillRejected(t *testing.T) {
	hh := newDelegateAliasHarness(t)
	w := serveWith(hh.r, http.MethodPut, "/internal/users/"+hh.userID.String()+"/availability",
		putAvailBody(`,"delegate_id":"`+hh.other.String()+`","delegate":"x"`))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Empty(t, hh.pub.Events())
}
