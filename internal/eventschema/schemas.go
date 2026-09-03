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

//go:embed tenant_offboarded.json
var TenantOffboarded []byte
