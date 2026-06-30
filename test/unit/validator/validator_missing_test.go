// Package validator_test — additional coverage for service-layer validation
// functions that are not exercised in validator_test.go.
//
// Functions covered here:
//   - ValidateJobTitle (empty, valid, too_long, invalid_chars)
//   - ValidateNote (empty, valid, too_long)
//   - ValidateNotificationChannels (empty, valid, too_many, invalid channel)
package validator_test

import (
	"strings"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/stretchr/testify/assert"
)

// ── ValidateJobTitle ──────────────────────────────────────────────────────────

// VAL-NEW-01: Empty job title is accepted (optional field).
func TestValidateJobTitle_Empty_Accepted(t *testing.T) {
	errs := service.ValidateJobTitle("job_title", "")
	assert.Empty(t, errs, "empty job_title must be accepted (optional)")
}

// VAL-NEW-02: A typical job title value is accepted.
func TestValidateJobTitle_Valid(t *testing.T) {
	cases := []string{
		"Software Engineer",
		"VP of Engineering",
		"Director, Product & Design",
		"100% Architect",
		strings.Repeat("a", 200), // exactly at limit
	}
	for _, v := range cases {
		errs := service.ValidateJobTitle("job_title", v)
		assert.Empty(t, errs, "valid job_title %q must not produce errors", v)
	}
}

// VAL-NEW-03: A job title exceeding 200 rune characters must be rejected.
func TestValidateJobTitle_TooLong(t *testing.T) {
	long := strings.Repeat("a", 201)
	errs := service.ValidateJobTitle("job_title", long)
	assert.True(t, hasErr(errs, "job_title", "too_long"),
		"job_title > 200 chars must produce too_long error")
}

// VAL-NEW-04: Job titles containing control characters must be rejected.
func TestValidateJobTitle_ControlChar(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"null byte", "Engineer\x00"},
		{"tab", "Engineer\tII"},
		{"newline", "Engineer\nIII"},
		{"escape", "Engineer\x1bIV"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := service.ValidateJobTitle("job_title", tc.input)
			assert.True(t, hasErr(errs, "job_title", "invalid_chars"),
				"job_title with control char %q must produce invalid_chars error", tc.input)
		})
	}
}

// VAL-NEW-05: A job title that is both too long AND contains a control char
// returns both too_long and invalid_chars errors.
func TestValidateJobTitle_TooLong_AndControlChar_BothErrors(t *testing.T) {
	input := strings.Repeat("a", 201) + "\x00"
	errs := service.ValidateJobTitle("job_title", input)
	assert.True(t, hasErr(errs, "job_title", "too_long"),
		"must report too_long when both conditions are met")
	assert.True(t, hasErr(errs, "job_title", "invalid_chars"),
		"must report invalid_chars when both conditions are met")
}

// ── ValidateNote ──────────────────────────────────────────────────────────────

// VAL-NEW-06: Empty note is accepted (optional field).
func TestValidateNote_Empty_Accepted(t *testing.T) {
	errs := service.ValidateNote("note", "")
	assert.Empty(t, errs, "empty note must be accepted (optional)")
}

// VAL-NEW-07: A typical note value is accepted.
func TestValidateNote_Valid(t *testing.T) {
	cases := []string{
		"Out of office this week",
		strings.Repeat("a", 500), // exactly at limit
		"Handles all escalations. Contact via Slack #eng-oncall.",
	}
	for _, v := range cases {
		errs := service.ValidateNote("note", v)
		assert.Empty(t, errs, "valid note %q must not produce errors", v)
	}
}

// VAL-NEW-08: A note exceeding 500 rune characters must be rejected.
func TestValidateNote_TooLong(t *testing.T) {
	long := strings.Repeat("a", 501)
	errs := service.ValidateNote("note", long)
	assert.True(t, hasErr(errs, "note", "too_long"),
		"note > 500 chars must produce too_long error")
}

// VAL-NEW-09: A note at exactly 500 characters must be accepted.
func TestValidateNote_ExactlyMaxLen_Accepted(t *testing.T) {
	at500 := strings.Repeat("a", 500)
	errs := service.ValidateNote("note", at500)
	assert.Empty(t, errs, "note at exactly 500 chars must be accepted")
}

// VAL-NEW-10: A note at 501 characters must be rejected.
func TestValidateNote_OnePastMaxLen_Rejected(t *testing.T) {
	at501 := strings.Repeat("a", 501)
	errs := service.ValidateNote("note", at501)
	assert.True(t, hasErr(errs, "note", "too_long"))
}

// ── ValidateNotificationChannels ──────────────────────────────────────────────

// VAL-NEW-11: An empty channel slice must be rejected (at least one required).
func TestValidateNotificationChannels_Empty_Error(t *testing.T) {
	errs := service.ValidateNotificationChannels("channels", []string{})
	assert.True(t, hasErr(errs, "channels", "required"),
		"empty channels slice must produce required error")
}

// VAL-NEW-12: A single valid channel is accepted.
func TestValidateNotificationChannels_SingleValid(t *testing.T) {
	for _, ch := range []string{"email", "sms", "in_app", "push"} {
		errs := service.ValidateNotificationChannels("channels", []string{ch})
		assert.Empty(t, errs, "single valid channel %q must be accepted", ch)
	}
}

// VAL-NEW-13: All four valid channels together must be accepted (at limit).
func TestValidateNotificationChannels_Valid(t *testing.T) {
	all := []string{"email", "sms", "in_app", "push"}
	errs := service.ValidateNotificationChannels("channels", all)
	assert.Empty(t, errs, "all four valid channels must be accepted")
}

// VAL-NEW-14: More than four channels must be rejected.
func TestValidateNotificationChannels_TooMany(t *testing.T) {
	tooMany := []string{"email", "sms", "in_app", "push", "email"}
	errs := service.ValidateNotificationChannels("channels", tooMany)
	assert.True(t, hasErr(errs, "channels", "too_many_channels"),
		"five channels must produce too_many_channels error")
}

// VAL-NEW-15: An invalid channel name must be rejected.
func TestValidateNotificationChannels_InvalidChannel(t *testing.T) {
	errs := service.ValidateNotificationChannels("channels", []string{"telegram"})
	assert.True(t, hasErr(errs, "channels[0]", "invalid_channel"),
		"unknown channel must produce invalid_channel error")
}

// VAL-NEW-16: A mix of valid and invalid channels reports only the invalid ones.
func TestValidateNotificationChannels_MixedValid_And_Invalid(t *testing.T) {
	errs := service.ValidateNotificationChannels("channels", []string{"email", "carrier-pigeon"})
	assert.Empty(t, filterErrs(errs, "channels[0]"),
		"the valid channel must not produce an error")
	assert.True(t, hasErr(errs, "channels[1]", "invalid_channel"),
		"the invalid channel must produce an invalid_channel error")
}

// VAL-NEW-17: Nil slice is equivalent to empty — at least one channel required.
func TestValidateNotificationChannels_Nil_Error(t *testing.T) {
	errs := service.ValidateNotificationChannels("channels", nil)
	assert.True(t, hasErr(errs, "channels", "required"),
		"nil channel slice must be treated as empty (required error)")
}

// ── helpers (local to this file, supplement the ones in validator_test.go) ────

// filterErrs returns all FieldErrors whose Field matches the given value.
func filterErrs(errs []service.FieldError, field string) []service.FieldError {
	var out []service.FieldError
	for _, e := range errs {
		if e.Field == field {
			out = append(out, e)
		}
	}
	return out
}
