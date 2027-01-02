package protocol

// APIError is the machine-readable error payload of every non-2xx REST
// response.
type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ErrorResponse is the REST error envelope: {"error": {"code": ..., "message": ...}}.
type ErrorResponse struct {
	Error APIError `json:"error"`
}

// NewErrorResponse builds the envelope for a code/message pair.
func NewErrorResponse(code, message string) ErrorResponse {
	return ErrorResponse{Error: APIError{Code: code, Message: message}}
}

// APIError.Code values, the vocabulary of protocol.md "Errors"; disjoint from
// the RunError codes in messages.go, which classify a run, not a request.
const (
	CodeValidation       = "validation"
	CodeUnauthorized     = "unauthorized"
	CodeForbidden        = "forbidden"
	CodeNotFound         = "not_found"
	CodeSyncPending      = "sync_pending"
	CodeRevisionConflict = "revision_conflict"
	CodeConflict         = "conflict"
	CodeUpstream         = "upstream"
	CodeInternal         = "internal"
	// CodeUnavailable is a transient refusal (the server is shutting down):
	// retry later.
	CodeUnavailable = "unavailable"
	// CodeRateLimited is a per-client refusal (HTTP 429).
	CodeRateLimited = "rate_limited"
)
