package domain

// NotificationContext is the per-user projection Notification (router and
// dispatcher) reads in batch to resolve recipients: address, locale, account
// status and the user's active per-event-type preference rows (C-UP-2).
type NotificationContext struct {
	UserID        UserID
	Email         *string // primary address; nil when the user has none (or only the provisional placeholder)
	EmailVerified bool    // primary address verified; always true when Email != nil (see service doc)
	DisplayName   string
	Locale        string
	Status        UserStatus
	Preferences   []*NotificationPreference // active (deleted_at IS NULL) rows; empty for deleted users
}
