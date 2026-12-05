package http

import (
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/google/uuid"
)

// ── User ──────────────────────────────────────────────────────────────────────

type UserResponse struct {
	ID                    uuid.UUID         `json:"id"                      format:"uuid" example:"a1b2c3d4-e5f6-7890-abcd-ef1234567890"`
	TenantID              uuid.UUID         `json:"tenant_id"               format:"uuid" example:"f0e1d2c3-b4a5-6789-0fed-cba987654321"`
	Email                 *string           `json:"email,omitempty"         example:"alice.smith@acmecorp.com"`
	Username              string            `json:"username,omitempty"      example:"Alice Smith"`
	DisplayName           string            `json:"display_name"            example:"Alice Smith"`
	DisplayNameOverridden bool              `json:"display_name_overridden" example:"true"`
	JobTitle              string            `json:"job_title"               example:"Senior Engineer"`
	JobTitleOverridden    bool              `json:"job_title_overridden"    example:"false"`
	Timezone              string            `json:"timezone"                example:"America/New_York"`
	Locale                string            `json:"locale"                  example:"en-US"`
	Phone                 string            `json:"phone,omitempty"         example:"+12125551234"`
	Status                string            `json:"status"                  example:"active"`
	Source                string            `json:"source"                  example:"local"`
	Provisional           bool              `json:"provisional"             example:"false"`
	Credentials           map[string]string `json:"credentials,omitempty" example:"department:Engineering,employee_id:E-1042,org:BCBP"`
	RecordVersion         int64             `json:"record_version"          example:"3"`
	CreatedAt             time.Time         `json:"created_at"              format:"date-time" example:"2026-01-01T00:00:00Z"`
	UpdatedAt             time.Time         `json:"updated_at"              format:"date-time" example:"2026-06-01T12:00:00Z"`
	Availability          *AvailabilityResp `json:"availability,omitempty"`
}

type AvailabilityResp struct {
	Status         AvailabilityStatus `json:"status"               example:"ooo"`
	OOOFrom        *time.Time         `json:"ooo_from,omitempty"   format:"date-time" example:"2026-07-01T00:00:00Z"`
	OOOUntil       *time.Time         `json:"ooo_until,omitempty"  format:"date-time" example:"2026-07-14T23:59:59Z"`
	DelegateUserID *uuid.UUID         `json:"delegate_user_id,omitempty" format:"uuid" example:"b2c3d4e5-f6a7-8901-bcde-f12345678901"`
	Note           string             `json:"note,omitempty"        example:"Annual leave"`
}

// PatchUserRequest updates mutable user profile fields.
// All fields are optional; omitted fields are left unchanged.
// phone must be E.164 format (e.g. +12125551234) or omitted.
// timezone must be a valid IANA timezone name (e.g. America/New_York).
// locale must be a valid BCP-47 locale tag (e.g. en-US).
// display_name must be 1-200 chars with no control characters (LLD §5.1).
// credentials values may contain alphanumeric, +, -, /, ., (, ), and spaces only.
// Credentials are merged with existing values (not replaced). To delete a credential key, pass it in delete_credentials.
type PatchUserRequest struct {
	DisplayName           *string           `json:"display_name"            binding:"omitempty,max=200"        example:"Alice Smith"`
	DisplayNameOverridden *bool             `json:"display_name_overridden"                                   example:"true"`
	JobTitle              *string           `json:"job_title"               binding:"omitempty,max=200"       example:"Staff Engineer"`
	JobTitleOverridden    *bool             `json:"job_title_overridden"                                      example:"false"`
	Timezone              *string           `json:"timezone"                binding:"omitempty,min=1,max=64"  example:"America/New_York"`
	Locale                *string           `json:"locale"                  binding:"omitempty,min=2,max=20"  example:"en-US"`
	Phone                 *string           `json:"phone"                   binding:"omitempty,phone"         example:"+12125551234"`
	Credentials           map[string]string `json:"credentials" example:"certifications:AWS-SAA"`
	DeleteCredentials     []string          `json:"delete_credentials" binding:"omitempty,max=100,dive,min=1,max=100" example:"certifications"`
	ExpectedVersion       *int64            `json:"expected_version"        binding:"omitempty,min=1"         example:"2"`
}

type BatchRequest struct {
	IDs []uuid.UUID `json:"ids" binding:"required,min=1,max=200" format:"uuid"`
}

// PaginationMeta is the standard pagination envelope embedded in list/batch responses.
// Pagination is cursor-based: callers advance pages by passing the previous next_cursor
// value as the cursor query parameter on the next request. offset-based pagination is
// intentionally omitted — offset queries become increasingly expensive at scale.
// For ID-based batch endpoints (e.g. BatchGetUsers), limit = len(ids_requested),
// total = len(results_found), and next_cursor is always omitted.
type PaginationMeta struct {
	Limit      int    `json:"limit"                  example:"20"`
	Total      int    `json:"total"                  example:"42"`
	NextCursor string `json:"next_cursor,omitempty"  example:"eyJpZCI6ImFiYzEyMyJ9"`
}

// ── Availability ──────────────────────────────────────────────────────────────

// PutAvailabilityRequest sets the user's availability status.
// When status is "ooo", ooo_from and ooo_until are required.
// ooo_until must be after ooo_from; the window must not exceed 180 days.
type PutAvailabilityRequest struct {
	Status          AvailabilityStatus `json:"status"           binding:"required"                         example:"ooo"`
	OOOFrom         *time.Time         `json:"ooo_from"                                                      format:"date-time" example:"2026-07-01T00:00:00Z"`
	OOOUntil        *time.Time         `json:"ooo_until"                                                     format:"date-time" example:"2026-07-14T23:59:59Z"`
	DelegateUserID  *uuid.UUID         `json:"delegate_user_id"  format:"uuid"                                                  example:"b2c3d4e5-f6a7-8901-bcde-f12345678901"`
	Note            string             `json:"note"             binding:"omitempty,max=500"                  example:"Annual leave — contact delegate"`
	ExpectedVersion *int64             `json:"expected_version" binding:"omitempty,min=1"                    example:"1"`
}

// ── LLM Preferences ───────────────────────────────────────────────────────────

type LLMPrefsResponse struct {
	PreferredModel   string      `json:"preferred_model"  example:"claude-opus-4-7"`
	WritingTone      WritingTone `json:"writing_tone"     example:"technical"`
	Templates        []string    `json:"templates"`
	ContextDocuments []string    `json:"context_documents"`
	RecordVersion    int64       `json:"record_version"   example:"2"`
	UpdatedAt        time.Time   `json:"updated_at"       format:"date-time" example:"2026-01-01T00:00:00Z"`
}

// PutLLMPrefsRequest replaces the user's LLM model and writing preferences.
// writing_tone must be one of: formal, technical, concise, persuasive, neutral.
type PutLLMPrefsRequest struct {
	PreferredModel   *string      `json:"preferred_model"  binding:"omitempty,min=1,max=128"                   example:"claude-opus-4-7"`
	WritingTone      *WritingTone `json:"writing_tone"     binding:"omitempty"                                            example:"technical"`
	Templates        []string     `json:"templates"          binding:"omitempty,max=20,dive,min=1,max=500"`
	ContextDocuments []string     `json:"context_documents"  binding:"omitempty,max=10,dive,min=1,max=1000"`
	ExpectedVersion  *int64       `json:"expected_version"   binding:"omitempty,min=1"                       example:"1"`
}

// ── Notification Preferences ─────────────────────────────────────────────────

// NotifPrefItem is a single event-type notification routing rule.
type NotifPrefItem struct {
	EventType        string           `json:"event_type"        binding:"omitempty,event_type,max=100" example:"document.approved"`
	Channels         []string         `json:"channels"          binding:"omitempty"                    example:"[\"email\",\"push\"]"`
	UrgencyThreshold UrgencyThreshold `json:"urgency_threshold" binding:"omitempty"                    example:"normal"`
}

type PutNotifPrefsRequest struct {
	// min=0 intentional: an empty array clears all preferences (user opts into
	// system defaults for every event type). min=1 would prevent that.
	Preferences []NotifPrefItem `json:"preferences" binding:"required,min=0,max=50,dive"`
}

// ── Signature ─────────────────────────────────────────────────────────────────

// PresignRequest requests a presigned upload URL for a signature image.
// byte_size is the declared upload size in bytes — bound into the presigned
// PUT via content-length-range so S3 rejects oversized uploads at the edge
// (LLD §5.4 #10, §10.3). Range 1..1_048_576.
type PresignRequest struct {
	ContentType SignatureContentType `json:"content_type" binding:"required"                    example:"image/png"`
	ByteSize    int64                `json:"byte_size"    binding:"required,min=1,max=1048576"  example:"48213"`
}

type PresignResponse struct {
	UploadURL string `json:"upload_url" example:"https://s3.amazonaws.com/bucket/key?X-Amz-Signature=..."`
	ObjectKey string `json:"object_key" example:"f0e1d2c3-b4a5-6789-0fed-cba987654321/signatures/sig.png"`
	ExpiresIn int    `json:"expires_in" example:"300"`
}

// ConfirmSignatureRequest confirms a completed signature upload.
// sha256 must be exactly 64 lowercase hex characters (SHA-256).
// object_key must be scoped under the caller's tenant prefix (<tenant_id>/).
type ConfirmSignatureRequest struct {
	ObjectKey       string `json:"object_key"       binding:"required,min=1,max=500" example:"f0e1d2c3-b4a5-6789-0fed-cba987654321/signatures/sig.png"`
	SHA256          string `json:"sha256"           binding:"required,len=64"        example:"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"`
	ExpectedVersion *int64 `json:"expected_version" binding:"omitempty,min=1"        example:"1"`
}

// ── Internal provisioning ─────────────────────────────────────────────────────

// ProvisionRequest provisions a new user profile record.
// email must be a valid RFC 5322 address in lowercase.
// display_name must be 1-200 chars with no control characters (optional, LLD §5.1).
// saml_attributes is forwarded by the Event Consumer from federated IdP assertions;
// it is accepted and silently ignored (LLD §5.4 #15: "passed through for traceability only").
type ProvisionRequest struct {
	UserID         uuid.UUID         `json:"user_id"          binding:"required" format:"uuid"               example:"a1b2c3d4-e5f6-7890-abcd-ef1234567890"`
	TenantID       uuid.UUID         `json:"tenant_id"        binding:"required" format:"uuid"               example:"f0e1d2c3-b4a5-6789-0fed-cba987654321"`
	Email          string            `json:"email"            binding:"required,max=254"                     example:"alice.smith@acmecorp.com"`
	Username       string            `json:"username"         binding:"omitempty,min=3,max=64"               example:"alice_smith"`
	DisplayName    string            `json:"display_name"     binding:"omitempty,max=200"                    example:"Alice Smith"`
	JobTitle       string            `json:"job_title"        binding:"omitempty,max=200"                    example:"Senior Engineer"`
	Source         string            `json:"source"           binding:"omitempty"                            example:"local"`
	Credentials    map[string]string `json:"credentials"      example:"department:Engineering,employee_id:E-1042,org:BCBP"`
	SamlAttributes map[string]string `json:"saml_attributes"` // accepted and ignored (LLD §5.4 #15)
	// EventTime is the Keycloak webhook envelope timestamp forwarded by iam-event-consumer.
	// When provided, it seeds users.last_idp_sync_at so the recency guard in PatchIdentity
	// is effective from the very first provision (EC-4 fix). Optional — direct callers
	// (manual tests, ad-hoc integrations) should omit it.
	EventTime *time.Time `json:"event_time" format:"date-time" example:"2026-06-01T12:00:00Z"`
	// InvitedBy is the user who sent the accepted invitation (C-IAM-2). Optional;
	// forwarded unchanged into the UserProvisioned event's invited_by.
	InvitedBy *uuid.UUID `json:"invited_by,omitempty" format:"uuid" example:"11111111-2222-3333-4444-555555555555"`
}

// PatchIdentityRequest updates Keycloak-sourced identity fields on an existing profile.
// email must be a valid RFC 5322 address in lowercase (optional).
// display_name must be 1-200 chars with no control characters (optional, LLD §5.1).
// Credentials are merged with existing values (not replaced). To delete a credential key, pass it in delete_credentials.
//
// event_time is the source webhook's CloudEvents timestamp used by the LLD
// §8.8.16 recency guard. The Event Consumer forwards this from the SQS envelope
// so out-of-order Keycloak webhooks cannot regress email/display fields. Direct
// callers (manual API tests, ad-hoc integrations) should OMIT event_time — when
// supplied but <= users.last_idp_sync_at, the patch is silently accepted as a
// no-op (HTTP 200 with the unchanged record + response header
// X-IdP-Sync-Skipped: true; iam_user_profile_stale_idp_sync_skipped_total is incremented).
type PatchIdentityRequest struct {
	Email             *string           `json:"email"                binding:"omitempty,max=254"               example:"alice.smith@acmecorp.com"`
	Username          *string           `json:"username"            binding:"omitempty,min=3,max=64"         example:"alice_smith"`
	DisplayName       *string           `json:"display_name"        binding:"omitempty,max=200"              example:"Alice Smith"`
	JobTitle          *string           `json:"job_title"           binding:"omitempty,max=200"               example:"Staff Engineer"`
	Status            *string           `json:"status"              binding:"omitempty,max=20"                example:"disabled"`
	Credentials       map[string]string `json:"credentials"         example:"department:Engineering,employee_id:E-1042,org:BCBP"`
	DeleteCredentials []string          `json:"delete_credentials"  binding:"omitempty,max=100,dive,min=1,max=100" example:"certifications"`
	// EventTime is the source webhook's CloudEvents timestamp used by the
	// LLD §8.8.16 recency guard. Intended for Event Consumer forwarding only;
	// direct callers should omit. Stale values (<= users.last_idp_sync_at)
	// silently no-op the patch and set X-IdP-Sync-Skipped: true on the response.
	EventTime *time.Time `json:"event_time"          format:"date-time" example:"2026-06-01T12:00:00Z"`
}

// ── Swagger-only response types ───────────────────────────────────────────────
// These typed structs mirror the gin.H maps returned by several handlers and
// are referenced solely in Swaggo @Success/@Failure annotations so that the
// generated spec contains accurate JSON schemas.

type AvailabilityResponse struct {
	UserID         uuid.UUID          `json:"user_id"        format:"uuid"      example:"a1b2c3d4-e5f6-7890-abcd-ef1234567890"`
	Status         AvailabilityStatus `json:"status"         example:"ooo"`
	OOOFrom        *time.Time         `json:"ooo_from"       format:"date-time" example:"2026-07-01T00:00:00Z"`
	OOOUntil       *time.Time         `json:"ooo_until"      format:"date-time" example:"2026-07-14T23:59:59Z"`
	DelegateUserID *uuid.UUID         `json:"delegate_user_id" format:"uuid"    example:"b2c3d4e5-f6a7-8901-bcde-f12345678901"`
	Note           string             `json:"note"           example:"Annual leave"`
	RecordVersion  int64              `json:"record_version" example:"2"`
	UpdatedAt      time.Time          `json:"updated_at"     format:"date-time" example:"2026-01-01T00:00:00Z"`
}

type NotifPrefItemResponse struct {
	EventType        string           `json:"event_type"        example:"document.approved"`
	Channels         []string         `json:"channels"          example:"[\"email\",\"push\"]"`
	UrgencyThreshold UrgencyThreshold `json:"urgency_threshold" example:"normal"`
}

type NotifPrefsListResponse struct {
	Preferences []NotifPrefItemResponse `json:"preferences"`
}

// LLMContextResponse matches LLD §5.4 (13) exactly. tenant_id and
// availability_status were previously emitted; they are dropped because RAG
// & Generation reads only what the LLD enumerates and additional fields make
// strict-schema clients fail validation.
type LLMContextResponse struct {
	UserID           uuid.UUID         `json:"user_id"          format:"uuid" example:"a1b2c3d4-e5f6-7890-abcd-ef1234567890"`
	PreferredModel   string            `json:"preferred_model"                example:"claude-opus-4-7"`
	WritingTone      WritingTone       `json:"writing_tone"                   example:"technical"`
	Templates        []string          `json:"templates"`
	ContextDocuments []string          `json:"context_documents"`
	Credentials      map[string]string `json:"credentials"`
	DisplayName      string            `json:"display_name"                   example:"Alice Smith"`
	JobTitle         string            `json:"job_title"                      example:"Staff Engineer"`
	Locale           string            `json:"locale"                         example:"en-US"`
	Timezone         string            `json:"timezone"                       example:"America/New_York"`
	// Deleted is true for a GDPR soft-deleted user; the other fields are then
	// scrubbed placeholders and must not be used to build a prompt.
	Deleted bool `json:"deleted" example:"false"`
}

type SignatureConfirmResponse struct {
	UserID             uuid.UUID `json:"user_id"              format:"uuid"      example:"a1b2c3d4-e5f6-7890-abcd-ef1234567890"`
	SignatureKey       string    `json:"signature_key"        example:"f0e1d2c3-b4a5-6789-0fed-cba987654321/signatures/sig.png"`
	SignatureImageHash string    `json:"signature_image_hash" example:"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"`
	UpdatedAt          time.Time `json:"updated_at"           format:"date-time" example:"2026-06-01T12:00:00Z"`
}

// SignatureURLResponse is returned by GET /internal/users/:id/signature.
// Fields follow LLD §5.4 #14 exactly: user_id, signature_url,
// signature_image_hash, updated_at.
type SignatureURLResponse struct {
	UserID             uuid.UUID `json:"user_id"              format:"uuid"      example:"a1b2c3d4-e5f6-7890-abcd-ef1234567890"`
	SignatureURL       string    `json:"signature_url"        example:"https://s3.amazonaws.com/bucket/key?X-Amz-Signature=..."`
	SignatureImageHash string    `json:"signature_image_hash" example:"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"`
	UpdatedAt          time.Time `json:"updated_at"           format:"date-time" example:"2026-06-01T12:00:00Z"`
}

type BatchUsersResponse struct {
	Users      []UserResponse `json:"users"`
	Missing    []uuid.UUID    `json:"missing" format:"uuid"`
	Pagination PaginationMeta `json:"pagination"`
}

// ── Converters ────────────────────────────────────────────────────────────────

// toUserResponse builds the public UserResponse. showPhone gates the `phone`
// field per LLD §5.2: it is returned only to the user themselves or to a
// tenant_admin / tenant_owner. Internal iam-system callers pass true.
func toUserResponse(u *domain.User, a *domain.Availability, showPhone bool) UserResponse {
	phone := ""
	if showPhone {
		phone = u.Phone
	}
	resp := UserResponse{
		ID:                    u.ID,
		TenantID:              u.TenantID,
		Email:                 u.Email,
		Username:              u.Username,
		DisplayName:           u.DisplayName,
		DisplayNameOverridden: u.DisplayNameOverridden,
		JobTitle:              u.JobTitle,
		JobTitleOverridden:    u.JobTitleOverridden,
		Timezone:              u.Timezone,
		Locale:                u.Locale,
		Phone:                 phone,
		Status:                string(u.Status),
		Source:                string(u.Source),
		Provisional:           u.Provisional,
		Credentials:           u.Credentials,
		RecordVersion:         u.RecordVersion,
		CreatedAt:             u.CreatedAt,
		UpdatedAt:             u.UpdatedAt,
	}
	if a != nil {
		ar := &AvailabilityResp{
			Status:         AvailabilityStatus(a.Status),
			OOOFrom:        a.OOOFrom,
			OOOUntil:       a.OOOUntil,
			DelegateUserID: a.DelegateUserID,
			Note:           a.Note,
		}
		resp.Availability = ar
	}
	return resp
}

func toLLMPrefsResponse(p *domain.LLMPreferences) LLMPrefsResponse {
	templates := p.Templates
	if templates == nil {
		templates = []string{}
	}
	docs := p.ContextDocuments
	if docs == nil {
		docs = []string{}
	}
	return LLMPrefsResponse{
		PreferredModel:   p.PreferredModel,
		WritingTone:      WritingTone(p.WritingTone),
		Templates:        templates,
		ContextDocuments: docs,
		RecordVersion:    p.RecordVersion,
		UpdatedAt:        p.UpdatedAt,
	}
}

func toLLMContextResponse(lc *domain.LLMContext) LLMContextResponse {
	templates := lc.Templates
	if templates == nil {
		templates = []string{}
	}
	docs := lc.ContextDocuments
	if docs == nil {
		docs = []string{}
	}
	creds := lc.Credentials
	if creds == nil {
		creds = map[string]string{}
	}
	return LLMContextResponse{
		UserID:           lc.UserID,
		PreferredModel:   lc.PreferredModel,
		WritingTone:      WritingTone(lc.WritingTone),
		Templates:        templates,
		ContextDocuments: docs,
		Credentials:      creds,
		DisplayName:      lc.DisplayName,
		JobTitle:         lc.JobTitle,
		Locale:           lc.Locale,
		Timezone:         lc.Timezone,
		Deleted:          lc.Deleted,
	}
}

// ── Notification context (internal) ───────────────────────────────────────────

// NotificationContextRequest is the body of POST /internal/users:notification-context.
type NotificationContextRequest struct {
	TenantID uuid.UUID   `json:"tenant_id" binding:"required"                   format:"uuid" example:"f0e1d2c3-b4a5-6789-0fed-cba987654321"`
	UserIDs  []uuid.UUID `json:"user_ids"  binding:"required,min=1,max=100"     format:"uuid"`
}

// NotificationContextPref is one active user_notification_preferences row.
type NotificationContextPref struct {
	EventType        string           `json:"event_type"        example:"task.assigned"`
	Channels         []string         `json:"channels"          example:"email,push"`
	UrgencyThreshold UrgencyThreshold `json:"urgency_threshold" example:"normal"`
}

// NotificationContextUser is the per-user notification context.
// email is the primary address, null when the user has none; email_verified is
// true exactly when email is non-null (primary addresses are always verified).
type NotificationContextUser struct {
	UserID        uuid.UUID                 `json:"user_id"        format:"uuid" example:"a1b2c3d4-e5f6-7890-abcd-ef1234567890"`
	Email         *string                   `json:"email"          example:"alice.smith@acmecorp.com"`
	EmailVerified bool                      `json:"email_verified" example:"true"`
	DisplayName   string                    `json:"display_name"   example:"Alice Smith"`
	Locale        string                    `json:"locale"         example:"en-US"`
	Status        string                    `json:"status"         enums:"active,disabled,deleted" example:"active"`
	Preferences   []NotificationContextPref `json:"preferences"`
}

// NotificationContextResponse lists the users that exist in the tenant; unknown
// IDs are omitted, not reported.
type NotificationContextResponse struct {
	Users []NotificationContextUser `json:"users"`
}

func toNotificationContextResponse(items []*domain.NotificationContext) NotificationContextResponse {
	users := make([]NotificationContextUser, 0, len(items))
	for _, nc := range items {
		prefs := make([]NotificationContextPref, 0, len(nc.Preferences))
		for _, p := range nc.Preferences {
			chs := make([]string, len(p.Channels))
			for i, ch := range p.Channels {
				chs[i] = string(ch)
			}
			prefs = append(prefs, NotificationContextPref{
				EventType: p.EventType, Channels: chs, UrgencyThreshold: UrgencyThreshold(p.UrgencyThreshold),
			})
		}
		users = append(users, NotificationContextUser{
			UserID: nc.UserID, Email: nc.Email, EmailVerified: nc.EmailVerified,
			DisplayName: nc.DisplayName, Locale: nc.Locale, Status: string(nc.Status), Preferences: prefs,
		})
	}
	return NotificationContextResponse{Users: users}
}
