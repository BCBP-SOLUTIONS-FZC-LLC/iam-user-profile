package eventbus

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/google/uuid"
)

const (
	// glueHeaderVersion is the magic byte for the AWS Glue Schema Registry wire format.
	glueHeaderVersion byte = 0x03
	// glueNoCompression signals an uncompressed payload.
	glueNoCompression byte = 0x00
	// glueHeaderSize = 1 (version) + 1 (compression) + 16 (schema version UUID) = 18 bytes.
	glueHeaderSize = 18
)

// GlueCodec and NoopCodec implement platform-events' events.Codec directly
// (github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events) — no local
// Codec interface is defined here. They are injected via events.WithCodec at
// the SNS-publish step (see cmd/server/main.go), not at outbox-enqueue time:
// the transactional outbox always stores plain, validated JSON regardless of
// which codec is configured; wire-format encoding (e.g. the Glue header) is
// applied transiently by the SNS publisher immediately before publish.

// Logger is the structured logging interface eventbus adapters use.
// Matches platform-gincommon's port.Logger shape so the same Zap-backed
// logger built in main.go satisfies it directly.
type Logger interface {
	Debug(msg string, fields map[string]interface{})
	Info(msg string, fields map[string]interface{})
	Warn(msg string, fields map[string]interface{})
	Error(msg string, fields map[string]interface{})
}

// GlueCodec prepends the AWS Glue Schema Registry wire-format header to each payload:
//
//	[0x03][0x00][16-byte schema version UUID (big-endian)]
//
// Schema version IDs are fetched from Glue at startup and cached in memory.
// A cache miss triggers a fresh lookup; the result is stored for subsequent calls.
// log is optional — see WithLogger on GlueCodec.
type GlueCodec struct {
	client       *glue.Client
	registryName string
	mu           sync.RWMutex
	versionCache map[string]string // schemaName → schema version UUID string
	log          Logger            // optional — see WithLogger
}

var _ events.Codec = (*GlueCodec)(nil)

// WithLogger attaches log so StartRefresher's background refresh-failure
// warnings route through the same Zap-backed sink as the rest of the
// service. Optional — nil is a valid value (the default), in which case
// those warnings fall back to slog.Default().
func (g *GlueCodec) WithLogger(log Logger) *GlueCodec {
	g.log = log
	return g
}

// NewGlueCodec creates a GlueCodec and pre-fetches the latest schema version ID for
// each name in schemaNames. Fails fast at startup if any lookup fails — the alternative
// is a silent publish failure on the first event of that type.
func NewGlueCodec(ctx context.Context, client *glue.Client, registryName string, schemaNames []string) (*GlueCodec, error) {
	c := &GlueCodec{
		client:       client,
		registryName: registryName,
		versionCache: make(map[string]string, len(schemaNames)),
	}
	for _, name := range schemaNames {
		id, err := c.fetchVersionID(ctx, name)
		if err != nil {
			// Surface both the event-type key AND the resolved Glue name so
			// operators can immediately see whether the registry is missing
			// the schema (rare) or whether GlueSchemaName is producing the
			// wrong translation (much rarer — the mapping is deterministic).
			return nil, fmt.Errorf(
				"prefetch glue schema %q (event type %q) in registry %q: %w — "+
					"run `make schema-verify` to confirm the four expected schemas exist",
				domain.GlueSchemaName(name), name, registryName, err,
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
	out, err := prependGlueHeader(versionID, payload)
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
	return stripGlueHeader(encoded)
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
	// Translate the domain event type (dot-notation, e.g. "user.provisioned")
	// to the Glue registry schema name (PascalCase, "UserProvisioned") per
	// LLD §7.3.1. The versionCache is still keyed by the dot-notation name
	// callers pass in — only the AWS API boundary uses PascalCase.
	glueName := domain.GlueSchemaName(schemaName)
	out, err := g.client.GetSchemaVersion(ctx, &glue.GetSchemaVersionInput{
		SchemaId: &gluetypes.SchemaId{
			SchemaName:   &glueName,
			RegistryName: &g.registryName,
		},
		SchemaVersionNumber: &gluetypes.SchemaVersionNumber{
			LatestVersion: true,
		},
	})
	if err != nil {
		return "", err
	}
	if out.SchemaVersionId == nil {
		return "", fmt.Errorf("nil SchemaVersionId for schema %q (glue name %q) in registry %q", schemaName, glueName, g.registryName)
	}
	return *out.SchemaVersionId, nil
}

// StartRefresher runs a background goroutine that re-fetches every cached schema
// version ID at the given interval. This ensures that schema updates in the Glue
// registry are picked up without requiring a pod restart. The goroutine exits when
// ctx is cancelled. Fetch errors are non-fatal — the stale cached ID remains in use
// until the next successful refresh.
func (g *GlueCodec) StartRefresher(ctx context.Context, interval time.Duration) {
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				g.mu.RLock()
				names := make([]string, 0, len(g.versionCache))
				for name := range g.versionCache {
					names = append(names, name)
				}
				g.mu.RUnlock()
				for _, name := range names {
					if id, err := g.fetchVersionID(ctx, name); err == nil {
						g.mu.Lock()
						g.versionCache[name] = id
						g.mu.Unlock()
					} else if g.log != nil {
						g.log.Warn("glue schema version refresh failed — using cached ID",
							map[string]interface{}{"schema": name, "error": err.Error()})
					} else {
						slog.Warn("glue schema version refresh failed — using cached ID",
							"schema", name, "error", err.Error())
					}
				}
			}
		}
	}()
}

func prependGlueHeader(schemaVersionID string, payload []byte) ([]byte, error) {
	id, err := uuid.Parse(schemaVersionID)
	if err != nil {
		return nil, fmt.Errorf("parse schema version UUID %q: %w", schemaVersionID, err)
	}
	out := make([]byte, glueHeaderSize+len(payload))
	out[0] = glueHeaderVersion
	out[1] = glueNoCompression
	copy(out[2:18], id[:])
	copy(out[glueHeaderSize:], payload)
	return out, nil
}

func stripGlueHeader(encoded []byte) (json.RawMessage, error) {
	if len(encoded) < glueHeaderSize {
		return nil, fmt.Errorf("glue codec: encoded payload is %d bytes — shorter than the %d-byte Glue header", len(encoded), glueHeaderSize)
	}
	if encoded[0] != glueHeaderVersion {
		return nil, fmt.Errorf("glue codec: unexpected header version byte 0x%02x — want 0x%02x", encoded[0], glueHeaderVersion)
	}
	return json.RawMessage(encoded[glueHeaderSize:]), nil
}

// GlueDecodeCodec decodes Glue-wire-format payloads without a Glue client,
// registry name, or schema names — stripping the header is fully
// self-describing. Used by the inbound SQS consumer to decode events
// produced by iam-realm-provisioner (and other Glue-encoded publishers)
// regardless of this service's own publish-side Glue configuration.
type GlueDecodeCodec struct{}

var _ events.Codec = GlueDecodeCodec{}

// Encode always fails — GlueDecodeCodec is decode-only.
func (GlueDecodeCodec) Encode(_ context.Context, eventType string, _ json.RawMessage) (encoded []byte, schemaVersionID string, err error) {
	return nil, "", fmt.Errorf("glue decode codec: Encode is not supported (decode-only, event type %q) — use GlueCodec to publish", eventType)
}

// Decode strips the Glue wire header from encoded, returning the raw JSON
// payload.
func (GlueDecodeCodec) Decode(_ context.Context, _ string, encoded []byte) (json.RawMessage, error) {
	return stripGlueHeader(encoded)
}

// NoopCodec returns payloads unchanged. Used when no Glue registry is configured
// (dev/test environments without AWS).
type NoopCodec struct{}

var _ events.Codec = NoopCodec{}

func (NoopCodec) Encode(_ context.Context, _ string, payload json.RawMessage) ([]byte, string, error) {
	return payload, "", nil
}

func (NoopCodec) Decode(_ context.Context, _ string, encoded []byte) (json.RawMessage, error) {
	return json.RawMessage(encoded), nil
}
