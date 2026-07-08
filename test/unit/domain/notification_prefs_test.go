package domain_test

import (
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/stretchr/testify/assert"
)

func TestValidChannels_ContainsAll(t *testing.T) {
	for _, ch := range []domain.NotificationChannel{
		domain.ChannelEmail, domain.ChannelSMS, domain.ChannelInApp, domain.ChannelPush,
	} {
		_, ok := domain.ValidChannels[ch]
		assert.True(t, ok, "channel %q must be in ValidChannels", ch)
	}
}

func TestValidChannels_RejectsUnknown(t *testing.T) {
	_, ok := domain.ValidChannels["telegram"]
	assert.False(t, ok)
}

func TestValidUrgencies_ContainsAll(t *testing.T) {
	for _, u := range []domain.UrgencyThreshold{
		domain.UrgencyAny, domain.UrgencyNormal, domain.UrgencyHigh, domain.UrgencyCritical,
	} {
		_, ok := domain.ValidUrgencies[u]
		assert.True(t, ok, "urgency %q must be in ValidUrgencies", u)
	}
}

func TestValidUrgencies_RejectsUnknown(t *testing.T) {
	_, ok := domain.ValidUrgencies["low"]
	assert.False(t, ok)
}

// Table-driven: verify channel string values match spec.
func TestChannelConstants_StringValues(t *testing.T) {
	cases := []struct {
		ch   domain.NotificationChannel
		want string
	}{
		{domain.ChannelEmail, "email"},
		{domain.ChannelSMS, "sms"},
		{domain.ChannelInApp, "in_app"},
		{domain.ChannelPush, "push"},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, string(tc.ch))
	}
}

// Table-driven: verify urgency string values match spec.
func TestUrgencyConstants_StringValues(t *testing.T) {
	cases := []struct {
		u    domain.UrgencyThreshold
		want string
	}{
		{domain.UrgencyAny, "any"},
		{domain.UrgencyNormal, "normal"},
		{domain.UrgencyHigh, "high"},
		{domain.UrgencyCritical, "critical"},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, string(tc.u))
	}
}
