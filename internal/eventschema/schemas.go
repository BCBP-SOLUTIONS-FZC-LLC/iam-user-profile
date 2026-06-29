package eventschema

import _ "embed"

//go:embed user.provisioned.json
var UserProvisioned []byte

//go:embed user.updated.json
var UserUpdated []byte

//go:embed user.deleted.json
var UserDeleted []byte

//go:embed user.availability.changed.json
var UserAvailabilityChanged []byte
