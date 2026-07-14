package eventbus

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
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

// Codec encodes event payloads before they are written to the transactional outbox.
// Encode returns the encoded bytes and the schema version ID used (a Glue schema version
// UUID for GlueCodec, empty string for NoopCodec). The caller uses the version ID to
// populate the envelope's schema_version field so the JSON body carries the same UUID
// that is already present in the 18-byte Glue wire-format header.
type Codec interface {
	Encode(ctx context.Context, schemaName string, payload []byte) (encoded []byte, schemaVersionID string, err error)
}

// GlueCodec prepends the AWS Glue Schema Registry wire-format header to each payload:
//
//	[0x03][0x00][16-byte schema version UUID (big-endian)]
//
// Schema version IDs are fetched from Glue at startup and cached in memory.
// A cache miss triggers a fresh lookup; the result is stored for subsequent calls.
type GlueCodec struct {
	client       *glue.Client
	registryName string
	mu           sync.RWMutex
	versionCache map[string]string // schemaName → schema version UUID string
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
func (g *GlueCodec) Encode(ctx context.Context, schemaName string, payload []byte) ([]byte, string, error) {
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

// NoopCodec returns payloads unchanged. Used when no Glue registry is configured
// (dev/test environments without AWS).
type NoopCodec struct{}

func (NoopCodec) Encode(_ context.Context, _ string, payload []byte) ([]byte, string, error) {
	return payload, "", nil
}
