package eventschema

import _ "embed"

//go:embed user_provisioned.json
var UserProvisioned []byte

//go:embed user_updated.json
var UserUpdated []byte

//go:embed user_status_changed.json
var UserStatusChanged []byte

//go:embed user_deleted.json
var UserDeleted []byte

//go:embed user_availability_changed.json
var UserAvailabilityChanged []byte

// ByEventType maps each frozen domain event type (PascalCase — matching
// domain.EventUserProvisioned etc.) to its embedded payload schema for the
// enqueue-time ValidatingCodec.
var ByEventType = map[string][]byte{
	"UserProvisioned":         UserProvisioned,
	"UserUpdated":             UserUpdated,
	"UserStatusChanged":       UserStatusChanged,
	"UserDeleted":             UserDeleted,
	"UserAvailabilityChanged": UserAvailabilityChanged,
}
