// Package glueformat implements the AWS Glue Schema Registry wire-format
// header: [0x03][0x00][16-byte schema version UUID] = 18 bytes, prepended to
// every Glue-encoded payload.
//
// It backs the publish-side eventbus.GlueCodec. Consumers decode inbound
// Glue-framed messages with platform-events' own decode-only
// events.GlueDecodeCodec, which reads the same header (round-trip covered by
// test/unit/glueformat).
package glueformat

import (
	"encoding/json"
	"fmt"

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
