package http

import (
	"errors"
	"strings"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/gin-gonic/gin"
)

func unwrapDomainError(err error) (*domain.DomainError, bool) {
	var de *domain.DomainError
	if errors.As(err, &de) {
		return de, true
	}
	return nil, false
}

// mustRC extracts the typed request context from the Gin context.
// It aborts with 401 and returns (nil, false) when the context is absent,
// which happens only if the middleware chain is misconfigured.
// Callers must return immediately on false.
func mustRC(c *gin.Context) (*requestctx.RequestContext, bool) {
	rc, ok := requestctx.FromContext(c.Request.Context())
	if !ok {
		gincommon.AbortWithProblem(c, problem.NewUnauthorizedError("request context not set — check middleware configuration"))
		return nil, false
	}
	return rc, true
}

// handleError maps domain and infrastructure errors to RFC 9457 problem responses
// and aborts the chain. Logging is delegated to gincommon.AbortWithProblem.
func handleError(c *gin.Context, err error) {
	if de, ok := unwrapDomainError(err); ok {
		gincommon.AbortWithProblem(c, domainErrorToProblem(de))
		return
	}
	if pgcommon.IsConnectionException(err) || pgcommon.IsInsufficientResources(err) || isOperatorOrSystemErrorSQLState(err) {
		gincommon.AbortWithProblem(c, problem.NewError(typeDependencyUnavailable, "database unavailable"))
		return
	}
	gincommon.AbortWithProblem(c, problem.NewInternalError(err))
}

// isOperatorOrSystemErrorSQLState reports SQLSTATE class 57/58 without
// importing pgconn — pgcommon covers 08/53 but not these two.
func isOperatorOrSystemErrorSQLState(err error) bool {
	if !pgcommon.IsPgError(err) {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "SQLSTATE 57") || strings.Contains(msg, "SQLSTATE 58")
}

// abortWithDomainError writes a named domain problem error and aborts the chain.
// Handlers call this instead of importing gincommon/problem directly.
func abortWithDomainError(c *gin.Context, t problem.Type, detail string) {
	gincommon.AbortWithProblem(c, problem.NewError(t, detail))
}

// abortForbidden writes a 403 Forbidden problem and aborts the chain.
func abortForbidden(c *gin.Context, detail string) {
	gincommon.AbortWithProblem(c, problem.NewForbiddenError(detail))
}

// abortBindingError classifies a bindJSONStrict or ShouldBind error as an
// RFC 9457 problem (400 bad-request / 400 validation-failed / 413) and aborts.
func abortBindingError(c *gin.Context, err error) {
	gincommon.AbortWithProblem(c, gincommon.BindingError(err))
}
