package domain_test

import (
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/stretchr/testify/assert"
)

func TestValidChannels_ContainsAll(t *testing.T) {
	for _, ch := range []domain.NotificationChannel{
		domain.ChannelEmail, domain.ChannelPush, domain.ChannelSlack, domain.ChannelTeams,
	} {
		_, ok := domain.ValidChannels[ch]
		assert.True(t, ok, "channel %q must be in ValidChannels", ch)
	}
}

func TestValidChannels_RejectsUnknown(t *testing.T) {
	_, ok := domain.ValidChannels["telegram"]
	assert.False(t, ok)
}

// C-UP-1: sms is out of MVP and in_app is always on (never stored).
func TestValidChannels_RejectsRetiredChannels(t *testing.T) {
	for _, ch := range []domain.NotificationChannel{"sms", "in_app"} {
		_, ok := domain.ValidChannels[ch]
		assert.False(t, ok, "channel %q was retired by C-UP-1", ch)
	}
	assert.Len(t, domain.ValidChannels, 4, "chk_channels_max_4 fits exactly the four stored channels")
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
		{domain.ChannelPush, "push"},
		{domain.ChannelSlack, "slack"},
		{domain.ChannelTeams, "teams"},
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
