package domain

import "time"

type NotificationChannel string

const (
	ChannelEmail NotificationChannel = "email"
	ChannelSMS   NotificationChannel = "sms"
	ChannelInApp NotificationChannel = "in_app"
	ChannelPush  NotificationChannel = "push"
)

var ValidChannels = map[NotificationChannel]struct{}{
	ChannelEmail: {},
	ChannelSMS:   {},
	ChannelInApp: {},
	ChannelPush:  {},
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
