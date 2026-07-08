package domain

import "time"

type LLMPreferences struct {
	UserID           UserID
	TenantID         TenantID
	PreferredModel   string
	WritingTone      string
	Templates        []string
	ContextDocuments []string
	RecordVersion    int64
	UpdatedAt        time.Time
}
