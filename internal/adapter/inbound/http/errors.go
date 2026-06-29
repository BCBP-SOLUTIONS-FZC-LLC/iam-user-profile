package http

import (
	"errors"
	"net/http"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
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
// It writes a 401 response and returns (nil, false) when the context is absent,
// which happens only if the middleware chain is misconfigured.
// Callers must return immediately on false.
func mustRC(c *gin.Context) (*requestctx.RequestContext, bool) {
	rc, ok := requestctx.FromContext(c.Request.Context())
	if !ok {
		c.AbortWithStatusJSON(http.StatusUnauthorized, ErrorResponse{
			Code:    "missing_context",
			Message: "request context not set — check middleware configuration",
		})
		return nil, false
	}
	return rc, true
}
