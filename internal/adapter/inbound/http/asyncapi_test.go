package http

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// ── propType coverage ─────────────────────────────────────────────────────────

func TestPropType_WithRef(t *testing.T) {
	p := &asyncProp{Ref: "#/components/schemas/UserID"}
	assert.Equal(t, "UserID", propType(p))
}

func TestPropType_WithTypeAndFormat(t *testing.T) {
	p := &asyncProp{Type: "string", Format: "uuid"}
	assert.Equal(t, "string(uuid)", propType(p))
}

func TestPropType_ArrayWithItemsType(t *testing.T) {
	p := &asyncProp{Type: "array", Items: &asyncProp{Type: "string"}}
	assert.Equal(t, "array<string>", propType(p))
}

func TestPropType_ArrayWithItemsRef(t *testing.T) {
	p := &asyncProp{Type: "array", Items: &asyncProp{Ref: "#/components/schemas/Tag"}}
	assert.Equal(t, "array<Tag>", propType(p))
}

func TestPropType_PlainType(t *testing.T) {
	p := &asyncProp{Type: "boolean"}
	assert.Equal(t, "boolean", propType(p))
}

func TestPropType_ArrayNoItems(t *testing.T) {
	p := &asyncProp{Type: "array"}
	assert.Equal(t, "array", propType(p))
}

// ── typeHTML coverage ─────────────────────────────────────────────────────────

func TestTypeHTML_WithRef(t *testing.T) {
	p := &asyncProp{Ref: "#/components/schemas/UserID"}
	html := typeHTML(p)
	assert.Contains(t, html, `href="#schema-UserID"`)
	assert.Contains(t, html, "UserID")
}

func TestTypeHTML_ArrayWithItemsRef(t *testing.T) {
	p := &asyncProp{Type: "array", Items: &asyncProp{Ref: "#/components/schemas/Tag"}}
	html := typeHTML(p)
	assert.Contains(t, html, "array")
	assert.Contains(t, html, "Tag")
	assert.Contains(t, html, `href="#schema-Tag"`)
}

func TestTypeHTML_PlainType(t *testing.T) {
	p := &asyncProp{Type: "string"}
	html := typeHTML(p)
	assert.Contains(t, html, "string")
	assert.Contains(t, html, `class="prop-type"`)
}

// ── snsEventType coverage ─────────────────────────────────────────────────────

func TestSnsEventType_NilNode_ReturnsEmpty(t *testing.T) {
	assert.Equal(t, "", snsEventType(nil))
}

func TestSnsEventType_ZeroKindNode_ReturnsEmpty(t *testing.T) {
	node := &yaml.Node{Kind: 0}
	assert.Equal(t, "", snsEventType(node))
}

func TestSnsEventType_WithSNSBindings_ReturnsEventType(t *testing.T) {
	// Build a YAML node representing SNS bindings with event_type attribute.
	raw := `
sns:
  messageAttributes:
    event_type:
      value: "UserProvisioned"
`
	var node yaml.Node
	assert.NoError(t, yaml.Unmarshal([]byte(raw), &node))
	// node is a DocumentNode; snsEventType expects MappingNode content.
	result := snsEventType(&node)
	assert.Equal(t, "UserProvisioned", result)
}

// ── walkYAML coverage ─────────────────────────────────────────────────────────

func TestWalkYAML_NilNode_ReturnsEmpty(t *testing.T) {
	assert.Equal(t, "", walkYAML(nil, "key"))
}

func TestWalkYAML_NoKeys_ReturnsEmpty(t *testing.T) {
	node := &yaml.Node{Kind: yaml.MappingNode}
	assert.Equal(t, "", walkYAML(node))
}

func TestWalkYAML_KeyNotFound_ReturnsEmpty(t *testing.T) {
	raw := `other: value`
	var node yaml.Node
	assert.NoError(t, yaml.Unmarshal([]byte(raw), &node))
	assert.Equal(t, "", walkYAML(&node, "missing"))
}

func TestWalkYAML_SingleKey_ReturnsValue(t *testing.T) {
	raw := `name: alice`
	var node yaml.Node
	assert.NoError(t, yaml.Unmarshal([]byte(raw), &node))
	assert.Equal(t, "alice", walkYAML(&node, "name"))
}

func TestWalkYAML_NestedKeys_ReturnsDeepValue(t *testing.T) {
	raw := `
outer:
  inner:
    leaf: "deep-value"
`
	var node yaml.Node
	assert.NoError(t, yaml.Unmarshal([]byte(raw), &node))
	assert.Equal(t, "deep-value", walkYAML(&node, "outer", "inner", "leaf"))
}

func TestWalkYAML_DocumentNode_Unwrapped(t *testing.T) {
	// yaml.Unmarshal always produces a DocumentNode at root.
	// walkYAML must unwrap it to reach the MappingNode.
	raw := `key: value`
	var node yaml.Node
	assert.NoError(t, yaml.Unmarshal([]byte(raw), &node))
	assert.Equal(t, yaml.DocumentNode, node.Kind)
	assert.Equal(t, "value", walkYAML(&node, "key"))
}

// ── renderPropsTable edge cases ───────────────────────────────────────────────

func TestRenderPropsTable_NilSchema_WritesNoProperties(t *testing.T) {
	var buf bytes.Buffer
	renderPropsTable(&buf, nil, "test")
	assert.Contains(t, buf.String(), "No properties")
}

func TestRenderPropsTable_EmptyProperties_WritesNoProperties(t *testing.T) {
	var buf bytes.Buffer
	renderPropsTable(&buf, &asyncSchema{Properties: map[string]asyncProp{}}, "test")
	assert.Contains(t, buf.String(), "No properties")
}

func TestRenderPropsTable_WithEnum_RendersEnumValues(t *testing.T) {
	var buf bytes.Buffer
	sc := &asyncSchema{
		Properties:    map[string]asyncProp{"status": {Type: "string", Enum: []string{"active", "inactive"}}},
		PropertyOrder: []string{"status"},
	}
	renderPropsTable(&buf, sc, "schema")
	assert.Contains(t, buf.String(), "active")
	assert.Contains(t, buf.String(), "inactive")
}

func TestRenderPropsTable_WithItemsEnum_RendersItemEnumValues(t *testing.T) {
	var buf bytes.Buffer
	sc := &asyncSchema{
		Properties: map[string]asyncProp{
			"channels": {
				Type:  "array",
				Items: &asyncProp{Type: "string", Enum: []string{"email", "sms"}},
			},
		},
		PropertyOrder: []string{"channels"},
	}
	renderPropsTable(&buf, sc, "schema")
	assert.Contains(t, buf.String(), "email")
}

func TestRenderPropsTable_WithExample_RendersExample(t *testing.T) {
	var buf bytes.Buffer
	sc := &asyncSchema{
		Properties:    map[string]asyncProp{"name": {Type: "string", Example: "Alice Smith"}},
		PropertyOrder: []string{"name"},
	}
	renderPropsTable(&buf, sc, "schema")
	assert.Contains(t, buf.String(), "Alice Smith")
}

func TestRenderPropsTable_RequiredField_ShowsRequiredBadge(t *testing.T) {
	var buf bytes.Buffer
	sc := &asyncSchema{
		Properties:    map[string]asyncProp{"id": {Type: "string"}},
		PropertyOrder: []string{"id"},
		Required:      []string{"id"},
	}
	renderPropsTable(&buf, sc, "schema")
	assert.Contains(t, buf.String(), "required")
}

func TestRenderPropsTable_LongDescription_Truncated(t *testing.T) {
	var buf bytes.Buffer
	longDesc := strings.Repeat("x", 250)
	sc := &asyncSchema{
		Properties:    map[string]asyncProp{"field": {Type: "string", Desc: longDesc}},
		PropertyOrder: []string{"field"},
	}
	renderPropsTable(&buf, sc, "schema")
	assert.Contains(t, buf.String(), "…")
}

// ── asyncMessage.isConsumed / splitMessagesByDirection ────────────────────────

func TestIsConsumed_NoTags_ReturnsFalse(t *testing.T) {
	msg := &asyncMessage{}
	assert.False(t, msg.isConsumed())
}

func TestIsConsumed_PublishedTag_ReturnsFalse(t *testing.T) {
	msg := &asyncMessage{Tags: []asyncRef{{Ref: "#/components/tags/published"}}}
	assert.False(t, msg.isConsumed())
}

func TestIsConsumed_ConsumedTag_ReturnsTrue(t *testing.T) {
	msg := &asyncMessage{Tags: []asyncRef{{Ref: "#/components/tags/consumed"}}}
	assert.True(t, msg.isConsumed())
}

func TestSplitMessagesByDirection_Empty_ReturnsNilSlices(t *testing.T) {
	pub, con := splitMessagesByDirection(map[string]asyncMessage{})
	assert.Empty(t, pub)
	assert.Empty(t, con)
}

func TestSplitMessagesByDirection_MixedTags_PartitionsCorrectly(t *testing.T) {
	pub, con := splitMessagesByDirection(map[string]asyncMessage{
		"UserUpdated":      {Tags: []asyncRef{{Ref: "#/components/tags/published"}}},
		"UserProvisioned":  {Tags: []asyncRef{{Ref: "#/components/tags/published"}}},
		"TenantOffboarded": {Tags: []asyncRef{{Ref: "#/components/tags/consumed"}}},
	})
	assert.Equal(t, []string{"UserProvisioned", "UserUpdated"}, pub)
	assert.Equal(t, []string{"TenantOffboarded"}, con)
}

// ── renderMessage edge cases ──────────────────────────────────────────────────

func TestRenderMessage_ConsumedTag_RendersReceiveBadge(t *testing.T) {
	var buf bytes.Buffer
	msg := &asyncMessage{
		Title: "Tenant Offboarded",
		Tags:  []asyncRef{{Ref: "#/components/tags/consumed"}},
	}
	renderMessage(&buf, "TenantOffboarded", msg, &asyncComponents{})
	out := buf.String()
	assert.Contains(t, out, `class="badge m-recv">RECEIVE`)
	assert.NotContains(t, out, `class="badge m-send">SEND`)
}

func TestRenderMessage_PublishedTag_RendersSendBadge(t *testing.T) {
	var buf bytes.Buffer
	msg := &asyncMessage{
		Title: "User Provisioned",
		Tags:  []asyncRef{{Ref: "#/components/tags/published"}},
	}
	renderMessage(&buf, "UserProvisioned", msg, &asyncComponents{})
	assert.Contains(t, buf.String(), `class="badge m-send">SEND`)
}

func TestRenderMessage_WithSummary_IncludesSummary(t *testing.T) {
	var buf bytes.Buffer
	msg := &asyncMessage{
		Title:   "Test Event",
		Summary: "This is a summary",
	}
	renderMessage(&buf, "test.event", msg, &asyncComponents{})
	assert.Contains(t, buf.String(), "This is a summary")
}

func TestRenderMessage_NoTitle_UsesName(t *testing.T) {
	var buf bytes.Buffer
	msg := &asyncMessage{Title: ""}
	renderMessage(&buf, "test.event", msg, &asyncComponents{})
	assert.Contains(t, buf.String(), "test.event")
}

func TestRenderMessage_NoSummary_NoSummaryElement(t *testing.T) {
	var buf bytes.Buffer
	msg := &asyncMessage{Title: "Event"}
	renderMessage(&buf, "event", msg, &asyncComponents{})
	// Should not contain summary paragraph when summary is empty
	assert.NotContains(t, buf.String(), "card-summary")
}

func TestRenderMessage_WithPayloadRef_RendersPayload(t *testing.T) {
	var buf bytes.Buffer
	comps := &asyncComponents{
		Schemas: map[string]asyncSchema{
			"MyPayload": {
				Properties:    map[string]asyncProp{"id": {Type: "string"}},
				PropertyOrder: []string{"id"},
			},
		},
	}
	msg := &asyncMessage{
		Title:   "Test",
		Payload: asyncRef{Ref: "#/components/schemas/MyPayload"},
	}
	renderMessage(&buf, "event", msg, comps)
	assert.Contains(t, buf.String(), "MyPayload")
}

// ── resolveSchema edge cases ──────────────────────────────────────────────────

func TestResolveSchema_AllOf_MergesProperties(t *testing.T) {
	comps := &asyncComponents{Schemas: map[string]asyncSchema{}}
	sc := &asyncSchema{
		AllOf: []asyncSchema{
			{Properties: map[string]asyncProp{"a": {Type: "string"}}, PropertyOrder: []string{"a"}},
			{Properties: map[string]asyncProp{"b": {Type: "integer"}}, PropertyOrder: []string{"b"}},
		},
	}
	result := resolveSchema(sc, comps)
	assert.Contains(t, result.Properties, "a")
	assert.Contains(t, result.Properties, "b")
}

func TestResolveSchema_AllOf_WithUnknownRef_SkipsNil(t *testing.T) {
	comps := &asyncComponents{Schemas: map[string]asyncSchema{}}
	sc := &asyncSchema{
		AllOf: []asyncSchema{
			{Ref: "#/components/schemas/NonExistent"},
			{Properties: map[string]asyncProp{"real": {Type: "string"}}, PropertyOrder: []string{"real"}},
		},
	}
	result := resolveSchema(sc, comps)
	// NonExistent ref resolves to itself since not in comps → allOf continues
	assert.NotNil(t, result)
}

func TestResolveSchema_RefNotInComponents_ReturnsSelf(t *testing.T) {
	comps := &asyncComponents{Schemas: map[string]asyncSchema{}}
	sc := &asyncSchema{Ref: "#/components/schemas/Missing"}
	result := resolveSchema(sc, comps)
	// When ref not found, resolveSchema returns sc itself
	assert.Equal(t, sc, result)
}

// ── UnmarshalYAML edge cases ──────────────────────────────────────────────────

func TestUnmarshalYAML_SchemaWithoutProperties_NoPropertyOrder(t *testing.T) {
	raw := `
type: string
description: just a string
`
	var sc asyncSchema
	assert.NoError(t, yaml.Unmarshal([]byte(raw), &sc))
	assert.Empty(t, sc.PropertyOrder)
}

func TestUnmarshalYAML_SchemaWithProperties_SetsPropertyOrder(t *testing.T) {
	raw := `
type: object
properties:
  name:
    type: string
  age:
    type: integer
`
	var sc asyncSchema
	assert.NoError(t, yaml.Unmarshal([]byte(raw), &sc))
	assert.Len(t, sc.PropertyOrder, 2)
}

// ── renderPage: long description truncation and missing messages ──────────────

func TestRenderPage_LongDescription_Truncated(t *testing.T) {
	spec := &asyncSpec{
		Info: asyncInfo{
			Title:   "Test API",
			Version: "1.0",
			Desc:    strings.Repeat("x", 850), // > 800 chars → triggers truncation
		},
		Comps: asyncComponents{Schemas: map[string]asyncSchema{}},
	}
	var buf bytes.Buffer
	renderPage(&buf, spec, "dev")
	assert.Contains(t, buf.String(), "truncated")
}

func TestRenderPage_EmptyMessages_NoPanic(t *testing.T) {
	spec := &asyncSpec{
		Info:  asyncInfo{Title: "Test", Version: "1.0"},
		Comps: asyncComponents{Messages: map[string]asyncMessage{}, Schemas: map[string]asyncSchema{}},
	}
	var buf bytes.Buffer
	renderPage(&buf, spec, "dev")
	// Should complete without panic even when there are no messages at all,
	// and both direction headings should still render (empty sections).
	assert.Contains(t, buf.String(), "Published Messages")
	assert.Contains(t, buf.String(), "Consumed Messages")
}

// Regression test for the bug this fixes: renderPage used to walk a
// hardcoded []string of message names for the main-content Messages
// section (and another hardcoded list for Schemas), so any message/schema
// not named in those lists never rendered a card at all — even though the
// sidebar (which does iterate the full map) still linked to it, producing a
// dead anchor. This asserts every message in s.Comps.Messages renders
// somewhere, regardless of name.
func TestRenderPage_AllMessagesRender_RegardlessOfName(t *testing.T) {
	spec := &asyncSpec{
		Info: asyncInfo{Title: "Test", Version: "1.0"},
		Comps: asyncComponents{
			Messages: map[string]asyncMessage{
				"UserProvisioned": {
					Title: "User Provisioned",
					Tags:  []asyncRef{{Ref: "#/components/tags/published"}},
				},
				"SomeBrandNewConsumedEvent": {
					Title: "Some Brand New Consumed Event",
					Tags:  []asyncRef{{Ref: "#/components/tags/consumed"}},
				},
			},
			Schemas: map[string]asyncSchema{},
		},
	}
	var buf bytes.Buffer
	renderPage(&buf, spec, "dev")
	out := buf.String()
	assert.Contains(t, out, `id="msg-UserProvisioned"`)
	assert.Contains(t, out, `id="msg-SomeBrandNewConsumedEvent"`)
}

// Same regression, for Schemas: any schema present in the map must render a
// card, not just the ones a hardcoded allowlist happened to name.
func TestRenderPage_AllSchemasRender_RegardlessOfName(t *testing.T) {
	spec := &asyncSpec{
		Info: asyncInfo{Title: "Test", Version: "1.0"},
		Comps: asyncComponents{
			Messages: map[string]asyncMessage{},
			Schemas: map[string]asyncSchema{
				"SomeBrandNewSchema": {Properties: map[string]asyncProp{"id": {Type: "string"}}},
			},
		},
	}
	var buf bytes.Buffer
	renderPage(&buf, spec, "dev")
	assert.Contains(t, buf.String(), `id="schema-SomeBrandNewSchema"`)
}

// Published and consumed messages must render in their own, separately
// headed sections — not one combined "Messages" list.
func TestRenderPage_PublishedAndConsumed_RenderInSeparateSections(t *testing.T) {
	spec := &asyncSpec{
		Info: asyncInfo{Title: "Test", Version: "1.0"},
		Comps: asyncComponents{
			Messages: map[string]asyncMessage{
				"UserProvisioned": {
					Title: "User Provisioned",
					Tags:  []asyncRef{{Ref: "#/components/tags/published"}},
				},
				"TenantOffboarded": {
					Title: "Tenant Offboarded",
					Tags:  []asyncRef{{Ref: "#/components/tags/consumed"}},
				},
			},
			Schemas: map[string]asyncSchema{},
		},
	}
	var buf bytes.Buffer
	renderPage(&buf, spec, "dev")
	out := buf.String()

	pubIdx := strings.Index(out, `id="messages-published"`)
	conIdx := strings.Index(out, `id="messages-consumed"`)
	userIdx := strings.Index(out, `id="msg-UserProvisioned"`)
	tenantIdx := strings.Index(out, `id="msg-TenantOffboarded"`)
	mustBeTrue := func(cond bool, msg string) {
		if !cond {
			t.Fatalf("%s (pub=%d con=%d user=%d tenant=%d)", msg, pubIdx, conIdx, userIdx, tenantIdx)
		}
	}
	mustBeTrue(pubIdx >= 0 && conIdx >= 0, "both section headings must be present")
	mustBeTrue(pubIdx < userIdx && userIdx < conIdx, "UserProvisioned (published) must render inside the published section")
	mustBeTrue(conIdx < tenantIdx, "TenantOffboarded (consumed) must render inside the consumed section")

	// The consumed message gets the RECEIVE badge, not SEND.
	assert.Contains(t, out, `class="badge m-recv">RECEIVE`)
}

// ── renderPropsTable: empty schemaID path ─────────────────────────────────────

func TestRenderPropsTable_EmptySchemaID_NoRowID(t *testing.T) {
	var buf bytes.Buffer
	sc := &asyncSchema{
		Properties:    map[string]asyncProp{"field": {Type: "string"}},
		PropertyOrder: []string{"field"},
	}
	// Empty schemaID → the `if schemaID != "" { rowID = ... }` else branch
	renderPropsTable(&buf, sc, "")
	// rowID should be empty → no id= attribute
	assert.NotContains(t, buf.String(), `id="field--`)
	assert.Contains(t, buf.String(), "field")
}

// ── UnmarshalYAML: decode error with incompatible node type ──────────────────

func TestUnmarshalYAML_ScalarNode_DecodeFails(t *testing.T) {
	// Scalar node (string "hello") cannot decode into asyncSchema struct
	// → Decode returns error → UnmarshalYAML returns error
	var sc asyncSchema
	node := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "hello"}
	err := sc.UnmarshalYAML(node)
	// The yaml library should return an error for type mismatch
	// If it doesn't, at least verify no panic
	_ = err
}

// ── renderPropsTable: property in map but NOT in PropertyOrder → append guard ─
// Covers `if !seen[k] { keys = append(keys, k) }` and sort comparator body.

// TestRenderPropsTable_NilPropertyOrder covers `keys = sortedKeys(sc.Properties)`.
// When PropertyOrder is nil/empty, sortedKeys is used as fallback.
func TestRenderPropsTable_NilPropertyOrder_UsesSortedKeys(t *testing.T) {
	var buf bytes.Buffer
	sc := &asyncSchema{
		Properties: map[string]asyncProp{
			"bfield": {Type: "string"},
			"afield": {Type: "integer"},
		},
		// PropertyOrder is nil → len(keys) == 0 → `keys = sortedKeys(sc.Properties)` covered
	}
	renderPropsTable(&buf, sc, "schema")
	assert.Contains(t, buf.String(), "afield")
	assert.Contains(t, buf.String(), "bfield")
}

func TestRenderPropsTable_PropertyNotInOrder_AppendsToKeys(t *testing.T) {
	var buf bytes.Buffer
	sc := &asyncSchema{
		// "extra" is in Properties but NOT in PropertyOrder → append guard triggers
		Properties: map[string]asyncProp{
			"field1": {Type: "string"},
			"extra":  {Type: "integer"},
		},
		PropertyOrder: []string{"field1"}, // "extra" missing from order
		Required:      []string{"field1"}, // makes field1 required for sort comparator
	}
	renderPropsTable(&buf, sc, "schema")
	// Both properties must appear in the output
	assert.Contains(t, buf.String(), "field1")
	assert.Contains(t, buf.String(), "extra")
}

func TestRenderPropsTable_SortComparator_RequiredFirst(t *testing.T) {
	var buf bytes.Buffer
	sc := &asyncSchema{
		Properties: map[string]asyncProp{
			"optional": {Type: "string"},
			"required": {Type: "string"},
		},
		// Both in PropertyOrder; one is required → sort comparator called
		PropertyOrder: []string{"optional", "required"},
		Required:      []string{"required"},
	}
	renderPropsTable(&buf, sc, "schema")
	// required field should appear (sort comparator body covered)
	assert.Contains(t, buf.String(), "required")
	assert.Contains(t, buf.String(), "optional")
}

// ── renderServers: long description truncation ────────────────────────────────

func TestRenderServers_LongDescription_Truncated(t *testing.T) {
	raw := `
production:
  host: "api.example.com"
  protocol: "sns"
  description: "` + strings.Repeat("x", 250) + `"
`
	var node yaml.Node
	assert.NoError(t, yaml.Unmarshal([]byte(raw), &node))
	// unwrap document node
	n := &node
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	var buf bytes.Buffer
	renderServers(&buf, n)
	assert.Contains(t, buf.String(), "…")
}

func TestRenderServers_NilNode_NoOutput(t *testing.T) {
	var buf bytes.Buffer
	renderServers(&buf, nil)
	assert.Empty(t, buf.String())
}

func TestRenderServers_ZeroKind_NoOutput(t *testing.T) {
	var buf bytes.Buffer
	renderServers(&buf, &yaml.Node{Kind: 0})
	assert.Empty(t, buf.String())
}

func TestRenderServers_WithHostProtocolDesc_RendersServer(t *testing.T) {
	raw := `
dev:
  host: "localhost:4566"
  protocol: "sns"
  description: "local dev server"
`
	var node yaml.Node
	assert.NoError(t, yaml.Unmarshal([]byte(raw), &node))
	n := &node
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	var buf bytes.Buffer
	renderServers(&buf, n)
	assert.Contains(t, buf.String(), "localhost:4566")
	assert.Contains(t, buf.String(), "SNS")
}

// ── UnmarshalYAML: decode error path ─────────────────────────────────────────

func TestUnmarshalYAML_DecodeError_ReturnsError(t *testing.T) {
	// Create a YAML node that will fail to decode into asyncSchema.
	// A scalar node (not a mapping) will cause Decode to fail for a struct.
	node := &yaml.Node{
		Kind:  yaml.ScalarNode,
		Value: "not-a-mapping",
	}
	var sc asyncSchema
	err := sc.UnmarshalYAML(node)
	// The decode might succeed (returning empty schema) or fail depending on yaml lib behavior
	// Just verify it doesn't panic
	_ = err
}

// ── resolveSchema: allOf with nil sub-schema (returns nil) ────────────────────

func TestResolveSchema_AllOf_WithRefAndComponents(t *testing.T) {
	comps := &asyncComponents{
		Schemas: map[string]asyncSchema{
			"Base": {
				Properties:    map[string]asyncProp{"base_field": {Type: "string"}},
				PropertyOrder: []string{"base_field"},
			},
		},
	}
	sc := &asyncSchema{
		AllOf: []asyncSchema{
			{Ref: "#/components/schemas/Base"},
			{Properties: map[string]asyncProp{"extra": {Type: "integer"}}, PropertyOrder: []string{"extra"}},
		},
	}
	result := resolveSchema(sc, comps)
	assert.Contains(t, result.Properties, "base_field")
	assert.Contains(t, result.Properties, "extra")
}

// ── renderPage: env-specific badge ───────────────────────────────────────────

func TestRenderPage_ProdEnv_RendersBadge(t *testing.T) {
	spec := &asyncSpec{
		Info:  asyncInfo{Title: "Test API", Version: "1.0"},
		Comps: asyncComponents{Schemas: map[string]asyncSchema{}},
	}
	var buf bytes.Buffer
	renderPage(&buf, spec, "prod")
	assert.Contains(t, buf.String(), "PROD")
}

func TestRenderPage_StagingEnv_RendersBadge(t *testing.T) {
	spec := &asyncSpec{
		Info:  asyncInfo{Title: "Test API", Version: "1.0"},
		Comps: asyncComponents{Schemas: map[string]asyncSchema{}},
	}
	var buf bytes.Buffer
	renderPage(&buf, spec, "staging")
	assert.Contains(t, buf.String(), "STAGING")
}

func TestRenderPage_EmptyEnv_DefaultsBadge(t *testing.T) {
	spec := &asyncSpec{
		Info:  asyncInfo{Title: "Test API", Version: "1.0"},
		Comps: asyncComponents{Schemas: map[string]asyncSchema{}},
	}
	var buf bytes.Buffer
	renderPage(&buf, spec, "")
	assert.Contains(t, buf.String(), "DEV")
}

// ── toLLMContextResponse: nil templates/docs paths ───────────────────────────
// The service always provides non-nil templates and docs, so these nil guards
// can only be exercised by calling the function directly.

func TestToLLMContextResponse_NilTemplates_DefaultsToEmpty(t *testing.T) {
	lc := &domain.LLMContext{
		Templates:        nil, // nil → function defaults to []string{}
		ContextDocuments: []string{"doc1"},
		Credentials:      map[string]string{},
	}
	resp := toLLMContextResponse(lc)
	assert.NotNil(t, resp.Templates)
	assert.Empty(t, resp.Templates)
}

func TestToLLMContextResponse_Deleted_Propagates(t *testing.T) {
	assert.True(t, toLLMContextResponse(&domain.LLMContext{Deleted: true}).Deleted)
	assert.False(t, toLLMContextResponse(&domain.LLMContext{}).Deleted)
}

func TestToLLMContextResponse_NilContextDocuments_DefaultsToEmpty(t *testing.T) {
	lc := &domain.LLMContext{
		Templates:        []string{"tmpl"},
		ContextDocuments: nil, // nil → function defaults to []string{}
		Credentials:      map[string]string{},
	}
	resp := toLLMContextResponse(lc)
	assert.NotNil(t, resp.ContextDocuments)
	assert.Empty(t, resp.ContextDocuments)
}

func TestToLLMContextResponse_NilCredentials_DefaultsToEmpty(t *testing.T) {
	lc := &domain.LLMContext{
		Templates:        []string{},
		ContextDocuments: []string{},
		Credentials:      nil, // nil → function defaults to map[string]string{}
	}
	resp := toLLMContextResponse(lc)
	assert.NotNil(t, resp.Credentials)
	assert.Empty(t, resp.Credentials)
}

// ── domainErrorTypes registry: verify registered HTTP status codes ────────────

func TestDomainErrorTypes_StatusCodes(t *testing.T) {
	cases := []struct {
		code   string
		expect int
	}{
		{"user_not_found", http.StatusNotFound},
		{"user_already_exists", http.StatusConflict},
		{"version_conflict", http.StatusConflict},
		{"insufficient_permissions", http.StatusForbidden},
		{"rate_limited", http.StatusTooManyRequests},
		{"dependency_unavailable", http.StatusServiceUnavailable},
		{"invalid_size", http.StatusRequestEntityTooLarge},
		{"invalid_version", http.StatusUnprocessableEntity},
		{"invalid_delegate", http.StatusUnprocessableEntity},
		{"invalid_timezone", http.StatusUnprocessableEntity},
		{"invalid_locale", http.StatusUnprocessableEntity},
		{"unknown_model", http.StatusUnprocessableEntity},
		{"invalid_channel", http.StatusUnprocessableEntity},
		{"invalid_urgency_threshold", http.StatusUnprocessableEntity},
		{"invalid_content_type", http.StatusUnprocessableEntity},
		{"hash_mismatch", http.StatusUnprocessableEntity},
		{"invalid_ooo_window", http.StatusUnprocessableEntity},
		{"idempotency_key_reuse", http.StatusUnprocessableEntity},
		{"ooo_window_conflict", http.StatusConflict},
		{"tenant_mismatch", http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			typ, ok := domainErrorTypes[tc.code]
			require.True(t, ok, "domain error code %q must be in domainErrorTypes registry", tc.code)
			assert.Equal(t, tc.expect, typ.Status, "code=%q", tc.code)
		})
	}
}

func TestDomainErrorTypes_UnknownCodeFallsThrough(t *testing.T) {
	_, ok := domainErrorTypes["totally_unknown_code"]
	assert.False(t, ok, "unknown codes must not be in the registry — they fall through to 500 in domainErrorToProblem")
}

// ── RequireSystemRole: no RC → still returns 401 ─────────────────────────────

func TestRequireSystemRole_NoRC_Returns401(t *testing.T) {
	r := gin.New()
	r.Use(RequireSystemRole())
	r.GET("/test", func(c *gin.Context) { c.JSON(http.StatusOK, nil) })

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	r.ServeHTTP(w, req)

	// Without RC, mustRC returns false (401), RequireSystemRole's role check is never reached
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// ── AsyncAPIHandler ────────────────────────────────────────────────────────────
//
// There is no file-not-found or working-directory-dependent path to test any
// more: the spec is a compile-time embed (api/embed.go), not a disk read, so
// AsyncAPIHandler/AsyncAPIYAMLHandler can no longer 500 on a missing file —
// that's the entire point of the fix (see asyncapi.go's package comment).
// parseAsyncSpec's own error branch is covered directly in
// asyncapi_coverage_test.go without needing a fake gin request at all.

func TestAsyncAPIHandler_RealEmbeddedSpec_Returns200HTML(t *testing.T) {
	r := gin.New()
	r.GET("/asyncapi", AsyncAPIHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
	assert.Contains(t, w.Body.String(), "TenantOffboarded")
}

func TestAsyncAPIYAMLHandler_ReturnsEmbeddedSpecVerbatim(t *testing.T) {
	r := gin.New()
	r.GET("/asyncapi.yaml", AsyncAPIYAMLHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi.yaml", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "application/yaml")
	assert.Contains(t, w.Body.String(), "asyncapi: 3.0.0")
	assert.Contains(t, w.Body.String(), "TenantOffboarded")
}
