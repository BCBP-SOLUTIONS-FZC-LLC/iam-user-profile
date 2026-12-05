package validator_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hasErr reports whether errs contains a FieldError with the given field and code.
func hasErr(errs []service.FieldError, field, code string) bool {
	for _, e := range errs {
		if e.Field == field && e.Code == code {
			return true
		}
	}
	return false
}

// noErr asserts there are no errors and provides a useful failure message.
func noErr(t *testing.T, errs []service.FieldError, context string) {
	t.Helper()
	assert.Empty(t, errs, "expected no validation errors for: %s", context)
}

// ── ValidateDisplayName ───────────────────────────────────────────────────────

func TestDisplayName_Valid(t *testing.T) {
	t.Parallel()
	cases := []string{
		"Alice",
		"Alice Smith",
		strings.Repeat("a", 200), // exactly at limit
		"Ünïcödé Näme",           // unicode OK (no control chars)
		"O'Brien",                // apostrophe
		"100% Engineer",          // special chars
	}
	for _, v := range cases {
		noErr(t, service.ValidateDisplayName("display_name", v), v)
	}
}

func TestDisplayName_Empty(t *testing.T) {
	t.Parallel()
	errs := service.ValidateDisplayName("display_name", "")
	assert.True(t, hasErr(errs, "display_name", "required"))
}

// TestDisplayName_WhitespaceOnly_Required covers UPX-P-01: a name made only of
// whitespace (spaces, non-breaking or em spaces) is treated like an empty name
// (same "required" error). Surrounding spaces on a real name stay valid — the
// trim is only used for the blank check, the value itself is not changed.
func TestDisplayName_WhitespaceOnly_Required(t *testing.T) {
	t.Parallel()
	for _, v := range []string{" ", "   ", "  "} {
		errs := service.ValidateDisplayName("display_name", v)
		assert.True(t, hasErr(errs, "display_name", "required"), "%q must be rejected as blank", v)
	}
	noErr(t, service.ValidateDisplayName("display_name", "  Ann  "), "  Ann  ")
}

func TestDisplayName_TooLong(t *testing.T) {
	t.Parallel()
	errs := service.ValidateDisplayName("display_name", strings.Repeat("a", 256))
	assert.True(t, hasErr(errs, "display_name", "too_long"))
}

func TestDisplayName_ControlChars(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		input string
	}{
		{"null byte", "Alice\x00Smith"},
		{"tab", "Alice\tSmith"},
		{"newline", "Alice\nSmith"},
		{"carriage return", "Alice\rSmith"},
		{"escape", "Alice\x1bSmith"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := service.ValidateDisplayName("display_name", tc.input)
			assert.True(t, hasErr(errs, "display_name", "invalid_chars"), "input: %q", tc.input)
		})
	}
}

func TestDisplayName_MultiError_TooLongAndControlChar(t *testing.T) {
	t.Parallel()
	// Both too_long and invalid_chars should be returned.
	input := strings.Repeat("a", 256) + "\x00"
	errs := service.ValidateDisplayName("display_name", input)
	assert.True(t, hasErr(errs, "display_name", "too_long"))
	assert.True(t, hasErr(errs, "display_name", "invalid_chars"))
}

// ── ValidateEmail ─────────────────────────────────────────────────────────────

func TestEmail_Valid(t *testing.T) {
	t.Parallel()
	cases := []string{
		"user@example.com",
		"user.name+tag@sub.domain.org",
		"a@b.co",
		"first.last@company.io",
	}
	for _, v := range cases {
		noErr(t, service.ValidateEmail("email", v), v)
	}
}

func TestEmail_Empty(t *testing.T) {
	t.Parallel()
	errs := service.ValidateEmail("email", "")
	assert.True(t, hasErr(errs, "email", "required"))
}

func TestEmail_TooLong(t *testing.T) {
	t.Parallel()
	// Build a 255-char email: local@<long-domain>.com
	local := strings.Repeat("a", 243)
	email := local + "@example.com" // 243 + 12 = 255 chars
	require.Len(t, email, 255, "test setup error")
	errs := service.ValidateEmail("email", email)
	assert.True(t, hasErr(errs, "email", "too_long"))
}

func TestEmail_ExactlyMaxLen(t *testing.T) {
	t.Parallel()
	// Build a valid 254-char email satisfying BOTH the 254-char envelope limit
	// (RFC 5321 §4.5.3) and the 64-char local part limit.
	// local (64) + @ (1) + domain (189) = 254.
	local := strings.Repeat("a", 64)
	domain := strings.Repeat("a", 185) + ".com" // 185 + 4 = 189 chars
	email := local + "@" + domain
	require.Len(t, email, 254, "test setup error")
	errs := service.ValidateEmail("email", email)
	assert.False(t, hasErr(errs, "email", "too_long"))
	assert.False(t, hasErr(errs, "email", "invalid_format"))
}

func TestEmail_InvalidFormat(t *testing.T) {
	t.Parallel()
	cases := []string{
		"not-an-email",
		"@nodomain",
		"noatsign",
		"user @example.com", // space in local part
		"user@@example.com",
	}
	for _, v := range cases {
		errs := service.ValidateEmail("email", v)
		assert.True(t, hasErr(errs, "email", "invalid_format"), "expected invalid_format for %q", v)
	}
}

func TestEmail_DisplayNameRejected(t *testing.T) {
	t.Parallel()
	errs := service.ValidateEmail("email", "Alice <alice@example.com>")
	assert.True(t, hasErr(errs, "email", "invalid_format"))
}

func TestEmail_UppercaseRejected(t *testing.T) {
	t.Parallel()
	errs := service.ValidateEmail("email", "User@Example.COM")
	assert.True(t, hasErr(errs, "email", "not_lowercase"))
}

func TestEmail_TLDTooShort(t *testing.T) {
	t.Parallel()
	// TLD is only 1 char — invalid.
	errs := service.ValidateEmail("email", "user@domain.c")
	assert.True(t, hasErr(errs, "email", "invalid_tld"))
}

func TestEmail_NoDotInDomain(t *testing.T) {
	t.Parallel()
	// No dot in domain means no TLD at all.
	errs := service.ValidateEmail("email", "user@localhost")
	assert.True(t, hasErr(errs, "email", "invalid_tld"))
}

func TestEmail_TLDExactlyTwoChars(t *testing.T) {
	t.Parallel()
	noErr(t, service.ValidateEmail("email", "user@example.uk"), "2-char TLD")
	noErr(t, service.ValidateEmail("email", "user@example.de"), "2-char TLD")
}

func TestEmail_TLDLong(t *testing.T) {
	t.Parallel()
	noErr(t, service.ValidateEmail("email", "user@example.travel"), "long TLD")
}

func TestEmail_LocalPartTooLong(t *testing.T) {
	t.Parallel()
	// RFC 5321 §4.5.3: local part must not exceed 64 characters.
	local := strings.Repeat("a", 65)
	errs := service.ValidateEmail("email", local+"@example.com")
	assert.True(t, hasErr(errs, "email", "invalid_format"), "local part > 64 chars must be rejected")
}

func TestEmail_LocalPartExactlyMaxLen(t *testing.T) {
	t.Parallel()
	local := strings.Repeat("a", 64)
	noErr(t, service.ValidateEmail("email", local+"@example.com"), "local part at exactly 64 chars must be valid")
}

func TestEmail_ConsecutiveDots(t *testing.T) {
	t.Parallel()
	cases := []string{
		"a..b@example.com",
		"user..name@example.com",
	}
	for _, v := range cases {
		errs := service.ValidateEmail("email", v)
		assert.True(t, hasErr(errs, "email", "invalid_format"), "consecutive dots must be rejected: %q", v)
	}
}

func TestEmail_LeadingTrailingDot(t *testing.T) {
	t.Parallel()
	cases := []string{
		".user@example.com",
		"user.@example.com",
	}
	for _, v := range cases {
		errs := service.ValidateEmail("email", v)
		assert.True(t, hasErr(errs, "email", "invalid_format"), "leading/trailing dot must be rejected: %q", v)
	}
}

// ── ValidatePhone ─────────────────────────────────────────────────────────────

func TestPhone_ValidE164(t *testing.T) {
	t.Parallel()
	cases := []string{
		"+12125551234",     // US (11 digits)
		"+447911123456",    // UK (12 digits)
		"+33612345678",     // France (11 digits)
		"+1234567",         // minimum — 7 digits total (+ + 7)
		"+999999999999999", // maximum — 15 digits total (+ + 15)
	}
	for _, v := range cases {
		noErr(t, service.ValidatePhone("phone", v), v)
	}
}

func TestPhone_Empty(t *testing.T) {
	t.Parallel()
	noErr(t, service.ValidatePhone("phone", ""), "empty string")
}

func TestPhone_InvalidFormat(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		input string
	}{
		{"missing plus", "12125551234"},
		{"dashes", "+1-800-555-1234"},
		{"spaces", "+1 800 555 1234"},
		{"leading zero country", "+0123456789"},
		{"too short", "+123456"}, // only 6 digits after +
		{"letters", "+1abc567890"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := service.ValidatePhone("phone", tc.input)
			assert.True(t, hasErr(errs, "phone", "invalid_format"), "input: %q", tc.input)
		})
	}
}

// ── ValidateTimezone ──────────────────────────────────────────────────────────

func TestTimezone_Valid(t *testing.T) {
	t.Parallel()
	cases := []string{"UTC", "America/New_York", "Europe/London", "Asia/Tokyo", "Pacific/Auckland"}
	for _, v := range cases {
		noErr(t, service.ValidateTimezone("timezone", v), v)
	}
}

func TestTimezone_Invalid(t *testing.T) {
	t.Parallel()
	// Note: Go's time.LoadLocation accepts some abbreviations (EST, GMT, UTC) as
	// fixed-offset zones, so we only test strings that are genuinely unrecognised.
	cases := []string{"Not/A/Timezone", "America/Fake", "ZZZZ", "random_garbage"}
	for _, v := range cases {
		errs := service.ValidateTimezone("timezone", v)
		assert.True(t, hasErr(errs, "timezone", "invalid_timezone"), "expected error for %q", v)
	}
}

func TestTimezone_Empty(t *testing.T) {
	t.Parallel()
	errs := service.ValidateTimezone("timezone", "")
	assert.True(t, hasErr(errs, "timezone", "invalid_timezone"))
}

// ── ValidateLocale ────────────────────────────────────────────────────────────

func TestLocale_Valid(t *testing.T) {
	t.Parallel()
	cases := []string{"en", "en-US", "zh-Hans-CN", "sr-Latn-RS", "pt-BR", "ar"}
	for _, v := range cases {
		noErr(t, service.ValidateLocale("locale", v), v)
	}
}

func TestLocale_Empty(t *testing.T) {
	t.Parallel()
	noErr(t, service.ValidateLocale("locale", ""), "empty is OK (optional)")
}

func TestLocale_Invalid(t *testing.T) {
	t.Parallel()
	cases := []string{"1234", "e", "en_US", "toolongsubtag-xxxxxxxxx"}
	for _, v := range cases {
		errs := service.ValidateLocale("locale", v)
		assert.True(t, hasErr(errs, "locale", "invalid_locale"), "expected error for %q", v)
	}
}

// ── ValidateUsername ──────────────────────────────────────────────────────────

func TestUsername_Valid(t *testing.T) {
	t.Parallel()
	cases := []string{
		"alice",
		"alice_smith",
		"alice-smith",
		"alice123",
		"a1b",                   // exactly 3 chars
		strings.Repeat("a", 64), // exactly 64 chars
		"user_123-name",
	}
	for _, v := range cases {
		noErr(t, service.ValidateUsername("username", v), v)
	}
}

func TestUsername_Empty(t *testing.T) {
	t.Parallel()
	// Username is optional — empty string returns no errors.
	noErr(t, service.ValidateUsername("username", ""), "empty is optional")
}

func TestUsername_TooShort(t *testing.T) {
	t.Parallel()
	cases := []string{"a", "ab"}
	for _, v := range cases {
		errs := service.ValidateUsername("username", v)
		assert.True(t, hasErr(errs, "username", "too_short"), "expected too_short for %q", v)
	}
}

func TestUsername_TooLong(t *testing.T) {
	t.Parallel()
	errs := service.ValidateUsername("username", strings.Repeat("a", 65))
	assert.True(t, hasErr(errs, "username", "too_long"))
}

func TestUsername_InvalidChars(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		input string
	}{
		{"space", "alice smith"},
		{"uppercase", "Alice"},
		{"at sign", "alice@example"},
		{"dot", "alice.smith"},
		{"unicode", "aliceé"},
		{"emoji", "alice\U0001F600"},
		{"slash", "alice/smith"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := service.ValidateUsername("username", tc.input)
			assert.True(t, hasErr(errs, "username", "invalid_format"), "input: %q", tc.input)
		})
	}
}

func TestUsername_ExactlyThreeChars(t *testing.T) {
	t.Parallel()
	noErr(t, service.ValidateUsername("username", "abc"), "3 chars is the minimum")
}

func TestUsername_ExactlySixtyFourChars(t *testing.T) {
	t.Parallel()
	noErr(t, service.ValidateUsername("username", strings.Repeat("a", 64)), "64 chars is the maximum")
}

func TestUsername_SixtyFiveCharsIsInvalid(t *testing.T) {
	t.Parallel()
	errs := service.ValidateUsername("username", strings.Repeat("a", 65))
	assert.True(t, hasErr(errs, "username", "too_long"))
}

// ── ValidateCredentials ───────────────────────────────────────────────────────

func TestCredentials_Valid(t *testing.T) {
	t.Parallel()
	creds := map[string]string{
		"certifications": "AWS-SAA, GCP-Associate, CISM",
		"license":        "PE-12345",
		"degree":         "B.Sc. (Hons)",
		"single":         "AWS-Developer",
		"empty_val":      "", // empty values are skipped
	}
	noErr(t, service.ValidateCredentials("credentials", creds), "valid comma-separated creds")
}

func TestCredentials_NilMap(t *testing.T) {
	t.Parallel()
	noErr(t, service.ValidateCredentials("credentials", nil), "nil map")
}

func TestCredentials_EmptyMap(t *testing.T) {
	t.Parallel()
	noErr(t, service.ValidateCredentials("credentials", map[string]string{}), "empty map")
}

func TestCredentials_SingleValidItem(t *testing.T) {
	t.Parallel()
	creds := map[string]string{"cert": "CISSP"}
	noErr(t, service.ValidateCredentials("credentials", creds), "single item")
}

func TestCredentials_ItemWithAllowedSpecialChars(t *testing.T) {
	t.Parallel()
	creds := map[string]string{
		"a": "AWS/GCP (Professional). v2",
	}
	noErr(t, service.ValidateCredentials("credentials", creds), "slashes, parens, dot, space")
}

func TestCredentials_EmptyItemAfterSplit(t *testing.T) {
	t.Parallel()
	// Trailing comma produces an empty item after split.
	creds := map[string]string{"key": "AWS-SAA,"}
	errs := service.ValidateCredentials("credentials", creds)
	assert.True(t, hasErr(errs, "credentials.key", "invalid_item"))
}

func TestCredentials_ConsecutiveCommas(t *testing.T) {
	t.Parallel()
	// Two commas adjacent produce an empty item.
	creds := map[string]string{"key": "AWS-SAA,,CISSP"}
	errs := service.ValidateCredentials("credentials", creds)
	assert.True(t, hasErr(errs, "credentials.key", "invalid_item"))
}

func TestCredentials_ItemTooLong(t *testing.T) {
	t.Parallel()
	longItem := strings.Repeat("a", 101)
	creds := map[string]string{"key": longItem}
	errs := service.ValidateCredentials("credentials", creds)
	assert.True(t, hasErr(errs, "credentials.key", "item_too_long"))
}

func TestCredentials_ItemExactlyMaxLen(t *testing.T) {
	t.Parallel()
	exactItem := strings.Repeat("a", 64)
	creds := map[string]string{"key": exactItem}
	noErr(t, service.ValidateCredentials("credentials", creds), "64-char item is at limit")
}

func TestCredentials_InvalidCharsAtSign(t *testing.T) {
	t.Parallel()
	creds := map[string]string{"email": "user@example.com"}
	errs := service.ValidateCredentials("credentials", creds)
	assert.True(t, hasErr(errs, "credentials.email", "invalid_chars"))
}

func TestCredentials_InvalidCharsNullByte(t *testing.T) {
	t.Parallel()
	creds := map[string]string{"key": "val\x00ue"}
	errs := service.ValidateCredentials("credentials", creds)
	assert.True(t, hasErr(errs, "credentials.key", "invalid_chars"))
}

func TestCredentials_InvalidCharsPlus(t *testing.T) {
	t.Parallel()
	// '+' is not in the allowed set for credential items.
	creds := map[string]string{"key": "A+B"}
	errs := service.ValidateCredentials("credentials", creds)
	assert.True(t, hasErr(errs, "credentials.key", "invalid_chars"))
}

func TestCredentials_MultipleInvalidItems(t *testing.T) {
	t.Parallel()
	// Two bad items in the same value — both reported.
	creds := map[string]string{"key": "good, ba@d, al$o-bad"}
	errs := service.ValidateCredentials("credentials", creds)
	assert.GreaterOrEqual(t, len(errs), 2)
}

// ── ValidateOOOWindow ─────────────────────────────────────────────────────────

func nowUTC() time.Time { return time.Now().UTC() }

func TestOOO_Valid(t *testing.T) {
	t.Parallel()
	from := nowUTC()
	until := from.Add(48 * time.Hour)
	noErr(t, service.ValidateOOOWindow("ooo_from", "ooo_until", &from, &until), "48h window")
}

func TestOOO_UntilBeforeFrom(t *testing.T) {
	t.Parallel()
	from := nowUTC()
	until := from.Add(-1 * time.Hour)
	errs := service.ValidateOOOWindow("ooo_from", "ooo_until", &from, &until)
	assert.True(t, hasErr(errs, "ooo_until", "invalid_window"))
}

func TestOOO_UntilEqualsFrom(t *testing.T) {
	t.Parallel()
	from := nowUTC()
	until := from
	errs := service.ValidateOOOWindow("ooo_from", "ooo_until", &from, &until)
	assert.True(t, hasErr(errs, "ooo_until", "invalid_window"))
}

func TestOOO_ExceedsMaxDays(t *testing.T) {
	t.Parallel()
	from := nowUTC()
	until := from.Add(181 * 24 * time.Hour)
	errs := service.ValidateOOOWindow("ooo_from", "ooo_until", &from, &until)
	assert.True(t, hasErr(errs, "ooo_until", "window_too_large"))
}

func TestOOO_ExactlyMaxDays(t *testing.T) {
	t.Parallel()
	from := nowUTC()
	until := from.Add(180 * 24 * time.Hour)
	noErr(t, service.ValidateOOOWindow("ooo_from", "ooo_until", &from, &until), "exactly 180 days")
}

func TestOOO_OneNanosecondOverMaxDays(t *testing.T) {
	t.Parallel()
	from := nowUTC()
	until := from.Add(180*24*time.Hour + time.Nanosecond)
	errs := service.ValidateOOOWindow("ooo_from", "ooo_until", &from, &until)
	assert.True(t, hasErr(errs, "ooo_until", "window_too_large"), "180 days + 1ns must be rejected")
}

func TestOOO_NilFrom(t *testing.T) {
	t.Parallel()
	until := nowUTC()
	errs := service.ValidateOOOWindow("ooo_from", "ooo_until", nil, &until)
	assert.True(t, hasErr(errs, "ooo_from", "required"))
	assert.False(t, hasErr(errs, "ooo_until", "required"), "until was provided")
}

func TestOOO_NilUntil(t *testing.T) {
	t.Parallel()
	from := nowUTC()
	errs := service.ValidateOOOWindow("ooo_from", "ooo_until", &from, nil)
	assert.True(t, hasErr(errs, "ooo_until", "required"))
	assert.False(t, hasErr(errs, "ooo_from", "required"), "from was provided")
}

func TestOOO_BothNil(t *testing.T) {
	t.Parallel()
	errs := service.ValidateOOOWindow("ooo_from", "ooo_until", nil, nil)
	assert.True(t, hasErr(errs, "ooo_from", "required"))
	assert.True(t, hasErr(errs, "ooo_until", "required"))
}

// ── ValidateLLMTone ───────────────────────────────────────────────────────────

func TestLLMTone_Valid(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"formal", "technical", "concise", "persuasive", "neutral"} {
		noErr(t, service.ValidateLLMTone("writing_tone", v), v)
	}
}

func TestLLMTone_Empty(t *testing.T) {
	t.Parallel()
	noErr(t, service.ValidateLLMTone("writing_tone", ""), "empty is optional")
}

func TestLLMTone_Invalid(t *testing.T) {
	t.Parallel()
	cases := []string{"Formal", "casual", "conversational", "friendly", "professional", "random", "formal "}
	for _, v := range cases {
		errs := service.ValidateLLMTone("writing_tone", v)
		assert.True(t, hasErr(errs, "writing_tone", "invalid_tone"), "expected error for %q", v)
	}
}

// ── ValidateSignatureHash ─────────────────────────────────────────────────────

func TestSignatureHash_Valid(t *testing.T) {
	t.Parallel()
	cases := []string{
		strings.Repeat("a", 64),
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		strings.Repeat("0", 64),
		strings.Repeat("f", 64),
	}
	for _, v := range cases {
		noErr(t, service.ValidateSignatureHash("sig_hash", v), v[:8]+"...")
	}
}

func TestSignatureHash_TooShort(t *testing.T) {
	t.Parallel()
	errs := service.ValidateSignatureHash("sig_hash", strings.Repeat("a", 63))
	assert.True(t, hasErr(errs, "sig_hash", "invalid_hash"))
}

func TestSignatureHash_TooLong(t *testing.T) {
	t.Parallel()
	errs := service.ValidateSignatureHash("sig_hash", strings.Repeat("a", 65))
	assert.True(t, hasErr(errs, "sig_hash", "invalid_hash"))
}

func TestSignatureHash_Uppercase(t *testing.T) {
	t.Parallel()
	errs := service.ValidateSignatureHash("sig_hash", strings.Repeat("A", 64))
	assert.True(t, hasErr(errs, "sig_hash", "invalid_hash"))
}

func TestSignatureHash_NonHex(t *testing.T) {
	t.Parallel()
	errs := service.ValidateSignatureHash("sig_hash", strings.Repeat("g", 64))
	assert.True(t, hasErr(errs, "sig_hash", "invalid_hash"))
}

func TestSignatureHash_Empty(t *testing.T) {
	t.Parallel()
	errs := service.ValidateSignatureHash("sig_hash", "")
	assert.True(t, hasErr(errs, "sig_hash", "invalid_hash"))
}

func TestSignatureHash_MixedCase(t *testing.T) {
	t.Parallel()
	// Mix of valid hex but uppercase chars — rejected.
	hash := strings.Repeat("Ab", 32)
	errs := service.ValidateSignatureHash("sig_hash", hash)
	assert.True(t, hasErr(errs, "sig_hash", "invalid_hash"))
}

// ── ValidateSignatureKey ──────────────────────────────────────────────────────
// Confirm accepts only the key PresignPut issues for the target user
// (domain.SignatureObjectKey). A tenant-prefix check alone let user A confirm
// user B's object as A's own signature — and A's later DELETE would erase B's.

func TestSignatureKey_ExactUserKey_Valid(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	noErr(t, service.ValidateSignatureKey("object_key", domain.SignatureObjectKey(tenantID, userID), tenantID, userID), "issued key")
}

func TestSignatureKey_OtherUsersKeyInSameTenant_Rejected(t *testing.T) {
	t.Parallel()
	tenantID, userA, userB := uuid.New(), uuid.New(), uuid.New()
	errs := service.ValidateSignatureKey("object_key", domain.SignatureObjectKey(tenantID, userB), tenantID, userA)
	assert.True(t, hasErr(errs, "object_key", "invalid_key"), "user A must not confirm user B's object")
}

func TestSignatureKey_Rejected(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	for name, key := range map[string]string{
		"other tenant":       domain.SignatureObjectKey(uuid.New(), userID),
		"other object":       tenantID.String() + "/" + userID.String() + "/other.png",
		"tenant prefix only": tenantID.String() + "/",
		"arbitrary path":     tenantID.String() + "/deep/nested/path/file",
		"no prefix":          "users/sig.png",
		"empty":              "",
	} {
		errs := service.ValidateSignatureKey("object_key", key, tenantID, userID)
		assert.True(t, hasErr(errs, "object_key", "invalid_key"), name)
	}
}

// ── ValidateSignatureContentType: accepted types and SVG rejection (TC-NEW-06) ─

// LLD §5.4 #10: "image/svg+xml is deliberately not allowed — SVG can carry
// <script>/external references, making it a stored-XSS / SSRF vector."
// This is a semantic security rule → service layer → 422 (not 400).
func TestSignatureContentType_AcceptsPNG(t *testing.T) {
	t.Parallel()
	noErr(t, service.ValidateSignatureContentType("content_type", "image/png"), "PNG must be accepted")
}

func TestSignatureContentType_AcceptsJPEG(t *testing.T) {
	t.Parallel()
	noErr(t, service.ValidateSignatureContentType("content_type", "image/jpeg"), "JPEG must be accepted")
}

func TestSignatureContentType_RejectsSVG(t *testing.T) {
	t.Parallel()
	// SVG is explicitly forbidden (security concern). The handler calls
	// respondValidationErrors which maps this to HTTP 422. SIG-06 currently
	// returns 400; this test documents the LLD-correct behaviour (TC-NEW-06).
	errs := service.ValidateSignatureContentType("content_type", "image/svg+xml")
	assert.True(t, hasErr(errs, "content_type", "invalid_content_type"),
		"image/svg+xml must be rejected with invalid_content_type (→ 422)")
}

func TestSignatureContentType_RejectsGIF(t *testing.T) {
	t.Parallel()
	errs := service.ValidateSignatureContentType("content_type", "image/gif")
	assert.True(t, hasErr(errs, "content_type", "invalid_content_type"))
}

func TestSignatureContentType_RejectsEmpty(t *testing.T) {
	t.Parallel()
	errs := service.ValidateSignatureContentType("content_type", "")
	assert.True(t, hasErr(errs, "content_type", "invalid_content_type"))
}

// The allowlist is exactly {"image/png", "image/jpeg"}. These cases pin the
// contract for MIME types clients might reasonably try but which must be
// rejected. Grouped as a table so future additions are one-liners.
func TestSignatureContentType_RejectsOtherFormats(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		contentType string
	}{
		{"WEBP", "image/webp"},
		{"BMP", "image/bmp"},
		{"TIFF", "image/tiff"},
		{"jpg misspelling", "image/jpg"},
		{"PDF", "application/pdf"},
		{"plain text", "text/plain"},
		{"uppercase PNG (case-sensitive lookup)", "image/PNG"},
		{"uppercase JPEG (case-sensitive lookup)", "IMAGE/JPEG"},
	}
	for _, c := range cases {
		errs := service.ValidateSignatureContentType("content_type", c.contentType)
		assert.True(t, hasErr(errs, "content_type", "invalid_content_type"),
			"%s (%q) must be rejected", c.name, c.contentType)
	}
}

// ── ValidateAvailabilityStatus ───────────────────────────────────────────────

func TestAvailabilityStatus_Valid(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"available", "busy", "ooo"} {
		errs := service.ValidateAvailabilityStatus("status", s)
		assert.Empty(t, errs, "status=%q must be valid", s)
	}
}

func TestAvailabilityStatus_Invalid(t *testing.T) {
	t.Parallel()
	errs := service.ValidateAvailabilityStatus("status", "sleeping")
	assert.True(t, hasErr(errs, "status", "invalid_status"))
}

func TestAvailabilityStatus_Empty(t *testing.T) {
	t.Parallel()
	errs := service.ValidateAvailabilityStatus("status", "")
	assert.True(t, hasErr(errs, "status", "invalid_status"))
}

// ── ValidateNotificationChannel ──────────────────────────────────────────────

func TestNotificationChannel_Valid(t *testing.T) {
	t.Parallel()
	for _, ch := range []string{"email", "slack", "teams", "push"} {
		errs := service.ValidateNotificationChannel("channel", ch)
		assert.Empty(t, errs, "channel=%q must be valid", ch)
	}
}

func TestNotificationChannel_RetiredChannelsRejected(t *testing.T) {
	t.Parallel()
	for _, ch := range []string{"sms", "in_app"} {
		errs := service.ValidateNotificationChannel("channel", ch)
		assert.True(t, hasErr(errs, "channel", "invalid_channel"), "channel=%q was retired by C-UP-1", ch)
	}
}

func TestNotificationChannel_Invalid(t *testing.T) {
	t.Parallel()
	errs := service.ValidateNotificationChannel("channel", "telegram")
	assert.True(t, hasErr(errs, "channel", "invalid_channel"))
}

func TestNotificationChannel_Empty(t *testing.T) {
	t.Parallel()
	errs := service.ValidateNotificationChannel("channel", "")
	assert.True(t, hasErr(errs, "channel", "invalid_channel"))
}

// ── ValidateUrgencyThreshold ─────────────────────────────────────────────────

func TestUrgencyThreshold_Valid(t *testing.T) {
	t.Parallel()
	for _, u := range []string{"any", "normal", "high", "critical"} {
		errs := service.ValidateUrgencyThreshold("urgency_threshold", u)
		assert.Empty(t, errs, "urgency=%q must be valid", u)
	}
}

func TestUrgencyThreshold_Invalid(t *testing.T) {
	t.Parallel()
	errs := service.ValidateUrgencyThreshold("urgency_threshold", "low")
	assert.True(t, hasErr(errs, "urgency_threshold", "invalid_urgency_threshold"))
}

func TestUrgencyThreshold_Empty(t *testing.T) {
	t.Parallel()
	errs := service.ValidateUrgencyThreshold("urgency_threshold", "")
	assert.True(t, hasErr(errs, "urgency_threshold", "invalid_urgency_threshold"))
}

// ── ValidateUserSource ───────────────────────────────────────────────────────

func TestUserSource_Valid(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"local", "federated"} {
		errs := service.ValidateUserSource("source", s)
		assert.Empty(t, errs, "source=%q must be valid", s)
	}
}

func TestUserSource_Invalid(t *testing.T) {
	t.Parallel()
	errs := service.ValidateUserSource("source", "keycloak")
	assert.True(t, hasErr(errs, "source", "invalid_source"))
}

func TestUserSource_Uppercase(t *testing.T) {
	t.Parallel()
	// "Federated" (capital F) is not normalized — must be rejected
	errs := service.ValidateUserSource("source", "Federated")
	assert.True(t, hasErr(errs, "source", "invalid_source"))
}

func TestUserSource_Empty_Accepted(t *testing.T) {
	t.Parallel()
	// empty source is accepted (caller defaults to "local")
	errs := service.ValidateUserSource("source", "")
	assert.Empty(t, errs)
}

// ── ValidateUserStatus ───────────────────────────────────────────────────────

func TestUserStatus_Valid(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"active", "disabled"} {
		errs := service.ValidateUserStatus("status", s)
		assert.Empty(t, errs, "status=%q must be valid", s)
	}
}

func TestUserStatus_Deleted_Rejected(t *testing.T) {
	t.Parallel()
	// "deleted" is intentionally excluded — use SoftDelete endpoint instead
	errs := service.ValidateUserStatus("status", "deleted")
	assert.True(t, hasErr(errs, "status", "invalid_status"))
}

func TestUserStatus_Invalid(t *testing.T) {
	t.Parallel()
	errs := service.ValidateUserStatus("status", "suspended")
	assert.True(t, hasErr(errs, "status", "invalid_status"))
}

func TestUserStatus_Empty_Accepted(t *testing.T) {
	t.Parallel()
	errs := service.ValidateUserStatus("status", "")
	assert.Empty(t, errs)
}

// ── ValidateCredentials: additional edge cases ────────────────────────────────

func TestCredentials_TooManyKeys(t *testing.T) {
	t.Parallel()
	creds := make(map[string]string, 51)
	for i := 0; i < 51; i++ {
		creds[fmt.Sprintf("key%d", i)] = "value"
	}
	errs := service.ValidateCredentials("credentials", creds)
	assert.True(t, hasErr(errs, "credentials", "too_many_keys"))
}

func TestCredentials_KeyTooLong(t *testing.T) {
	t.Parallel()
	longKey := strings.Repeat("k", 65) // > 64 chars
	errs := service.ValidateCredentials("credentials", map[string]string{longKey: "value"})
	assert.True(t, hasErr(errs, "credentials."+longKey, "key_too_long"))
}

func TestCredentials_EmptyValue_Accepted(t *testing.T) {
	t.Parallel()
	errs := service.ValidateCredentials("credentials", map[string]string{"cert": ""})
	assert.Empty(t, errs, "empty value must be accepted (no credential for that key)")
}

// ── ValidateEmail: non-ASCII domain ──────────────────────────────────────────

func TestEmail_NonASCIIDomain_Rejected(t *testing.T) {
	t.Parallel()
	// IDN must be punycode-encoded; raw non-ASCII is rejected
	errs := service.ValidateEmail("email", "user@münchen.de")
	assert.True(t, hasErr(errs, "email", "invalid_format"))
}

// ── ValidateContextDocuments ──────────────────────────────────────────────────

func TestValidateContextDocuments_AcceptsUpToTen(t *testing.T) {
	t.Parallel()
	docs := make([]string, 10)
	for i := range docs {
		docs[i] = "doc"
	}
	noErr(t, service.ValidateContextDocuments("context_documents", docs), "exactly 10 docs")
}

func TestValidateContextDocuments_RejectsElevenItems(t *testing.T) {
	t.Parallel()
	docs := make([]string, 11)
	errs := service.ValidateContextDocuments("context_documents", docs)
	assert.True(t, hasErr(errs, "context_documents", "too_many_items"))
}

func TestValidateContextDocuments_RejectsItemOver1000Chars(t *testing.T) {
	t.Parallel()
	docs := []string{strings.Repeat("a", 1001)}
	errs := service.ValidateContextDocuments("context_documents", docs)
	assert.True(t, hasErr(errs, "context_documents[0]", "item_too_long"))
}

func TestValidateContextDocuments_AcceptsItemAt1000Chars(t *testing.T) {
	t.Parallel()
	docs := []string{strings.Repeat("a", 1000)}
	noErr(t, service.ValidateContextDocuments("context_documents", docs), "item at exactly 1000 chars")
}

func TestValidateContextDocuments_AcceptsEmpty(t *testing.T) {
	t.Parallel()
	noErr(t, service.ValidateContextDocuments("context_documents", []string{}), "empty slice")
}

// ── ValidateTemplates ─────────────────────────────────────────────────────────

func TestValidateTemplates_AcceptsUpToTwenty(t *testing.T) {
	t.Parallel()
	tmpl := make([]string, 20)
	for i := range tmpl {
		tmpl[i] = "template"
	}
	noErr(t, service.ValidateTemplates("templates", tmpl), "exactly 20 templates")
}

func TestValidateTemplates_RejectsTwentyOneItems(t *testing.T) {
	t.Parallel()
	tmpl := make([]string, 21)
	errs := service.ValidateTemplates("templates", tmpl)
	assert.True(t, hasErr(errs, "templates", "too_many_items"))
}

func TestValidateTemplates_RejectsItemOver500Chars(t *testing.T) {
	t.Parallel()
	tmpl := []string{strings.Repeat("a", 501)}
	errs := service.ValidateTemplates("templates", tmpl)
	assert.True(t, hasErr(errs, "templates[0]", "item_too_long"))
}

func TestValidateTemplates_AcceptsItemAt500Chars(t *testing.T) {
	t.Parallel()
	tmpl := []string{strings.Repeat("a", 500)}
	noErr(t, service.ValidateTemplates("templates", tmpl), "item at exactly 500 chars")
}

func TestValidateTemplates_AcceptsEmpty(t *testing.T) {
	t.Parallel()
	noErr(t, service.ValidateTemplates("templates", []string{}), "empty slice")
}

// ── FieldError JSON marshaling (structural) ───────────────────────────────────

func TestFieldError_Fields(t *testing.T) {
	t.Parallel()
	e := service.ValidateEmail("email", "")
	require.Len(t, e, 1)
	assert.Equal(t, "email", e[0].Field)
	assert.Equal(t, "required", e[0].Code)
	assert.NotEmpty(t, e[0].Message)
}
