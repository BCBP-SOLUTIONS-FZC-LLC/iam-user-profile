package service

import (
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
)

// FieldError describes a single input validation failure.
type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

var (
	// E.164: + followed by 7-15 digits (country code first digit is non-zero).
	// Allows no spaces, dashes, or other chars — digits + leading + only.
	e164Re = regexp.MustCompile(`^\+[1-9]\d{6,14}$`)

	// BCP-47: 2-3 letter language tag with optional subtags (e.g. en-US, zh-Hans-CN).
	bcp47Re = regexp.MustCompile(`^[a-zA-Z]{2,3}(-[a-zA-Z0-9]{2,8})*$`)

	// credItemRe validates a single item in a comma-separated credential value.
	// Allowed: alphanumeric, hyphen, slash, parentheses, dot, ASCII space.
	credItemRe = regexp.MustCompile(`^[a-zA-Z0-9\-/(). ]+$`)

	// SHA-256 hex: exactly 64 lowercase hex characters.
	sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

	// usernameValRe is the service-layer username validator (post-normalization).
	// Accepts lowercase letters, digits, hyphens, and underscores only.
	usernameValRe = regexp.MustCompile(`^[a-z0-9_-]+$`)

	validLLMTones = map[string]bool{
		"formal": true, "technical": true, "concise": true, "persuasive": true, "neutral": true,
	}

	validAvailabilityStatuses = map[string]bool{
		"available": true, "busy": true, "ooo": true,
	}

	validNotificationChannels = map[string]bool{
		"email": true, "push": true, "slack": true, "teams": true,
	}

	validUrgencyThresholds = map[string]bool{
		"any": true, "normal": true, "high": true, "critical": true,
	}

	validSignatureContentTypes = map[string]bool{
		"image/png": true, "image/jpeg": true,
	}
)

const (
	oooMaxDays         = 180
	emailMaxLen        = 254 // RFC 5321 §4.5.3
	localPartMaxLen    = 64  // RFC 5321 §4.5.3
	usernameMinLen     = 3
	usernameMaxLen     = 64
	credItemMaxLen     = 64
	credMaxKeys        = 32
	credKeyMaxLen      = 64
	noteMaxLen         = 500
	ctxDocsMax         = 10
	ctxDocItemMaxLen   = 1000
	templatesMax       = 20
	templateItemMaxLen = 500
)

func fe(field, code, msg string) FieldError {
	return FieldError{Field: field, Code: code, Message: msg}
}

// ValidateDisplayName checks v is 1-200 chars with no control characters (LLD §5.1).
// A whitespace-only value counts as empty; the trim is used only for this check
// and does not change the value the caller stores.
func ValidateDisplayName(field, v string) []FieldError {
	if strings.TrimSpace(v) == "" {
		return []FieldError{fe(field, "required", "must not be empty")}
	}
	var errs []FieldError
	if len([]rune(v)) > 200 {
		errs = append(errs, fe(field, "too_long", "must be 200 characters or fewer"))
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			errs = append(errs, fe(field, "invalid_chars", "must not contain control characters"))
			break
		}
	}
	return errs
}

// ValidateEmail checks v is RFC 5322 compliant, normalized to lowercase,
// at most 254 chars, and has a TLD of at least 2 characters.
// It rejects display-name syntax (e.g. "Alice <a@b.com>").
// The IdP is the source of truth; users cannot change their own email.
func ValidateEmail(field, v string) []FieldError {
	if v == "" {
		return []FieldError{fe(field, "required", "must not be empty")}
	}
	if len(v) > emailMaxLen {
		return []FieldError{fe(field, "too_long", "must not exceed 254 characters")}
	}
	addr, err := mail.ParseAddress(v)
	if err != nil || addr.Address != v {
		return []FieldError{fe(field, "invalid_format", "must be a valid RFC 5322 email address")}
	}
	if v != strings.ToLower(v) {
		return []FieldError{fe(field, "not_lowercase", "email address must be lowercase")}
	}
	atIdx := strings.LastIndex(v, "@")
	local := v[:atIdx]
	domain := v[atIdx+1:]

	// RFC 5321 §4.5.3: local part must not exceed 64 characters.
	if len(local) > localPartMaxLen {
		return []FieldError{fe(field, "invalid_format", "local part must not exceed 64 characters")}
	}
	// RFC 5322: consecutive dots are not permitted in the local part.
	if strings.Contains(local, "..") {
		return []FieldError{fe(field, "invalid_format", "local part must not contain consecutive dots")}
	}
	// RFC 5322: local part must not start or end with a dot.
	if strings.HasPrefix(local, ".") || strings.HasSuffix(local, ".") {
		return []FieldError{fe(field, "invalid_format", "local part must not start or end with a dot")}
	}

	// TLD must be at least 2 chars to prevent injection and spoofing.
	// Reject non-ASCII domain (IDN must be punycode-encoded before reaching this service).
	for _, r := range domain {
		if r > 127 {
			return []FieldError{fe(field, "invalid_format", "must be a valid RFC 5322 email address")}
		}
	}
	lastDot := strings.LastIndex(domain, ".")
	if lastDot < 0 || len(domain[lastDot+1:]) < 2 {
		return []FieldError{fe(field, "invalid_tld", "email domain must have a TLD of at least 2 characters")}
	}
	return nil
}

// ValidatePhone checks v is strict E.164 format (digits + leading + only, max 15 digits)
// or empty. Prevents injection — no spaces, dashes, or parentheses are permitted.
func ValidatePhone(field, v string) []FieldError {
	if v == "" {
		return nil
	}
	if !e164Re.MatchString(v) {
		return []FieldError{fe(field, "invalid_format", "must be in E.164 format (+<digits>, e.g. +12125551234) or empty")}
	}
	return nil
}

// ValidateTimezone checks v is a non-empty, valid IANA timezone name.
func ValidateTimezone(field, v string) []FieldError {
	if v == "" {
		return []FieldError{fe(field, "invalid_timezone", "must be a valid IANA timezone (e.g. America/New_York)")}
	}
	if err := validateTimezone(v); err != nil {
		return []FieldError{fe(field, "invalid_timezone", "must be a valid IANA timezone (e.g. America/New_York)")}
	}
	return nil
}

// ValidateLocale checks v matches the BCP-47 pattern. Empty values are accepted.
func ValidateLocale(field, v string) []FieldError {
	if v == "" {
		return nil
	}
	if !bcp47Re.MatchString(v) {
		return []FieldError{fe(field, "invalid_locale", "must be a valid BCP-47 locale tag (e.g. en-US)")}
	}
	return nil
}

// ValidateUsername checks v is 3-64 chars of lowercase letters, digits, hyphens,
// and underscores only (no spaces, unicode, or other special characters).
// The caller must normalize to lowercase with strings.ToLower before calling.
// Username is immutable from the IdP; users cannot change it directly.
func ValidateUsername(field, v string) []FieldError {
	if v == "" {
		return nil
	}
	if len(v) < usernameMinLen {
		return []FieldError{fe(field, "too_short", "must be at least 3 characters")}
	}
	if len(v) > usernameMaxLen {
		return []FieldError{fe(field, "too_long", "must be 64 characters or fewer")}
	}
	if !usernameValRe.MatchString(v) {
		return []FieldError{fe(field, "invalid_format", "must contain only lowercase letters, digits, hyphens, and underscores")}
	}
	return nil
}

// ValidateCredentials validates credential map values as comma-separated lists.
// Each comma-separated item must be 1-100 chars of alphanumeric, -, /, (, ), ., or space.
// Example value: "AWS-SAA, GCP-Associate, CISM".
// Prevents log-line injection and display confusion.
func ValidateCredentials(field string, creds map[string]string) []FieldError {
	if len(creds) > credMaxKeys {
		return []FieldError{fe(field, "too_many_keys", "credentials map must not exceed 32 entries")}
	}
	var errs []FieldError
	for k, v := range creds {
		if len(k) > credKeyMaxLen {
			errs = append(errs, fe(field+"."+k, "key_too_long", "credential key must be 64 characters or fewer"))
			continue
		}
		if v == "" {
			continue
		}
		items := strings.Split(v, ",")
		for _, raw := range items {
			item := strings.TrimSpace(raw)
			if item == "" {
				errs = append(errs, fe(field+"."+k, "invalid_item",
					"comma-separated items must not be empty"))
				continue
			}
			if len(item) > credItemMaxLen {
				errs = append(errs, fe(field+"."+k, "item_too_long",
					"each credential item must be 64 characters or fewer"))
				continue
			}
			if !credItemRe.MatchString(item) {
				errs = append(errs, fe(field+"."+k, "invalid_chars",
					"each item must contain only alphanumeric, -, /, (, ), ., and space characters"))
			}
		}
	}
	return errs
}

// ValidateOOOWindow validates that until is after from and the window is at most 180 days.
// Both from and until must be non-nil when status is OOO.
func ValidateOOOWindow(fromField, untilField string, from, until *time.Time) []FieldError {
	var errs []FieldError
	if from == nil {
		errs = append(errs, fe(fromField, "required", "ooo_from is required when status is ooo"))
	}
	if until == nil {
		errs = append(errs, fe(untilField, "required", "ooo_until is required when status is ooo"))
	}
	if from != nil && until != nil {
		if !until.After(*from) {
			errs = append(errs, fe(untilField, "invalid_window", "ooo_until must be after ooo_from"))
		} else if until.Sub(*from) > oooMaxDays*24*time.Hour {
			errs = append(errs, fe(untilField, "window_too_large", "OOO window must not exceed 180 days"))
		}
	}
	return errs
}

// ValidateLLMTone checks v is one of the allowed writing tone values.
// Empty values are accepted (field is optional).
func ValidateLLMTone(field, v string) []FieldError {
	if v == "" {
		return nil
	}
	if !validLLMTones[v] {
		return []FieldError{fe(field, "invalid_tone", "must be one of: formal, technical, concise, persuasive, neutral")}
	}
	return nil
}

// ValidateAvailabilityStatus checks v is one of: available, busy, ooo.
func ValidateAvailabilityStatus(field, v string) []FieldError {
	if !validAvailabilityStatuses[v] {
		return []FieldError{fe(field, "invalid_status", "must be one of: available, busy, ooo")}
	}
	return nil
}

// ValidateJobTitle checks v is at most 200 chars with no control characters.
// Empty values are accepted — job title is an optional field.
func ValidateJobTitle(field, v string) []FieldError {
	if v == "" {
		return nil
	}
	var errs []FieldError
	if len([]rune(v)) > 200 {
		errs = append(errs, fe(field, "too_long", "must be 200 characters or fewer"))
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			errs = append(errs, fe(field, "invalid_chars", "must not contain control characters"))
			break
		}
	}
	return errs
}

// ValidateNote checks v is at most 500 chars. Empty values are accepted.
func ValidateNote(field, v string) []FieldError {
	if v == "" {
		return nil
	}
	if len([]rune(v)) > noteMaxLen {
		return []FieldError{fe(field, "too_long", "must be 500 characters or fewer")}
	}
	return nil
}

// ValidateContextDocuments checks the slice has at most 10 entries and each
// entry is at most 1000 characters.
func ValidateContextDocuments(field string, docs []string) []FieldError {
	if len(docs) > ctxDocsMax {
		return []FieldError{fe(field, "too_many_items", "must not exceed 10 context documents")}
	}
	var errs []FieldError
	for i, doc := range docs {
		if len([]rune(doc)) > ctxDocItemMaxLen {
			errs = append(errs, fe(fmt.Sprintf("%s[%d]", field, i), "item_too_long",
				"each context document must be 1000 characters or fewer"))
		}
	}
	return errs
}

// ValidateTemplates checks the slice has at most 20 entries and each entry is
// at most 500 characters.
func ValidateTemplates(field string, templates []string) []FieldError {
	if len(templates) > templatesMax {
		return []FieldError{fe(field, "too_many_items", "must not exceed 20 templates")}
	}
	var errs []FieldError
	for i, t := range templates {
		if len([]rune(t)) > templateItemMaxLen {
			errs = append(errs, fe(fmt.Sprintf("%s[%d]", field, i), "item_too_long",
				"each template must be 500 characters or fewer"))
		}
	}
	return errs
}

// ValidateNotificationChannel checks v is one of the accepted delivery channels.
func ValidateNotificationChannel(field, v string) []FieldError {
	if !validNotificationChannels[v] {
		return []FieldError{fe(field, "invalid_channel", "must be one of: email, push, slack, teams")}
	}
	return nil
}

// ValidateNotificationChannels validates a 0–4 element slice of channel strings.
// An empty slice is valid and means the user has muted this event type (LLD §4.2, §5.4 #9).
func ValidateNotificationChannels(field string, vs []string) []FieldError {
	if len(vs) > 4 {
		return []FieldError{fe(field, "too_many_channels", "at most 4 channels are allowed")}
	}
	var errs []FieldError
	for i, v := range vs {
		if !validNotificationChannels[v] {
			errs = append(errs, fe(fmt.Sprintf("%s[%d]", field, i), "invalid_channel",
				"must be one of: email, push, slack, teams"))
		}
	}
	return errs
}

// ValidateUrgencyThreshold checks v is one of the accepted urgency levels.
func ValidateUrgencyThreshold(field, v string) []FieldError {
	if !validUrgencyThresholds[v] {
		return []FieldError{fe(field, "invalid_urgency_threshold", "must be one of: any, normal, high, critical")}
	}
	return nil
}

// ValidateSignatureContentType checks v is an accepted image MIME type.
func ValidateSignatureContentType(field, v string) []FieldError {
	if !validSignatureContentTypes[v] {
		return []FieldError{fe(field, "invalid_content_type", "must be one of: image/png, image/jpeg")}
	}
	return nil
}

// ValidateSignatureHash checks v is a 64-character lowercase hex SHA-256 digest.
func ValidateSignatureHash(field, v string) []FieldError {
	if !sha256Re.MatchString(v) {
		return []FieldError{fe(field, "invalid_hash", "must be a 64-character lowercase hex SHA-256 hash")}
	}
	return nil
}

// ValidateSignatureKey checks v is exactly the target user's signature key
// (domain.SignatureObjectKey) — the key PresignPut issued. A tenant-prefix
// check alone let a user confirm another user's object as their own, and a
// later DELETE would then erase that other user's signature.
func ValidateSignatureKey(field, v string, tenantID, userID uuid.UUID) []FieldError {
	if v != domain.SignatureObjectKey(tenantID, userID) {
		return []FieldError{fe(field, "invalid_key", "object key must be the key issued by the presign call for this user")}
	}
	return nil
}

var (
	validUserSources = map[string]bool{
		"local": true, "federated": true,
	}
	// "deleted" is intentionally excluded — use SoftDelete to set this status;
	// it scrubs PII fields and emits the correct domain event.
	validUserStatuses = map[string]bool{
		"active": true, "disabled": true,
	}
)

// ValidateUserSource checks v is one of: local, federated. Empty is accepted (defaults to local).
func ValidateUserSource(field, v string) []FieldError {
	if v == "" {
		return nil
	}
	if !validUserSources[v] {
		return []FieldError{fe(field, "invalid_source", "must be one of: local, federated")}
	}
	return nil
}

// ValidateUserStatus checks v is one of: active, disabled. Empty is accepted (no change).
func ValidateUserStatus(field, v string) []FieldError {
	if v == "" {
		return nil
	}
	if !validUserStatuses[v] {
		return []FieldError{fe(field, "invalid_status", "must be one of: active, disabled")}
	}
	return nil
}
