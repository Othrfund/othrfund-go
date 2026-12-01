package othrfund

import (
	"encoding/json"
	"io"
	"time"
)

// The types of openapi/openapi.yaml, written by hand. contract_test.go checks
// every struct's JSON fields against its schema and every enum constant
// against its enum, so a contract change that is not made here fails the
// tests.
//
// Response enums (statuses, event types, error codes) are open sets: they are
// plain strings, and a value this SDK does not know yet still decodes.
// Request enums are closed; their constants are listed below.
//
// Nullable response fields are pointers (nil is null). ReferralCompany,
// ReferralContact and ReferralFundingNeed are used in requests and responses;
// their optional strings are plain strings, empty when absent or null.

// Money is an amount in a currency: a decimal string with the currency's
// ISO 4217 minor-unit decimals ("250000.00") and the ISO 4217 code.
type Money struct {
	Amount   string `json:"amount"`
	Currency string `json:"currency"`
}

// ReferralStatusParam is a referral status in a request.
type ReferralStatusParam string

// The referral statuses.
const (
	ReferralStatusParamSubmitted      ReferralStatusParam = "submitted"
	ReferralStatusParamDataCollection ReferralStatusParam = "data_collection"
	ReferralStatusParamScreening      ReferralStatusParam = "screening"
	ReferralStatusParamMatched        ReferralStatusParam = "matched"
	ReferralStatusParamFundingSecured ReferralStatusParam = "funding_secured"
	ReferralStatusParamPaidOut        ReferralStatusParam = "paid_out"
	ReferralStatusParamDeclined       ReferralStatusParam = "declined"
	ReferralStatusParamWithdrawn      ReferralStatusParam = "withdrawn"
)

// DeclineReasonParam is a decline reason in a request.
type DeclineReasonParam string

// The decline reasons.
const (
	DeclineReasonParamNotEligible      DeclineReasonParam = "not_eligible"
	DeclineReasonParamInsufficientData DeclineReasonParam = "insufficient_data"
	DeclineReasonParamDuplicate        DeclineReasonParam = "duplicate"
	DeclineReasonParamOther            DeclineReasonParam = "other"
)

// DocumentCategory is the category of a referral document.
type DocumentCategory string

// The document categories.
const (
	DocumentCategoryAccounting DocumentCategory = "accounting"
	DocumentCategoryRevenue    DocumentCategory = "revenue"
	DocumentCategoryBanking    DocumentCategory = "banking"
	DocumentCategorySales      DocumentCategory = "sales"
	DocumentCategoryLegal      DocumentCategory = "legal"
	DocumentCategoryOther      DocumentCategory = "other"
)

// EventTypeNameParam is an event type in a request.
type EventTypeNameParam string

// The event types.
const (
	EventTypeNameParamReferralCreated        EventTypeNameParam = "referral.created"
	EventTypeNameParamReferralStatusChanged  EventTypeNameParam = "referral.status_changed"
	EventTypeNameParamReferralDocumentAdded  EventTypeNameParam = "referral.document_added"
	EventTypeNameParamReferralFundingSecured EventTypeNameParam = "referral.funding_secured"
	EventTypeNameParamReferralDeclined       EventTypeNameParam = "referral.declined"
	EventTypeNameParamReferralWithdrawn      EventTypeNameParam = "referral.withdrawn"
)

// WebhookEndpointStatusParam is an endpoint status in a request.
type WebhookEndpointStatusParam string

// The endpoint statuses an integrator may set.
const (
	WebhookEndpointStatusParamEnabled  WebhookEndpointStatusParam = "enabled"
	WebhookEndpointStatusParamDisabled WebhookEndpointStatusParam = "disabled"
)

// WebhookDeliveryStatusParam is a delivery status in a list filter.
type WebhookDeliveryStatusParam string

// The delivery statuses.
const (
	WebhookDeliveryStatusParamPending   WebhookDeliveryStatusParam = "pending"
	WebhookDeliveryStatusParamSucceeded WebhookDeliveryStatusParam = "succeeded"
	WebhookDeliveryStatusParamFailed    WebhookDeliveryStatusParam = "failed"
)

// ReferralCompany is the referred company.
type ReferralCompany struct {
	Name                   string `json:"name"`
	Country                string `json:"country"`
	RegistrationNumber     string `json:"registration_number,omitempty"`
	Website                string `json:"website,omitempty"`
	Sector                 string `json:"sector,omitempty"`
	EstimatedAnnualRevenue *Money `json:"estimated_annual_revenue,omitempty"`
}

// ReferralContact is the person at the referred company.
type ReferralContact struct {
	Name  string `json:"name"`
	Email string `json:"email"`
	Phone string `json:"phone,omitempty"`
}

// ReferralFundingNeed is what the company needs.
type ReferralFundingNeed struct {
	Description string `json:"description,omitempty"`
	Amount      *Money `json:"amount,omitempty"`
}

// ReferralDocument is a document attached to a referral.
type ReferralDocument struct {
	ID          string    `json:"id"`
	Object      string    `json:"object"`
	Filename    string    `json:"filename"`
	Category    string    `json:"category"`
	Size        int64     `json:"size"`
	ContentType *string   `json:"content_type"`
	Origin      string    `json:"origin"`
	CreatedAt   time.Time `json:"created_at"`
}

// Referral is a company referred to Othrfund.
type Referral struct {
	ID              string              `json:"id"`
	Object          string              `json:"object"`
	Environment     string              `json:"environment"`
	ExternalID      *string             `json:"external_id"`
	Status          string              `json:"status"`
	StatusChangedAt time.Time           `json:"status_changed_at"`
	Company         ReferralCompany     `json:"company"`
	Contact         ReferralContact     `json:"contact"`
	FundingNeed     ReferralFundingNeed `json:"funding_need"`
	FundingSecured  *Money              `json:"funding_secured"`
	FundedAt        *time.Time          `json:"funded_at"`
	DeclineReason   *string             `json:"decline_reason"`
	Documents       []ReferralDocument  `json:"documents"`
	Metadata        map[string]string   `json:"metadata"`
	CreatedAt       time.Time           `json:"created_at"`
	UpdatedAt       time.Time           `json:"updated_at"`
}

// ReferralCreateParams is the body of referrals.create.
type ReferralCreateParams struct {
	ExternalID  string               `json:"external_id,omitempty"`
	Company     ReferralCompany      `json:"company"`
	Contact     ReferralContact      `json:"contact"`
	FundingNeed *ReferralFundingNeed `json:"funding_need,omitempty"`
	Metadata    map[string]string    `json:"metadata,omitempty"`
}

// ReferralDocumentUploadParams is the multipart body of
// referrals.documents.upload. File is read to its end before the first
// attempt, so a retry sends the same bytes.
type ReferralDocumentUploadParams struct {
	Category DocumentCategory
	File     io.Reader
	FileName string
}

// SandboxReferralAdvanceParams is the body of sandbox.referrals.advance.
type SandboxReferralAdvanceParams struct {
	To             ReferralStatusParam `json:"to"`
	FundingSecured *Money              `json:"funding_secured,omitempty"`
	DeclineReason  DeclineReasonParam  `json:"decline_reason,omitempty"`
}

// List is one page of a list: newest first, Data, and NextCursor while
// HasMore. Iter on a service walks every page.
type List[T any] struct {
	Object     string  `json:"object"`
	Data       []T     `json:"data"`
	HasMore    bool    `json:"has_more"`
	NextCursor *string `json:"next_cursor"`
}

// The list types of the contract.
type (
	ReferralList        = List[Referral]
	EventList           = List[Event]
	EventTypeList       = List[EventType]
	WebhookEndpointList = List[WebhookEndpoint]
	WebhookDeliveryList = List[WebhookDelivery]
	RequestLogList      = List[RequestLog]
)

// Event is something that happened to a referral. Data holds the JSON of
// the event's data; for every referral.* type it decodes into
// ReferralEventData.
type Event struct {
	ID          string          `json:"id"`
	Object      string          `json:"object"`
	Type        string          `json:"type"`
	APIVersion  string          `json:"api_version"`
	Environment string          `json:"environment"`
	Test        bool            `json:"test"`
	CreatedAt   time.Time       `json:"created_at"`
	Data        json.RawMessage `json:"data"`
}

// ReferralEventData is the data of a referral.* event. PreviousStatus is set
// on the status events, Document on referral.document_added.
type ReferralEventData struct {
	Object         Referral          `json:"object"`
	PreviousStatus *string           `json:"previous_status,omitempty"`
	Document       *ReferralDocument `json:"document,omitempty"`
}

// ReferralData decodes the event's data as ReferralEventData.
func (e *Event) ReferralData() (*ReferralEventData, error) {
	data := new(ReferralEventData)
	if err := json.Unmarshal(e.Data, data); err != nil {
		return nil, err
	}
	return data, nil
}

// EventType is one event type with a sample event.
type EventType struct {
	Object      string `json:"object"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Sample      Event  `json:"sample"`
}

// WebhookEndpoint is a URL that receives the events.
type WebhookEndpoint struct {
	ID             string    `json:"id"`
	Object         string    `json:"object"`
	Environment    string    `json:"environment"`
	URL            string    `json:"url"`
	Description    *string   `json:"description"`
	EventTypes     []string  `json:"event_types"`
	Status         string    `json:"status"`
	DisabledReason *string   `json:"disabled_reason"`
	CreatedAt      time.Time `json:"created_at"`
}

// WebhookEndpointWithSecret is an endpoint with its signing secret, returned
// only by create and roll_secret.
type WebhookEndpointWithSecret struct {
	WebhookEndpoint
	Secret                  string     `json:"secret"`
	PreviousSecretExpiresAt *time.Time `json:"previous_secret_expires_at"`
}

// WebhookEndpointCreateParams is the body of webhookEndpoints.create. No
// EventTypes means every event type.
type WebhookEndpointCreateParams struct {
	URL         string               `json:"url"`
	Description string               `json:"description,omitempty"`
	EventTypes  []EventTypeNameParam `json:"event_types,omitempty"`
}

// WebhookEndpointUpdateParams is the body of webhookEndpoints.update. Only
// the fields that are set are sent. ClearDescription sends a null
// description; AllEventTypes sends an empty event_types, which subscribes
// the endpoint to every event type again. When both EventTypes and
// AllEventTypes are set, AllEventTypes wins.
type WebhookEndpointUpdateParams struct {
	URL              string                     `json:"url,omitempty"`
	Description      string                     `json:"description,omitempty"`
	ClearDescription bool                       `json:"-"`
	EventTypes       []EventTypeNameParam       `json:"event_types,omitempty"`
	AllEventTypes    bool                       `json:"-"`
	Status           WebhookEndpointStatusParam `json:"status,omitempty"`
}

// MarshalJSON sends description null when ClearDescription is set and
// event_types [] when AllEventTypes is set.
func (p WebhookEndpointUpdateParams) MarshalJSON() ([]byte, error) {
	type plain WebhookEndpointUpdateParams
	b, err := json.Marshal(plain(p))
	if err != nil || (!p.ClearDescription && !p.AllEventTypes) {
		return b, err
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &fields); err != nil {
		return nil, err
	}
	if p.ClearDescription {
		fields["description"] = json.RawMessage("null")
	}
	if p.AllEventTypes {
		fields["event_types"] = json.RawMessage("[]")
	}
	return json.Marshal(fields)
}

// WebhookEndpointRollSecretParams is the body of
// webhookEndpoints.rollSecret. GracePeriodSeconds (0 to 604800) is how long
// the old secret keeps signing; nil means the default of 24 hours. Use
// Int(0) to stop the old secret at once.
type WebhookEndpointRollSecretParams struct {
	GracePeriodSeconds *int `json:"grace_period_seconds,omitempty"`
}

// WebhookEndpointTestParams is the body of webhookEndpoints.test.
type WebhookEndpointTestParams struct {
	EventType EventTypeNameParam `json:"event_type"`
}

// DeletedWebhookEndpoint is the answer of webhookEndpoints.delete.
type DeletedWebhookEndpoint struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Deleted bool   `json:"deleted"`
}

// WebhookDelivery is one event sent to one endpoint.
type WebhookDelivery struct {
	ID             string     `json:"id"`
	Object         string     `json:"object"`
	EndpointID     string     `json:"endpoint_id"`
	EventID        string     `json:"event_id"`
	EventType      string     `json:"event_type"`
	Test           bool       `json:"test"`
	Status         string     `json:"status"`
	AttemptCount   int        `json:"attempt_count"`
	NextAttemptAt  *time.Time `json:"next_attempt_at"`
	LastStatusCode *int       `json:"last_status_code"`
	CreatedAt      time.Time  `json:"created_at"`
}

// WebhookAttempt is one try of a delivery.
type WebhookAttempt struct {
	ID              string    `json:"id"`
	Object          string    `json:"object"`
	StartedAt       time.Time `json:"started_at"`
	DurationMs      int       `json:"duration_ms"`
	StatusCode      *int      `json:"status_code"`
	Error           *string   `json:"error"`
	ResponseExcerpt *string   `json:"response_excerpt"`
	Manual          bool      `json:"manual"`
}

// WebhookDeliveryWithAttempts is a delivery with its payload and attempts.
type WebhookDeliveryWithAttempts struct {
	WebhookDelivery
	Payload  Event            `json:"payload"`
	Attempts []WebhookAttempt `json:"attempts"`
}

// RequestLog is one API request.
type RequestLog struct {
	ID             string    `json:"id"`
	Object         string    `json:"object"`
	Environment    string    `json:"environment"`
	KeyID          *string   `json:"key_id"`
	Method         string    `json:"method"`
	Path           string    `json:"path"`
	Status         int       `json:"status"`
	DurationMs     int       `json:"duration_ms"`
	ErrorCode      *string   `json:"error_code"`
	IdempotencyKey *string   `json:"idempotency_key"`
	IP             string    `json:"ip"`
	UserAgent      *string   `json:"user_agent"`
	SDK            *string   `json:"sdk"`
	ResourceID     *string   `json:"resource_id"`
	CreatedAt      time.Time `json:"created_at"`
}

// RequestLogDetail is a request log with its redacted bodies.
type RequestLogDetail struct {
	RequestLog
	RequestBody   json.RawMessage `json:"request_body"`
	ResponseBody  json.RawMessage `json:"response_body"`
	BodyTruncated bool            `json:"body_truncated"`
}

// Me is the org, environment and key a call is made with.
type Me struct {
	Object string `json:"object"`
	Org    struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		LiveStatus string `json:"live_status"`
	} `json:"org"`
	Environment struct {
		ID   string `json:"id"`
		Mode string `json:"mode"`
	} `json:"environment"`
	Key struct {
		ID        string     `json:"id"`
		Name      string     `json:"name"`
		Access    string     `json:"access"`
		Prefix    string     `json:"prefix"`
		Last4     string     `json:"last4"`
		ExpiresAt *time.Time `json:"expires_at"`
	} `json:"key"`
	APIVersion string `json:"api_version"`
}

// ErrorIssue is one problem of a validation error.
type ErrorIssue struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// Int returns a pointer to n, for optional integer parameters.
func Int(n int) *int { return &n }
