package fixtures

import (
	"encoding/json"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/glueformat"
	"github.com/google/uuid"
)

// Golden UUIDs — stable across test runs so the Workflow team can reference
// them in their own handler test fixture.
var (
	GoldenAvailabilityUserID     = uuid.MustParse("a0a0a0a0-0000-0000-0000-000000000001")
	GoldenAvailabilityDelegateID = uuid.MustParse("b0b0b0b0-0000-0000-0000-000000000002")
)

// GoldenSchemaVersionID is the stub Glue schema version UUID used in unit-test
// fixtures. It stands in for the environment-specific UUID that GlueCodec
// resolves from AWS Glue at startup via GetSchemaByDefinition. This value has
// no meaning in the real registry — substitute the actual registry UUID for
// end-to-end or integration tests that hit a live Glue endpoint.
const GoldenSchemaVersionID = "550e8400-e29b-41d4-a716-446655440000"

// GoldenUserAvailabilityChangedOOO returns the canonical UserAvailabilityChanged
// payload for the OOO-with-delegate case. All five AsyncAPI-documented fields are
// populated. Use this as the authoritative source when building cross-service
// compat tests — Workflow's handler test decodes against these exact values.
func GoldenUserAvailabilityChangedOOO() domain.UserAvailabilityChangedPayload {
	oooFrom := time.Date(2026, 11, 2, 8, 0, 0, 0, time.UTC)
	oooUntil := time.Date(2026, 11, 7, 17, 0, 0, 0, time.UTC)
	delegateUserID := GoldenAvailabilityDelegateID
	return domain.UserAvailabilityChangedPayload{
		UserID:         GoldenAvailabilityUserID,
		Status:         domain.AvailabilityOOO,
		OooFrom:        &oooFrom,
		OooUntil:       &oooUntil,
		DelegateUserID: &delegateUserID,
	}
}

// GoldenUserAvailabilityChangedPayloadJSON returns the OOO payload as compact
// JSON. Field order matches the Go struct definition: user_id, status,
// ooo_from, ooo_until, delegate_user_id.
func GoldenUserAvailabilityChangedPayloadJSON() json.RawMessage {
	raw, err := json.Marshal(GoldenUserAvailabilityChangedOOO())
	if err != nil {
		panic("fixtures: marshal GoldenUserAvailabilityChangedOOO: " + err.Error())
	}
	return raw
}

// GoldenUserAvailabilityChangedGlueFrame returns the OOO payload wrapped in
// the 18-byte AWS Glue Schema Registry wire-format header:
//
//	[0x03][0x00][16-byte schema version UUID][JSON payload]
//
// Pass GoldenSchemaVersionID for unit tests (no Glue registry needed).
// Pass the UUID returned by GlueCodec.Encode for integration or e2e tests.
//
// The Workflow team uses this in their handler test: feed the returned bytes
// as the raw SQS message body and assert the decoded payload matches
// GoldenUserAvailabilityChangedOOO(). The concrete base64-encoded form with
// GoldenSchemaVersionID is stored in testdata/golden_user_availability_changed_ooo_glue_frame.b64.
func GoldenUserAvailabilityChangedGlueFrame(schemaVersionID string) []byte {
	frame, err := glueformat.PrependHeader(schemaVersionID, GoldenUserAvailabilityChangedPayloadJSON())
	if err != nil {
		panic("fixtures: GoldenUserAvailabilityChangedGlueFrame: " + err.Error())
	}
	return frame
}
