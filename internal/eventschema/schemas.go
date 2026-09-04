package eventschema

import _ "embed"

//go:embed user_provisioned.json
var UserProvisioned []byte

//go:embed user_updated.json
var UserUpdated []byte

//go:embed user_deleted.json
var UserDeleted []byte

//go:embed user_availability_changed.json
var UserAvailabilityChanged []byte

// ByEventType maps each frozen domain event type to its embedded payload
// schema for the enqueue-time ValidatingCodec (matching realm-provisioner).
var ByEventType = map[string][]byte{
	"user.provisioned":          UserProvisioned,
	"user.updated":              UserUpdated,
	"user.deleted":              UserDeleted,
	"user.availability.changed": UserAvailabilityChanged,
}
