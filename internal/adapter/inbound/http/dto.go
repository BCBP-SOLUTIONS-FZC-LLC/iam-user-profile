package http

import (
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/google/uuid"
)

// ── User ──────────────────────────────────────────────────────────────────────

type UserResponse struct {
	ID                    uuid.UUID         `json:"id"`
	TenantID              uuid.UUID         `json:"tenant_id"`
	Email                 string            `json:"email"`
	Username              string            `json:"username,omitempty"`
	DisplayName           string            `json:"display_name"`
	DisplayNameOverridden bool              `json:"display_name_overridden"`
	JobTitle              string            `json:"job_title"`
	JobTitleOverridden    bool              `json:"job_title_overridden"`
	Timezone              string            `json:"timezone"`
	Locale                string            `json:"locale"`
	Phone                 string            `json:"phone,omitempty"`
	Status                string            `json:"status"`
	Provisional           bool              `json:"provisional"`
	RecordVersion         int64             `json:"record_version"`
	UpdatedAt             time.Time         `json:"updated_at"`
	Availability          *AvailabilityResp `json:"availability,omitempty"`
}

type AvailabilityResp struct {
	Status     string     `json:"status"`
	OOOFrom    *time.Time `json:"ooo_from,omitempty"`
	OOOUntil   *time.Time `json:"ooo_until,omitempty"`
	DelegateID *uuid.UUID `json:"delegate_id,omitempty"`
	Note       string     `json:"note,omitempty"`
}

type PatchUserRequest struct {
	DisplayName           *string           `json:"display_name"`
	DisplayNameOverridden *bool             `json:"display_name_overridden"`
	JobTitle              *string           `json:"job_title"`
	JobTitleOverridden    *bool             `json:"job_title_overridden"`
	Timezone              *string           `json:"timezone"`
	Locale                *string           `json:"locale"`
	Phone                 *string           `json:"phone"`
	Credentials           map[string]string `json:"credentials"`
	ExpectedVersion       *int64            `json:"expected_version"`
}

type BatchRequest struct {
	IDs []uuid.UUID `json:"ids" binding:"required,min=1,max=200"`
}

// ── Availability ──────────────────────────────────────────────────────────────

type PutAvailabilityRequest struct {
	Status          string     `json:"status" binding:"required"`
	OOOFrom         *time.Time `json:"ooo_from"`
	OOOUntil        *time.Time `json:"ooo_until"`
	DelegateID      *uuid.UUID `json:"delegate_id"`
	Note            string     `json:"note"`
	ExpectedVersion *int64     `json:"expected_version"`
}

// ── LLM Preferences ───────────────────────────────────────────────────────────

type LLMPrefsResponse struct {
	PreferredModel   string    `json:"preferred_model"`
	WritingTone      string    `json:"writing_tone"`
	Templates        []string  `json:"templates"`
	ContextDocuments []string  `json:"context_documents"`
	RecordVersion    int64     `json:"record_version"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type PutLLMPrefsRequest struct {
	PreferredModel   *string  `json:"preferred_model"`
	WritingTone      *string  `json:"writing_tone"`
	Templates        []string `json:"templates"`
	ContextDocuments []string `json:"context_documents"`
	ExpectedVersion  *int64   `json:"expected_version"`
}

// ── Notification Preferences ─────────────────────────────────────────────────

type NotifPrefItem struct {
	EventType        string `json:"event_type" binding:"required"`
	Channel          string `json:"channel" binding:"required"`
	UrgencyThreshold string `json:"urgency_threshold" binding:"required"`
}

type PutNotifPrefsRequest struct {
	Preferences []NotifPrefItem `json:"preferences" binding:"required"`
}

// ── Signature ─────────────────────────────────────────────────────────────────

type PresignRequest struct {
	ContentType string `json:"content_type" binding:"required"`
}

type PresignResponse struct {
	UploadURL string `json:"upload_url"`
	ObjectKey string `json:"object_key"`
	ExpiresIn int    `json:"expires_in_seconds"`
}

type ConfirmSignatureRequest struct {
	ObjectKey          string `json:"object_key" binding:"required"`
	SignatureImageHash string `json:"signature_image_hash" binding:"required"`
	ExpectedVersion    *int64 `json:"expected_version"`
}

// ── Internal provisioning ─────────────────────────────────────────────────────

type ProvisionRequest struct {
	UserID      uuid.UUID         `json:"user_id" binding:"required"`
	TenantID    uuid.UUID         `json:"tenant_id" binding:"required"`
	Email       string            `json:"email" binding:"required"`
	Username    string            `json:"username"`
	DisplayName string            `json:"display_name"`
	JobTitle    string            `json:"job_title"`
	Attributes  map[string]string `json:"attributes"`
}

type PatchIdentityRequest struct {
	Email       *string           `json:"email"`
	Username    *string           `json:"username"`
	DisplayName *string           `json:"display_name"`
	JobTitle    *string           `json:"job_title"`
	Attributes  map[string]string `json:"attributes"`
}

// ── Error response ────────────────────────────────────────────────────────────

type ErrorResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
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
		Provisional:           u.Provisional,
		RecordVersion:         u.RecordVersion,
		UpdatedAt:             u.UpdatedAt,
	}
	if a != nil {
		ar := &AvailabilityResp{
			Status:     string(a.Status),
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
		WritingTone:      p.WritingTone,
		Templates:        templates,
		ContextDocuments: docs,
		RecordVersion:    p.RecordVersion,
		UpdatedAt:        p.UpdatedAt,
	}
}
