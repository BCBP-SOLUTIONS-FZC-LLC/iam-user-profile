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
	Status     AvailabilityStatus `json:"status"               example:"ooo"`
	OOOFrom    *time.Time         `json:"ooo_from,omitempty"   format:"date-time" example:"2026-07-01T00:00:00Z"`
	OOOUntil   *time.Time         `json:"ooo_until,omitempty"  format:"date-time" example:"2026-07-14T23:59:59Z"`
	DelegateID *uuid.UUID         `json:"delegate_id,omitempty" format:"uuid" example:"b2c3d4e5-f6a7-8901-bcde-f12345678901"`
	Note       string             `json:"note,omitempty"        example:"Annual leave"`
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
	DelegateID      *uuid.UUID         `json:"delegate_id"  format:"uuid"                                                       example:"b2c3d4e5-f6a7-8901-bcde-f12345678901"`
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
	Channels         []string         `json:"channels"          binding:"omitempty"                    example:"[\"email\",\"in_app\"]"`
	UrgencyThreshold UrgencyThreshold `json:"urgency_threshold" binding:"omitempty"                    example:"normal"`
}

type PutNotifPrefsRequest struct {
	Preferences []NotifPrefItem `json:"preferences" binding:"required,min=1,max=50,dive"`
}

// ── Signature ─────────────────────────────────────────────────────────────────

// PresignRequest requests a presigned upload URL for a signature image.
type PresignRequest struct {
	ContentType SignatureContentType `json:"content_type" binding:"required"                           example:"image/png"`
}

type PresignResponse struct {
	UploadURL        string `json:"upload_url"          example:"https://s3.amazonaws.com/bucket/key?X-Amz-Signature=..."`
	ObjectKey        string `json:"object_key"          example:"f0e1d2c3-b4a5-6789-0fed-cba987654321/signatures/sig.png"`
	ExpiresIn        int    `json:"expires_in_seconds"  example:"300"`
	MaxFileSizeBytes int64  `json:"max_file_size_bytes" example:"1048576"`
}

// ConfirmSignatureRequest confirms a completed signature upload.
// signature_image_hash must be exactly 64 lowercase hex characters (SHA-256).
// object_key must be scoped under the caller's tenant prefix (<tenant_id>/).
type ConfirmSignatureRequest struct {
	ObjectKey          string `json:"object_key"           binding:"required,min=1,max=500" example:"f0e1d2c3-b4a5-6789-0fed-cba987654321/signatures/sig.png"`
	SignatureImageHash string `json:"signature_image_hash" binding:"required,len=64"        example:"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"`
	ExpectedVersion    *int64 `json:"expected_version"     binding:"omitempty,min=1"        example:"1"`
}

// ── Internal provisioning ─────────────────────────────────────────────────────

// ProvisionRequest provisions a new user profile record.
// email must be a valid RFC 5322 address in lowercase.
// display_name must be 1-200 chars with no control characters (optional, LLD §5.1).
// saml_attributes is forwarded by the Event Consumer from federated IdP assertions;
// it is accepted and silently ignored (LLD §5.4 #15: "passed through for traceability only").
type ProvisionRequest struct {
	UserID          uuid.UUID         `json:"user_id"          binding:"required" format:"uuid"               example:"a1b2c3d4-e5f6-7890-abcd-ef1234567890"`
	TenantID        uuid.UUID         `json:"tenant_id"        binding:"required" format:"uuid"               example:"f0e1d2c3-b4a5-6789-0fed-cba987654321"`
	Email           string            `json:"email"            binding:"required,max=254"                     example:"alice.smith@acmecorp.com"`
	Username        string            `json:"username"         binding:"omitempty,min=3,max=64"               example:"alice_smith"`
	DisplayName     string            `json:"display_name"     binding:"omitempty,max=200"                    example:"Alice Smith"`
	JobTitle        string            `json:"job_title"        binding:"omitempty,max=200"                    example:"Senior Engineer"`
	Source          string            `json:"source"           binding:"omitempty"                            example:"local"`
	Credentials     map[string]string `json:"credentials"      example:"department:Engineering,employee_id:E-1042,org:BCBP"`
	SamlAttributes  map[string]string `json:"saml_attributes"` // accepted and ignored (LLD §5.4 #15)
}

// PatchIdentityRequest updates Keycloak-sourced identity fields on an existing profile.
// email must be a valid RFC 5322 address in lowercase (optional).
// display_name must be 1-200 chars with no control characters (optional, LLD §5.1).
// Credentials are merged with existing values (not replaced). To delete a credential key, pass it in delete_credentials.
type PatchIdentityRequest struct {
	Email             *string           `json:"email"                binding:"omitempty,max=254"               example:"alice.smith@acmecorp.com"`
	Username          *string           `json:"username"            binding:"omitempty,min=3,max=64"         example:"alice_smith"`
	DisplayName       *string           `json:"display_name"        binding:"omitempty,max=200"              example:"Alice Smith"`
	JobTitle          *string           `json:"job_title"           binding:"omitempty,max=200"               example:"Staff Engineer"`
	Status            *string           `json:"status"              binding:"omitempty,max=20"                example:"disabled"`
	Credentials       map[string]string `json:"credentials"         example:"department:Engineering,employee_id:E-1042,org:BCBP"`
	DeleteCredentials []string          `json:"delete_credentials"  binding:"omitempty,max=100,dive,min=1,max=100" example:"certifications"`
}

// ── Error responses ───────────────────────────────────────────────────────────

// ErrorResponse is the unified error body for all non-2xx responses.
// For 422 validation failures, Details is populated with per-field errors;
// for all other status codes (400, 403, 404, 409, 429, 500) Details is omitted.
type ErrorResponse struct {
	Code    string            `json:"code"              example:"user_not_found"`
	Message string            `json:"message"           example:"user not found"`
	Details []ValidationError `json:"details,omitempty"`
}

// ValidationError is a single field-level validation failure, embedded in ErrorResponse.Details.
type ValidationError struct {
	Field   string `json:"field"   example:"display_name"`
	Code    string `json:"code"    example:"too_long"`
	Message string `json:"message" example:"must be 200 characters or fewer"`
}

// ── Swagger-only response types ───────────────────────────────────────────────
// These typed structs mirror the gin.H maps returned by several handlers and
// are referenced solely in Swaggo @Success/@Failure annotations so that the
// generated spec contains accurate JSON schemas.

type AvailabilityResponse struct {
	UserID        uuid.UUID          `json:"user_id"        format:"uuid"      example:"a1b2c3d4-e5f6-7890-abcd-ef1234567890"`
	Status        AvailabilityStatus `json:"status"         example:"ooo"`
	OOOFrom       *time.Time         `json:"ooo_from"       format:"date-time" example:"2026-07-01T00:00:00Z"`
	OOOUntil      *time.Time         `json:"ooo_until"      format:"date-time" example:"2026-07-14T23:59:59Z"`
	DelegateID    *uuid.UUID         `json:"delegate_id"    format:"uuid"      example:"b2c3d4e5-f6a7-8901-bcde-f12345678901"`
	Note          string             `json:"note"           example:"Annual leave"`
	RecordVersion int64              `json:"record_version" example:"2"`
	UpdatedAt     time.Time          `json:"updated_at"     format:"date-time" example:"2026-01-01T00:00:00Z"`
}

type NotifPrefItemResponse struct {
	EventType        string           `json:"event_type"        example:"document.approved"`
	Channels         []string         `json:"channels"          example:"[\"email\",\"in_app\"]"`
	UrgencyThreshold UrgencyThreshold `json:"urgency_threshold" example:"normal"`
}

type NotifPrefsListResponse struct {
	Preferences []NotifPrefItemResponse `json:"preferences"`
}

type LLMContextResponse struct {
	UserID             uuid.UUID          `json:"user_id"             format:"uuid"      example:"a1b2c3d4-e5f6-7890-abcd-ef1234567890"`
	TenantID           uuid.UUID          `json:"tenant_id"           format:"uuid"      example:"f0e1d2c3-b4a5-6789-0fed-cba987654321"`
	DisplayName        string             `json:"display_name"                           example:"Alice Smith"`
	JobTitle           string             `json:"job_title"                              example:"Staff Engineer"`
	Timezone           string             `json:"timezone"                               example:"America/New_York"`
	Locale             string             `json:"locale"                                 example:"en-US"`
	Credentials        map[string]string  `json:"credentials"`
	PreferredModel     string             `json:"preferred_model"                        example:"claude-opus-4-7"`
	WritingTone        WritingTone        `json:"writing_tone"                           example:"technical"`
	Templates          []string           `json:"templates"`
	ContextDocuments   []string           `json:"context_documents"`
	AvailabilityStatus AvailabilityStatus `json:"availability_status"                    example:"ooo"`
}

type SignatureConfirmResponse struct {
	UserID             uuid.UUID `json:"user_id"              format:"uuid" example:"a1b2c3d4-e5f6-7890-abcd-ef1234567890"`
	SignatureKey       string    `json:"signature_key"        example:"f0e1d2c3-b4a5-6789-0fed-cba987654321/signatures/sig.png"`
	SignatureImageHash string    `json:"signature_image_hash" example:"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"`
}

type SignatureURLResponse struct {
	URL                string `json:"url"                  example:"https://s3.amazonaws.com/bucket/key?X-Amz-Signature=..."`
	SignatureImageHash string `json:"signature_image_hash" example:"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"`
	ExpiresInSeconds   int    `json:"expires_in_seconds"   example:"300"`
}

type BatchUsersResponse struct {
	Users      []UserResponse `json:"users"`
	Missing    []uuid.UUID    `json:"missing" format:"uuid"`
	Pagination PaginationMeta `json:"pagination"`
}

// ── Converters ────────────────────────────────────────────────────────────────

func toUserResponse(u *domain.User, a *domain.Availability) UserResponse {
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
		Phone:                 u.Phone,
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
			Status:     AvailabilityStatus(a.Status),
			OOOFrom:    a.OOOFrom,
			OOOUntil:   a.OOOUntil,
			DelegateID: a.DelegateID,
			Note:       a.Note,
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
		UserID:             lc.UserID,
		TenantID:           lc.TenantID,
		DisplayName:        lc.DisplayName,
		JobTitle:           lc.JobTitle,
		Timezone:           lc.Timezone,
		Locale:             lc.Locale,
		Credentials:        creds,
		PreferredModel:     lc.PreferredModel,
		WritingTone:        WritingTone(lc.WritingTone),
		Templates:          templates,
		ContextDocuments:   docs,
		AvailabilityStatus: AvailabilityStatus(lc.AvailabilityStatus),
	}
}
