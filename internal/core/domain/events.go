package domain

import "time"

const (
	EventUserProvisioned         = "user.provisioned"
	EventUserUpdated             = "user.updated"
	EventUserAvailabilityChanged = "user.availability.changed"
	EventUserDeleted             = "user.deleted"
)

// ActorSystem is the actor value used for events emitted by background workers,
// provisioning pipelines, or any operation without an authenticated human caller.
const ActorSystem = "iam-system"

// DownstreamQueue constants document the SQS queue names defined in api/asyncapi.yaml.
// These queues are owned by their respective consuming services; this service publishes
// to the SNS topic only. Constants are informational — used in documentation and tests.
const (
	QueueAuditLog  = "user-audit-q"   // Audit Log Service — all four event types
	QueueAuthZ     = "user-authz-q"   // AuthZ Enrichment — user.updated, user.availability.changed, user.deleted
	QueueWorkflow  = "user-wf-q"      // Workflow Service — user.availability.changed, user.deleted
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
	FieldPreferredModel          = "preferred_model"
	FieldWritingTone             = "writing_tone"
	FieldTemplates               = "templates"
	FieldContextDocuments        = "context_documents"
	FieldNotificationPreferences = "notification_preferences"
	FieldSource                  = "source"
	FieldStatus                  = "status"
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
	UserID    UserID     `json:"user_id"`
	Email     string     `json:"email"`
	Username  string     `json:"username,omitempty"`
	Source    UserSource `json:"source"`
	CreatedAt time.Time  `json:"created_at"`
}

type UserUpdatedPayload struct {
	UserID        UserID   `json:"user_id"`
	ChangedFields []string `json:"changed_fields"`
	Email         *string  `json:"email,omitempty"`
}

type UserAvailabilityChangedPayload struct {
	UserID         UserID             `json:"user_id"`
	Status         AvailabilityStatus `json:"status"`
	OooFrom        *time.Time         `json:"ooo_from,omitempty"`
	OooUntil       *time.Time         `json:"ooo_until,omitempty"`
	DelegateUserID *UserID            `json:"delegate_user_id,omitempty"`
}

type UserDeletedPayload struct {
	UserID    UserID    `json:"user_id"`
	DeletedAt time.Time `json:"deleted_at"`
}
