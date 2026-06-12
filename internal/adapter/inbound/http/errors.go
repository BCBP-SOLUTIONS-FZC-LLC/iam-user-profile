package http

import (
	"errors"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
)

func unwrapDomainError(err error) (*domain.DomainError, bool) {
	var de *domain.DomainError
	if errors.As(err, &de) {
		return de, true
	}
	return nil, false
}
