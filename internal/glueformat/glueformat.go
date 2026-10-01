// Package glueformat implements the AWS Glue Schema Registry wire-format
// header: [0x03][0x00][16-byte schema version UUID] = 18 bytes, prepended to
// every Glue-encoded payload.
//
// It lives outside internal/adapter/outbound/eventbus (which owns the
// publish-side GlueCodec) so both an outbound adapter (eventbus, encoding
// for SNS publish) and an inbound adapter (consumer, decoding SQS messages
// published by other services) can depend on it without adapters_inbound
// importing adapters_outbound, which go-arch-lint forbids.
package glueformat

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/google/uuid"
)

const (
	// HeaderVersion is the magic byte for the AWS Glue Schema Registry wire format.
	HeaderVersion byte = 0x03
	// NoCompression signals an uncompressed payload.
	NoCompression byte = 0x00
	// HeaderSize = 1 (version) + 1 (compression) + 16 (schema version UUID) = 18 bytes.
	HeaderSize = 18
)

// PrependHeader prepends the 18-byte Glue wire-format header — built from
// schemaVersionID — to payload.
func PrependHeader(schemaVersionID string, payload []byte) ([]byte, error) {
	id, err := uuid.Parse(schemaVersionID)
	if err != nil {
		return nil, fmt.Errorf("parse schema version UUID %q: %w", schemaVersionID, err)
	}
	out := make([]byte, HeaderSize+len(payload))
	out[0] = HeaderVersion
	out[1] = NoCompression
	copy(out[2:18], id[:])
	copy(out[HeaderSize:], payload)
	return out, nil
}

// StripHeader removes the 18-byte Glue wire-format header from encoded and
// returns the remaining plain-JSON payload.
func StripHeader(encoded []byte) (json.RawMessage, error) {
	if len(encoded) < HeaderSize {
		return nil, fmt.Errorf("glueformat: encoded payload is %d bytes — shorter than the %d-byte Glue header", len(encoded), HeaderSize)
	}
	if encoded[0] != HeaderVersion {
		return nil, fmt.Errorf("glueformat: unexpected header version byte 0x%02x — want 0x%02x", encoded[0], HeaderVersion)
	}
	return json.RawMessage(encoded[HeaderSize:]), nil
}

// DecodeCodec decodes Glue-wire-format payloads without a Glue client,
// registry name, or schema names — stripping the header is fully
// self-describing. Used by the inbound SQS consumer to decode events
// produced by iam-realm-provisioner (and other Glue-encoded publishers)
// regardless of this service's own publish-side Glue configuration.
type DecodeCodec struct{}

var _ events.Codec = DecodeCodec{}

// Encode always fails — DecodeCodec is decode-only.
func (DecodeCodec) Encode(_ context.Context, eventType string, _ json.RawMessage) (encoded []byte, schemaVersionID string, err error) {
	return nil, "", fmt.Errorf("glue decode codec: Encode is not supported (decode-only, event type %q) — use eventbus.GlueCodec to publish", eventType)
}

// Decode strips the Glue wire header from encoded, returning the raw JSON
// payload.
func (DecodeCodec) Decode(_ context.Context, _ string, encoded []byte) (json.RawMessage, error) {
	return StripHeader(encoded)
}
