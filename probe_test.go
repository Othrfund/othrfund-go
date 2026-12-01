package othrfund

// Tester probes for SDK-03 (SPEC §9 and the cross-SDK agreements): retries,
// idempotency keys, Retry-After, context cancel, Iter, VerifyWebhook edges.
// Every read of the fake API's requests goes through snapshot() so the race
// detector stays quiet.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func (f *fakeAPI) snapshot() []seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]seen(nil), f.requests...)
}

func answers(a ...func(http.ResponseWriter, *http.Request)) *fakeAPI {
	return &fakeAPI{answers: a}
}

func TestProbeUploadRetryAfterNetworkErrorKeepsBytesBoundaryKey(t *testing.T) {
	doc := `{"id":"doc_1","object":"referral_document"}`
	f := answers(hangUp, apiError(503, "api_error", "unavailable"), reply(201, doc))
	c, _ := newTestClient(t, f)
	payload := bytes.Repeat([]byte("%PDF-1.7 binary\x00\xff"), 1000)
	if _, err := c.Referrals.Documents.Upload(context.Background(), "ref_1", &ReferralDocumentUploadParams{
		Category: DocumentCategoryBanking, File: bytes.NewReader(payload), FileName: "s.pdf",
	}, WithIdempotencyKey("caller-upload-1")); err != nil {
		t.Fatal(err)
	}
	rs := f.snapshot()
	if len(rs) != 3 {
		t.Fatalf("%d requests, want 3", len(rs))
	}
	for i, r := range rs {
		if r.header.Get("Idempotency-Key") != "caller-upload-1" {
			t.Fatalf("attempt %d key %q", i, r.header.Get("Idempotency-Key"))
		}
		if r.header.Get("Content-Type") != rs[0].header.Get("Content-Type") || !bytes.Equal(r.body, rs[0].body) {
			t.Fatalf("attempt %d differs in boundary or bytes", i)
		}
	}
	if !bytes.Contains(rs[0].body, payload) {
		t.Fatal("payload not in multipart body")
	}
}

func TestProbeCallerKeyOnEveryKeyedPOST(t *testing.T) {
	f := answers(apiError(500, "api_error", "internal"), reply(200, `{"id":"x"}`))
	c, _ := newTestClient(t, f)
	ctx := context.Background()
	calls := map[string]func() error{
		"create":   func() error { _, err := c.Referrals.Create(ctx, createParams, WithIdempotencyKey("k")); return err },
		"withdraw": func() error { _, err := c.Referrals.Withdraw(ctx, "ref_1", WithIdempotencyKey("k")); return err },
		"advance": func() error {
			_, err := c.Sandbox.Referrals.Advance(ctx, "ref_1", &SandboxReferralAdvanceParams{To: ReferralStatusParamMatched}, WithIdempotencyKey("k"))
			return err
		},
		"test": func() error {
			_, err := c.WebhookEndpoints.Test(ctx, "we_1", &WebhookEndpointTestParams{EventType: EventTypeNameParamReferralCreated}, WithIdempotencyKey("k"))
			return err
		},
		"retry": func() error {
			_, err := c.WebhookEndpoints.Deliveries.Retry(ctx, "we_1", "wd_1", WithIdempotencyKey("k"))
			return err
		},
	}
	for name, call := range calls {
		f.mu.Lock()
		f.requests = nil
		f.mu.Unlock()
		if err := call(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		rs := f.snapshot()
		if len(rs) != 2 {
			t.Fatalf("%s: %d requests", name, len(rs))
		}
		for _, r := range rs {
			if r.header.Get("Idempotency-Key") != "k" {
				t.Fatalf("%s: key %q", name, r.header.Get("Idempotency-Key"))
			}
		}
	}
}

func TestProbeClientErrorsNotRetried(t *testing.T) {
	cases := []struct {
		status    int
		typ, code string
	}{
		{401, "authentication_error", "invalid_api_key"},
		{403, "permission_error", "read_only_key"},
		{404, "not_found_error", "not_found"},
		{422, "invalid_request_error", "validation_error"},
		{422, "idempotency_error", "idempotency_key_reused"},
		{409, "conflict_error", "already_exists"},
	}
	for _, tc := range cases {
		for _, method := range []string{"GET", "POST", "PATCH", "DELETE"} {
			f := answers(apiError(tc.status, tc.typ, tc.code))
			c, waits := newTestClient(t, f, WithMaxRetries(5))
			ctx := context.Background()
			var err error
			switch method {
			case "GET":
				_, err = c.Me.Get(ctx)
			case "POST":
				_, err = c.Referrals.Create(ctx, createParams)
			case "PATCH":
				_, err = c.WebhookEndpoints.Update(ctx, "we_1", &WebhookEndpointUpdateParams{})
			case "DELETE":
				_, err = c.WebhookEndpoints.Delete(ctx, "we_1")
			}
			var apiErr *Error
			if !errors.As(err, &apiErr) || apiErr.Status != tc.status || apiErr.Code != tc.code || apiErr.Type != tc.typ {
				t.Fatalf("%d %s %s: err %v", tc.status, tc.code, method, err)
			}
			if n := len(f.snapshot()); n != 1 || len(*waits) != 0 {
				t.Fatalf("%d %s %s: %d requests, waits %v", tc.status, tc.code, method, n, *waits)
			}
		}
	}
}

func TestProbeMaxRetriesZero(t *testing.T) {
	for _, n := range []int{0, -3} {
		for _, a := range []func(http.ResponseWriter, *http.Request){
			hangUp, apiError(503, "api_error", "unavailable"), apiError(429, "rate_limit_error", "rate_limited"),
			apiError(409, "idempotency_error", "request_in_progress"),
		} {
			f := answers(a, reply(201, referralJSON))
			c, waits := newTestClient(t, f, WithMaxRetries(n))
			if _, err := c.Referrals.Create(context.Background(), createParams); err == nil {
				t.Fatalf("MaxRetries %d: no error", n)
			}
			if got := len(f.snapshot()); got != 1 || len(*waits) != 0 {
				t.Fatalf("MaxRetries %d: %d requests, waits %v", n, got, *waits)
			}
		}
	}
}

func TestProbeRetryAfter(t *testing.T) {
	h := http.Header{}
	h.Set("Retry-After", time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat))
	if d := wait(h, 3); d != 0 {
		t.Fatalf("past date waits %v, want 0", d)
	}
	h.Set("Retry-After", time.Now().Add(time.Hour).UTC().Format(http.TimeFormat))
	if d := wait(h, 0); d != maxRetryAfter {
		t.Fatalf("future date +1h waits %v, want %v", d, maxRetryAfter)
	}
	h.Set("Retry-After", "61")
	if d := wait(h, 0); d != 60*time.Second {
		t.Fatalf("61 s waits %v", d)
	}
	h.Set("Retry-After", "0")
	if d := wait(h, 4); d != 0 {
		t.Fatalf("0 s waits %v", d)
	}
	// Retry-After wins over the backoff even when it is longer than 8 s.
	h.Set("Retry-After", "20")
	if d := wait(h, 0); d != 20*time.Second {
		t.Fatalf("20 s waits %v", d)
	}
	for _, junk := range []string{"", "soon", "-5", "1.5"} {
		h.Set("Retry-After", junk)
		if d := wait(h, 0); d < 250*time.Millisecond || d > 500*time.Millisecond {
			t.Fatalf("Retry-After %q waits %v, want backoff 0.25..0.5 s", junk, d)
		}
	}
	// End to end: a past HTTP date on a 503 retries without waiting.
	f := answers(reply(503, `{"error":{"type":"api_error","code":"unavailable","message":"m","param":null,"issues":[]}}`,
		"Retry-After", time.Now().Add(-time.Minute).UTC().Format(http.TimeFormat)), reply(200, `{"object":"me"}`))
	c, waits := newTestClient(t, f)
	if _, err := c.Me.Get(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*waits) != 1 || (*waits)[0] != 0 {
		t.Fatalf("waits %v", *waits)
	}
}

func TestProbeBackoffCurve(t *testing.T) {
	// 0.5 s doubling, cap 8 s, jitter between half and all.
	want := []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 8 * time.Second, 8 * time.Second}
	for i, w := range want {
		for range 200 {
			d := backoff(i)
			if d < w/2 || d > w {
				t.Fatalf("backoff(%d) = %v, want %v..%v", i, d, w/2, w)
			}
		}
	}
	// Large attempt numbers do not overflow into negative or zero waits.
	for _, i := range []int{40, 62, 63, 64, 100} {
		if d := backoff(i); d < 4*time.Second || d > 8*time.Second {
			t.Fatalf("backoff(%d) = %v", i, d)
		}
	}
}

func TestProbeRequestInProgressCapWithNetworkErrorsBetween(t *testing.T) {
	ip := apiError(409, "idempotency_error", "request_in_progress")
	f := answers(ip, hangUp, ip, ip, reply(201, referralJSON))
	c, _ := newTestClient(t, f, WithMaxRetries(10))
	_, err := c.Referrals.Create(context.Background(), createParams)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != "request_in_progress" {
		t.Fatalf("err %v", err)
	}
	if n := len(f.snapshot()); n != 4 {
		t.Fatalf("%d requests, want 4 (3 in-progress answers + 1 network error)", n)
	}
}

func TestProbeContextCancelMidBackoff(t *testing.T) {
	f := answers(apiError(503, "api_error", "unavailable"), reply(200, `{"object":"me"}`))
	srv := newServer(t, f)
	c := New("of_test_key", WithBaseURL(srv), WithMaxRetries(5))
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := c.Me.Get(ctx) // real sleep: backoff(0) is 250..500 ms
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("no error after cancel")
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("cancel took %v; the backoff did not stop", elapsed)
	}
	if n := len(f.snapshot()); n != 1 {
		t.Fatalf("%d requests after cancel", n)
	}
	var lastAPI *Error
	if !errors.Is(err, context.Canceled) || !errors.As(err, &lastAPI) || lastAPI.Status != 503 {
		t.Fatalf("cancel mid-backoff after a 503: %v (Is Canceled %v, As *Error %v)", err, errors.Is(err, context.Canceled), lastAPI)
	}

	// Mid-backoff after a network error: the context error comes back.
	f2 := answers(hangUp, reply(200, `{"object":"me"}`))
	c2 := New("of_test_key", WithBaseURL(newServer(t, f2)), WithMaxRetries(5))
	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel2() }()
	_, err = c2.Me.Get(ctx2)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel after network error: %v is not context.Canceled", err)
	}
	if n := len(f2.snapshot()); n != 1 {
		t.Fatalf("%d requests after cancel", n)
	}
}

func newServer(t *testing.T, h http.Handler) string {
	t.Helper()
	return httptestServer(t, h) + "/v1"
}

func httptestServer(t *testing.T, h http.Handler) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

type errTransport struct{ err error }

func (e errTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, e.err }

var errSentinel = errors.New("sentinel dial failure")

func TestProbeNetworkErrorIsWrapped(t *testing.T) {
	c := New("of_test_key", WithBaseURL("http://api.invalid/v1"), WithHTTPClient(&http.Client{Transport: errTransport{errSentinel}}))
	var waits int
	c.sleep = func(context.Context, time.Duration) error { waits++; return nil }
	_, err := c.Referrals.Create(context.Background(), createParams)
	if !errors.Is(err, errSentinel) {
		t.Fatalf("err %v does not wrap the transport error", err)
	}
	var apiErr *Error
	if errors.As(err, &apiErr) {
		t.Fatal("network error became *Error")
	}
	if waits != DefaultMaxRetries {
		t.Fatalf("%d waits, want %d", waits, DefaultMaxRetries)
	}
}

func TestProbePatchDeleteRetries(t *testing.T) {
	ep := `{"id":"we_1","object":"webhook_endpoint"}`
	for _, method := range []string{"PATCH", "DELETE"} {
		for _, first := range []func(http.ResponseWriter, *http.Request){hangUp, apiError(500, "api_error", "internal"),
			apiError(429, "rate_limit_error", "rate_limited"), apiError(409, "idempotency_error", "request_in_progress")} {
			f := answers(first, reply(200, ep))
			c, _ := newTestClient(t, f)
			var err error
			if method == "PATCH" {
				_, err = c.WebhookEndpoints.Update(context.Background(), "we_1", &WebhookEndpointUpdateParams{URL: "https://h.example"})
			} else {
				_, err = c.WebhookEndpoints.Delete(context.Background(), "we_1")
			}
			rs := f.snapshot()
			if err != nil || len(rs) != 2 {
				t.Fatalf("%s: err %v, %d requests", method, err, len(rs))
			}
			for _, r := range rs {
				if r.method != method || r.header.Get("Idempotency-Key") != "" {
					t.Fatalf("%s: got %s with key %q", method, r.method, r.header.Get("Idempotency-Key"))
				}
			}
			if !bytes.Equal(rs[0].body, rs[1].body) {
				t.Fatalf("%s: retry body differs", method)
			}
		}
	}
}

func TestProbeWebhookCreateRollNoKeyOnly429(t *testing.T) {
	ep := `{"id":"we_1","object":"webhook_endpoint","secret":"whsec_x"}`
	ctx := context.Background()
	for _, op := range []string{"create", "roll"} {
		run := func(c *Client) error {
			if op == "create" {
				_, err := c.WebhookEndpoints.Create(ctx, &WebhookEndpointCreateParams{URL: "https://h.example"}, WithIdempotencyKey("ignored"))
				return err
			}
			_, err := c.WebhookEndpoints.RollSecret(ctx, "we_1", nil, WithIdempotencyKey("ignored"))
			return err
		}
		for _, first := range []func(http.ResponseWriter, *http.Request){hangUp, apiError(500, "api_error", "internal"),
			apiError(502, "api_error", "bad_gateway"), apiError(409, "idempotency_error", "request_in_progress")} {
			f := answers(first, reply(201, ep))
			c, _ := newTestClient(t, f, WithMaxRetries(5))
			if err := run(c); err == nil {
				t.Fatalf("%s: retried a non-429 failure", op)
			}
			if n := len(f.snapshot()); n != 1 {
				t.Fatalf("%s: %d requests", op, n)
			}
		}
		f := answers(reply(429, `{"error":{"type":"rate_limit_error","code":"rate_limited","message":"m","param":null,"issues":[]}}`, "Retry-After", "2"),
			reply(201, ep))
		c, waits := newTestClient(t, f)
		if err := run(c); err != nil {
			t.Fatalf("%s 429: %v", op, err)
		}
		rs := f.snapshot()
		if len(rs) != 2 || len(*waits) != 1 || (*waits)[0] != 2*time.Second {
			t.Fatalf("%s 429: %d requests, waits %v", op, len(rs), *waits)
		}
		for _, r := range rs {
			if _, ok := r.header["Idempotency-Key"]; ok {
				t.Fatalf("%s sent Idempotency-Key", op)
			}
		}
	}
}

func TestProbeErrorParamIssues(t *testing.T) {
	f := answers(reply(409, `{"error":{"type":"conflict_error","code":"already_exists","message":"exists","param":"ref_9","issues":[],
"doc_url":"https://developer.othrfund.com/docs/errors#already_exists","request_id":"req_9"}}`, "X-Request-Id", "req_hdr"))
	c, _ := newTestClient(t, f)
	_, err := c.Referrals.Create(context.Background(), createParams)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Param != "ref_9" || apiErr.RequestID != "req_9" || apiErr.Issues == nil ||
		apiErr.DocURL == "" || apiErr.Status != 409 {
		t.Fatalf("%+v", apiErr)
	}
	if !strings.Contains(err.Error(), "already_exists") {
		t.Fatalf("Error() %q", err.Error())
	}
}

// --- Iter ---

func pageJSON(ids []string, hasMore bool, next string) string {
	var data []string
	for _, id := range ids {
		data = append(data, `{"id":"`+id+`","object":"referral"}`)
	}
	cur := "null"
	if next != "" {
		cur = `"` + next + `"`
	}
	return fmt.Sprintf(`{"object":"list","data":[%s],"has_more":%t,"next_cursor":%s}`, strings.Join(data, ","), hasMore, cur)
}

func TestProbeIterStopsOnHasMoreFalseEvenWithCursor(t *testing.T) {
	f := answers(reply(200, pageJSON([]string{"a", "b"}, true, "c1")), reply(200, pageJSON([]string{"c"}, false, "c2")),
		reply(200, pageJSON([]string{"SHOULD_NOT"}, false, "")))
	c, _ := newTestClient(t, f)
	var got []string
	for r, err := range c.Referrals.Iter(context.Background(), &ReferralListParams{Limit: 2, Status: ReferralStatusParamMatched}) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, r.ID)
	}
	rs := f.snapshot()
	if strings.Join(got, ",") != "a,b,c" || len(rs) != 2 {
		t.Fatalf("got %v, %d requests", got, len(rs))
	}
	if !strings.Contains(rs[1].query, "after=c1") || !strings.Contains(rs[1].query, "status=matched") || !strings.Contains(rs[1].query, "limit=2") {
		t.Fatalf("second page query %q", rs[1].query)
	}
	if strings.Contains(rs[0].query, "after=") {
		t.Fatalf("first page query %q", rs[0].query)
	}
}

func TestProbeIterStopsOnErrorAndOnBreak(t *testing.T) {
	f := answers(reply(200, pageJSON([]string{"a"}, true, "c1")), apiError(401, "authentication_error", "invalid_api_key"),
		reply(200, pageJSON([]string{"z"}, false, "")))
	c, _ := newTestClient(t, f)
	var ids []string
	var errs []error
	for r, err := range c.Referrals.Iter(context.Background(), nil) {
		if err != nil {
			errs = append(errs, err)
			continue // a caller that keeps going must still see the end
		}
		ids = append(ids, r.ID)
	}
	if len(ids) != 1 || len(errs) != 1 || len(f.snapshot()) != 2 {
		t.Fatalf("ids %v errs %v requests %d", ids, errs, len(f.snapshot()))
	}
	var apiErr *Error
	if !errors.As(errs[0], &apiErr) || apiErr.Status != 401 {
		t.Fatalf("err %v", errs[0])
	}
	// Breaking early fetches no further page.
	f = answers(reply(200, pageJSON([]string{"a", "b"}, true, "c1")), reply(200, pageJSON([]string{"c"}, false, "")))
	c, _ = newTestClient(t, f)
	for range c.Referrals.Iter(context.Background(), nil) {
		break
	}
	if n := len(f.snapshot()); n != 1 {
		t.Fatalf("break fetched %d pages", n)
	}
	// Empty list.
	f = answers(reply(200, pageJSON(nil, false, "")))
	c, _ = newTestClient(t, f)
	n := 0
	for range c.Events.Iter(context.Background(), nil) {
		n++
	}
	if n != 0 {
		t.Fatalf("empty list yielded %d", n)
	}
}

func TestProbeDeliveriesIterPath(t *testing.T) {
	f := answers(reply(200, `{"object":"list","data":[{"id":"wd_1"}],"has_more":true,"next_cursor":"x"}`),
		reply(200, `{"object":"list","data":[{"id":"wd_2"}],"has_more":false,"next_cursor":null}`))
	c, _ := newTestClient(t, f)
	n := 0
	for d, err := range c.WebhookEndpoints.Deliveries.Iter(context.Background(), "we/1", &WebhookDeliveryListParams{Status: "failed"}) {
		if err != nil {
			t.Fatal(err)
		}
		_ = d
		n++
	}
	rs := f.snapshot()
	if n != 2 || rs[0].path != "/v1/webhook_endpoints/we/1/deliveries" && rs[0].path != "/v1/webhook_endpoints/we%2F1/deliveries" {
		t.Fatalf("n %d path %q", n, rs[0].path)
	}
}

// --- VerifyWebhook ---

func sign(secret, id, ts string, body []byte) string {
	key, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, "whsec_"))
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + ts + "."))
	mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func signedHeader(secret, id string, ts int64, body []byte) http.Header {
	s := strconv.FormatInt(ts, 10)
	h := http.Header{}
	h.Set("webhook-id", id)
	h.Set("webhook-timestamp", s)
	h.Set("webhook-signature", sign(secret, id, s, body))
	return h
}

func expectVerifyErr(t *testing.T, name string, ev *Event, err error) {
	t.Helper()
	var verr *WebhookVerificationError
	if err == nil || !errors.As(err, &verr) || ev != nil {
		t.Fatalf("%s: event %v err %v (%T)", name, ev, err, err)
	}
}

func TestProbeVerifyWebhookEdges(t *testing.T) {
	body := []byte(`{"id":"evt_1","object":"event","type":"referral.created","data":{"object":{"id":"ref_1"}},"test":true}`)
	now := time.Now().Unix()

	ev, err := VerifyWebhook(body, signedHeader(vectorSecret, "evt_1", now, body), vectorSecret)
	if err != nil || ev == nil || ev.ID != "evt_1" {
		t.Fatalf("valid: %v %v", ev, err)
	}

	tampered := bytes.Replace(body, []byte("ref_1"), []byte("ref_2"), 1)
	ev, err = VerifyWebhook(tampered, signedHeader(vectorSecret, "evt_1", now, body), vectorSecret)
	expectVerifyErr(t, "tampered body", ev, err)

	h := signedHeader(vectorSecret, "evt_1", now, body)
	h.Set("webhook-id", "evt_2")
	ev, err = VerifyWebhook(body, h, vectorSecret)
	expectVerifyErr(t, "tampered id", ev, err)

	other := "whsec_" + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	ev, err = VerifyWebhook(body, signedHeader(vectorSecret, "evt_1", now, body), other)
	expectVerifyErr(t, "wrong secret", ev, err)

	for _, off := range []int64{301, -301, 3600, -3600} {
		ev, err = VerifyWebhook(body, signedHeader(vectorSecret, "evt_1", now+off, body), vectorSecret)
		expectVerifyErr(t, fmt.Sprintf("offset %d s", off), ev, err)
	}
	for _, off := range []int64{299, -299, 0} {
		if _, err := VerifyWebhook(body, signedHeader(vectorSecret, "evt_1", now+off, body), vectorSecret); err != nil {
			t.Fatalf("offset %d s rejected: %v", off, err)
		}
	}

	for _, ts := range []string{"abc", "1.5e9", "", " ", "0x10", strconv.FormatInt(now, 10) + "ms", "99999999999999999999"} {
		h := signedHeader(vectorSecret, "evt_1", now, body)
		h.Set("webhook-timestamp", ts)
		h.Set("webhook-signature", sign(vectorSecret, "evt_1", ts, body))
		ev, err = VerifyWebhook(body, h, vectorSecret)
		expectVerifyErr(t, "timestamp "+strconv.Quote(ts), ev, err)
	}

	// Multiple signatures: a rolling secret sends both; either one verifies.
	oldSecret := other
	s := strconv.FormatInt(now, 10)
	h = http.Header{}
	h.Set("webhook-id", "evt_1")
	h.Set("webhook-timestamp", s)
	h.Set("webhook-signature", sign(oldSecret, "evt_1", s, body)+" "+sign(vectorSecret, "evt_1", s, body))
	for _, sec := range []string{oldSecret, vectorSecret} {
		if _, err := VerifyWebhook(body, h, sec); err != nil {
			t.Fatalf("multi sig with %s: %v", sec, err)
		}
	}
	h.Set("webhook-signature", "v1,garbage!! v1a,"+strings.TrimPrefix(sign(vectorSecret, "evt_1", s, body), "v1,")+" "+sign(oldSecret, "evt_1", s, body))
	ev, err = VerifyWebhook(body, h, vectorSecret)
	expectVerifyErr(t, "only non-matching v1 + v1a", ev, err)

	// Header case: canonical, lower and upper names all read.
	for _, names := range [][3]string{
		{"Webhook-Id", "Webhook-Timestamp", "Webhook-Signature"},
		{"WEBHOOK-ID", "WEBHOOK-TIMESTAMP", "WEBHOOK-SIGNATURE"},
		{"webhook-id", "webhook-timestamp", "webhook-signature"},
	} {
		h := http.Header{}
		h.Set(names[0], "evt_1")
		h.Set(names[1], s)
		h.Set(names[2], sign(vectorSecret, "evt_1", s, body))
		if _, err := VerifyWebhook(body, h, vectorSecret); err != nil {
			t.Fatalf("header names %v: %v", names, err)
		}
	}

	// Missing headers.
	for _, drop := range []string{"webhook-id", "webhook-timestamp", "webhook-signature"} {
		h := signedHeader(vectorSecret, "evt_1", now, body)
		h.Del(drop)
		ev, err = VerifyWebhook(body, h, vectorSecret)
		expectVerifyErr(t, "missing "+drop, ev, err)
	}
	ev, err = VerifyWebhook(body, nil, vectorSecret)
	expectVerifyErr(t, "nil header", ev, err)

	// Empty and junk secrets.
	for _, sec := range []string{"", "whsec_", "whsec_!!!"} {
		ev, err = VerifyWebhook(body, signedHeader(vectorSecret, "evt_1", now, body), sec)
		expectVerifyErr(t, "secret "+strconv.Quote(sec), ev, err)
	}

	// A correctly signed body that is not an event is a verification error.
	notJSON := []byte("not json")
	ev, err = VerifyWebhook(notJSON, signedHeader(vectorSecret, "evt_1", now, notJSON), vectorSecret)
	expectVerifyErr(t, "non-JSON body", ev, err)
}

// A header map built by hand with lower-case keys (not via Set) — what a
// framework adapter might pass. Recorded as behaviour, not a requirement.
func TestProbeVerifyWebhookRawLowercaseMap(t *testing.T) {
	body := []byte(`{"id":"evt_1","object":"event"}`)
	s := strconv.FormatInt(time.Now().Unix(), 10)
	h := http.Header{
		"webhook-id":        {"evt_1"},
		"webhook-timestamp": {s},
		"webhook-signature": {sign(vectorSecret, "evt_1", s, body)},
	}
	_, err := VerifyWebhook(body, h, vectorSecret)
	t.Logf("raw lower-case header map: err = %v", err)
}

func TestProbeConcurrentUse(t *testing.T) {
	var hits atomic.Int64
	srv := httptestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1)%3 == 0 {
			apiError(503, "api_error", "unavailable")(w, r)
			return
		}
		reply(201, referralJSON)(w, r)
	}))
	c := New("of_test_key", WithBaseURL(srv+"/v1"), WithMaxRetries(5))
	c.sleep = func(context.Context, time.Duration) error { return nil }
	errc := make(chan error, 50)
	for range 50 {
		go func() {
			_, err := c.Referrals.Create(context.Background(), createParams)
			errc <- err
		}()
	}
	for range 50 {
		if err := <-errc; err != nil {
			t.Fatal(err)
		}
	}
}

func TestProbeUnexpected2xxBody(t *testing.T) {
	for _, body := range []string{"", "<html>proxy</html>", "{"} {
		f := answers(reply(200, body), reply(200, `{"object":"me"}`))
		c, _ := newTestClient(t, f)
		_, err := c.Me.Get(context.Background())
		var apiErr *Error
		if !errors.As(err, &apiErr) || apiErr.Type != "api_error" || apiErr.Code != "unexpected_response" || apiErr.Status != 200 {
			t.Fatalf("body %q: err %v", body, err)
		}
		if n := len(f.snapshot()); n != 1 {
			t.Fatalf("body %q: %d requests (a 2xx must not be retried)", body, n)
		}
	}
}

func TestProbeUploadBoundaryIsDeterministicAcrossCalls(t *testing.T) {
	doc := `{"id":"doc_1","object":"referral_document"}`
	f := answers(reply(201, doc))
	c, _ := newTestClient(t, f)
	up := func(cat DocumentCategory, name string, data []byte) {
		t.Helper()
		if _, err := c.Referrals.Documents.Upload(context.Background(), "ref_1", &ReferralDocumentUploadParams{
			Category: cat, File: bytes.NewReader(data), FileName: name}, WithIdempotencyKey("same")); err != nil {
			t.Fatal(err)
		}
	}
	data := []byte("--othrfund-\r\nContent-Disposition: fake\r\n%PDF")
	up(DocumentCategoryLegal, "a.pdf", data)
	up(DocumentCategoryLegal, "a.pdf", data)
	up(DocumentCategoryLegal, "b.pdf", data)
	up(DocumentCategoryOther, "a.pdf", data)
	up(DocumentCategoryLegal, "a.pdf", append(append([]byte{}, data...), 'x'))
	up(DocumentCategoryLegal, `we"ird\r\nname.pdf`, data)
	rs := f.snapshot()
	ct := func(i int) string { return rs[i].header.Get("Content-Type") }
	if ct(0) != ct(1) || !bytes.Equal(rs[0].body, rs[1].body) {
		t.Fatal("two separate sends of the same upload differ")
	}
	if !strings.HasPrefix(ct(0), "multipart/form-data; boundary=othrfund-") || len(strings.TrimPrefix(ct(0), "multipart/form-data; boundary=othrfund-")) != 32 {
		t.Fatalf("content type %q", ct(0))
	}
	seenCT := map[string]bool{}
	for i := 1; i < 5; i++ {
		if seenCT[ct(i)] {
			t.Fatalf("send %d reuses a boundary of other content", i)
		}
		seenCT[ct(i)] = true
	}
	// Each body parses back to the right parts.
	for i, r := range rs {
		req, _ := http.NewRequest("POST", "/", bytes.NewReader(r.body))
		req.Header.Set("Content-Type", r.header.Get("Content-Type"))
		if err := req.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
		if req.FormValue("category") == "" || req.MultipartForm.File["file"] == nil {
			t.Fatalf("send %d: parts %v", i, req.MultipartForm)
		}
	}
}
