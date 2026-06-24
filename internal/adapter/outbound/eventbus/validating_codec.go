package eventbus

import (
	"context"
	"fmt"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/eventschema"
)

// ValidatingCodec wraps any Codec and validates the JSON payload against the
// registered JSON Schema for the event type before delegating to the inner codec.
// Validation catches producer-side contract violations (missing required fields,
// unknown enum values, wrong types) before the payload reaches the outbox — turning
// a silent corruption into an immediate, descriptive error.
//
// Unknown event types pass through without validation so that new types can be
// deployed before their schemas are registered (forward-compatible evolution).
type ValidatingCodec struct {
	inner   Codec
	schemas eventschema.Compiled
}

// NewValidatingCodec wraps inner with payload validation using the pre-compiled schemas.
// Call eventschema.Compile() once at startup and pass the result here.
func NewValidatingCodec(inner Codec, schemas eventschema.Compiled) *ValidatingCodec {
	return &ValidatingCodec{inner: inner, schemas: schemas}
}

// Encode validates payload against the registered schema for schemaName, then
// delegates to the inner codec. Returns an error if the payload fails validation
// so the caller's transaction rolls back rather than committing a malformed event.
func (v *ValidatingCodec) Encode(ctx context.Context, schemaName string, payload []byte) ([]byte, string, error) {
	if err := v.schemas.Validate(schemaName, payload); err != nil {
		return nil, "", fmt.Errorf("outbox: %w", err)
	}
	return v.inner.Encode(ctx, schemaName, payload)
}
