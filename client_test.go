package othrfund

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// seen is one request the fake API received.
type seen struct {
	method, path, query string
	header              http.Header
	body                []byte
}

// fakeAPI answers with the handlers in order (the last one repeats) and
// records every request.
type fakeAPI struct {
	mu       sync.Mutex
	requests []seen
	answers  []func(w http.ResponseWriter, r *http.Request)
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	n := len(f.requests)
	f.requests = append(f.requests, seen{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone(), body})
	answer := f.answers[min(n, len(f.answers)-1)]
	f.mu.Unlock()
	answer(w, r)
}

func reply(status int, body string, headers ...string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func apiError(status int, typ, code string) func(http.ResponseWriter, *http.Request) {
	return reply(status, `{"error":{"type":"`+typ+`","code":"`+code+`","message":"m","param":null,"issues":[],"doc_url":"https://developer.othrfund.com/docs/errors#`+code+`","request_id":"req_1"}}`)
}

// hangUp closes the connection without an answer: a network error.
func hangUp(w http.ResponseWriter, _ *http.Request) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		_ = conn.Close()
	}
}

const referralJSON = `{"id":"ref_1","object":"referral","environment":"sandbox","external_id":"x-1","status":"submitted",
"status_changed_at":"2026-12-01T10:00:00Z","company":{"name":"Fixture 1 Ltd","country":"GB","registration_number":null,
"website":null,"sector":null,"estimated_annual_revenue":null},"contact":{"name":"Fixture Contact","email":"c@fixture1.example","phone":null},
"funding_need":{"description":null,"amount":null},"funding_secured":null,"funded_at":null,"decline_reason":null,"documents":[],
"metadata":{},"created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-01T10:00:00Z"}`

// newTestClient returns a client on the fake API whose waits are recorded
// instead of slept.
func newTestClient(t *testing.T, f *fakeAPI, opts ...ClientOption) (*Client, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c := New("of_test_key", append([]ClientOption{WithBaseURL(srv.URL + "/v1")}, opts...)...)
	var waits []time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	return c, &waits
}

var createParams = &ReferralCreateParams{
	ExternalID: "x-1",
	Company:    ReferralCompany{Name: "Fixture 1 Ltd", Country: "GB"},
	Contact:    ReferralContact{Name: "Fixture Contact", Email: "c@fixture1.example"},
}

func TestEveryRequestSendsVersionSDKAndKey(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){reply(201, referralJSON)}}
	c, _ := newTestClient(t, f)
	ref, err := c.Referrals.Create(context.Background(), createParams)
	if err != nil {
		t.Fatal(err)
	}
	if ref.ID != "ref_1" || ref.Company.Name != "Fixture 1 Ltd" || ref.FundingSecured != nil {
		t.Fatalf("decoded %+v", ref)
	}
	if _, err := c.Referrals.Get(context.Background(), "ref_1"); err != nil {
		t.Fatal(err)
	}
	post, get := f.snapshot()[0], f.snapshot()[1]
	for _, r := range f.snapshot() {
		if r.header.Get("Authorization") != "Bearer of_test_key" || r.header.Get("Othrfund-Version") != "2026-12-01" ||
			r.header.Get("Othrfund-SDK") != "go/"+Version {
			t.Fatalf("%s %s headers %v", r.method, r.path, r.header)
		}
	}
	if post.method != "POST" || post.path != "/v1/referrals" || post.header.Get("Content-Type") != "application/json" {
		t.Fatalf("post %+v", post)
	}
	if post.header.Get("Idempotency-Key") == "" {
		t.Fatal("a POST without Idempotency-Key")
	}
	if get.header.Get("Idempotency-Key") != "" || get.path != "/v1/referrals/ref_1" {
		t.Fatalf("get %+v", get)
	}
	var body map[string]any
	_ = json.Unmarshal(post.body, &body)
	if _, ok := body["funding_need"]; ok || body["external_id"] != "x-1" {
		t.Fatalf("body %s", post.body)
	}
}

func TestKeyFromEnvironment(t *testing.T) {
	t.Setenv("OTHRFUND_API_KEY", "of_test_fromenv")
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){reply(200, `{"object":"me"}`)}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	if _, err := New("", WithBaseURL(srv.URL)).Me.Get(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := f.snapshot()[0].header.Get("Authorization"); got != "Bearer of_test_fromenv" {
		t.Fatalf("Authorization %q", got)
	}
}

func TestNoKeyFailsWithoutACall(t *testing.T) {
	t.Setenv("OTHRFUND_API_KEY", "")
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){reply(200, `{}`)}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	if _, err := New("", WithBaseURL(srv.URL)).Me.Get(context.Background()); err == nil || len(f.snapshot()) != 0 {
		t.Fatalf("err %v, %d requests", err, len(f.snapshot()))
	}
}

func TestRetriedPOSTReusesKeyAndBytes(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){
		hangUp, apiError(503, "api_error", "unavailable"), reply(201, referralJSON),
	}}
	c, waits := newTestClient(t, f)
	if _, err := c.Referrals.Create(context.Background(), createParams); err != nil {
		t.Fatal(err)
	}
	if len(f.snapshot()) != 3 || len(*waits) != 2 {
		t.Fatalf("%d requests, waits %v", len(f.snapshot()), *waits)
	}
	first := f.snapshot()[0]
	for _, r := range f.snapshot()[1:] {
		if r.header.Get("Idempotency-Key") != first.header.Get("Idempotency-Key") || !bytes.Equal(r.body, first.body) {
			t.Fatalf("retry differs: key %q body %s", r.header.Get("Idempotency-Key"), r.body)
		}
	}
}

func TestEachPOSTGetsItsOwnKey(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){reply(201, referralJSON)}}
	c, _ := newTestClient(t, f)
	for range 2 {
		if _, err := c.Referrals.Create(context.Background(), createParams); err != nil {
			t.Fatal(err)
		}
	}
	if f.snapshot()[0].header.Get("Idempotency-Key") == f.snapshot()[1].header.Get("Idempotency-Key") {
		t.Fatal("two calls share a key")
	}
}

func TestCallerIdempotencyKey(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){apiError(500, "api_error", "internal"), reply(200, referralJSON)}}
	c, _ := newTestClient(t, f)
	if _, err := c.Referrals.Withdraw(context.Background(), "ref_1", WithIdempotencyKey("mine-1")); err != nil {
		t.Fatal(err)
	}
	for _, r := range f.snapshot() {
		if r.header.Get("Idempotency-Key") != "mine-1" || r.path != "/v1/referrals/ref_1/withdraw" {
			t.Fatalf("%s key %q", r.path, r.header.Get("Idempotency-Key"))
		}
	}
}

func TestRetryAfterIsHonoured(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){
		reply(429, `{"error":{"type":"rate_limit_error","code":"rate_limited","message":"m","param":null,"issues":[]}}`, "Retry-After", "3"),
		reply(200, `{"object":"me"}`),
	}}
	c, waits := newTestClient(t, f)
	if _, err := c.Me.Get(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*waits) != 1 || (*waits)[0] != 3*time.Second {
		t.Fatalf("waits %v", *waits)
	}
}

func TestBackoffGrowsWithoutRetryAfter(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){apiError(502, "api_error", "bad_gateway")}}
	c, waits := newTestClient(t, f, WithMaxRetries(4))
	_, err := c.Me.Get(context.Background())
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Status != 502 || len(f.snapshot()) != 5 {
		t.Fatalf("err %v, %d requests", err, len(f.snapshot()))
	}
	for i, d := range *waits {
		lo, hi := min(initialBackoff<<i, maxBackoff)/2, min(initialBackoff<<i, maxBackoff)
		if d < lo || d > hi {
			t.Fatalf("wait %d = %v, want %v..%v", i, d, lo, hi)
		}
	}
}

func TestRetryAfterIsCappedAndReadsDates(t *testing.T) {
	h := http.Header{}
	h.Set("Retry-After", "3600")
	if d := wait(h, 0); d != maxRetryAfter {
		t.Fatalf("3600 s waits %v", d)
	}
	h.Set("Retry-After", time.Now().Add(10*time.Second).UTC().Format(http.TimeFormat))
	if d := wait(h, 0); d < 8*time.Second || d > 10*time.Second {
		t.Fatalf("date waits %v", d)
	}
}

func TestRequestInProgressRetriesAreCapped(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){apiError(409, "idempotency_error", "request_in_progress")}}
	// Capped at 2 retries even when MaxRetries allows more.
	c, _ := newTestClient(t, f, WithMaxRetries(10))
	_, err := c.Referrals.Create(context.Background(), createParams)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != "request_in_progress" {
		t.Fatalf("err %v", err)
	}
	if len(f.snapshot()) != maxInProgressRetries+1 {
		t.Fatalf("%d requests, want %d", len(f.snapshot()), maxInProgressRetries+1)
	}
}

func TestClientErrorsAreNotRetried(t *testing.T) {
	for _, code := range []string{"already_exists", "invalid_status"} {
		f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){apiError(409, "conflict_error", code)}}
		c, _ := newTestClient(t, f)
		if _, err := c.Referrals.Create(context.Background(), createParams); err == nil || len(f.snapshot()) != 1 {
			t.Fatalf("%s: err %v, %d requests", code, err, len(f.snapshot()))
		}
	}
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){apiError(400, "invalid_request_error", "invalid_parameter")}}
	c, _ := newTestClient(t, f)
	if _, err := c.Referrals.List(context.Background(), nil); err == nil || len(f.snapshot()) != 1 {
		t.Fatalf("400: err %v, %d requests", err, len(f.snapshot()))
	}
}

func TestPOSTWithoutKeyRetriesOnlyOn429(t *testing.T) {
	endpoint := `{"id":"we_1","object":"webhook_endpoint","url":"https://h.example","secret":"whsec_abc"}`
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){apiError(503, "api_error", "unavailable")}}
	c, _ := newTestClient(t, f)
	if _, err := c.WebhookEndpoints.Create(context.Background(), &WebhookEndpointCreateParams{URL: "https://h.example"},
		WithIdempotencyKey("ignored")); err == nil || len(f.snapshot()) != 1 {
		t.Fatalf("503: err %v, %d requests", err, len(f.snapshot()))
	}
	if k := f.snapshot()[0].header.Get("Idempotency-Key"); k != "" {
		t.Fatalf("create sent Idempotency-Key %q", k)
	}
	f = &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){apiError(429, "rate_limit_error", "rate_limited"), reply(200, endpoint)}}
	c, _ = newTestClient(t, f)
	got, err := c.WebhookEndpoints.RollSecret(context.Background(), "we_1", &WebhookEndpointRollSecretParams{GracePeriodSeconds: Int(0)})
	if err != nil || got.Secret != "whsec_abc" || got.ID != "we_1" || len(f.snapshot()) != 2 {
		t.Fatalf("429: %+v %v, %d requests", got, err, len(f.snapshot()))
	}
	if string(f.snapshot()[0].body) != `{"grace_period_seconds":0}` {
		t.Fatalf("roll body %s", f.snapshot()[0].body)
	}
	f = &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){hangUp, reply(200, endpoint)}}
	c, _ = newTestClient(t, f)
	if _, err := c.WebhookEndpoints.RollSecret(context.Background(), "we_1", nil); err == nil || len(f.snapshot()) != 1 {
		t.Fatalf("network error: err %v, %d requests", err, len(f.snapshot()))
	}
}

func TestErrorCarriesTheEnvelope(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){reply(422, `{"error":{"type":"invalid_request_error",
"code":"validation_error","message":"2 problems","param":"company.name","issues":[{"path":"company.name","message":"is required"},
{"path":"contact.email","message":"is not an email"}],"doc_url":"https://developer.othrfund.com/docs/errors#validation_error",
"request_id":"req_abc"}}`)}}
	c, _ := newTestClient(t, f)
	_, err := c.Referrals.Create(context.Background(), createParams)
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("err %T %v", err, err)
	}
	if e.Status != 422 || e.Type != "invalid_request_error" || e.Code != "validation_error" || e.Param != "company.name" ||
		e.RequestID != "req_abc" || len(e.Issues) != 2 || e.Issues[1] != (ErrorIssue{"contact.email", "is not an email"}) ||
		!strings.Contains(e.Error(), "validation_error") {
		t.Fatalf("error %+v", e)
	}
}

func TestErrorWithoutEnvelope(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){reply(404, `<html>not here</html>`, "X-Request-Id", "req_x")}}
	c, _ := newTestClient(t, f)
	_, err := c.Referrals.Get(context.Background(), "ref_1")
	var e *Error
	if !errors.As(err, &e) || e.Status != 404 || e.Type != "api_error" || e.Code != "unexpected_response" || e.RequestID != "req_x" {
		t.Fatalf("err %+v", err)
	}
}

func TestRetriedUploadSendsSameMultipart(t *testing.T) {
	doc := `{"id":"doc_1","object":"referral_document","filename":"a.pdf","category":"accounting","size":5,"content_type":"application/pdf","origin":"integrator","created_at":"2026-12-01T10:00:00Z"}`
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){apiError(500, "api_error", "internal"), reply(201, doc)}}
	c, _ := newTestClient(t, f)
	got, err := c.Referrals.Documents.Upload(context.Background(), "ref_1", &ReferralDocumentUploadParams{
		Category: DocumentCategoryAccounting, File: strings.NewReader("%PDF-"), FileName: "a.pdf",
	})
	if err != nil || got.ID != "doc_1" {
		t.Fatalf("%+v %v", got, err)
	}
	a, b := f.snapshot()[0], f.snapshot()[1]
	if a.header.Get("Content-Type") != b.header.Get("Content-Type") || !bytes.Equal(a.body, b.body) ||
		a.header.Get("Idempotency-Key") != b.header.Get("Idempotency-Key") {
		t.Fatal("the retry sent other bytes, boundary or key")
	}
	if !strings.HasPrefix(a.header.Get("Content-Type"), "multipart/form-data; boundary=") ||
		!bytes.Contains(a.body, []byte("%PDF-")) || !bytes.Contains(a.body, []byte(`name="category"`)) {
		t.Fatalf("multipart %s", a.body)
	}
}

func TestIterWalksEveryPage(t *testing.T) {
	page := func(ids []string, next string) string {
		var data []string
		for _, id := range ids {
			data = append(data, strings.Replace(referralJSON, `"ref_1"`, `"`+id+`"`, 1))
		}
		cursor := "null"
		if next != "" {
			cursor = `"` + next + `"`
		}
		return `{"object":"list","data":[` + strings.Join(data, ",") + `],"has_more":` +
			map[bool]string{true: "true", false: "false"}[next != ""] + `,"next_cursor":` + cursor + `}`
	}
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){reply(200, page([]string{"ref_3", "ref_2"}, "c2")), reply(200, page([]string{"ref_1"}, ""))}}
	c, _ := newTestClient(t, f)
	var ids []string
	for ref, err := range c.Referrals.Iter(context.Background(), &ReferralListParams{Limit: 2, Status: ReferralStatusParamScreening}) {
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, ref.ID)
	}
	if strings.Join(ids, ",") != "ref_3,ref_2,ref_1" {
		t.Fatalf("ids %v", ids)
	}
	if f.snapshot()[0].query != "limit=2&status=screening" || f.snapshot()[1].query != "after=c2&limit=2&status=screening" {
		t.Fatalf("queries %q %q", f.snapshot()[0].query, f.snapshot()[1].query)
	}
}

func TestIterStopsOnError(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){apiError(401, "authentication_error", "invalid_api_key")}}
	c, _ := newTestClient(t, f)
	n := 0
	for _, err := range c.Events.Iter(context.Background(), nil) {
		n++
		if err == nil {
			t.Fatal("no error")
		}
	}
	if n != 1 {
		t.Fatalf("%d items", n)
	}
}

func TestListQuery(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){reply(200, `{"object":"list","data":[],"has_more":false,"next_cursor":null}`)}}
	c, _ := newTestClient(t, f)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if _, err := c.Logs.List(context.Background(), &LogListParams{Status: "4xx", Path: "/v1/referrals", CreatedGte: &at}); err != nil {
		t.Fatal(err)
	}
	if got := f.snapshot()[0].query; got != "created%5Bgte%5D=2026-12-01T10%3A00%3A00Z&path=%2Fv1%2Freferrals&status=4xx" {
		t.Fatalf("query %q", got)
	}
	if _, err := c.WebhookEndpoints.Deliveries.List(context.Background(), "we_1", &WebhookDeliveryListParams{Status: WebhookDeliveryStatusParamSucceeded}); err != nil {
		t.Fatal(err)
	}
	if r := f.snapshot()[1]; r.path != "/v1/webhook_endpoints/we_1/deliveries" || r.query != "status=succeeded" {
		t.Fatalf("%s?%s", r.path, r.query)
	}
}

func TestUpdateCanClearDescription(t *testing.T) {
	b, _ := json.Marshal(&WebhookEndpointUpdateParams{ClearDescription: true, Status: WebhookEndpointStatusParamDisabled})
	if string(b) != `{"description":null,"status":"disabled"}` {
		t.Fatalf("%s", b)
	}
	b, _ = json.Marshal(&WebhookEndpointUpdateParams{EventTypes: []EventTypeNameParam{EventTypeNameParamReferralCreated}})
	if string(b) != `{"event_types":["referral.created"]}` {
		t.Fatalf("%s", b)
	}
}

func TestNetworkErrorAfterRetriesIsReturned(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){hangUp}}
	c, _ := newTestClient(t, f)
	_, err := c.Me.Get(context.Background())
	var apiErr *Error
	if err == nil || errors.As(err, &apiErr) || len(f.snapshot()) != DefaultMaxRetries+1 {
		t.Fatalf("err %v, %d requests", err, len(f.snapshot()))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { time.Sleep(200 * time.Millisecond) }))
	defer srv.Close()
	c = New("of_test_key", WithBaseURL(srv.URL), WithMaxRetries(0))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := c.Me.Get(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout err %v is not context.DeadlineExceeded", err)
	}
}

func TestContextCancelStopsRetries(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){apiError(503, "api_error", "unavailable")}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	c := New("of_test_key", WithBaseURL(srv.URL))
	c.sleep = func(ctx context.Context, d time.Duration) error {
		cancel()
		return sleepContext(ctx, d)
	}
	_, err := c.Me.Get(ctx)
	var apiErr *Error
	if !errors.Is(err, context.Canceled) || !errors.As(err, &apiErr) || apiErr.Status != 503 || len(f.snapshot()) != 1 {
		t.Fatalf("err %v, %d requests", err, len(f.snapshot()))
	}
}

func TestReferralEventData(t *testing.T) {
	e := Event{Data: json.RawMessage(`{"object":` + referralJSON + `,"previous_status":"screening"}`)}
	d, err := e.ReferralData()
	if err != nil || d.Object.ID != "ref_1" || d.PreviousStatus == nil || *d.PreviousStatus != "screening" {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestUnexpected2xxBodyIsAnAPIError(t *testing.T) {
	for _, body := range []string{"", "<html>ok</html>", `{"id":`} {
		f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){reply(200, body, "X-Request-Id", "req_u")}}
		c, _ := newTestClient(t, f)
		_, err := c.Referrals.Get(context.Background(), "ref_1")
		var e *Error
		if !errors.As(err, &e) || e.Type != "api_error" || e.Code != "unexpected_response" || e.Status != 200 ||
			e.RequestID != "req_u" || len(f.snapshot()) != 1 {
			t.Fatalf("body %q: err %v, %d requests", body, err, len(f.snapshot()))
		}
	}
}

func TestBackoffIsEqualJitter(t *testing.T) {
	for attempt := range 64 {
		d := maxBackoff
		if attempt < 5 {
			d = initialBackoff << attempt
		}
		for range 200 {
			if got := backoff(attempt); got < d/2 || got > d {
				t.Fatalf("attempt %d: %v outside %v..%v", attempt, got, d/2, d)
			}
		}
	}
	if initialBackoff<<4 != maxBackoff {
		t.Fatal("the 8 s cap is not 0.5 s << 4")
	}
}

func TestPatchAndDeleteRetryLikeGet(t *testing.T) {
	endpoint := `{"id":"we_1","object":"webhook_endpoint","url":"https://h.example"}`
	deleted := `{"id":"we_1","object":"webhook_endpoint","deleted":true}`
	for _, failure := range []func(http.ResponseWriter, *http.Request){
		hangUp, apiError(503, "api_error", "unavailable"), apiError(429, "rate_limit_error", "rate_limited"),
	} {
		f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){failure, reply(200, endpoint)}}
		c, _ := newTestClient(t, f)
		if _, err := c.WebhookEndpoints.Update(context.Background(), "we_1", &WebhookEndpointUpdateParams{URL: "https://h.example"}); err != nil || len(f.snapshot()) != 2 {
			t.Fatalf("PATCH: err %v, %d requests", err, len(f.snapshot()))
		}
		if !bytes.Equal(f.snapshot()[0].body, f.snapshot()[1].body) || f.snapshot()[0].method != "PATCH" {
			t.Fatal("the PATCH retry sent other bytes")
		}
		f = &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){failure, reply(200, deleted)}}
		c, _ = newTestClient(t, f)
		if got, err := c.WebhookEndpoints.Delete(context.Background(), "we_1"); err != nil || !got.Deleted || len(f.snapshot()) != 2 {
			t.Fatalf("DELETE: err %v, %d requests", err, len(f.snapshot()))
		}
	}
}

func TestUploadBytesDependOnlyOnContent(t *testing.T) {
	doc := `{"id":"doc_1","object":"referral_document","filename":"a.pdf","category":"accounting","size":5,"content_type":null,"origin":"integrator","created_at":"2026-12-01T10:00:00Z"}`
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){reply(201, doc)}}
	c, _ := newTestClient(t, f)
	upload := func(category DocumentCategory, content, name string) {
		t.Helper()
		if _, err := c.Referrals.Documents.Upload(context.Background(), "ref_1", &ReferralDocumentUploadParams{
			Category: category, File: strings.NewReader(content), FileName: name,
		}, WithIdempotencyKey("same-key")); err != nil {
			t.Fatal(err)
		}
	}
	upload(DocumentCategoryAccounting, "%PDF-1", "a.pdf")
	upload(DocumentCategoryAccounting, "%PDF-1", "a.pdf")
	upload(DocumentCategoryAccounting, "%PDF-2", "a.pdf")
	upload(DocumentCategoryLegal, "%PDF-1", "a.pdf")
	upload(DocumentCategoryAccounting, "%PDF-1", "b.pdf")
	r := f.snapshot()
	if r[0].header.Get("Content-Type") != r[1].header.Get("Content-Type") || !bytes.Equal(r[0].body, r[1].body) {
		t.Fatal("the same upload twice sent other bytes")
	}
	if !strings.HasPrefix(r[0].header.Get("Content-Type"), "multipart/form-data; boundary=othrfund-") {
		t.Fatalf("content type %q", r[0].header.Get("Content-Type"))
	}
	for i := 2; i < len(r); i++ {
		if r[i].header.Get("Content-Type") == r[0].header.Get("Content-Type") {
			t.Fatalf("upload %d: another input kept the boundary", i)
		}
	}
}

func TestUpdateCanSubscribeToAllEventTypes(t *testing.T) {
	b, _ := json.Marshal(&WebhookEndpointUpdateParams{AllEventTypes: true})
	if string(b) != `{"event_types":[]}` {
		t.Fatalf("%s", b)
	}
	b, _ = json.Marshal(&WebhookEndpointUpdateParams{AllEventTypes: true, ClearDescription: true, URL: "https://h.example"})
	if string(b) != `{"description":null,"event_types":[],"url":"https://h.example"}` {
		t.Fatalf("%s", b)
	}
}

func TestIterStartsAtTheCallersCursor(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){reply(200, `{"object":"list","data":[],"has_more":false,"next_cursor":null}`)}}
	c, _ := newTestClient(t, f)
	for _, err := range c.Events.Iter(context.Background(), &EventListParams{After: "c9"}) {
		t.Fatal(err)
	}
	if q := f.snapshot()[0].query; q != "after=c9" {
		t.Fatalf("query %q", q)
	}
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

func TestUploadOverTheLimitFailsBeforeSending(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){reply(201, `{}`)}}
	c, _ := newTestClient(t, f)
	_, err := c.Referrals.Documents.Upload(context.Background(), "ref_1", &ReferralDocumentUploadParams{
		Category: DocumentCategoryOther, File: io.LimitReader(zeros{}, MaxUploadBytes+1), FileName: "big.pdf",
	})
	if err == nil || !strings.Contains(err.Error(), "20 MB") || len(f.snapshot()) != 0 {
		t.Fatalf("err %v, %d requests", err, len(f.snapshot()))
	}
}

func TestErrorIssuesNeverNil(t *testing.T) {
	for _, body := range []string{`not json`, `{"error":{"type":"api_error","code":"internal","message":"m","param":null}}`} {
		e := parseError(&http.Response{StatusCode: 500, Header: http.Header{}}, []byte(body))
		if e.Issues == nil {
			t.Fatalf("%s: Issues is nil", body)
		}
	}
}

func TestUploadFilenameEndingInBackslash(t *testing.T) {
	body, contentType, err := multipartBody("accounting", `x\`, []byte("%PDF-"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(body, []byte(`filename="x\\"`)) {
		t.Fatalf("backslash not escaped: %s", body)
	}
	_, params, _ := mime.ParseMediaType(contentType)
	r := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	names := map[string]string{}
	for {
		p, err := r.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names[p.FormName()] = p.FileName()
	}
	if _, ok := names["category"]; !ok || names["file"] != `x\` {
		t.Fatalf("parts %v", names)
	}
}

func TestRedirectIsAnErrorNotFollowed(t *testing.T) {
	f := &fakeAPI{answers: []func(http.ResponseWriter, *http.Request){
		reply(302, "", "Location", "/v1/elsewhere"), reply(200, referralJSON),
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := New("of_test_key", WithBaseURL(srv.URL+"/v1"))
	ref, err := c.Referrals.Create(context.Background(), createParams)
	var e *Error
	if !errors.As(err, &e) || e.Status != 302 || e.Type != "api_error" || e.Code != "unexpected_response" || ref != nil {
		t.Fatalf("ref %+v err %v", ref, err)
	}
	if r := f.snapshot(); len(r) != 1 || r[0].method != "POST" {
		t.Fatalf("%d requests reached the server", len(r))
	}
}
