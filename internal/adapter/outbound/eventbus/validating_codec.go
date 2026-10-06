package eventbus

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/eventschema"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ValidatingCodec wraps inner (always NoopCodec at enqueue time) and
// validates each event's payload against the embedded JSON Schema for its
// event type before allowing the outbox insert to proceed. Compiles every
// schema in internal/eventschema once at construction time.
//
// Unlike realm-provisioner's pass-through for unknown types, this codec is
// fail-closed: an unregistered event type is rejected so a new type added
// to domain/events.go cannot be published without a schema.
type ValidatingCodec struct {
	inner   events.Codec
	schemas map[string]*jsonschema.Schema
	mu      sync.RWMutex
}

var _ events.Codec = (*ValidatingCodec)(nil)

// SchemaValidator is the historical name for the enqueue-time validator.
// Production wiring uses NewValidatingCodec; tests may still call
// NewSchemaValidator / Validate.
type SchemaValidator = ValidatingCodec

// NewValidatingCodec compiles the embedded schemas and returns a codec
// that validates against them, falling through to inner. Compilation
// failure is a programming error surfaced immediately (CrashLoopBackoff
// rather than silently publishing malformed events).
func NewValidatingCodec(inner events.Codec) (*ValidatingCodec, error) {
	if inner == nil {
		inner = events.NoopCodec{}
	}
	c := &ValidatingCodec{inner: inner, schemas: make(map[string]*jsonschema.Schema, len(eventschema.ByEventType))}
	compiler := jsonschema.NewCompiler()
	for name, raw := range eventschema.ByEventType {
		sch, err := compileSchema(compiler, name, raw)
		if err != nil {
			return nil, err
		}
		c.schemas[name] = sch
	}
	return c, nil
}

// NewSchemaValidator compiles the published event schemas and returns a
// ValidatingCodec wrapping platform-events NoopCodec — the production enqueue path.
func NewSchemaValidator() (*ValidatingCodec, error) {
	return NewValidatingCodec(events.NoopCodec{})
}

func compileSchema(compiler *jsonschema.Compiler, name string, raw []byte) (*jsonschema.Schema, error) {
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("eventbus: parse embedded schema %s: %w", name, err)
	}
	if err := compiler.AddResource(name, doc); err != nil {
		return nil, fmt.Errorf("eventbus: add schema resource %s: %w", name, err)
	}
	sch, err := compiler.Compile(name)
	if err != nil {
		return nil, fmt.Errorf("eventbus: compile schema %s: %w", name, err)
	}
	return sch, nil
}

// schemaEntry pairs an event-type name with its raw JSON schema bytes.
type schemaEntry struct {
	name string
	src  []byte
}

// newSchemaValidatorFromEntries is the testable core used by white-box
// tests that inject bad JSON, duplicate names, or invalid schemas — every
// call site only asserts on the error path, so this returns error alone.
func newSchemaValidatorFromEntries(entries []schemaEntry) error {
	compiler := jsonschema.NewCompiler()
	for _, e := range entries {
		url := "iam-event-schema:" + e.name
		var v any
		if err := json.Unmarshal(e.src, &v); err != nil {
			return fmt.Errorf("load event schema %q: %w", e.name, err)
		}
		if err := compiler.AddResource(url, v); err != nil {
			return fmt.Errorf("load event schema %q: %w", e.name, err)
		}
		if _, err := compiler.Compile(url); err != nil {
			return fmt.Errorf("compile event schema %q: %w", e.name, err)
		}
	}
	return nil
}

// Encode validates payload against eventType's schema and then delegates
// to inner. Unknown event types are rejected (fail-closed).
func (c *ValidatingCodec) Encode(ctx context.Context, eventType string, payload json.RawMessage) (encoded []byte, schemaVersionID string, err error) {
	c.mu.RLock()
	sch, ok := c.schemas[eventType]
	c.mu.RUnlock()
	if !ok {
		return nil, "", fmt.Errorf("no schema registered for event type %q — add it to eventschema.ByEventType", eventType)
	}
	var doc any
	if err := json.Unmarshal(payload, &doc); err != nil {
		return nil, "", fmt.Errorf("validate %s: payload is not JSON: %w", eventType, err)
	}
	if err := sch.Validate(doc); err != nil {
		return nil, "", fmt.Errorf("validate %s: %w", eventType, err)
	}
	return c.inner.Encode(ctx, eventType, payload)
}

// Decode delegates to inner — enqueue never decodes; this satisfies events.Codec.
func (c *ValidatingCodec) Decode(ctx context.Context, schemaID string, encoded []byte) (json.RawMessage, error) {
	return c.inner.Decode(ctx, schemaID, encoded)
}

// Validate checks payload against the schema registered for eventType.
func (c *ValidatingCodec) Validate(ctx context.Context, eventType string, payload json.RawMessage) error {
	_, _, err := c.Encode(ctx, eventType, payload)
	return err
}
