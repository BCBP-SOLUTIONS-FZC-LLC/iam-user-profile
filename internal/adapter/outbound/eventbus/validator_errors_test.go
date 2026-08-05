// White-box tests for newSchemaValidatorFromEntries error paths.
// These must be in package eventbus (not events_test) to access unexported types.
package eventbus

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── newSchemaValidatorFromEntries error path tests ────────────────────────────

// TestNewSchemaValidatorFromEntries_BadJSON covers line 40:
// json.Unmarshal returns error when schema bytes are not valid JSON.
func TestNewSchemaValidatorFromEntries_BadJSON(t *testing.T) {
	entries := []schemaEntry{
		{name: "user.test", src: []byte(`{not valid json`)},
	}
	_, err := newSchemaValidatorFromEntries(entries)
	require.Error(t, err, "malformed JSON schema bytes must return error")
	assert.Contains(t, err.Error(), "user.test", "error must name the failing schema")
}

// TestNewSchemaValidatorFromEntries_DuplicateURL covers line 44:
// c.AddResource returns error when the same URL is registered twice.
func TestNewSchemaValidatorFromEntries_DuplicateURL(t *testing.T) {
	validSchema := []byte(`{"type":"object"}`)
	entries := []schemaEntry{
		{name: "user.test", src: validSchema},
		{name: "user.test", src: validSchema}, // duplicate name → same URL → AddResource fails
	}
	_, err := newSchemaValidatorFromEntries(entries)
	require.Error(t, err, "duplicate schema name must return error from AddResource")
	assert.Contains(t, err.Error(), "user.test")
}

// TestNewSchemaValidatorFromEntries_InvalidSchema covers line 48:
// c.Compile returns error when the schema JSON is valid but not a valid JSON Schema.
func TestNewSchemaValidatorFromEntries_InvalidSchema(t *testing.T) {
	// Valid JSON but references a non-existent $schema that causes Compile to fail.
	invalidSchema := []byte(`{"$ref": "iam-event-schema:nonexistent"}`)
	entries := []schemaEntry{
		{name: "user.test", src: invalidSchema},
	}
	_, err := newSchemaValidatorFromEntries(entries)
	require.Error(t, err, "schema with unresolvable $ref must fail at Compile")
	assert.Contains(t, err.Error(), "user.test")
}
