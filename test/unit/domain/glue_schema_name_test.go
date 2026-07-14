package domain_test

import (
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/stretchr/testify/assert"
)

// LLD §7.3.1 fixes the Glue registry schema names as PascalCase. The domain
// layer carries dot-notation event types because AsyncAPI and the SNS
// MessageAttribute `EventType` use that shape; domain.GlueSchemaName is the
// single mapping point invoked at every AWS Glue API boundary.

func TestGlueSchemaName_MapsAllFourEventTypesToPascalCase(t *testing.T) {
	t.Parallel()
	cases := []struct {
		eventType string
		want      string
	}{
		{domain.EventUserProvisioned, "UserProvisioned"},
		{domain.EventUserUpdated, "UserUpdated"},
		{domain.EventUserAvailabilityChanged, "UserAvailabilityChanged"},
		{domain.EventUserDeleted, "UserDeleted"},
	}
	for _, c := range cases {
		t.Run(c.eventType, func(t *testing.T) {
			assert.Equal(t, c.want, domain.GlueSchemaName(c.eventType),
				"LLD §7.3.1 registry name for %q", c.eventType)
		})
	}
}

func TestGlueSchemaName_UnknownEventPassesThrough(t *testing.T) {
	t.Parallel()
	// Synthetic event types used in tests / mock registries must be passed
	// through unchanged so a test-only publisher does not need to extend the
	// mapping table.
	assert.Equal(t, "synthetic.test", domain.GlueSchemaName("synthetic.test"))
	assert.Equal(t, "", domain.GlueSchemaName(""))
}
