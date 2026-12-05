package domain

import "time"

type NotificationChannel string

const (
	ChannelEmail NotificationChannel = "email"
	ChannelPush  NotificationChannel = "push"
	ChannelSlack NotificationChannel = "slack"
	ChannelTeams NotificationChannel = "teams"
)

// ValidChannels is the stored channel vocabulary (C-UP-1, migration 000003):
// email, push, slack, teams — exactly four, so chk_channels_max_4 fits.
// in_app is always on and never stored; sms is out of MVP and returns when a
// provider is chosen.
var ValidChannels = map[NotificationChannel]struct{}{
	ChannelEmail: {},
	ChannelPush:  {},
	ChannelSlack: {},
	ChannelTeams: {},
}

type UrgencyThreshold string

const (
	UrgencyAny      UrgencyThreshold = "any"
	UrgencyNormal   UrgencyThreshold = "normal"
	UrgencyHigh     UrgencyThreshold = "high"
	UrgencyCritical UrgencyThreshold = "critical"
)

var ValidUrgencies = map[UrgencyThreshold]struct{}{
	UrgencyAny:      {},
	UrgencyNormal:   {},
	UrgencyHigh:     {},
	UrgencyCritical: {},
}

type NotificationPreference struct {
	UserID           UserID
	TenantID         TenantID
	EventType        string
	Channels         []NotificationChannel
	UrgencyThreshold UrgencyThreshold
	RecordVersion    int64
	DeletedAt        *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}
