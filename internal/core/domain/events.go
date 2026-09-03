package domain

import "time"

const (
	EventUserProvisioned         = "user.provisioned"
	EventUserUpdated             = "user.updated"
	EventUserAvailabilityChanged = "user.availability.changed"
	EventUserDeleted             = "user.deleted"
)

// GlueSchemaName maps a domain event type to the PascalCase schema name
// registered in the AWS Glue Schema Registry per LLD §7.3.1 (registry layout
// table). Domain code carries the dot-notation form because AsyncAPI and the
// SNS `EventType` MessageAttribute use that shape; Glue holds the same schemas
// under PascalCase names.
//
// The mapping is explicit (switch, not a mechanical transform) so a new event
// type will not silently register under a wrong name — a caller that forgets
// to extend this switch surfaces the miss at the first publish attempt, when
// GlueCodec.fetchVersionID errors out.
//
// The snake_case JSON *filenames* in internal/eventschema/ (per CHANGELOG.md)
// are a separate concern — they satisfy schema-gov validate's coverage rule
// and do not dictate the registered Glue schema name.
func GlueSchemaName(eventType string) string {
	switch eventType {
	case EventUserProvisioned:
		return "UserProvisioned"
	case EventUserUpdated:
		return "UserUpdated"
	case EventUserAvailabilityChanged:
		return "UserAvailabilityChanged"
	case EventUserDeleted:
		return "UserDeleted"
	default:
		// Pass through unmapped types unchanged so synthetic test event types
		// still work with mock registries.
		return eventType
	}
}

// ActorSystem is the actor value used for events emitted by background workers,
// provisioning pipelines, or any operation without an authenticated human caller.
const ActorSystem = "iam-system"

// DownstreamQueue constants document the SQS queue names defined in api/asyncapi.yaml.
// These queues are owned by their respective consuming services; this service publishes
// to the SNS topic only. Constants are informational — used in documentation and tests.
const (
	QueueAuditLog = "user-audit-q" // Audit Log Service — all four event types
	QueueAuthZ    = "user-authz-q" // AuthZ Enrichment — user.updated, user.availability.changed, user.deleted
	QueueWorkflow = "user-wf-q"    // Workflow Service — user.availability.changed, user.deleted
)

// ProcessedEventsConsumer is the frozen processed_events.consumer value for
// this service's inbound SQS subscription (tenant-lifecycle-user-profile-q).
// The string value is stable across releases — do not rename without a
// migration plan, since it is part of the composite primary key.
type ProcessedEventsConsumer string

const (
	// ConsumerTenantLifecycle is the sole inbound consumer today (GAP-02:
	// TenantOffboarded from iam-realm-provisioner). The legacy wire value
	// "user_event_consumer" is retained so existing processed_events rows
	// remain valid across deploys.
	ConsumerTenantLifecycle ProcessedEventsConsumer = "user_event_consumer"
)

// ChangedField constants are the canonical values for UserUpdatedPayload.ChangedFields.
// Using constants instead of raw strings keeps the event contract in one place and
// avoids typos that silently produce values outside the AsyncAPI enum.
const (
	FieldDisplayName             = "display_name"
	FieldJobTitle                = "job_title"
	FieldTimezone                = "timezone"
	FieldLocale                  = "locale"
	FieldPhone                   = "phone"
	FieldCredentials             = "credentials"
	FieldEmail                   = "email"
	FieldUsername                = "username"
	FieldSignatureKey            = "signature_key"
	FieldSignatureImageHash      = "signature_image_hash"
	FieldSignatureVersionID      = "signature_version_id"
	FieldPreferredModel          = "preferred_model"
	FieldWritingTone             = "writing_tone"
	FieldTemplates               = "templates"
	FieldContextDocuments        = "context_documents"
	FieldNotificationPreferences = "notification_preferences"
	// FieldSource is reserved for future use; it is intentionally absent from the
	// UserUpdatedPayload.ChangedFields validate tag and user_updated.json enum because
	// source is immutable after provisioning and never updated via PatchIdentity.
	FieldSource = "source"
	FieldStatus = "status"
)

type DomainEvent struct {
	ID         string
	Type       string
	Subject    string // canonical entity ID (user_id.String()); maps to the CloudEvents subject attribute
	Actor      string // principal that triggered the event; ActorSystem for background workers
	TenantID   TenantID
	UserID     UserID
	OccurredAt time.Time
	Data       any
	IPAddress  string // client IP from the originating HTTP request; empty for background events
	UserAgent  string // HTTP User-Agent from the originating request; empty for background events
}

// tenant_id is carried by DomainEvent.TenantID (and the envelope's tenant_id field);
// it is intentionally absent from payload structs to avoid mismatch risk.

type UserProvisionedPayload struct {
	UserID    UserID     `json:"user_id"            validate:"required"`
	Email     string     `json:"email"              validate:"required,email"`
	Username  string     `json:"username,omitempty" validate:"omitempty,min=1,max=255"`
	Source    UserSource `json:"source"             validate:"required,oneof=local federated"`
	CreatedAt time.Time  `json:"created_at"         validate:"required"`
}

type UserUpdatedPayload struct {
	UserID        UserID   `json:"user_id"        validate:"required"`
	ChangedFields []string `json:"changed_fields" validate:"dive,oneof=display_name job_title timezone locale phone credentials email username signature_key signature_image_hash signature_version_id preferred_model writing_tone templates context_documents notification_preferences status"`
	Email         *string  `json:"email,omitempty" validate:"omitempty,email"`
	// Status is the user's new status, populated only when "status" is in
	// ChangedFields — mirrors Email's conditional-population pattern. Added
	// for Bug 2: without the new value itself, a consumer (e.g. the
	// Delegation Service reacting to a delegate being disabled) cannot tell
	// what the status changed TO from ChangedFields alone, and status is not
	// otherwise queryable from this event.
	Status *UserStatus `json:"status,omitempty" validate:"omitempty,oneof=active disabled deleted"`
}

type UserAvailabilityChangedPayload struct {
	UserID         UserID             `json:"user_id"                    validate:"required"`
	Status         AvailabilityStatus `json:"status"                     validate:"required,oneof=available busy ooo"`
	OooFrom        *time.Time         `json:"ooo_from,omitempty"         validate:"omitempty"`
	OooUntil       *time.Time         `json:"ooo_until,omitempty"        validate:"omitempty"`
	DelegateUserID *UserID            `json:"delegate_user_id,omitempty" validate:"omitempty"`
}

type UserDeletedPayload struct {
	UserID    UserID    `json:"user_id"    validate:"required"`
	DeletedAt time.Time `json:"deleted_at" validate:"required"`
}
