package requestctx

import "github.com/google/uuid"

const (
	// IamSystemPrincipal is the reserved x-user-id / role string of the IAM
	// internal callers (Event Consumer, Delegation, Org & Membership). Bridged
	// to uuid.Nil by the HTTP layer and accepted on every internal route.
	IamSystemPrincipal = "iam-system"

	// LLMSystemPrincipal is the reserved x-user-id / role string of the LLM
	// domain's system callers: the llm-workers Temporal workers, which read a
	// principal's llm-context before each section with no user request in
	// hand (LLD rev 0.76). Accepted only on the routes in the HTTP layer's
	// llmSystemAllowedRoutes (GET /api/v1/internal/users/:id/llm-context) and
	// refused on every other route. It is never a real user: the subject of
	// an llm-context read is the path :id, not the caller.
	LLMSystemPrincipal = "llm-system"

	// LLMSystemSentinelUUID is the fixed UUID the HTTP layer maps the
	// "llm-system" x-user-id to. It is the cross-repo value Org & Membership
	// uses for the same principal, outside the a1 (iam-system) and c1
	// (commercial-system) values so the identities stay distinguishable.
	LLMSystemSentinelUUID = "00000000-0000-0000-0000-0000000000d1"
)

// LLMSystemUUID is the parsed LLMSystemSentinelUUID.
var LLMSystemUUID = uuid.MustParse(LLMSystemSentinelUUID)

// IsLLMSystem reports whether the caller is the llm-system principal, by
// user ID or by role. Either is enough: a request carrying llm-system in any
// form is held to llm-system's allow-list, even if it also claims iam-system,
// so the principal can never widen its access by adding roles.
func (rc *RequestContext) IsLLMSystem() bool {
	return rc.UserID == LLMSystemUUID || rc.HasRole(LLMSystemPrincipal)
}
