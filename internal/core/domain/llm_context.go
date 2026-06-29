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
}
