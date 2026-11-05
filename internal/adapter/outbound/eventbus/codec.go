package eventbus

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/eventschema"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/glueformat"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"go.opentelemetry.io/otel/attribute"
)

// GlueCodec implements platform-events' events.Codec directly
// (github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events) — no local
// Codec interface is defined here. The no-op case uses platform-events' own
// events.NoopCodec directly rather than a local duplicate. GlueCodec is
// injected via events.WithCodec at the SNS-publish step (see
// cmd/server/main.go), not at outbox-enqueue time:
// the transactional outbox always stores plain, validated JSON regardless of
// which codec is configured; wire-format encoding (e.g. the Glue header) is
// applied transiently by the SNS publisher immediately before publish.
//
// The Glue wire-format header itself (prepend/strip) lives in
// internal/glueformat. The inbound SQS consumer decodes other services'
// Glue-framed messages with platform-events' events.GlueDecodeCodec, which
// reads the same header.

// GlueCodec prepends the AWS Glue Schema Registry wire-format header to each payload:
//
//	[0x03][0x00][16-byte schema version UUID (big-endian)]
//
// Version resolution is by content, not recency: each schema's version UUID
// is looked up with GetSchemaByDefinition using this binary's own embedded
// schema (internal/eventschema.ByEventType), so every event is stamped with
// the version this binary actually produces — never merely the registry's
// latest, which runs ahead of the running code when a schema is registered
// before deploy (or after a rollback) and behind it when a deploy races
// schema-registry.yml. The UUID is fixed for the life of the process; there
// is no background refresh.
type GlueCodec struct {
	client       *glue.Client
	registryName string
	definitions  map[string][]byte // schemaName → embedded JSON Schema
	mu           sync.RWMutex
	versionCache map[string]string // schemaName → schema version UUID string
	tracer       gincommon.Tracer
}

var _ events.Codec = (*GlueCodec)(nil)

// NewGlueCodec creates a GlueCodec and resolves, for each name in
// schemaNames, the version whose definition matches this binary's embedded
// schema. Fails fast at startup if any lookup fails — including a
// definition not registered yet (a deploy that outran schema-registry.yml,
// which self-heals on the first restart after registration lands). Starting
// anyway would stamp events with a version that doesn't describe them.
func NewGlueCodec(ctx context.Context, client *glue.Client, registryName string, schemaNames []string) (*GlueCodec, error) {
	c := &GlueCodec{
		client:       client,
		registryName: registryName,
		definitions:  eventschema.ByEventType,
		versionCache: make(map[string]string, len(schemaNames)),
		tracer:       gincommon.NewTracer("iam-user-profile/glue"),
	}
	for _, name := range schemaNames {
		id, err := c.fetchVersionID(ctx, name)
		if err != nil {
			return nil, fmt.Errorf(
				"resolve glue schema %q in registry %q by definition: %w — "+
					"this binary's schema version isn't registered yet: wait for schema-registry.yml to register it, or run `make schema-verify`",
				name, registryName, err,
			)
		}
		c.versionCache[name] = id
	}
	return c, nil
}

// Encode looks up the cached schema version ID for schemaName, prepends the
// 18-byte Glue wire-format header to payload, and returns the schema version UUID
// so the caller can echo it into the envelope's schema_version field.
func (g *GlueCodec) Encode(ctx context.Context, schemaName string, payload json.RawMessage) ([]byte, string, error) {
	versionID, err := g.versionID(ctx, schemaName)
	if err != nil {
		return nil, "", fmt.Errorf("get glue schema version %q: %w", schemaName, err)
	}
	out, err := glueformat.PrependHeader(versionID, payload)
	if err != nil {
		return nil, "", err
	}
	return out, versionID, nil
}

// Decode strips the 18-byte Glue wire-format header from encoded and returns
// the remaining plain-JSON payload. The schemaID parameter is accepted for
// events.Codec interface compatibility but is not needed to strip the
// header — the schema version UUID is self-contained in the encoded bytes
// at offset 2:18 — so it is not cross-checked against anything here.
func (g *GlueCodec) Decode(_ context.Context, _ string, encoded []byte) (json.RawMessage, error) {
	return glueformat.StripHeader(encoded)
}

func (g *GlueCodec) versionID(ctx context.Context, schemaName string) (string, error) {
	g.mu.RLock()
	id, ok := g.versionCache[schemaName]
	g.mu.RUnlock()
	if ok {
		return id, nil
	}
	id, err := g.fetchVersionID(ctx, schemaName)
	if err != nil {
		return "", err
	}
	g.mu.Lock()
	g.versionCache[schemaName] = id
	g.mu.Unlock()
	return id, nil
}

func (g *GlueCodec) fetchVersionID(ctx context.Context, schemaName string) (string, error) {
	ctx, span := g.tracer.Start(ctx, "glue.get_schema_by_definition")
	span.SetAttributes(attribute.String("schema.name", schemaName), attribute.String("glue.registry", g.registryName))
	defer span.End()
	// schemaName IS the Glue registry schema name — no translation. Event
	// type constants (domain.EventUserProvisioned, etc.) are already
	// PascalCase and used verbatim, same as iam-delegation's convention.
	raw, ok := g.definitions[schemaName]
	if !ok {
		return "", fmt.Errorf("no embedded schema for %q", schemaName)
	}
	definition, err := registeredDefinition(raw)
	if err != nil {
		return "", fmt.Errorf("schema %q: %w", schemaName, err)
	}
	out, err := g.client.GetSchemaByDefinition(ctx, &glue.GetSchemaByDefinitionInput{
		SchemaId: &gluetypes.SchemaId{
			SchemaName:   &schemaName,
			RegistryName: &g.registryName,
		},
		SchemaDefinition: &definition,
	})
	if err != nil {
		return "", err
	}
	if out.SchemaVersionId == nil {
		return "", fmt.Errorf("nil SchemaVersionId for schema %q in registry %q", schemaName, g.registryName)
	}
	if out.Status != gluetypes.SchemaVersionStatusAvailable {
		return "", fmt.Errorf("schema %q version %s in registry %q is %s, not AVAILABLE", schemaName, *out.SchemaVersionId, g.registryName, out.Status)
	}
	return *out.SchemaVersionId, nil
}

// registeredDefinition returns raw in exactly the form schema-gov register
// uploads it: Python's json.dumps(schema, separators=(",", ":")) —
// compact, key order preserved, non-ASCII escaped as \uXXXX (ensure_ascii
// defaults to True). Sending the byte-identical string makes
// GetSchemaByDefinition match whether or not Glue normalises JSON
// definitions. TestRegisteredDefinition_MatchesSchemaGov pins this against
// real Python for every produced schema.
func registeredDefinition(raw []byte) (string, error) {
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return "", fmt.Errorf("compact schema: %w", err)
	}
	return asciiEscape(compact.Bytes()), nil
}

// asciiEscape rewrites every non-ASCII rune as a JSON \uXXXX escape
// (UTF-16 surrogate pairs above U+FFFF), matching Python's ensure_ascii.
// Non-ASCII can only appear inside JSON strings, so this is always safe.
func asciiEscape(b []byte) string {
	var out strings.Builder
	out.Grow(len(b))
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		b = b[size:]
		switch {
		case r < utf8.RuneSelf:
			out.WriteRune(r)
		case r > 0xFFFF:
			r -= 0x10000
			fmt.Fprintf(&out, "\\u%04x\\u%04x", 0xD800+(r>>10), 0xDC00+(r&0x3FF))
		default:
			fmt.Fprintf(&out, "\\u%04x", r)
		}
	}
	return out.String()
}
