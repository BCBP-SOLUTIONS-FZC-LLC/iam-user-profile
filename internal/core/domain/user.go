package domain

import (
	"time"

	"github.com/google/uuid"
)

type UserID = uuid.UUID
type TenantID = uuid.UUID

// UserStatus mirrors the user_status PostgreSQL ENUM.
type UserStatus string

const (
	UserStatusActive   UserStatus = "active"
	UserStatusDisabled UserStatus = "disabled" // replaces the old "inactive" value
	UserStatusDeleted  UserStatus = "deleted"
)

// MaxSignatureSizeBytes is the enforced upper bound for uploaded signature
// images. Emitted to clients in PresignResponse.max_file_size_bytes and used
// by the S3 adapter to reject oversized objects before hashing.
const MaxSignatureSizeBytes = 1 * 1024 * 1024 // 1 MB

// UserSource mirrors the user_source PostgreSQL ENUM.
type UserSource string

const (
	UserSourceLocal     UserSource = "local"
	UserSourceFederated UserSource = "federated"
)

type User struct {
	ID                    UserID
	TenantID              TenantID
	Email                 *string
	Username              string
	DisplayName           string
	DisplayNameOverridden bool
	JobTitle              string
	JobTitleOverridden    bool
	Credentials           map[string]string
	Timezone              string
	Locale                string
	Phone                 string
	SignatureKey          string
	SignatureImageHash    string
	// SignatureVersionID is the S3 object versionId captured at confirm time
	// (GAP-01). Empty for rows uploaded before this field existed, or when
	// the bucket is unversioned — PresignGet treats an empty value as
	// "unpinned" and serves whatever S3 considers current.
	SignatureVersionID string
	Status             UserStatus
	Source             UserSource
	Provisional        bool
	// SignatureErasurePending marks a user whose signature object still needs
	// version-aware deletion in S3 (primary + CRR replica) after a GDPR
	// soft-delete. Cleared by the signature-erasure reconciler CronJob.
	SignatureErasurePending bool
	// LastIdpSyncAt is the event_time of the most recent IdP-sourced patch
	// applied to this user. Used by PatchIdentity to reject out-of-order
	// webhooks (event_time <= last_idp_sync_at is skipped).
	LastIdpSyncAt *time.Time
	RecordVersion int64
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DeletedAt     *time.Time
}
