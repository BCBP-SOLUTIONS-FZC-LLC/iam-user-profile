package http

// AvailabilityStatus represents a user's current availability state.
type AvailabilityStatus string

const (
	AvailabilityStatusAvailable AvailabilityStatus = "available"
	AvailabilityStatusBusy      AvailabilityStatus = "busy"
	AvailabilityStatusOOO       AvailabilityStatus = "ooo"
)

// WritingTone represents the LLM writing style preference.
type WritingTone string

const (
	WritingToneFormal     WritingTone = "formal"
	WritingToneTechnical  WritingTone = "technical"
	WritingToneConcise    WritingTone = "concise"
	WritingTonePersuasive WritingTone = "persuasive"
	WritingToneNeutral    WritingTone = "neutral"
)

// NotificationChannel represents a notification delivery channel.
type NotificationChannel string

const (
	NotificationChannelEmail NotificationChannel = "email"
	NotificationChannelPush  NotificationChannel = "push"
	NotificationChannelSlack NotificationChannel = "slack"
	NotificationChannelTeams NotificationChannel = "teams"
)

// UrgencyThreshold represents the minimum event urgency level for a notification rule.
type UrgencyThreshold string

const (
	UrgencyThresholdAny      UrgencyThreshold = "any"
	UrgencyThresholdNormal   UrgencyThreshold = "normal"
	UrgencyThresholdHigh     UrgencyThreshold = "high"
	UrgencyThresholdCritical UrgencyThreshold = "critical"
)

// SignatureContentType represents the accepted MIME types for signature images.
type SignatureContentType string

const (
	SignatureContentTypePNG  SignatureContentType = "image/png"
	SignatureContentTypeJPEG SignatureContentType = "image/jpeg"
)
