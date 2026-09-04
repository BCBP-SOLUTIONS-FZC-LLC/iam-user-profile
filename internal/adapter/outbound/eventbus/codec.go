package eventbus

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/glueformat"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
)

// GlueCodec and NoopCodec implement platform-events' events.Codec directly
// (github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events) — no local
// Codec interface is defined here. They are injected via events.WithCodec at
// the SNS-publish step (see cmd/server/main.go), not at outbox-enqueue time:
// the transactional outbox always stores plain, validated JSON regardless of
// which codec is configured; wire-format encoding (e.g. the Glue header) is
// applied transiently by the SNS publisher immediately before publish.
//
// The Glue wire-format header itself (prepend/strip) lives in
// internal/glueformat, not here — the inbound SQS consumer needs the same
// header-stripping logic (glueformat.DecodeCodec) to decode messages
// published by other services, and adapters_inbound may not import this
// outbound adapters_outbound package (go-arch-lint).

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
	log          port.Logger       // optional — see WithLogger
}

var _ events.Codec = (*GlueCodec)(nil)

// WithLogger attaches log so StartRefresher's background refresh-failure
// warnings route through the same Zap-backed sink as the rest of the
// service. Optional — nil skips the refresh warning (tests).
func (g *GlueCodec) WithLogger(log port.Logger) *GlueCodec {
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
			return nil, fmt.Errorf(
				"prefetch glue schema %q in registry %q: %w — "+
					"run `make schema-verify` to confirm the four expected schemas exist",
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
	// schemaName IS the Glue registry schema name — no translation. Event
	// type constants (domain.EventUserProvisioned, etc.) are already
	// PascalCase and used verbatim, same as iam-delegation's convention.
	out, err := g.client.GetSchemaVersion(ctx, &glue.GetSchemaVersionInput{
		SchemaId: &gluetypes.SchemaId{
			SchemaName:   &schemaName,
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
		return "", fmt.Errorf("nil SchemaVersionId for schema %q in registry %q", schemaName, g.registryName)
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
					}
					// No slog.Default() fallback — production always calls
					// WithLogger(log) with the gincommon Zap sink; tests that
					// omit WithLogger simply skip the refresh warning.
				}
			}
		}
	}()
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
