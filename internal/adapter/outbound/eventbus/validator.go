package eventbus

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/eventschema"
	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
)

// ValidatingCodec wraps an inner Codec and validates each payload against its
// JSON Schema before encoding. A payload that does not conform to the schema
// is rejected before it reaches the outbox — preventing malformed events from
// corrupting the iam-user-events SNS stream and all downstream consumers.
type ValidatingCodec struct {
	inner   Codec
	schemas map[string]*jsonschema.Schema
}

// schemaEntry pairs an event-type name with its raw JSON schema bytes.
type schemaEntry struct {
	name string
	src  []byte
}

// defaultSchemaEntries are the four event schemas embedded at build time.
var defaultSchemaEntries = []schemaEntry{
	{"user.provisioned", eventschema.UserProvisioned},
	{"user.updated", eventschema.UserUpdated},
	{"user.deleted", eventschema.UserDeleted},
	{"user.availability.changed", eventschema.UserAvailabilityChanged},
}

// NewValidatingCodec compiles the four event schemas from the embedded JSON files
// and returns a codec that validates payloads before delegating to inner.
func NewValidatingCodec(inner Codec) (*ValidatingCodec, error) {
	return newValidatingCodecFromEntries(inner, defaultSchemaEntries)
}

// newValidatingCodecFromEntries is the testable core of NewValidatingCodec.
// It accepts an explicit list of schema entries so tests can inject bad JSON,
// duplicate names, or invalid schemas to exercise error paths.
func newValidatingCodecFromEntries(inner Codec, entries []schemaEntry) (*ValidatingCodec, error) {
	c := jsonschema.NewCompiler()
	compiled := make(map[string]*jsonschema.Schema, len(entries))
	for _, e := range entries {
		// v6 AddResource expects an already-decoded JSON value (any), not an io.Reader.
		var v any
		if err := json.Unmarshal(e.src, &v); err != nil {
			return nil, fmt.Errorf("load event schema %q: %w", e.name, err)
		}
		url := "iam-event-schema:" + e.name
		if err := c.AddResource(url, v); err != nil {
			return nil, fmt.Errorf("load event schema %q: %w", e.name, err)
		}
		sch, err := c.Compile(url)
		if err != nil {
			return nil, fmt.Errorf("compile event schema %q: %w", e.name, err)
		}
		compiled[e.name] = sch
	}
	return &ValidatingCodec{inner: inner, schemas: compiled}, nil
}

// Encode validates payload against the schema registered for schemaName, then
// delegates to the inner Codec. Returns an error (without touching the outbox)
// if validation fails or if schemaName is not registered — the latter prevents
// silently publishing unvalidated events when a new event type is added to
// domain/events.go but not added to the entries slice in NewValidatingCodec.
func (v *ValidatingCodec) Encode(ctx context.Context, schemaName string, payload []byte) ([]byte, string, error) {
	sch, ok := v.schemas[schemaName]
	if !ok {
		return nil, "", fmt.Errorf("no schema registered for event type %q — add it to NewValidatingCodec entries", schemaName)
	}
	var instance any
	if err := json.Unmarshal(payload, &instance); err != nil {
		return nil, "", fmt.Errorf("schema validation: unmarshal %q payload: %w", schemaName, err)
	}
	if err := sch.Validate(instance); err != nil {
		return nil, "", fmt.Errorf("event payload violates schema %q: %w", schemaName, err)
	}
	return v.inner.Encode(ctx, schemaName, payload)
}
