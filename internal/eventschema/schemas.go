// Package eventschema embeds the JSON Schema definitions for every iam-user-events
// payload type and exposes a compiled registry that validates JSON bytes before
// they are written to the outbox. Schemas are extracted from api/asyncapi.yaml;
// the source of truth for the event contract remains the AsyncAPI spec.
package eventschema

import (
	_ "embed"
	"fmt"
	"strings"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed user.provisioned.json
var userProvisioned []byte

//go:embed user.updated.json
var userUpdated []byte

//go:embed user.availability.changed.json
var userAvailabilityChanged []byte

//go:embed user.deleted.json
var userDeleted []byte

// all maps every registered event type to its raw JSON Schema bytes.
// Add new event types here when the AsyncAPI spec gains new message types.
var all = map[string][]byte{
	"user.provisioned":          userProvisioned,
	"user.updated":              userUpdated,
	"user.availability.changed": userAvailabilityChanged,
	"user.deleted":              userDeleted,
}

// Raw returns the raw JSON Schema bytes for the given event type.
// Returns nil when no schema is registered for that event type.
func Raw(eventType string) []byte {
	return all[eventType]
}

// Compiled is a registry of pre-compiled JSON Schema validators keyed by event type.
// Build once at startup via Compile() and reuse across requests — compilation is
// expensive; validation is cheap.
type Compiled map[string]*jsonschema.Schema

// Compile loads and compiles every registered event schema. Returns an error if
// any schema is malformed — this is a programming error and should panic at startup.
func Compile() (Compiled, error) {
	c := jsonschema.NewCompiler()
	// Draft-07 is the dialect used in api/asyncapi.yaml; pin it explicitly so the
	// compiled schemas don't silently switch dialect if the library default changes.
	c.DefaultDraft(jsonschema.Draft7)
	// Format assertions are mandatory in draft-07; enable them so uuid/email/date-time
	// format strings are validated and not just treated as annotations.
	c.AssertFormat()

	registered := make(Compiled, len(all))
	for name, raw := range all {
		doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
		if err != nil {
			return nil, fmt.Errorf("parse schema %q: %w", name, err)
		}
		url := schemaURL(name)
		if err := c.AddResource(url, doc); err != nil {
			return nil, fmt.Errorf("register schema %q: %w", name, err)
		}
		sch, err := c.Compile(url)
		if err != nil {
			return nil, fmt.Errorf("compile schema %q: %w", name, err)
		}
		registered[name] = sch
	}
	return registered, nil
}

// Validate validates a raw JSON payload against the schema for the given event type.
// Returns nil when:
//   - the payload is schema-valid, or
//   - no schema is registered for the event type (forward-compat: new event types
//     deployed before their schemas are added pass through without rejection).
//
// Returns a descriptive error when the payload violates the registered schema.
func (c Compiled) Validate(eventType string, payload []byte) error {
	sch, ok := c[eventType]
	if !ok {
		return nil
	}
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(payload)))
	if err != nil {
		return fmt.Errorf("event %q: invalid JSON payload: %w", eventType, err)
	}
	if err := sch.Validate(doc); err != nil {
		return fmt.Errorf("event %q payload violates schema: %w", eventType, err)
	}
	return nil
}

func schemaURL(eventType string) string {
	return "https://schemas.iam-user-profile.internal/" + eventType + ".json"
}
