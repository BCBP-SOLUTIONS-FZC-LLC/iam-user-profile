package domain

// LLMContext is a composed read model consumed by the RAG & Generation Service
// to build personalized system prompts.
type LLMContext struct {
	UserID             UserID
	TenantID           TenantID
	DisplayName        string
	JobTitle           string
	Timezone           string
	Locale             string
	Credentials        map[string]string
	PreferredModel     string
	WritingTone        string
	Templates          []string
	ContextDocuments   []string
	AvailabilityStatus AvailabilityStatus
	// Deleted is true when the user was GDPR soft-deleted. The scrubbed row
	// (display_name "Deleted user") is still returned; consumers must not
	// render it into a prompt.
	Deleted bool
}
