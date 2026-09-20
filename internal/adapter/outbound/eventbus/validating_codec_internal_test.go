package eventbus

// validating_codec_internal_test.go — white-box tests for unexported functions
// in validating_codec.go and the NewValidatingCodec error path.
//
// Covers:
//   - validating_codec.go:47    — NewValidatingCodec: return nil, err when compileSchema fails
//   - validating_codec.go:63-65 — compileSchema: json.Unmarshal error path
//   - validating_codec.go:66-68 — compileSchema: compiler.AddResource error path (duplicate name)
//   - validating_codec.go:70-72 — compileSchema: compiler.Compile error path (bad $ref)
//   - validating_codec.go:100   — newSchemaValidatorFromEntries: Compile error path

import (
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/eventschema"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── compileSchema internal tests ──────────────────────────────────────────────

// TestCompileSchema_InvalidJSON covers validating_codec.go:63-65.
// Passing bytes that are not valid JSON causes json.Unmarshal to fail.
func TestCompileSchema_InvalidJSON(t *testing.T) {
	compiler := jsonschema.NewCompiler()
	_, err := compileSchema(compiler, "test.schema", []byte("{not valid json"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse embedded schema", "error must mention schema name")
}

// TestCompileSchema_CompileError covers validating_codec.go:70-72.
// A JSON schema with an unresolvable $ref causes compiler.Compile to fail.
func TestCompileSchema_CompileError(t *testing.T) {
	// A valid JSON schema that references a non-existent external schema.
	// The compiler can AddResource this successfully, but Compile fails when
	// it tries to resolve the $ref to a URL it doesn't know.
	badSchema := `{"$ref": "http://nonexistent.invalid/schema-that-does-not-exist"}`
	compiler := jsonschema.NewCompiler()
	_, err := compileSchema(compiler, "bad.schema", []byte(badSchema))
	require.Error(t, err, "unresolvable $ref must cause Compile to fail")
	assert.Contains(t, err.Error(), "compile schema", "error must mention compile step")
}

// TestCompileSchema_AddResourceError covers validating_codec.go:66-68.
// Adding the same URL to the compiler twice triggers ResourceExistsError.
func TestCompileSchema_AddResourceError(t *testing.T) {
	compiler := jsonschema.NewCompiler()
	// Add a valid schema once — must succeed.
	validSchema := []byte(`{"type": "object"}`)
	_, err := compileSchema(compiler, "urn:test:duplicate-schema", validSchema)
	require.NoError(t, err, "first AddResource must succeed")

	// Adding the same name again → ResourceExistsError from AddResource.
	_, err = compileSchema(compiler, "urn:test:duplicate-schema", validSchema)
	require.Error(t, err, "duplicate resource name must fail AddResource")
	assert.Contains(t, err.Error(), "add schema resource", "error must mention add step")
}

// ── newSchemaValidatorFromEntries internal tests ──────────────────────────────

// TestNewSchemaValidatorFromEntries_InvalidJSON covers the json.Unmarshal
// error path in newSchemaValidatorFromEntries (line 90-92 in validating_codec.go,
// which is the analogue inside the helper).
func TestNewSchemaValidatorFromEntries_InvalidJSON(t *testing.T) {
	err := newSchemaValidatorFromEntries([]schemaEntry{
		{name: "bad.event", src: []byte("{invalid json")},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "load event schema")
}

// TestNewSchemaValidatorFromEntries_CompileError covers validating_codec.go:100
// (the Compile error path in newSchemaValidatorFromEntries).
// A schema with an unresolvable $ref compiles the JSON fine but fails at Compile.
func TestNewSchemaValidatorFromEntries_CompileError(t *testing.T) {
	err := newSchemaValidatorFromEntries([]schemaEntry{
		{
			name: "bad.event",
			src:  []byte(`{"$ref": "http://nonexistent.invalid/schema-that-does-not-exist"}`),
		},
	})
	require.Error(t, err, "unresolvable $ref in newSchemaValidatorFromEntries must return error")
	assert.Contains(t, err.Error(), "compile event schema", "error must mention compile step")
}

// ── NewValidatingCodec error path ─────────────────────────────────────────────

// TestNewValidatingCodec_SchemaCompileError covers validating_codec.go:47-49
// (NewValidatingCodec returns nil, err when compileSchema fails for an entry
// in eventschema.ByEventType). We temporarily inject a bad schema entry into
// the global map to force the failure path.
//
// NOTE: This test MUST NOT be run in parallel because it mutates the global
// eventschema.ByEventType map. Registering bad data in parallel with other
// schema-validation tests could produce spurious failures.
func TestNewValidatingCodec_SchemaCompileError(t *testing.T) {
	// NOT t.Parallel() — mutates global state.
	const badKey = "test.coverage.bad"
	eventschema.ByEventType[badKey] = []byte("{invalid json — forces compileSchema to fail")
	t.Cleanup(func() { delete(eventschema.ByEventType, badKey) })

	_, err := NewValidatingCodec(events.NoopCodec{})
	require.Error(t, err, "NewValidatingCodec must return error when a schema entry is invalid")
}
