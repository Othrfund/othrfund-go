package othrfund

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"iter"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// One service per x-sdk prefix of openapi.yaml: referrals.create is
// Client.Referrals.Create, webhookEndpoints.deliveries.retry is
// Client.WebhookEndpoints.Deliveries.Retry.

// do runs a JSON request and decodes the answer into a new T.
func do[T any](ctx context.Context, c *Client, method, path string, query url.Values, body any, opts []RequestOption) (*T, error) {
	r, err := c.jsonRequest(method, path, body)
	if err != nil {
		return nil, err
	}
	r.query = query
	out := new(T)
	if err := c.call(ctx, r, out, opts); err != nil {
		return nil, err
	}
	return out, nil
}

// iterate walks every page of a list, starting at the page list(start)
// returns ("" is the first page).
func iterate[T any](start string, list func(after string) (*List[T], error)) iter.Seq2[*T, error] {
	return func(yield func(*T, error) bool) {
		after := start
		for {
			page, err := list(after)
			if err != nil {
				yield(nil, err)
				return
			}
			for i := range page.Data {
				if !yield(&page.Data[i], nil) {
					return
				}
			}
			if !page.HasMore || page.NextCursor == nil || *page.NextCursor == "" {
				return
			}
			after = *page.NextCursor
		}
	}
}

// Every list takes Limit, the page size (1 to 100; 0 means the default of
// 20), and After, the NextCursor of the previous page.
func paging(limit int, after string) url.Values {
	q := url.Values{}
	if limit != 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	set(q, "after", after)
	return q
}

func set(q url.Values, name, value string) {
	if value != "" {
		q.Set(name, value)
	}
}

func setTime(q url.Values, name string, t *time.Time) {
	if t != nil {
		q.Set(name, t.UTC().Format(time.RFC3339))
	}
}

// ReferralService is referrals.*.
type ReferralService struct {
	c         *Client
	Documents *ReferralDocumentService
}

// ReferralListParams filters referrals.list.
type ReferralListParams struct {
	Limit      int                 `json:"limit,omitempty"`
	After      string              `json:"after,omitempty"`
	Status     ReferralStatusParam `json:"status,omitempty"`
	ExternalID string              `json:"external_id,omitempty"`
	CreatedGte *time.Time          `json:"created[gte],omitempty"`
	CreatedLte *time.Time          `json:"created[lte],omitempty"`
}

func (p *ReferralListParams) values() url.Values {
	if p == nil {
		return nil
	}
	q := paging(p.Limit, p.After)
	set(q, "status", string(p.Status))
	set(q, "external_id", p.ExternalID)
	setTime(q, "created[gte]", p.CreatedGte)
	setTime(q, "created[lte]", p.CreatedLte)
	return q
}

// Create refers a company (POST /referrals).
func (s *ReferralService) Create(ctx context.Context, params *ReferralCreateParams, opts ...RequestOption) (*Referral, error) {
	return do[Referral](ctx, s.c, http.MethodPost, "/referrals", nil, params, opts)
}

// Get returns a referral (GET /referrals/{id}).
func (s *ReferralService) Get(ctx context.Context, id string, opts ...RequestOption) (*Referral, error) {
	return do[Referral](ctx, s.c, http.MethodGet, pathf("/referrals/%s", id), nil, nil, opts)
}

// List returns one page of referrals, newest first (GET /referrals).
func (s *ReferralService) List(ctx context.Context, params *ReferralListParams, opts ...RequestOption) (*ReferralList, error) {
	return do[ReferralList](ctx, s.c, http.MethodGet, "/referrals", params.values(), nil, opts)
}

// Iter walks every referral that matches params, page by page.
func (s *ReferralService) Iter(ctx context.Context, params *ReferralListParams, opts ...RequestOption) iter.Seq2[*Referral, error] {
	p := ReferralListParams{}
	if params != nil {
		p = *params
	}
	return iterate(p.After, func(after string) (*ReferralList, error) {
		p.After = after
		return s.List(ctx, &p, opts...)
	})
}

// Withdraw withdraws a referral (POST /referrals/{id}/withdraw).
func (s *ReferralService) Withdraw(ctx context.Context, id string, opts ...RequestOption) (*Referral, error) {
	return do[Referral](ctx, s.c, http.MethodPost, pathf("/referrals/%s/withdraw", id), nil, nil, opts)
}

// MaxUploadBytes is the largest document the API takes (20 MB).
const MaxUploadBytes = 20 << 20

// ReferralDocumentService is referrals.documents.*.
type ReferralDocumentService struct{ c *Client }

// Upload attaches a document to a referral (POST /referrals/{id}/documents,
// multipart). The file is read into memory first (the API takes at most
// 20 MB), so every retry sends the same bytes with the same boundary.
func (s *ReferralDocumentService) Upload(ctx context.Context, id string, params *ReferralDocumentUploadParams, opts ...RequestOption) (*ReferralDocument, error) {
	if params == nil || params.File == nil {
		return nil, errors.New("othrfund: upload needs a File")
	}
	file, err := io.ReadAll(io.LimitReader(params.File, MaxUploadBytes+1))
	if err != nil {
		return nil, fmt.Errorf("othrfund: read upload: %w", err)
	}
	if len(file) > MaxUploadBytes {
		return nil, fmt.Errorf("othrfund: upload is larger than the API's limit of %d bytes (20 MB)", MaxUploadBytes)
	}
	name := params.FileName
	if name == "" {
		name = "document"
	}
	body, contentType, err := multipartBody(string(params.Category), name, file)
	if err != nil {
		return nil, err
	}
	r := &request{
		method: http.MethodPost, path: pathf("/referrals/%s/documents", id),
		body: body, contentType: contentType, idempotent: true,
	}
	out := new(ReferralDocument)
	if err := s.c.call(ctx, r, out, opts); err != nil {
		return nil, err
	}
	return out, nil
}

// multipartBody encodes an upload. The boundary comes from the content
// ("othrfund-" + 32 hex of its SHA-256), so the same upload sent twice with
// the same Idempotency-Key has the same bytes, as the API's request hash
// requires.
func multipartBody(category, filename string, file []byte) ([]byte, string, error) {
	h := sha256.New()
	for _, field := range []string{category, filename} {
		h.Write([]byte(strconv.Itoa(len(field)) + ":" + field))
	}
	h.Write(file)
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if err := w.SetBoundary("othrfund-" + hex.EncodeToString(h.Sum(nil))[:32]); err != nil {
		return nil, "", err
	}
	if err := w.WriteField("category", category); err != nil {
		return nil, "", err
	}
	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		return nil, "", err
	}
	if _, err := part.Write(file); err != nil {
		return nil, "", err
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), w.FormDataContentType(), nil
}

// SandboxService is sandbox.*.
type SandboxService struct {
	Referrals *SandboxReferralService
}

// SandboxReferralService is sandbox.referrals.*.
type SandboxReferralService struct{ c *Client }

// Advance moves a sandbox referral to another status and fires the same
// events as live (POST /sandbox/referrals/{id}/advance; sandbox keys only).
func (s *SandboxReferralService) Advance(ctx context.Context, id string, params *SandboxReferralAdvanceParams, opts ...RequestOption) (*Referral, error) {
	return do[Referral](ctx, s.c, http.MethodPost, pathf("/sandbox/referrals/%s/advance", id), nil, params, opts)
}

// EventService is events.*.
type EventService struct{ c *Client }

// EventListParams filters events.list.
type EventListParams struct {
	Limit      int                `json:"limit,omitempty"`
	After      string             `json:"after,omitempty"`
	Type       EventTypeNameParam `json:"type,omitempty"`
	ResourceID string             `json:"resource_id,omitempty"`
	CreatedGte *time.Time         `json:"created[gte],omitempty"`
	CreatedLte *time.Time         `json:"created[lte],omitempty"`
}

func (p *EventListParams) values() url.Values {
	if p == nil {
		return nil
	}
	q := paging(p.Limit, p.After)
	set(q, "type", string(p.Type))
	set(q, "resource_id", p.ResourceID)
	setTime(q, "created[gte]", p.CreatedGte)
	setTime(q, "created[lte]", p.CreatedLte)
	return q
}

// List returns one page of events, newest first (GET /events).
func (s *EventService) List(ctx context.Context, params *EventListParams, opts ...RequestOption) (*EventList, error) {
	return do[EventList](ctx, s.c, http.MethodGet, "/events", params.values(), nil, opts)
}

// Iter walks every event that matches params.
func (s *EventService) Iter(ctx context.Context, params *EventListParams, opts ...RequestOption) iter.Seq2[*Event, error] {
	p := EventListParams{}
	if params != nil {
		p = *params
	}
	return iterate(p.After, func(after string) (*EventList, error) {
		p.After = after
		return s.List(ctx, &p, opts...)
	})
}

// Get returns an event (GET /events/{id}).
func (s *EventService) Get(ctx context.Context, id string, opts ...RequestOption) (*Event, error) {
	return do[Event](ctx, s.c, http.MethodGet, pathf("/events/%s", id), nil, nil, opts)
}

// EventTypeService is eventTypes.*.
type EventTypeService struct{ c *Client }

// List returns every event type with a sample (GET /event_types).
func (s *EventTypeService) List(ctx context.Context, opts ...RequestOption) (*EventTypeList, error) {
	return do[EventTypeList](ctx, s.c, http.MethodGet, "/event_types", nil, nil, opts)
}

// WebhookEndpointService is webhookEndpoints.*.
type WebhookEndpointService struct {
	c          *Client
	Deliveries *WebhookDeliveryService
}

// WebhookEndpointListParams pages webhookEndpoints.list.
type WebhookEndpointListParams struct {
	Limit int    `json:"limit,omitempty"`
	After string `json:"after,omitempty"`
}

func (p *WebhookEndpointListParams) values() url.Values {
	if p == nil {
		return nil
	}
	return paging(p.Limit, p.After)
}

// List returns one page of endpoints (GET /webhook_endpoints).
func (s *WebhookEndpointService) List(ctx context.Context, params *WebhookEndpointListParams, opts ...RequestOption) (*WebhookEndpointList, error) {
	return do[WebhookEndpointList](ctx, s.c, http.MethodGet, "/webhook_endpoints", params.values(), nil, opts)
}

// Iter walks every endpoint.
func (s *WebhookEndpointService) Iter(ctx context.Context, params *WebhookEndpointListParams, opts ...RequestOption) iter.Seq2[*WebhookEndpoint, error] {
	p := WebhookEndpointListParams{}
	if params != nil {
		p = *params
	}
	return iterate(p.After, func(after string) (*WebhookEndpointList, error) {
		p.After = after
		return s.List(ctx, &p, opts...)
	})
}

// Create adds an endpoint (POST /webhook_endpoints). Store Secret now: it
// is shown once. This call takes no Idempotency-Key, so it is retried only
// on 429; after a network error, list the endpoints before trying again.
func (s *WebhookEndpointService) Create(ctx context.Context, params *WebhookEndpointCreateParams, opts ...RequestOption) (*WebhookEndpointWithSecret, error) {
	return doWithoutKey[WebhookEndpointWithSecret](ctx, s.c, "/webhook_endpoints", params, opts)
}

// Get returns an endpoint (GET /webhook_endpoints/{id}).
func (s *WebhookEndpointService) Get(ctx context.Context, id string, opts ...RequestOption) (*WebhookEndpoint, error) {
	return do[WebhookEndpoint](ctx, s.c, http.MethodGet, pathf("/webhook_endpoints/%s", id), nil, nil, opts)
}

// Update changes an endpoint (PATCH /webhook_endpoints/{id}).
func (s *WebhookEndpointService) Update(ctx context.Context, id string, params *WebhookEndpointUpdateParams, opts ...RequestOption) (*WebhookEndpoint, error) {
	return do[WebhookEndpoint](ctx, s.c, http.MethodPatch, pathf("/webhook_endpoints/%s", id), nil, params, opts)
}

// Delete removes an endpoint (DELETE /webhook_endpoints/{id}).
func (s *WebhookEndpointService) Delete(ctx context.Context, id string, opts ...RequestOption) (*DeletedWebhookEndpoint, error) {
	return do[DeletedWebhookEndpoint](ctx, s.c, http.MethodDelete, pathf("/webhook_endpoints/%s", id), nil, nil, opts)
}

// RollSecret gives the endpoint a new secret; the old one keeps signing for
// the grace period (POST /webhook_endpoints/{id}/roll_secret). Like Create
// it takes no Idempotency-Key and is retried only on 429.
func (s *WebhookEndpointService) RollSecret(ctx context.Context, id string, params *WebhookEndpointRollSecretParams, opts ...RequestOption) (*WebhookEndpointWithSecret, error) {
	if params == nil {
		params = &WebhookEndpointRollSecretParams{}
	}
	return doWithoutKey[WebhookEndpointWithSecret](ctx, s.c, pathf("/webhook_endpoints/%s/roll_secret", id), params, opts)
}

// Test sends the sample event of a type to the endpoint, marked test
// (POST /webhook_endpoints/{id}/test).
func (s *WebhookEndpointService) Test(ctx context.Context, id string, params *WebhookEndpointTestParams, opts ...RequestOption) (*WebhookDelivery, error) {
	return do[WebhookDelivery](ctx, s.c, http.MethodPost, pathf("/webhook_endpoints/%s/test", id), nil, params, opts)
}

// doWithoutKey is a POST of an operation that takes no Idempotency-Key.
func doWithoutKey[T any](ctx context.Context, c *Client, path string, body any, opts []RequestOption) (*T, error) {
	r, err := c.jsonRequest(http.MethodPost, path, body)
	if err != nil {
		return nil, err
	}
	r.idempotent = false
	out := new(T)
	if err := c.call(ctx, r, out, opts); err != nil {
		return nil, err
	}
	return out, nil
}

// WebhookDeliveryService is webhookEndpoints.deliveries.*.
type WebhookDeliveryService struct{ c *Client }

// WebhookDeliveryListParams filters webhookEndpoints.deliveries.list.
type WebhookDeliveryListParams struct {
	Limit   int                        `json:"limit,omitempty"`
	After   string                     `json:"after,omitempty"`
	Status  WebhookDeliveryStatusParam `json:"status,omitempty"`
	EventID string                     `json:"event_id,omitempty"`
}

func (p *WebhookDeliveryListParams) values() url.Values {
	if p == nil {
		return nil
	}
	q := paging(p.Limit, p.After)
	set(q, "status", string(p.Status))
	set(q, "event_id", p.EventID)
	return q
}

// List returns one page of an endpoint's deliveries
// (GET /webhook_endpoints/{id}/deliveries).
func (s *WebhookDeliveryService) List(ctx context.Context, endpointID string, params *WebhookDeliveryListParams, opts ...RequestOption) (*WebhookDeliveryList, error) {
	return do[WebhookDeliveryList](ctx, s.c, http.MethodGet, pathf("/webhook_endpoints/%s/deliveries", endpointID), params.values(), nil, opts)
}

// Iter walks every delivery of an endpoint that matches params.
func (s *WebhookDeliveryService) Iter(ctx context.Context, endpointID string, params *WebhookDeliveryListParams, opts ...RequestOption) iter.Seq2[*WebhookDelivery, error] {
	p := WebhookDeliveryListParams{}
	if params != nil {
		p = *params
	}
	return iterate(p.After, func(after string) (*WebhookDeliveryList, error) {
		p.After = after
		return s.List(ctx, endpointID, &p, opts...)
	})
}

// Get returns a delivery with its payload and attempts
// (GET /webhook_endpoints/{id}/deliveries/{delivery_id}).
func (s *WebhookDeliveryService) Get(ctx context.Context, endpointID, deliveryID string, opts ...RequestOption) (*WebhookDeliveryWithAttempts, error) {
	return do[WebhookDeliveryWithAttempts](ctx, s.c, http.MethodGet, pathf("/webhook_endpoints/%s/deliveries/%s", endpointID, deliveryID), nil, nil, opts)
}

// Retry sends a delivery again now
// (POST /webhook_endpoints/{id}/deliveries/{delivery_id}/retry).
func (s *WebhookDeliveryService) Retry(ctx context.Context, endpointID, deliveryID string, opts ...RequestOption) (*WebhookDelivery, error) {
	return do[WebhookDelivery](ctx, s.c, http.MethodPost, pathf("/webhook_endpoints/%s/deliveries/%s/retry", endpointID, deliveryID), nil, nil, opts)
}

// LogService is logs.*.
type LogService struct{ c *Client }

// LogListParams filters logs.list. Status is a code ("422") or a class
// ("4xx").
type LogListParams struct {
	Limit      int        `json:"limit,omitempty"`
	After      string     `json:"after,omitempty"`
	Status     string     `json:"status,omitempty"`
	Method     string     `json:"method,omitempty"`
	Path       string     `json:"path,omitempty"`
	KeyID      string     `json:"key_id,omitempty"`
	CreatedGte *time.Time `json:"created[gte],omitempty"`
	CreatedLte *time.Time `json:"created[lte],omitempty"`
}

func (p *LogListParams) values() url.Values {
	if p == nil {
		return nil
	}
	q := paging(p.Limit, p.After)
	set(q, "status", p.Status)
	set(q, "method", p.Method)
	set(q, "path", p.Path)
	set(q, "key_id", p.KeyID)
	setTime(q, "created[gte]", p.CreatedGte)
	setTime(q, "created[lte]", p.CreatedLte)
	return q
}

// List returns one page of request logs, newest first (GET /logs).
func (s *LogService) List(ctx context.Context, params *LogListParams, opts ...RequestOption) (*RequestLogList, error) {
	return do[RequestLogList](ctx, s.c, http.MethodGet, "/logs", params.values(), nil, opts)
}

// Iter walks every request log that matches params.
func (s *LogService) Iter(ctx context.Context, params *LogListParams, opts ...RequestOption) iter.Seq2[*RequestLog, error] {
	p := LogListParams{}
	if params != nil {
		p = *params
	}
	return iterate(p.After, func(after string) (*RequestLogList, error) {
		p.After = after
		return s.List(ctx, &p, opts...)
	})
}

// Get returns a request log with its redacted bodies (GET /logs/{id}).
func (s *LogService) Get(ctx context.Context, id string, opts ...RequestOption) (*RequestLogDetail, error) {
	return do[RequestLogDetail](ctx, s.c, http.MethodGet, pathf("/logs/%s", id), nil, nil, opts)
}

// MeService is me.*.
type MeService struct{ c *Client }

// Get returns the org, environment and key of the client (GET /me).
func (s *MeService) Get(ctx context.Context, opts ...RequestOption) (*Me, error) {
	return do[Me](ctx, s.c, http.MethodGet, "/me", nil, nil, opts)
}
