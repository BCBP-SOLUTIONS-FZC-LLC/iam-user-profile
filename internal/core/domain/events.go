package domain

import "time"

// The five published event types, PascalCase — matching the HLD's Event
// Catalog (§9.4) verbatim, and every sibling IAM service's convention
// (iam-delegation's DelegationStarted, iam-realm-provisioner's
// TenantOffboarded, etc.). The constant value IS the Glue schema name — no
// separate translation layer, same as iam-delegation's domain.event.go.
// Migrated from dot-notation (user.provisioned, ...) while this service was
// still undeployed; see CHANGELOG.md and LLD rev 0.46.
const (
	EventUserProvisioned         = "UserProvisioned"
	EventUserUpdated             = "UserUpdated"
	EventUserStatusChanged       = "UserStatusChanged"
	EventUserAvailabilityChanged = "UserAvailabilityChanged"
	EventUserDeleted             = "UserDeleted"
)

// ActorSystem is the actor value used for events emitted by background workers,
// provisioning pipelines, or any operation without an authenticated human caller.
const ActorSystem = "iam-system"

// DownstreamQueue constants document the SQS queue names defined in api/asyncapi.yaml.
// These queues are owned by their respective consuming services; this service publishes
// to the SNS topic only. Constants are informational — used in documentation and tests.
const (
	QueueAuditLog          = "user-audit-q"         // Audit Log Service — all five event types
	QueueAuthZ             = "user-authz-q"         // AuthZ Enrichment — UserUpdated, UserAvailabilityChanged, UserDeleted
	QueueWorkflow          = "user-wf-q"            // Workflow Service — UserAvailabilityChanged, UserDeleted
	QueueNotification      = "user-notification-q"  // Notification Service — UserProvisioned, UserUpdated, UserStatusChanged, UserDeleted
	QueueDelegationCascade = "delegation-cascade-q" // Delegation Service — UserStatusChanged only
)

// ProcessedEventsConsumer is the frozen processed_events.consumer value for
// this service's inbound SQS subscription (tenant-lifecycle-user-profile-q).
// The string value is stable across releases — do not rename without a
// migration plan, since it is part of the composite primary key.
type ProcessedEventsConsumer string

const (
	// ConsumerTenantLifecycle is the TenantOffboarded consumer (GAP-02:
	// from iam-realm-provisioner). The legacy wire value "user_event_consumer"
	// is retained so existing processed_events rows remain valid.
	ConsumerTenantLifecycle ProcessedEventsConsumer = "user_event_consumer"

	// ConsumerDelegationEvents is the DelegationEnded consumer — handles
	// iam.delegation.events via delegation-ended-user-profile-q so User
	// Profile self-heals stale delegate pointers when a delegation ends
	// (Gap 7 Option C fix).
	ConsumerDelegationEvents ProcessedEventsConsumer = "delegation_events_consumer"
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
// it is intentionally absent from payload structs to avoid mismatch risk —
// the one exception is UserProvisionedPayload.TenantID (C-IAM-2), duplicated
// into the body because Notification fans the payload out without the envelope.

type UserProvisionedPayload struct {
	UserID UserID `json:"user_id"            validate:"required"`
	// TenantID duplicates the envelope tenant_id (C-IAM-2) — additive.
	TenantID TenantID `json:"tenant_id"          validate:"omitempty"`
	// InvitedBy is the user who sent the accepted invitation (C-IAM-2).
	// Omitted when the provision carried none (self-registration, lazy stub).
	InvitedBy *UserID    `json:"invited_by,omitempty" validate:"omitempty"`
	Email     string     `json:"email"              validate:"required,email"`
	Username  string     `json:"username,omitempty" validate:"omitempty,min=1,max=255"`
	Source    UserSource `json:"source"             validate:"required,oneof=local federated"`
	CreatedAt time.Time  `json:"created_at"         validate:"required"`
}

type UserUpdatedPayload struct {
	UserID        UserID   `json:"user_id"        validate:"required"`
	ChangedFields []string `json:"changed_fields" validate:"dive,oneof=display_name job_title timezone locale phone credentials email username signature_key signature_image_hash signature_version_id preferred_model writing_tone templates context_documents notification_preferences status"`
	Email         *string  `json:"email,omitempty" validate:"omitempty,email"`
	// PreviousEmail is the primary address before the change, populated only
	// when "email" is in ChangedFields and a deliverable previous address
	// existed (C-IAM-2: security.email_changed must reach the OLD address).
	// Omitted for the provisional-stub placeholder (@invalid), which is not
	// deliverable.
	PreviousEmail *string `json:"previous_email,omitempty" validate:"omitempty,email"`
	// Status is the user's new status, populated only when "status" is in
	// ChangedFields — mirrors Email's conditional-population pattern. Added
	// for Bug 2: without the new value itself, a consumer (e.g. the
	// Delegation Service reacting to a delegate being disabled) cannot tell
	// what the status changed TO from ChangedFields alone, and status is not
	// otherwise queryable from this event.
	Status *UserStatus `json:"status,omitempty" validate:"omitempty,oneof=active disabled deleted"`
}

// UserStatusChangedPayload is emitted co-transactionally with UserUpdated
// whenever a user's status field transitions. delegation-cascade-q subscribes
// to this event type only, giving iam-delegation a precise SNS-level filter
// with no consumer-side guard needed.
type UserStatusChangedPayload struct {
	UserID         UserID     `json:"user_id"          validate:"required"`
	PreviousStatus UserStatus `json:"previous_status"  validate:"required,oneof=active disabled deleted"`
	NewStatus      UserStatus `json:"new_status"        validate:"required,oneof=active disabled deleted"`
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
