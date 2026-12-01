// Package othrfund is the Go client of the Othrfund API
// (https://developer.othrfund.com/docs). Standard library only.
//
//	c := othrfund.New("") // reads OTHRFUND_API_KEY
//	referral, err := c.Referrals.Create(ctx, &othrfund.ReferralCreateParams{…})
//
// Every method sends Othrfund-Version 2026-12-01. Network errors, 409
// request_in_progress, 429 and 5xx answers are retried with backoff (and
// Retry-After) up to MaxRetries times; each POST carries an Idempotency-Key
// that stays the same across its retries. API errors are *Error.
package othrfund

import (
	"context"
	"net/http"
	"os"
	"time"
)

// Version is the SDK version sent in the Othrfund-SDK header.
const Version = "0.1.0"

// APIVersion is the API version every request asks for.
const APIVersion = "2026-12-01"

// DefaultBaseURL is the live and sandbox API; the key picks the environment.
const DefaultBaseURL = "https://api.othrfund.com/v1"

// DefaultMaxRetries is how often a failed request is retried by default.
const DefaultMaxRetries = 2

// Client calls the Othrfund API. It is safe for concurrent use.
type Client struct {
	Referrals        *ReferralService
	Sandbox          *SandboxService
	Events           *EventService
	EventTypes       *EventTypeService
	WebhookEndpoints *WebhookEndpointService
	Logs             *LogService
	Me               *MeService

	apiKey     string
	baseURL    string
	httpClient *http.Client
	maxRetries int
	// sleep waits between attempts; tests replace it.
	sleep func(ctx context.Context, d time.Duration) error
}

// ClientOption configures a Client.
type ClientOption func(*Client)

// WithBaseURL sets the API base, for example http://localhost:8080/v1.
func WithBaseURL(url string) ClientOption {
	return func(c *Client) { c.baseURL = url }
}

// WithHTTPClient sets the HTTP client (default: 60 s timeout per attempt,
// no redirects). The client must not follow redirects: a followed redirect
// turns a POST into a GET that still carries the API key.
func WithHTTPClient(h *http.Client) ClientOption {
	return func(c *Client) { c.httpClient = h }
}

// WithMaxRetries sets how often a failed request is retried (default 2,
// 0 turns retries off).
func WithMaxRetries(n int) ClientOption {
	return func(c *Client) { c.maxRetries = max(n, 0) }
}

// New returns a client for apiKey (of_test_… or of_live_…). An empty key
// reads OTHRFUND_API_KEY.
func New(apiKey string, opts ...ClientOption) *Client {
	if apiKey == "" {
		apiKey = os.Getenv("OTHRFUND_API_KEY")
	}
	c := &Client{
		apiKey:  apiKey,
		baseURL: DefaultBaseURL,
		// A 30x comes back as *Error (api_error), never followed or retried.
		httpClient: &http.Client{
			Timeout:       60 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		maxRetries: DefaultMaxRetries,
		sleep:      sleepContext,
	}
	for _, opt := range opts {
		opt(c)
	}
	c.Referrals = &ReferralService{c: c, Documents: &ReferralDocumentService{c: c}}
	c.Sandbox = &SandboxService{Referrals: &SandboxReferralService{c: c}}
	c.Events = &EventService{c: c}
	c.EventTypes = &EventTypeService{c: c}
	c.WebhookEndpoints = &WebhookEndpointService{c: c, Deliveries: &WebhookDeliveryService{c: c}}
	c.Logs = &LogService{c: c}
	c.Me = &MeService{c: c}
	return c
}

// RequestOption configures one request.
type RequestOption func(*requestConfig)

type requestConfig struct {
	idempotencyKey string
}

// WithIdempotencyKey sends key as the Idempotency-Key of this POST instead
// of a generated one. Reuse it to retry a request yourself: the API answers
// a retry with the same key and body with the first answer. Webhook
// endpoint create and roll_secret take no key; there it is not sent.
func WithIdempotencyKey(key string) RequestOption {
	return func(r *requestConfig) { r.idempotencyKey = key }
}
