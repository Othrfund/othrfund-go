package othrfund

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// Error is an error answer of the API. Branch on Type and Code, never on
// Message. Both are open sets: a new code can appear without a new SDK.
type Error struct {
	// Status is the HTTP status.
	Status int
	// Type is invalid_request_error, authentication_error, permission_error,
	// not_found_error, conflict_error, idempotency_error, rate_limit_error
	// or api_error.
	Type string
	// Code is the precise reason, for example validation_error.
	Code    string
	Message string
	// Param is the field the error is about, empty when none. On 409
	// already_exists it is the id of the existing referral.
	Param string
	// Issues lists every problem of a validation_error.
	Issues    []ErrorIssue
	DocURL    string
	RequestID string
	// Header is the answer's header (RateLimit-*, Retry-After, …).
	Header http.Header
}

func (e *Error) Error() string {
	s := fmt.Sprintf("othrfund: %d %s/%s: %s", e.Status, e.Type, e.Code, e.Message)
	if e.RequestID != "" {
		s += " (" + e.RequestID + ")"
	}
	return s
}

// parseError reads the error envelope; an answer without one (a proxy page)
// becomes api_error with the HTTP status text.
func parseError(res *http.Response, body []byte) *Error {
	var env struct {
		Error *struct {
			Type      string       `json:"type"`
			Code      string       `json:"code"`
			Message   string       `json:"message"`
			Param     *string      `json:"param"`
			Issues    []ErrorIssue `json:"issues"`
			DocURL    string       `json:"doc_url"`
			RequestID string       `json:"request_id"`
		} `json:"error"`
	}
	e := &Error{Status: res.StatusCode, Header: res.Header, RequestID: res.Header.Get("X-Request-Id"), Issues: []ErrorIssue{}}
	if json.Unmarshal(body, &env) != nil || env.Error == nil {
		e.Type, e.Code, e.Message = "api_error", "unexpected_response", http.StatusText(res.StatusCode)
		return e
	}
	v := env.Error
	e.Type, e.Code, e.Message, e.DocURL = v.Type, v.Code, v.Message, v.DocURL
	if v.Issues != nil {
		e.Issues = v.Issues
	}
	if v.Param != nil {
		e.Param = *v.Param
	}
	if v.RequestID != "" {
		e.RequestID = v.RequestID
	}
	return e
}
